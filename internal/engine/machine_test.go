package engine

import (
	"context"
	"sync"
	"testing"
	"time"

	"bluelock/internal/bridge"
	"bluelock/internal/model"
	"bluelock/internal/store"
)

type fakeAdapter struct {
	mu               sync.Mutex
	lockCalls        int
	lastMethod       model.LockMethod
	lastSleepDisplay bool
	connectCalls     int
	onEvent          bridge.EventHandler
}

func (f *fakeAdapter) DriverName() string   { return "fake" }
func (f *fakeAdapter) PlatformName() string { return "darwin" }
func (f *fakeAdapter) Capabilities() model.Capabilities {
	return model.Capabilities{
		BleBonding:      true,
		ConnectedRssi:   true,
		ClassicFallback: true,
		ScreenLock:      true,
		UnlockDetection: true,
	}
}
func (f *fakeAdapter) Start(ctx context.Context, onEvent bridge.EventHandler) error {
	f.mu.Lock()
	f.onEvent = onEvent
	f.mu.Unlock()
	return nil
}
func (f *fakeAdapter) StartScan(timeoutSec int) error                   { return nil }
func (f *fakeAdapter) StopScan() error                                  { return nil }
func (f *fakeAdapter) Connect(deviceID string, triggerBonding bool) error {
	f.mu.Lock()
	f.connectCalls++
	f.mu.Unlock()
	return nil
}
func (f *fakeAdapter) Disconnect(deviceID string) error                 { return nil }
func (f *fakeAdapter) ReadRSSI(deviceID string) error                   { return nil }
func (f *fakeAdapter) ClassicProbe(address string, timeoutMs int) error { return nil }
func (f *fakeAdapter) SetAutostart(enabled bool) error                  { return nil }
func (f *fakeAdapter) Close() error                                     { return nil }
func (f *fakeAdapter) LockScreen(method model.LockMethod, sleepDisplay bool) error {
	f.mu.Lock()
	f.lockCalls++
	f.lastMethod = method
	f.lastSleepDisplay = sleepDisplay
	f.mu.Unlock()
	return nil
}

func newTestMachine(t *testing.T) (*Machine, *fakeAdapter, *time.Time) {
	t.Helper()
	st, err := store.New("")
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	ad := &fakeAdapter{}
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	m := NewMachine(st, ad, WithClock(func() time.Time { return now }))
	return m, ad, &now
}

func boolPtr(b bool) *bool { return &b }
func intPtr(v int) *int    { return &v }

func TestAntiDeadlockNeverConnectedDoesNotLock(t *testing.T) {
	m, ad, now := newTestMachine(t)
	if err := m.PairDevice("DEV-1", "iPhone 16 Pro", "4A:00:00:00:00:01"); err != nil {
		t.Fatalf("PairDevice: %v", err)
	}

	// Never connected yet -> disconnect event must NOT enter grace or lock.
	m.HandleBridgeEvent(model.BridgeEvent{Event: "disconnected", DeviceID: "DEV-1", Reason: "timeout"})
	snap := m.Snapshot()
	if snap.State != model.StateConnecting {
		t.Fatalf("expected state connecting, got %s", snap.State)
	}
	*now = now.Add(10 * time.Second)
	m.Tick(*now)
	if ad.lockCalls != 0 {
		t.Fatalf("expected 0 lock calls before ever connecting, got %d", ad.lockCalls)
	}
}

func TestDisconnectGracePeriodRecoveryCancelsLock(t *testing.T) {
	m, ad, now := newTestMachine(t)
	_ = m.PairDevice("DEV-1", "iPhone 16 Pro", "4A:00:00:00:00:01")
	m.HandleBridgeEvent(model.BridgeEvent{Event: "connected", DeviceID: "DEV-1", Bonded: boolPtr(true)})

	// Disconnect triggers 3s grace period.
	m.HandleBridgeEvent(model.BridgeEvent{Event: "disconnected", DeviceID: "DEV-1", Reason: "link_supervision_timeout"})
	if m.Snapshot().State != model.StateGracePeriod {
		t.Fatalf("expected grace_period, got %s", m.Snapshot().State)
	}

	// After 1.5s, signal returns -> lock must be cancelled.
	*now = now.Add(1500 * time.Millisecond)
	m.Tick(*now)
	m.HandleBridgeEvent(model.BridgeEvent{Event: "connected", DeviceID: "DEV-1", Bonded: boolPtr(true)})

	if m.Snapshot().State != model.StateMonitoring {
		t.Fatalf("expected monitoring after recovery, got %s", m.Snapshot().State)
	}
	*now = now.Add(5 * time.Second)
	m.Tick(*now)
	if ad.lockCalls != 0 {
		t.Fatalf("expected 0 lock calls after recovery, got %d", ad.lockCalls)
	}
}

func TestDisconnectGraceExpiresAndLocksThenUnlockCooldownPreventsDeadlock(t *testing.T) {
	m, ad, now := newTestMachine(t)
	_ = m.PairDevice("DEV-1", "iPhone 16 Pro", "4A:00:00:00:00:01")
	m.HandleBridgeEvent(model.BridgeEvent{Event: "connected", DeviceID: "DEV-1", Bonded: boolPtr(true)})

	// Walk away -> disconnect -> grace expires after default 10s -> lock executed.
	m.HandleBridgeEvent(model.BridgeEvent{Event: "disconnected", DeviceID: "DEV-1", Reason: "out_of_range"})
	*now = now.Add(5 * time.Second)
	m.Tick(*now)
	if ad.lockCalls != 0 {
		t.Fatalf("must still be in 10s grace countdown at 5s, got %d lock calls", ad.lockCalls)
	}
	*now = now.Add(5 * time.Second)
	m.Tick(*now)

	if ad.lockCalls != 1 {
		t.Fatalf("expected 1 lock call, got %d", ad.lockCalls)
	}
	if ad.lastMethod != model.LockMethodSACImmediate {
		t.Fatalf("expected sac_immediate on darwin, got %s", ad.lastMethod)
	}
	if !ad.lastSleepDisplay {
		t.Fatalf("expected default sleepDisplay=true on lock")
	}

	// OS confirms screen locked.
	m.HandleBridgeEvent(model.BridgeEvent{Event: "screen_locked"})
	if m.Snapshot().State != model.StateLocked {
		t.Fatalf("expected locked, got %s", m.Snapshot().State)
	}

	// User forgot phone in living room, manually unlocks computer.
	m.HandleBridgeEvent(model.BridgeEvent{Event: "screen_unlocked"})
	if m.Snapshot().State != model.StateUnlockCooldown {
		t.Fatalf("expected unlock_cooldown, got %s", m.Snapshot().State)
	}

	// Cooldown expires after 20s with phone still absent -> must go to connecting, NOT re-lock!
	*now = now.Add(20 * time.Second)
	m.Tick(*now)
	snap := m.Snapshot()
	if snap.State != model.StateConnecting {
		t.Fatalf("expected connecting (anti-deadlock), got %s", snap.State)
	}
	if ad.lockCalls != 1 {
		t.Fatalf("must not trigger deadlock re-lock; lockCalls=%d", ad.lockCalls)
	}
}

func TestRssiProximityModeSmoothingAndHysteresis(t *testing.T) {
	m, ad, now := newTestMachine(t)
	cfg := m.GetConfig()
	cfg.LockMode = model.LockModeRssiProximity
	cfg.RssiThreshold = -75
	cfg.RssiHysteresis = 4
	cfg.RssiHoldSec = 4
	cfg.GracePeriodSec = 2
	cfg.RssiAlpha = 0.5
	if _, err := m.UpdateConfig(cfg); err != nil {
		t.Fatalf("UpdateConfig: %v", err)
	}

	_ = m.PairDevice("DEV-1", "iPhone 16 Pro", "4A:00:00:00:00:01")
	m.HandleBridgeEvent(model.BridgeEvent{Event: "connected", DeviceID: "DEV-1", Bonded: boolPtr(true)})

	// Baseline strong signal.
	m.HandleBridgeEvent(model.BridgeEvent{Event: "rssi", DeviceID: "DEV-1", RSSI: intPtr(-55)})

	// Single momentary glitch to -85 should smooth to -70 (above -75), no trigger.
	*now = now.Add(time.Second)
	m.HandleBridgeEvent(model.BridgeEvent{Event: "rssi", DeviceID: "DEV-1", RSSI: intPtr(-85)})
	if m.Snapshot().State != model.StateMonitoring {
		t.Fatalf("single spike should not trigger grace, got %s", m.Snapshot().State)
	}

	// Sustained walk-away low signal for 5 seconds triggers grace -> lock.
	for i := 0; i < 6; i++ {
		*now = now.Add(time.Second)
		m.HandleBridgeEvent(model.BridgeEvent{Event: "rssi", DeviceID: "DEV-1", RSSI: intPtr(-84)})
	}
	if m.Snapshot().State != model.StateGracePeriod {
		t.Fatalf("expected grace_period after sustained low RSSI, got %s", m.Snapshot().State)
	}
	*now = now.Add(2 * time.Second)
	m.Tick(*now)
	if ad.lockCalls != 1 {
		t.Fatalf("expected lock after RSSI grace expiry, got %d", ad.lockCalls)
	}
}

func TestHostBluetoothOffDefaultPolicyDoesNotLock(t *testing.T) {
	m, ad, now := newTestMachine(t)
	_ = m.PairDevice("DEV-1", "iPhone 16 Pro", "4A:00:00:00:00:01")
	m.HandleBridgeEvent(model.BridgeEvent{Event: "connected", DeviceID: "DEV-1", Bonded: boolPtr(true)})

	m.HandleBridgeEvent(model.BridgeEvent{Event: "bt_state", Powered: boolPtr(false)})
	if m.Snapshot().State != model.StateBluetoothOff {
		t.Fatalf("expected bluetooth_off, got %s", m.Snapshot().State)
	}
	*now = now.Add(10 * time.Second)
	m.Tick(*now)
	if ad.lockCalls != 0 {
		t.Fatalf("host bt off with default policy must not lock, got %d", ad.lockCalls)
	}

	// Turning host BT back on resumes connecting.
	m.HandleBridgeEvent(model.BridgeEvent{Event: "bt_state", Powered: boolPtr(true)})
	if m.Snapshot().State != model.StateConnecting {
		t.Fatalf("expected connecting when BT turns back on, got %s", m.Snapshot().State)
	}
}

func TestPauseResumeAndDryRunSafety(t *testing.T) {
	m, ad, now := newTestMachine(t)
	cfg := m.GetConfig()
	cfg.DryRun = true
	_, _ = m.UpdateConfig(cfg)

	_ = m.PairDevice("DEV-1", "iPhone 16 Pro", "4A:00:00:00:00:01")
	m.HandleBridgeEvent(model.BridgeEvent{Event: "connected", DeviceID: "DEV-1", Bonded: boolPtr(true)})

	// Pause 30 min -> disconnect ignored.
	m.Pause(30)
	if m.Snapshot().State != model.StatePaused {
		t.Fatalf("expected paused, got %s", m.Snapshot().State)
	}
	m.HandleBridgeEvent(model.BridgeEvent{Event: "disconnected", DeviceID: "DEV-1"})
	*now = now.Add(5 * time.Second)
	m.Tick(*now)
	if m.Snapshot().SimulatedLockCount != 0 || ad.lockCalls != 0 {
		t.Fatalf("paused state must not lock")
	}

	// Resume, reconnect, disconnect -> dry-run increments SimulatedLockCount after 10s grace without calling OS LockScreen.
	m.Resume()
	m.HandleBridgeEvent(model.BridgeEvent{Event: "connected", DeviceID: "DEV-1", Bonded: boolPtr(true)})
	m.HandleBridgeEvent(model.BridgeEvent{Event: "disconnected", DeviceID: "DEV-1"})
	*now = now.Add(10 * time.Second)
	m.Tick(*now)

	snap := m.Snapshot()
	if snap.SimulatedLockCount != 1 {
		t.Fatalf("expected 1 simulated lock, got %d", snap.SimulatedLockCount)
	}
	if ad.lockCalls != 0 {
		t.Fatalf("dry-run must NEVER invoke real OS LockScreen; got %d", ad.lockCalls)
	}
}

func TestHeartbeatKeepaliveAndScreenLockedNoFalseLock(t *testing.T) {
	m, ad, now := newTestMachine(t)
	_ = m.PairDevice("DEV-1", "TOUCHANDGO", "4A:00:00:00:00:01")
	m.HandleBridgeEvent(model.BridgeEvent{Event: "connected", DeviceID: "DEV-1", Bonded: boolPtr(true)})

	// Even if RSSI is temporarily unavailable (127), periodic heartbeat events keep monitoring alive.
	for i := 0; i < 10; i++ {
		*now = now.Add(4 * time.Second)
		m.HandleBridgeEvent(model.BridgeEvent{Event: "heartbeat", DeviceID: "DEV-1", BatteryLevel: intPtr(88)})
		m.Tick(*now)
	}
	if m.Snapshot().State != model.StateMonitoring || ad.lockCalls != 0 {
		t.Fatalf("heartbeat events must prevent heartbeat_timeout; state=%s locks=%d", m.Snapshot().State, ad.lockCalls)
	}

	// While screen is locked for 5 minutes with zero BLE polling, must NEVER trigger another lock.
	m.HandleBridgeEvent(model.BridgeEvent{Event: "screen_locked"})
	for i := 0; i < 60; i++ {
		*now = now.Add(5 * time.Second)
		m.Tick(*now)
	}
	if m.Snapshot().State != model.StateLocked || ad.lockCalls != 0 {
		t.Fatalf("screen_locked must never trigger lock; state=%s locks=%d", m.Snapshot().State, ad.lockCalls)
	}

	// Unlock -> 20s cooldown completes while still connected -> heartbeat timer resets cleanly (no immediate timeout!).
	m.HandleBridgeEvent(model.BridgeEvent{Event: "screen_unlocked"})
	*now = now.Add(20 * time.Second)
	m.Tick(*now)
	if m.Snapshot().State != model.StateMonitoring {
		t.Fatalf("expected monitoring after unlock cooldown, got %s", m.Snapshot().State)
	}
	*now = now.Add(4 * time.Second)
	m.Tick(*now)
	if m.Snapshot().State != model.StateMonitoring || ad.lockCalls != 0 {
		t.Fatalf("must not immediately heartbeat_timeout after unlock cooldown; state=%s locks=%d", m.Snapshot().State, ad.lockCalls)
	}
}
