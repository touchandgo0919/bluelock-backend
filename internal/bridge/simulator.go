package bridge

import (
	"context"
	"crypto/rand"
	"fmt"
	"math/big"
	"runtime"
	"sync"
	"time"

	"bluelock/internal/model"
)

// SimulatorAdapter provides a realistic virtual iPhone + host Bluetooth environment
// for development, frontend previews, and deterministic end-to-end verification.
type SimulatorAdapter struct {
	mu              sync.Mutex
	onEvent         EventHandler
	btPowered       bool
	screenLocked    bool
	connected       bool
	bonded          bool
	activeDeviceID  string
	activeName      string
	currentMAC      string
	targetRSSI      int
	batteryLevel    int
	scanning        bool
	jitterStep      int
	devices         []model.Device
	cancel          context.CancelFunc
	wg              sync.WaitGroup
	emitTelemetry   bool
}

func NewSimulatorAdapter() *SimulatorAdapter {
	return &SimulatorAdapter{
		btPowered:     true,
		targetRSSI:    -56,
		batteryLevel:  84,
		currentMAC:    "4A:8F:2C:91:E0:12",
		emitTelemetry: true,
		devices: []model.Device{
			{
				ID:             "SIM-IPHONE-16-PRO",
				Name:           "iPhone 16 Pro",
				Address:        "4A:8F:2C:91:E0:12",
				ClassicAddress: "A4:83:E7:2B:90:11",
				IsApple:        true,
				RSSI:           -54,
				BatteryLevel:   84,
				Transport:      "ble",
			},
			{
				ID:             "SIM-IPHONE-15",
				Name:           "iPhone 15 (Work)",
				Address:        "6C:12:AF:74:33:90",
				ClassicAddress: "A4:83:E7:55:10:02",
				IsApple:        true,
				RSSI:           -67,
				BatteryLevel:   62,
				Transport:      "ble",
			},
			{
				ID:           "SIM-WATCH-ULTRA",
				Name:         "Apple Watch Ultra 2",
				Address:      "5E:9A:01:44:BC:08",
				IsApple:      true,
				RSSI:         -71,
				BatteryLevel: 91,
				Transport:    "ble",
			},
		},
	}
}

func (s *SimulatorAdapter) DriverName() string   { return "simulator" }
func (s *SimulatorAdapter) PlatformName() string { return runtime.GOOS }

func (s *SimulatorAdapter) Capabilities() model.Capabilities {
	return model.Capabilities{
		BleBonding:        true,
		ConnectedRssi:     true,
		ClassicFallback:   true,
		ScreenLock:        true,
		UnlockDetection:   true,
		SimulatorControls: true,
	}
}

func (s *SimulatorAdapter) Start(ctx context.Context, onEvent EventHandler) error {
	s.mu.Lock()
	s.onEvent = onEvent
	runCtx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	caps := s.Capabilities()
	powered := s.btPowered
	s.mu.Unlock()

	s.emit(model.BridgeEvent{
		Event:        "ready",
		Platform:     s.PlatformName(),
		Capabilities: &caps,
		Timestamp:    time.Now().UTC(),
	})
	s.emit(model.BridgeEvent{
		Event:     "bt_state",
		Powered:   &powered,
		State:     "poweredOn",
		Timestamp: time.Now().UTC(),
	})

	s.wg.Add(1)
	go s.telemetryLoop(runCtx)
	return nil
}

func (s *SimulatorAdapter) telemetryLoop(ctx context.Context) {
	defer s.wg.Done()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	jitterPattern := []int{0, -1, 1, -2, 1, 0, 2, -1}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.mu.Lock()
			shouldEmit := s.emitTelemetry && s.btPowered && s.connected && !s.screenLocked && s.activeDeviceID != ""
			devID := s.activeDeviceID
			rssi := s.targetRSSI + jitterPattern[s.jitterStep%len(jitterPattern)]
			s.jitterStep++
			bat := s.batteryLevel
			s.mu.Unlock()

			if shouldEmit {
				s.emit(model.BridgeEvent{
					Event:        "rssi",
					DeviceID:     devID,
					RSSI:         &rssi,
					BatteryLevel: &bat,
					Timestamp:    time.Now().UTC(),
				})
			}
		}
	}
}

func (s *SimulatorAdapter) emit(ev model.BridgeEvent) {
	s.mu.Lock()
	h := s.onEvent
	s.mu.Unlock()
	if h != nil {
		h(ev)
	}
}

func (s *SimulatorAdapter) StartScan(timeoutSec int) error {
	s.mu.Lock()
	if !s.btPowered {
		s.mu.Unlock()
		return fmt.Errorf("host bluetooth is powered off")
	}
	s.scanning = true
	devs := make([]model.Device, len(s.devices))
	copy(devs, s.devices)
	s.mu.Unlock()

	go func() {
		for i := range devs {
			s.mu.Lock()
			stillScanning := s.scanning
			s.mu.Unlock()
			if !stillScanning {
				return
			}
			d := devs[i]
			d.LastSeen = time.Now().UTC()
			s.emit(model.BridgeEvent{
				Event:     "device_discovered",
				Device:    &d,
				Timestamp: d.LastSeen,
			})
			time.Sleep(150 * time.Millisecond)
		}
	}()
	return nil
}

func (s *SimulatorAdapter) StopScan() error {
	s.mu.Lock()
	s.scanning = false
	s.mu.Unlock()
	return nil
}

func (s *SimulatorAdapter) Connect(deviceID string, triggerBonding bool) error {
	s.mu.Lock()
	if !s.btPowered {
		s.mu.Unlock()
		return fmt.Errorf("host bluetooth is powered off")
	}
	name := "iPhone 16 Pro"
	addr := s.currentMAC
	for _, d := range s.devices {
		if d.ID == deviceID {
			name = d.Name
			addr = d.Address
			break
		}
	}
	s.activeDeviceID = deviceID
	s.activeName = name
	s.currentMAC = addr
	s.connected = true
	if triggerBonding {
		s.bonded = true
	}
	bonded := s.bonded
	rssi := s.targetRSSI
	bat := s.batteryLevel
	s.mu.Unlock()

	if triggerBonding {
		s.emit(model.BridgeEvent{
			Event:     "bonded",
			DeviceID:  deviceID,
			Service:   "ANCS (7905F431-B5CE-4E99-A04F-4B1E122D00D0)",
			Timestamp: time.Now().UTC(),
		})
	}
	s.emit(model.BridgeEvent{
		Event:     "connected",
		DeviceID:  deviceID,
		Name:      name,
		Address:   addr,
		Bonded:    &bonded,
		Transport: "ble",
		Timestamp: time.Now().UTC(),
	})
	s.emit(model.BridgeEvent{
		Event:        "rssi",
		DeviceID:     deviceID,
		RSSI:         &rssi,
		BatteryLevel: &bat,
		Timestamp:    time.Now().UTC(),
	})
	return nil
}

func (s *SimulatorAdapter) Disconnect(deviceID string) error {
	s.mu.Lock()
	wasConnected := s.connected && (deviceID == "" || s.activeDeviceID == deviceID)
	devID := s.activeDeviceID
	s.connected = false
	s.mu.Unlock()

	if wasConnected {
		s.emit(model.BridgeEvent{
			Event:     "disconnected",
			DeviceID:  devID,
			Reason:    "manual_disconnect",
			Transport: "ble",
			Timestamp: time.Now().UTC(),
		})
	}
	return nil
}

func (s *SimulatorAdapter) ReadRSSI(deviceID string) error {
	s.mu.Lock()
	if !s.btPowered || !s.connected {
		s.mu.Unlock()
		return nil
	}
	rssi := s.targetRSSI
	bat := s.batteryLevel
	devID := s.activeDeviceID
	s.mu.Unlock()

	s.emit(model.BridgeEvent{
		Event:        "rssi",
		DeviceID:     devID,
		RSSI:         &rssi,
		BatteryLevel: &bat,
		Timestamp:    time.Now().UTC(),
	})
	return nil
}

func (s *SimulatorAdapter) ClassicProbe(address string, timeoutMs int) error {
	s.mu.Lock()
	reachable := s.btPowered && s.connected
	rssi := s.targetRSSI
	s.mu.Unlock()

	s.emit(model.BridgeEvent{
		Event:     "classic_probe_result",
		Address:   address,
		Reachable: &reachable,
		RSSI:      &rssi,
		Timestamp: time.Now().UTC(),
	})
	return nil
}

func (s *SimulatorAdapter) LockScreen(method model.LockMethod, sleepDisplay bool) error {
	s.mu.Lock()
	s.screenLocked = true
	s.mu.Unlock()

	ok := true
	s.emit(model.BridgeEvent{
		Event:     "lock_result",
		Success:   &ok,
		Method:    method,
		Timestamp: time.Now().UTC(),
	})
	s.emit(model.BridgeEvent{
		Event:     "screen_locked",
		Timestamp: time.Now().UTC(),
	})
	return nil
}

func (s *SimulatorAdapter) SetAutostart(enabled bool) error {
	return nil
}

func (s *SimulatorAdapter) TriggerAction(action model.SimAction) error {
	switch action.Action {
	case "set_rssi":
		if action.RSSI < -100 || action.RSSI > -30 {
			return fmt.Errorf("rssi must be between -100 and -30")
		}
		s.mu.Lock()
		s.targetRSSI = action.RSSI
		connected := s.connected && s.btPowered
		devID := s.activeDeviceID
		bat := s.batteryLevel
		s.mu.Unlock()
		if connected && devID != "" {
			rssi := action.RSSI
			s.emit(model.BridgeEvent{
				Event:        "rssi",
				DeviceID:     devID,
				RSSI:         &rssi,
				BatteryLevel: &bat,
				Timestamp:    time.Now().UTC(),
			})
		}
		return nil

	case "disconnect":
		reason := action.Reason
		if reason == "" {
			reason = "link_supervision_timeout"
		}
		s.mu.Lock()
		devID := s.activeDeviceID
		s.connected = false
		s.mu.Unlock()
		s.emit(model.BridgeEvent{
			Event:     "disconnected",
			DeviceID:  devID,
			Reason:    reason,
			Transport: "ble",
			Timestamp: time.Now().UTC(),
		})
		return nil

	case "reconnect":
		s.mu.Lock()
		if !s.btPowered {
			s.mu.Unlock()
			return fmt.Errorf("cannot reconnect while host bluetooth is off")
		}
		devID := s.activeDeviceID
		if devID == "" {
			devID = s.devices[0].ID
			s.activeDeviceID = devID
			s.activeName = s.devices[0].Name
		}
		name := s.activeName
		addr := s.currentMAC
		s.connected = true
		s.bonded = true
		if s.targetRSSI < -70 {
			s.targetRSSI = -58
		}
		bonded := s.bonded
		rssi := s.targetRSSI
		bat := s.batteryLevel
		s.mu.Unlock()

		s.emit(model.BridgeEvent{
			Event:     "connected",
			DeviceID:  devID,
			Name:      name,
			Address:   addr,
			Bonded:    &bonded,
			Transport: "ble",
			Timestamp: time.Now().UTC(),
		})
		s.emit(model.BridgeEvent{
			Event:        "rssi",
			DeviceID:     devID,
			RSSI:         &rssi,
			BatteryLevel: &bat,
			Timestamp:    time.Now().UTC(),
		})
		return nil

	case "rotate_mac":
		newMAC := randomRPAAddress()
		s.mu.Lock()
		devID := s.activeDeviceID
		s.currentMAC = newMAC
		s.mu.Unlock()
		s.emit(model.BridgeEvent{
			Event:     "mac_rotated",
			DeviceID:  devID,
			Address:   newMAC,
			Message:   "iPhone rotated RPA BLE address; resolved seamlessly via stored IRK",
			Timestamp: time.Now().UTC(),
		})
		return nil

	case "screen_lock":
		s.mu.Lock()
		s.screenLocked = true
		s.mu.Unlock()
		s.emit(model.BridgeEvent{Event: "screen_locked", Timestamp: time.Now().UTC()})
		return nil

	case "screen_unlock":
		s.mu.Lock()
		s.screenLocked = false
		s.mu.Unlock()
		s.emit(model.BridgeEvent{Event: "screen_unlocked", Timestamp: time.Now().UTC()})
		return nil

	case "system_sleep":
		s.emit(model.BridgeEvent{Event: "system_sleep", Timestamp: time.Now().UTC()})
		return nil

	case "system_wake":
		s.mu.Lock()
		s.screenLocked = false
		s.mu.Unlock()
		s.emit(model.BridgeEvent{Event: "system_wake", Timestamp: time.Now().UTC()})
		return nil

	case "host_bt_power":
		if action.Powered == nil {
			return fmt.Errorf("powered boolean is required")
		}
		powered := *action.Powered
		s.mu.Lock()
		s.btPowered = powered
		if !powered {
			s.connected = false
		}
		s.mu.Unlock()
		st := "poweredOn"
		if !powered {
			st = "poweredOff"
		}
		s.emit(model.BridgeEvent{
			Event:     "bt_state",
			Powered:   &powered,
			State:     st,
			Timestamp: time.Now().UTC(),
		})
		return nil

	case "set_battery":
		if action.Battery < 0 || action.Battery > 100 {
			return fmt.Errorf("battery must be between 0 and 100")
		}
		s.mu.Lock()
		s.batteryLevel = action.Battery
		s.mu.Unlock()
		return nil

	default:
		return fmt.Errorf("unsupported simulator action: %q", action.Action)
	}
}

func (s *SimulatorAdapter) Close() error {
	s.mu.Lock()
	cancel := s.cancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.wg.Wait()
	return nil
}

func randomRPAAddress() string {
	b := make([]byte, 6)
	for i := range b {
		n, err := rand.Int(rand.Reader, big.NewInt(256))
		if err == nil {
			b[i] = byte(n.Int64())
		}
	}
	// Bluetooth Resolvable Private Address has top two bits = 01 (0x40..0x7F).
	b[0] = (b[0] & 0x3F) | 0x40
	return fmt.Sprintf("%02X:%02X:%02X:%02X:%02X:%02X", b[0], b[1], b[2], b[3], b[4], b[5])
}
