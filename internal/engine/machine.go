package engine

import (
	"context"
	"fmt"
	"runtime"
	"sort"
	"sync"
	"time"

	"bluelock/internal/bridge"
	"bluelock/internal/model"
	"bluelock/internal/store"
)

// Subscriber receives real-time snapshots and event logs (used by SSE broker).
type Subscriber interface {
	OnSnapshot(snap model.StatusSnapshot)
	OnLog(ev model.EventLog)
}

// Machine implements the core BlueLock anti-false-lock state machine.
type Machine struct {
	mu          sync.Mutex
	store       *store.Store
	adapter     bridge.PlatformAdapter
	nowFunc     func() time.Time
	subscribers map[Subscriber]struct{}

	state                   model.State
	bluetoothPowered        bool
	screenLocked            bool
	hasConnectedSinceUnlock bool
	capabilities            model.Capabilities
	platform                string

	activeDevice      *model.Device
	discovered        map[string]model.Device
	rssiTracker       *RssiTracker
	lastHeartbeat     time.Time
	missedHeartbeats  int
	lastProbeAt       time.Time
	classicFailures   int

	graceDeadline    time.Time
	graceDuration    time.Duration
	graceReason      model.LockReason
	cancelSnoozeUntil time.Time
	cooldownDeadline time.Time
	pauseDeadline    time.Time
	pauseIndefinite  bool
	scanDeadline     time.Time

	lockCount          int
	simulatedLockCount int

	cancel context.CancelFunc
	wg     sync.WaitGroup
}

type Option func(*Machine)

func WithClock(fn func() time.Time) Option {
	return func(m *Machine) {
		if fn != nil {
			m.nowFunc = fn
		}
	}
}

func NewMachine(st *store.Store, adapter bridge.PlatformAdapter, opts ...Option) *Machine {
	m := &Machine{
		store:            st,
		adapter:          adapter,
		nowFunc:          time.Now,
		subscribers:      make(map[Subscriber]struct{}),
		state:            model.StateIdle,
		bluetoothPowered: true,
		capabilities:     adapter.Capabilities(),
		platform:         adapter.PlatformName(),
		discovered:       make(map[string]model.Device),
		rssiTracker:      NewRssiTracker(),
	}
	if m.platform == "" {
		m.platform = runtime.GOOS
	}
	for _, opt := range opts {
		opt(m)
	}

	// Restore active device if persisted in config.
	cfg := st.GetConfig()
	if cfg.ActiveDeviceID != "" {
		for _, dev := range st.GetPairedDevices() {
			if dev.ID == cfg.ActiveDeviceID {
				d := dev
				d.Connected = false
				m.activeDevice = &d
				m.state = model.StateConnecting
				break
			}
		}
	}
	return m
}

func (m *Machine) Start(ctx context.Context) error {
	runCtx, cancel := context.WithCancel(ctx)
	m.mu.Lock()
	m.cancel = cancel
	m.mu.Unlock()

	if err := m.adapter.Start(runCtx, m.HandleBridgeEvent); err != nil {
		cancel()
		return err
	}

	// If a paired device was restored on boot, initiate connection right away.
	m.mu.Lock()
	var activeID string
	if m.activeDevice != nil {
		activeID = m.activeDevice.ID
	}
	m.mu.Unlock()
	if activeID != "" {
		_ = m.adapter.Connect(activeID, false)
	}

	m.wg.Add(1)
	go m.tickerLoop(runCtx)
	return nil
}

func (m *Machine) Close() error {
	m.mu.Lock()
	cancel := m.cancel
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	m.wg.Wait()
	return m.adapter.Close()
}

func (m *Machine) Subscribe(sub Subscriber) {
	m.mu.Lock()
	m.subscribers[sub] = struct{}{}
	snap := m.snapshotLocked(m.nowFunc())
	m.mu.Unlock()
	sub.OnSnapshot(snap)
}

func (m *Machine) Unsubscribe(sub Subscriber) {
	m.mu.Lock()
	delete(m.subscribers, sub)
	m.mu.Unlock()
}

func (m *Machine) tickerLoop(ctx context.Context) {
	defer m.wg.Done()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.Tick(m.nowFunc())
		}
	}
}

// Tick evaluates time-driven transitions (grace expiry, cooldown expiry, pause expiry,
// heartbeat supervision, classic fallback probing). Exposed for deterministic testing.
func (m *Machine) Tick(now time.Time) {
	var (
		shouldLock    bool
		lockMethod    model.LockMethod
		shouldConnect string
		shouldProbe   string
		probeTimeout  int
		shouldStop    bool
		broadcast     bool
		logs          []model.EventLog
	)

	m.mu.Lock()
	cfg := m.store.GetConfig()

	// Auto-stop scan after deadline.
	if m.state == model.StateScanning && !m.scanDeadline.IsZero() && !now.Before(m.scanDeadline) {
		m.scanDeadline = time.Time{}
		shouldStop = true
		if m.activeDevice != nil {
			if m.activeDevice.Connected {
				m.state = model.StateMonitoring
			} else {
				m.state = model.StateConnecting
			}
		} else {
			m.state = model.StateIdle
		}
		logs = append(logs, m.recordLocked("info", "scan_timeout", "蓝牙扫描已完成", nil, now))
		broadcast = true
	}

	// Pause timer expiration.
	if m.state == model.StatePaused && !m.pauseIndefinite && !m.pauseDeadline.IsZero() && !now.Before(m.pauseDeadline) {
		m.pauseDeadline = time.Time{}
		logs = append(logs, m.recordLocked("info", "pause_expired", "临时暂停已到期，自动恢复监控", nil, now))
		shouldConnect = m.restoreActiveStateLocked()
		broadcast = true
	}

	// Unlock / wake cooldown expiration.
	if m.state == model.StateUnlockCooldown && !m.cooldownDeadline.IsZero() {
		if !now.Before(m.cooldownDeadline) {
			m.cooldownDeadline = time.Time{}
			if m.activeDevice != nil && m.activeDevice.Connected {
				m.state = model.StateMonitoring
				m.hasConnectedSinceUnlock = true
				m.lastHeartbeat = now
				m.missedHeartbeats = 0
				logs = append(logs, m.recordLocked("info", "cooldown_complete", "解锁保护期结束，iPhone 已在线，恢复正常监控", nil, now))
			} else if m.activeDevice != nil {
				// Anti-deadlock invariant: enter connecting, DO NOT lock if never connected since unlock.
				m.state = model.StateConnecting
				shouldConnect = m.activeDevice.ID
				logs = append(logs, m.recordLocked("info", "cooldown_complete", "解锁保护期结束，尚未检测到 iPhone（防死锁保护生效，等待重连）", nil, now))
			} else {
				m.state = model.StateIdle
			}
		}
		broadcast = true
	}

	// Grace period countdown evaluation.
	if m.state == model.StateGracePeriod && !m.graceDeadline.IsZero() {
		if !now.Before(m.graceDeadline) {
			reason := m.graceReason
			m.graceDeadline = time.Time{}
			m.graceDuration = 0
			m.graceReason = model.LockReasonNone
			shouldLock, lockMethod = m.executeLockLocked(cfg, reason, now, &logs)
		}
		broadcast = true
	}

	// Heartbeat watchdog while monitoring.
	if m.state == model.StateMonitoring && m.activeDevice != nil && m.activeDevice.Connected && !m.lastHeartbeat.IsZero() {
		hbWindow := time.Duration(cfg.HeartbeatIntervalSec) * time.Second
		if now.Sub(m.lastHeartbeat) >= hbWindow {
			m.missedHeartbeats++
			m.lastHeartbeat = now
			if m.missedHeartbeats >= cfg.HeartbeatMissLimit {
				logs = append(logs, m.recordLocked("warn", "heartbeat_timeout",
					fmt.Sprintf("连续 %d 次未收到 BLE 心跳/信号更新", m.missedHeartbeats), nil, now))
				m.enterGraceLocked(cfg, model.LockReasonHeartbeatTimeout, now, &logs)
				broadcast = true
			}
		}
	}

	// Optional Classic Bluetooth fallback probe.
	if cfg.ClassicFallbackEnabled && m.bluetoothPowered && !m.screenLocked &&
		(m.state == model.StateMonitoring || m.state == model.StateConnecting) &&
		m.activeDevice != nil && m.activeDevice.ClassicAddress != "" && !m.activeDevice.Connected {
		interval := time.Duration(cfg.ClassicProbeIntervalSec) * time.Second
		if m.lastProbeAt.IsZero() || now.Sub(m.lastProbeAt) >= interval {
			m.lastProbeAt = now
			shouldProbe = m.activeDevice.ClassicAddress
			probeTimeout = 1800
		}
	}

	var snap model.StatusSnapshot
	if broadcast {
		snap = m.snapshotLocked(now)
	}
	m.mu.Unlock()

	if shouldStop {
		_ = m.adapter.StopScan()
	}
	if shouldConnect != "" {
		_ = m.adapter.Connect(shouldConnect, false)
	}
	if shouldProbe != "" {
		_ = m.adapter.ClassicProbe(shouldProbe, probeTimeout)
	}
	if shouldLock {
		if err := m.adapter.LockScreen(lockMethod, cfg.SleepDisplayOnLock); err != nil {
			m.appendError("lock_failed", fmt.Sprintf("调用系统锁屏失败: %v", err), now)
		}
	}
	if broadcast {
		m.notify(snap, logs)
	}
}

// HandleBridgeEvent ingests asynchronous events from the native macOS/Windows helper or simulator.
func (m *Machine) HandleBridgeEvent(ev model.BridgeEvent) {
	now := m.nowFunc()
	var (
		logs          []model.EventLog
		shouldConnect string
	)

	m.mu.Lock()
	cfg := m.store.GetConfig()

	switch ev.Event {
	case "ready":
		if ev.Capabilities != nil {
			m.capabilities = *ev.Capabilities
		}
		if ev.Platform != "" {
			m.platform = ev.Platform
		}
		if m.state == model.StateAdapterOffline {
			shouldConnect = m.restoreActiveStateLocked()
		}
		logs = append(logs, m.recordLocked("info", "adapter_ready",
			fmt.Sprintf("平台蓝牙驱动就绪 (%s / %s)", m.adapter.DriverName(), m.platform), nil, now))

	case "adapter_offline":
		// Safety rule: helper crash must NEVER trigger false screen lock.
		m.clearGraceLocked()
		m.state = model.StateAdapterOffline
		logs = append(logs, m.recordLocked("error", "adapter_offline", ev.Message, nil, now))

	case "bt_state":
		if ev.Powered != nil {
			wasPowered := m.bluetoothPowered
			m.bluetoothPowered = *ev.Powered
			if !m.bluetoothPowered && wasPowered {
				if m.activeDevice != nil {
					m.activeDevice.Connected = false
				}
				if cfg.LockOnHostBtOff && m.canTriggerLockLocked(cfg) {
					logs = append(logs, m.recordLocked("warn", "host_bt_off",
						"检测到本机蓝牙关闭（已开启关闭即锁策略），进入宽限倒计时", nil, now))
					m.enterGraceLocked(cfg, model.LockReasonHostBluetoothOff, now, &logs)
				} else {
					m.clearGraceLocked()
					m.state = model.StateBluetoothOff
					logs = append(logs, m.recordLocked("warn", "host_bt_off",
						"检测到本机蓝牙已关闭，按防误锁策略暂停监控（不锁屏）", nil, now))
				}
			} else if m.bluetoothPowered && !wasPowered {
				logs = append(logs, m.recordLocked("info", "host_bt_on", "本机蓝牙已重新开启，尝试回连设备", nil, now))
				if m.state == model.StateBluetoothOff {
					shouldConnect = m.restoreActiveStateLocked()
				}
			}
		}

	case "device_discovered":
		if ev.Device != nil {
			d := *ev.Device
			if d.LastSeen.IsZero() {
				d.LastSeen = now.UTC()
			}
			m.discovered[d.ID] = d
		}

	case "bonded":
		if m.activeDevice != nil && (ev.DeviceID == "" || m.activeDevice.ID == ev.DeviceID) {
			m.activeDevice.Bonded = true
			t := now.UTC()
			m.activeDevice.PairedAt = &t
			_ = m.store.UpsertPairedDevice(*m.activeDevice)
			logs = append(logs, m.recordLocked("action", "irk_bonded",
				fmt.Sprintf("iPhone IRK 加密绑定成功（服务：%s）", ev.Service), map[string]any{"deviceId": m.activeDevice.ID}, now))
		}

	case "connected":
		if m.activeDevice != nil && (ev.DeviceID == "" || m.activeDevice.ID == ev.DeviceID) {
			m.activeDevice.Connected = true
			if ev.Name != "" {
				m.activeDevice.Name = ev.Name
			}
			if ev.Address != "" {
				m.activeDevice.Address = ev.Address
			}
			if ev.Bonded != nil && *ev.Bonded {
				m.activeDevice.Bonded = true
			}
			if ev.Transport != "" {
				m.activeDevice.Transport = ev.Transport
			}
			m.activeDevice.LastSeen = now.UTC()
			m.lastHeartbeat = now
			m.missedHeartbeats = 0
			m.classicFailures = 0
			m.hasConnectedSinceUnlock = true
			_ = m.store.UpsertPairedDevice(*m.activeDevice)

			if m.state == model.StateGracePeriod {
				m.clearGraceLocked()
				m.rssiTracker.ResetLowTimer()
				m.state = model.StateMonitoring
				logs = append(logs, m.recordLocked("info", "grace_recovered",
					"宽限期内蓝牙重新连上，已自动取消锁屏", map[string]any{"deviceId": m.activeDevice.ID}, now))
			} else if m.state != model.StatePaused && m.state != model.StateLocked && m.state != model.StateUnlockCooldown {
				m.state = model.StateMonitoring
				logs = append(logs, m.recordLocked("info", "device_connected",
					fmt.Sprintf("已连接 %s，进入守护监控状态", m.activeDevice.Name), map[string]any{"deviceId": m.activeDevice.ID}, now))
			}
		}

	case "disconnected":
		if m.activeDevice != nil && (ev.DeviceID == "" || m.activeDevice.ID == ev.DeviceID) {
			m.activeDevice.Connected = false
			m.rssiTracker.ResetLowTimer()
			reasonText := ev.Reason
			if reasonText == "" {
				reasonText = "connection_lost"
			}
			if m.canTriggerLockLocked(cfg) {
				logs = append(logs, m.recordLocked("warn", "device_disconnected",
					fmt.Sprintf("检测到 %s 蓝牙断开 (%s)", m.activeDevice.Name, reasonText),
					map[string]any{"reason": reasonText}, now))
				m.enterGraceLocked(cfg, model.LockReasonBleDisconnected, now, &logs)
			} else {
				logs = append(logs, m.recordLocked("info", "device_disconnected_ignored",
					fmt.Sprintf("收到断开事件 (%s)，当前状态 [%s] 屏蔽锁屏", reasonText, m.state),
					map[string]any{"state": m.state, "hasConnectedSinceUnlock": m.hasConnectedSinceUnlock}, now))
				if m.state == model.StateMonitoring {
					m.state = model.StateConnecting
				}
			}
		}

	case "heartbeat":
		if m.activeDevice != nil && (ev.DeviceID == "" || m.activeDevice.ID == ev.DeviceID) {
			m.lastHeartbeat = now
			m.missedHeartbeats = 0
			m.activeDevice.LastSeen = now.UTC()
			if ev.BatteryLevel != nil && *ev.BatteryLevel >= 0 {
				m.activeDevice.BatteryLevel = *ev.BatteryLevel
			}
		}

	case "rssi":
		if m.activeDevice != nil && ev.RSSI != nil && (ev.DeviceID == "" || m.activeDevice.ID == ev.DeviceID) {
			m.lastHeartbeat = now
			m.missedHeartbeats = 0
			m.activeDevice.RSSI = *ev.RSSI
			m.activeDevice.LastSeen = now.UTC()
			if ev.BatteryLevel != nil && *ev.BatteryLevel >= 0 {
				m.activeDevice.BatteryLevel = *ev.BatteryLevel
			}

			smoothed, lowFor := m.rssiTracker.Update(*ev.RSSI, now, cfg.RssiThreshold, cfg.RssiHysteresis, cfg.RssiAlpha)
			m.activeDevice.SmoothedRSSI = smoothed

			if cfg.LockMode == model.LockModeRssiProximity {
				holdDur := time.Duration(cfg.RssiHoldSec) * time.Second
				if m.state == model.StateGracePeriod && m.graceReason == model.LockReasonRssiBelowThreshold {
					if smoothed >= float64(cfg.RssiThreshold+cfg.RssiHysteresis) {
						m.clearGraceLocked()
						m.rssiTracker.ResetLowTimer()
						m.state = model.StateMonitoring
						logs = append(logs, m.recordLocked("info", "grace_recovered",
							fmt.Sprintf("信号回升至 %.1f dBm，自动取消锁屏", smoothed), nil, now))
					}
				} else if m.canTriggerLockLocked(cfg) && lowFor >= holdDur {
					logs = append(logs, m.recordLocked("warn", "rssi_threshold_breach",
						fmt.Sprintf("平滑信号 %.1f dBm 持续低于阈值 %d dBm 超过 %ds", smoothed, cfg.RssiThreshold, cfg.RssiHoldSec),
						map[string]any{"smoothedRssi": smoothed, "threshold": cfg.RssiThreshold}, now))
					m.enterGraceLocked(cfg, model.LockReasonRssiBelowThreshold, now, &logs)
				}
			}
		}

	case "mac_rotated":
		if m.activeDevice != nil && (ev.DeviceID == "" || m.activeDevice.ID == ev.DeviceID) {
			if ev.Address != "" {
				m.activeDevice.Address = ev.Address
			}
			m.activeDevice.IRKRotations++
			_ = m.store.UpsertPairedDevice(*m.activeDevice)
			logs = append(logs, m.recordLocked("info", "irk_mac_rotated",
				fmt.Sprintf("iPhone 轮换随机 BLE MAC (%s)，IRK 自动解析并维持在线", ev.Address),
				map[string]any{"irkRotations": m.activeDevice.IRKRotations}, now))
		}

	case "classic_probe_result":
		if m.activeDevice != nil && ev.Reachable != nil {
			if *ev.Reachable {
				m.classicFailures = 0
				m.activeDevice.LastSeen = now.UTC()
				if ev.RSSI != nil {
					m.activeDevice.RSSI = *ev.RSSI
				}
				if m.state == model.StateGracePeriod && m.graceReason == model.LockReasonClassicProbeFailed {
					m.clearGraceLocked()
					m.state = model.StateMonitoring
					logs = append(logs, m.recordLocked("info", "grace_recovered", "经典蓝牙探测恢复可达，已取消锁屏", nil, now))
				}
			} else {
				m.classicFailures++
				if m.classicFailures >= 2 && m.canTriggerLockLocked(cfg) {
					logs = append(logs, m.recordLocked("warn", "classic_probe_failed", "经典蓝牙兜底连续探测失败", nil, now))
					m.enterGraceLocked(cfg, model.LockReasonClassicProbeFailed, now, &logs)
				}
			}
		}

	case "screen_locked":
		m.screenLocked = true
		m.clearGraceLocked()
		m.rssiTracker.ResetLowTimer()
		m.missedHeartbeats = 0
		if m.state != model.StatePaused {
			m.state = model.StateLocked
		}
		logs = append(logs, m.recordLocked("info", "screen_locked", "系统已进入锁屏状态，暂停离身检测与高频探测以省电", nil, now))

	case "screen_unlocked", "system_wake":
		m.screenLocked = false
		m.clearGraceLocked()
		m.rssiTracker.ResetLowTimer()
		// Anti-deadlock rule: reset connection proof unless already connected right now.
		if m.activeDevice == nil || !m.activeDevice.Connected {
			m.hasConnectedSinceUnlock = false
		}
		if m.state != model.StatePaused && m.state != model.StateBluetoothOff && m.activeDevice != nil {
			m.state = model.StateUnlockCooldown
			m.cooldownDeadline = now.Add(time.Duration(cfg.UnlockCooldownSec) * time.Second)
			shouldConnect = m.activeDevice.ID
			label := "屏幕已解锁"
			if ev.Event == "system_wake" {
				label = "系统已唤醒"
			}
			logs = append(logs, m.recordLocked("info", ev.Event,
				fmt.Sprintf("%s，进入 %d 秒解锁保护期并尝试自动回连", label, cfg.UnlockCooldownSec), nil, now))
		}

	case "system_sleep":
		m.clearGraceLocked()
		if m.state != model.StatePaused {
			m.state = model.StateLocked
		}
		logs = append(logs, m.recordLocked("info", "system_sleep", "系统即将休眠，已暂停蓝牙监测", nil, now))

	case "lock_result":
		if ev.Success != nil && !*ev.Success {
			logs = append(logs, m.recordLocked("error", "lock_failed",
				fmt.Sprintf("锁屏执行失败: %s", ev.Message), nil, now))
		}

	case "error":
		logs = append(logs, m.recordLocked("error", "adapter_error",
			fmt.Sprintf("[%s] %s", ev.Code, ev.Message), nil, now))
	}

	snap := m.snapshotLocked(now)
	m.mu.Unlock()

	if shouldConnect != "" {
		_ = m.adapter.Connect(shouldConnect, false)
	}
	m.notify(snap, logs)
}

func (m *Machine) canTriggerLockLocked(cfg model.Config) bool {
	if m.screenLocked {
		return false
	}
	if m.state != model.StateMonitoring {
		return false
	}
	if !m.cancelSnoozeUntil.IsZero() && m.nowFunc().Before(m.cancelSnoozeUntil) {
		return false
	}
	if cfg.LockOnlyAfterConnected && !m.hasConnectedSinceUnlock {
		return false
	}
	return true
}

func (m *Machine) enterGraceLocked(cfg model.Config, reason model.LockReason, now time.Time, logs *[]model.EventLog) {
	if cfg.GracePeriodSec == 0 {
		// Immediate lock on next tick (graceDeadline == now).
		m.state = model.StateGracePeriod
		m.graceDuration = 0
		m.graceDeadline = now
		m.graceReason = reason
		return
	}
	dur := time.Duration(cfg.GracePeriodSec) * time.Second
	m.state = model.StateGracePeriod
	m.graceDuration = dur
	m.graceDeadline = now.Add(dur)
	m.graceReason = reason
	*logs = append(*logs, m.recordLocked("warn", "grace_started",
		fmt.Sprintf("进入 %d 秒锁屏宽限期（原因：%s），期间重连或点击取消即可撤销", cfg.GracePeriodSec, reason),
		map[string]any{"reason": reason, "graceSec": cfg.GracePeriodSec}, now))
}

func (m *Machine) executeLockLocked(cfg model.Config, reason model.LockReason, now time.Time, logs *[]model.EventLog) (bool, model.LockMethod) {
	if cfg.DryRun {
		m.simulatedLockCount++
		m.rssiTracker.ResetLowTimer()
		if m.activeDevice != nil && m.activeDevice.Connected {
			m.state = model.StateMonitoring
		} else if m.activeDevice != nil {
			m.state = model.StateConnecting
			m.hasConnectedSinceUnlock = false
		} else {
			m.state = model.StateIdle
		}
		*logs = append(*logs, m.recordLocked("action", "lock_simulated",
			fmt.Sprintf("[演练模式] 已模拟执行锁屏（原因：%s），未触发真实系统锁屏", reason),
			map[string]any{"reason": reason, "dryRun": true}, now))
		return false, ""
	}

	m.state = model.StateLocking
	m.lockCount++
	method := cfg.LockMethod
	if method == model.LockMethodAuto {
		if m.platform == "windows" {
			method = model.LockMethodLockWorkStation
		} else {
			method = model.LockMethodSACImmediate
		}
	}
	*logs = append(*logs, m.recordLocked("action", "lock_triggered",
		fmt.Sprintf("执行系统立即锁屏（方式：%s，原因：%s）", method, reason),
		map[string]any{"method": method, "reason": reason}, now))
	return true, method
}

func (m *Machine) clearGraceLocked() {
	m.graceDeadline = time.Time{}
	m.graceDuration = 0
	m.graceReason = model.LockReasonNone
}

func (m *Machine) restoreActiveStateLocked() string {
	if !m.bluetoothPowered {
		m.state = model.StateBluetoothOff
		return ""
	}
	if m.activeDevice == nil {
		m.state = model.StateIdle
		return ""
	}
	if m.activeDevice.Connected {
		m.state = model.StateMonitoring
		return ""
	}
	m.state = model.StateConnecting
	return m.activeDevice.ID
}

func (m *Machine) recordLocked(level, evType, msg string, meta map[string]any, now time.Time) model.EventLog {
	return m.store.AppendEvent(level, evType, msg, meta, now)
}

func (m *Machine) appendError(evType, msg string, now time.Time) {
	m.mu.Lock()
	ev := m.recordLocked("error", evType, msg, nil, now)
	snap := m.snapshotLocked(now)
	m.mu.Unlock()
	m.notify(snap, []model.EventLog{ev})
}

func (m *Machine) notify(snap model.StatusSnapshot, logs []model.EventLog) {
	m.mu.Lock()
	subs := make([]Subscriber, 0, len(m.subscribers))
	for s := range m.subscribers {
		subs = append(subs, s)
	}
	m.mu.Unlock()

	for _, s := range subs {
		s.OnSnapshot(snap)
		for _, ev := range logs {
			s.OnLog(ev)
		}
	}
}

// --- User / API Actions ---

func (m *Machine) Snapshot() model.StatusSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snapshotLocked(m.nowFunc())
}

func (m *Machine) snapshotLocked(now time.Time) model.StatusSnapshot {
	var activeCopy *model.Device
	if m.activeDevice != nil {
		d := *m.activeDevice
		activeCopy = &d
	}

	discovered := make([]model.Device, 0, len(m.discovered))
	for _, d := range m.discovered {
		discovered = append(discovered, d)
	}
	sort.Slice(discovered, func(i, j int) bool {
		if discovered[i].IsApple != discovered[j].IsApple {
			return discovered[i].IsApple
		}
		return discovered[i].RSSI > discovered[j].RSSI
	})

	var graceRemMs, graceTotalMs, cooldownRemMs, pauseRemMs int64
	if m.state == model.StateGracePeriod && !m.graceDeadline.IsZero() {
		rem := m.graceDeadline.Sub(now)
		if rem > 0 {
			graceRemMs = rem.Milliseconds()
		}
		graceTotalMs = m.graceDuration.Milliseconds()
	}
	if m.state == model.StateUnlockCooldown && !m.cooldownDeadline.IsZero() {
		rem := m.cooldownDeadline.Sub(now)
		if rem > 0 {
			cooldownRemMs = rem.Milliseconds()
		}
	}
	if m.state == model.StatePaused && !m.pauseIndefinite && !m.pauseDeadline.IsZero() {
		rem := m.pauseDeadline.Sub(now)
		if rem > 0 {
			pauseRemMs = rem.Milliseconds()
		}
	}

	return model.StatusSnapshot{
		State:                   m.state,
		Driver:                  m.adapter.DriverName(),
		Platform:                m.platform,
		Capabilities:            m.capabilities,
		BluetoothPowered:        m.bluetoothPowered,
		ScreenLocked:            m.screenLocked,
		HasConnectedSinceUnlock: m.hasConnectedSinceUnlock,
		ActiveDevice:            activeCopy,
		PairedDevices:           m.store.GetPairedDevices(),
		DiscoveredDevices:       discovered,
		GraceRemainingMs:        graceRemMs,
		GraceTotalMs:            graceTotalMs,
		GraceReason:             m.graceReason,
		CooldownRemainingMs:     cooldownRemMs,
		PauseRemainingMs:        pauseRemMs,
		PauseIndefinite:         m.pauseIndefinite,
		RssiLowForMs:            m.rssiTracker.LowDuration(now).Milliseconds(),
		LockCount:               m.lockCount,
		SimulatedLockCount:      m.simulatedLockCount,
		RssiHistory:             m.rssiTracker.History(),
		Config:                  m.store.GetConfig(),
		UpdatedAt:               now.UTC(),
	}
}

func (m *Machine) StartScan(timeoutSec int) error {
	if timeoutSec <= 0 {
		timeoutSec = 15
	}
	now := m.nowFunc()
	m.mu.Lock()
	if !m.bluetoothPowered {
		m.mu.Unlock()
		return fmt.Errorf("host bluetooth is powered off")
	}
	m.discovered = make(map[string]model.Device)
	m.state = model.StateScanning
	m.scanDeadline = now.Add(time.Duration(timeoutSec) * time.Second)
	ev := m.recordLocked("info", "scan_started", "开始扫描附近的 iPhone / BLE 设备", nil, now)
	snap := m.snapshotLocked(now)
	m.mu.Unlock()

	m.notify(snap, []model.EventLog{ev})
	return m.adapter.StartScan(timeoutSec)
}

func (m *Machine) StopScan() error {
	now := m.nowFunc()
	m.mu.Lock()
	m.scanDeadline = time.Time{}
	if m.state == model.StateScanning {
		_ = m.restoreActiveStateLocked()
	}
	snap := m.snapshotLocked(now)
	m.mu.Unlock()

	m.notify(snap, nil)
	return m.adapter.StopScan()
}

func (m *Machine) PairDevice(deviceID, name, address string) error {
	if deviceID == "" {
		return fmt.Errorf("deviceId is required")
	}
	now := m.nowFunc()
	m.mu.Lock()
	dev, ok := m.discovered[deviceID]
	if !ok {
		dev = model.Device{
			ID:           deviceID,
			Name:         name,
			Address:      address,
			IsApple:      true,
			BatteryLevel: -1,
			Transport:    "ble",
		}
	}
	if name != "" {
		dev.Name = name
	}
	if dev.Name == "" {
		dev.Name = "iPhone"
	}
	if address != "" {
		dev.Address = address
	}
	t := now.UTC()
	dev.PairedAt = &t
	dev.LastSeen = t

	if err := m.store.UpsertPairedDevice(dev); err != nil {
		m.mu.Unlock()
		return err
	}
	cfg := m.store.GetConfig()
	cfg.ActiveDeviceID = dev.ID
	if err := m.store.SaveConfig(cfg); err != nil {
		m.mu.Unlock()
		return err
	}

	m.activeDevice = &dev
	m.rssiTracker.Reset()
	m.scanDeadline = time.Time{}
	m.state = model.StateConnecting
	ev := m.recordLocked("action", "pair_requested",
		fmt.Sprintf("正在连接 %s 并触发 GATT 加密特征读取以完成 IRK 绑定", dev.Name),
		map[string]any{"deviceId": dev.ID}, now)
	snap := m.snapshotLocked(now)
	m.mu.Unlock()

	_ = m.adapter.StopScan()
	m.notify(snap, []model.EventLog{ev})
	return m.adapter.Connect(dev.ID, true)
}

func (m *Machine) SelectDevice(deviceID string) error {
	now := m.nowFunc()
	m.mu.Lock()
	var found *model.Device
	for _, d := range m.store.GetPairedDevices() {
		if d.ID == deviceID {
			copyDev := d
			found = &copyDev
			break
		}
	}
	if found == nil {
		m.mu.Unlock()
		return fmt.Errorf("paired device %q not found", deviceID)
	}
	prevID := ""
	if m.activeDevice != nil && m.activeDevice.ID != deviceID {
		prevID = m.activeDevice.ID
	}
	cfg := m.store.GetConfig()
	cfg.ActiveDeviceID = deviceID
	if err := m.store.SaveConfig(cfg); err != nil {
		m.mu.Unlock()
		return err
	}
	found.Connected = false
	m.activeDevice = found
	m.rssiTracker.Reset()
	m.clearGraceLocked()
	m.hasConnectedSinceUnlock = false
	m.state = model.StateConnecting
	ev := m.recordLocked("info", "device_selected", fmt.Sprintf("切换监控目标设备为 %s", found.Name), nil, now)
	snap := m.snapshotLocked(now)
	m.mu.Unlock()

	if prevID != "" {
		_ = m.adapter.Disconnect(prevID)
	}
	m.notify(snap, []model.EventLog{ev})
	return m.adapter.Connect(deviceID, false)
}

func (m *Machine) RemoveDevice(deviceID string) error {
	now := m.nowFunc()
	m.mu.Lock()
	removed, err := m.store.RemovePairedDevice(deviceID)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	if !removed {
		m.mu.Unlock()
		return fmt.Errorf("device %q not found", deviceID)
	}
	wasActive := m.activeDevice != nil && m.activeDevice.ID == deviceID
	if wasActive {
		m.activeDevice = nil
		m.rssiTracker.Reset()
		m.clearGraceLocked()
		m.hasConnectedSinceUnlock = false
		m.state = model.StateIdle
	}
	ev := m.recordLocked("info", "device_removed", fmt.Sprintf("已移除绑定设备 %s", deviceID), nil, now)
	snap := m.snapshotLocked(now)
	m.mu.Unlock()

	if wasActive {
		_ = m.adapter.Disconnect(deviceID)
	}
	m.notify(snap, []model.EventLog{ev})
	return nil
}

func (m *Machine) Pause(durationMinutes int) {
	now := m.nowFunc()
	m.mu.Lock()
	m.clearGraceLocked()
	m.state = model.StatePaused
	var msg string
	if durationMinutes <= 0 {
		m.pauseIndefinite = true
		m.pauseDeadline = time.Time{}
		msg = "已手动暂停监控（直至手动恢复）"
	} else {
		m.pauseIndefinite = false
		m.pauseDeadline = now.Add(time.Duration(durationMinutes) * time.Minute)
		msg = fmt.Sprintf("已暂停监控 %d 分钟", durationMinutes)
	}
	ev := m.recordLocked("action", "monitor_paused", msg, map[string]any{"durationMinutes": durationMinutes}, now)
	snap := m.snapshotLocked(now)
	m.mu.Unlock()

	m.notify(snap, []model.EventLog{ev})
}

func (m *Machine) Resume() {
	now := m.nowFunc()
	m.mu.Lock()
	m.pauseIndefinite = false
	m.pauseDeadline = time.Time{}
	m.lastHeartbeat = now
	m.missedHeartbeats = 0
	shouldConnect := m.restoreActiveStateLocked()
	ev := m.recordLocked("action", "monitor_resumed", "已恢复蓝牙离身监控", nil, now)
	snap := m.snapshotLocked(now)
	m.mu.Unlock()

	if shouldConnect != "" {
		_ = m.adapter.Connect(shouldConnect, false)
	}
	m.notify(snap, []model.EventLog{ev})
}

func (m *Machine) CancelGrace() bool {
	now := m.nowFunc()
	m.mu.Lock()
	if m.state != model.StateGracePeriod {
		m.mu.Unlock()
		return false
	}
	reason := m.graceReason
	m.clearGraceLocked()
	m.rssiTracker.ResetLowTimer()
	if m.activeDevice != nil && m.activeDevice.Connected {
		m.state = model.StateMonitoring
		// Brief 30s snooze so cancelling a momentary RSSI dip does not re-trigger 4s later.
		m.cancelSnoozeUntil = now.Add(30 * time.Second)
	} else if m.activeDevice != nil {
		// Prevent immediate re-lock until reconnected.
		m.hasConnectedSinceUnlock = false
		m.state = model.StateConnecting
	} else {
		m.state = model.StateIdle
	}
	ev := m.recordLocked("action", "grace_cancelled",
		fmt.Sprintf("用户手动取消本次锁屏（原触发原因：%s，30 秒内免重复提醒）", reason), nil, now)
	snap := m.snapshotLocked(now)
	m.mu.Unlock()

	m.notify(snap, []model.EventLog{ev})
	return true
}

func (m *Machine) LockNow() error {
	now := m.nowFunc()
	var logs []model.EventLog

	m.mu.Lock()
	cfg := m.store.GetConfig()
	m.clearGraceLocked()
	shouldLock, method := m.executeLockLocked(cfg, model.LockReasonManualTest, now, &logs)
	snap := m.snapshotLocked(now)
	m.mu.Unlock()

	m.notify(snap, logs)
	if shouldLock {
		return m.adapter.LockScreen(method, cfg.SleepDisplayOnLock)
	}
	return nil
}

func (m *Machine) GetConfig() model.Config {
	return m.store.GetConfig()
}

func (m *Machine) UpdateConfig(cfg model.Config) (model.Config, error) {
	prev := m.store.GetConfig()
	if cfg.ActiveDeviceID == "" {
		cfg.ActiveDeviceID = prev.ActiveDeviceID
	}
	if cfg.Language == "" {
		if prev.Language != "" {
			cfg.Language = prev.Language
		} else {
			cfg.Language = "zh"
		}
	}
	if err := m.store.SaveConfig(cfg); err != nil {
		return prev, err
	}
	if cfg.LaunchAtLogin != prev.LaunchAtLogin {
		_ = m.adapter.SetAutostart(cfg.LaunchAtLogin)
	}

	now := m.nowFunc()
	m.mu.Lock()
	ev := m.recordLocked("info", "config_updated", "防误锁与蓝牙策略配置已更新", map[string]any{
		"lockMode":               cfg.LockMode,
		"gracePeriodSec":         cfg.GracePeriodSec,
		"unlockCooldownSec":      cfg.UnlockCooldownSec,
		"rssiThreshold":          cfg.RssiThreshold,
		"lockOnlyAfterConnected": cfg.LockOnlyAfterConnected,
		"dryRun":                 cfg.DryRun,
	}, now)
	snap := m.snapshotLocked(now)
	m.mu.Unlock()

	m.notify(snap, []model.EventLog{ev})
	return cfg, nil
}

func (m *Machine) ListEvents(limit int) []model.EventLog {
	return m.store.ListEvents(limit)
}

func (m *Machine) ClearEvents() {
	m.store.ClearEvents()
}

func (m *Machine) TriggerSimAction(action model.SimAction) error {
	sim, ok := m.adapter.(bridge.SimulatorController)
	if !ok {
		return fmt.Errorf("simulator actions are only available when running with --driver=sim")
	}
	return sim.TriggerAction(action)
}
