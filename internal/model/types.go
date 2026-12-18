package model

import (
	"errors"
	"fmt"
	"time"
)

// State represents the core anti-false-lock finite state machine state.
type State string

const (
	StateIdle           State = "idle"
	StateScanning       State = "scanning"
	StateConnecting     State = "connecting"
	StateMonitoring     State = "monitoring"
	StateGracePeriod    State = "grace_period"
	StateLocking        State = "locking"
	StateLocked         State = "locked"
	StateUnlockCooldown State = "unlock_cooldown"
	StatePaused         State = "paused"
	StateBluetoothOff   State = "bluetooth_off"
	StateAdapterOffline State = "adapter_offline"
)

// LockMode determines whether screen lock triggers on strict disconnect or RSSI proximity.
type LockMode string

const (
	LockModeDisconnectOnly LockMode = "disconnect_only"
	LockModeRssiProximity  LockMode = "rssi_proximity"
)

// LockMethod selects the OS-specific screen lock implementation.
type LockMethod string

const (
	LockMethodAuto            LockMethod = "auto"
	LockMethodSACImmediate    LockMethod = "sac_immediate"
	LockMethodPmsetSleep      LockMethod = "pmset_sleep"
	LockMethodHotkey          LockMethod = "hotkey"
	LockMethodLockWorkStation LockMethod = "lock_workstation"
)

// LockReason explains why a grace countdown or screen lock was initiated.
type LockReason string

const (
	LockReasonNone               LockReason = ""
	LockReasonBleDisconnected    LockReason = "ble_disconnected"
	LockReasonHeartbeatTimeout   LockReason = "heartbeat_timeout"
	LockReasonRssiBelowThreshold LockReason = "rssi_below_threshold"
	LockReasonClassicProbeFailed LockReason = "classic_probe_failed"
	LockReasonHostBluetoothOff   LockReason = "host_bluetooth_off"
	LockReasonManualTest         LockReason = "manual_test"
)

// Capabilities communicates platform-specific Bluetooth & OS features to the UI.
type Capabilities struct {
	BleBonding        bool `json:"bleBonding"`
	ConnectedRssi     bool `json:"connectedRssi"`
	ClassicFallback   bool `json:"classicFallback"`
	ScreenLock        bool `json:"screenLock"`
	UnlockDetection   bool `json:"unlockDetection"`
	SimulatorControls bool `json:"simulatorControls"`
}

// Device models a discovered or paired iPhone / Bluetooth peripheral.
type Device struct {
	ID             string     `json:"id"`
	Name           string     `json:"name"`
	Address        string     `json:"address"`
	ClassicAddress string     `json:"classicAddress,omitempty"`
	IsApple        bool       `json:"isApple"`
	Bonded         bool       `json:"bonded"`
	Connected      bool       `json:"connected"`
	RSSI           int        `json:"rssi"`
	SmoothedRSSI   float64    `json:"smoothedRssi"`
	BatteryLevel   int        `json:"batteryLevel"` // -1 when unknown
	Transport      string     `json:"transport"`    // "ble" or "classic"
	LastSeen       time.Time  `json:"lastSeen"`
	PairedAt       *time.Time `json:"pairedAt,omitempty"`
	IRKRotations   int        `json:"irkRotations"`
}

// RssiSample stores a single raw + EWMA smoothed RSSI sample for live charting.
type RssiSample struct {
	Timestamp time.Time `json:"timestamp"`
	Raw       int       `json:"raw"`
	Smoothed  float64   `json:"smoothed"`
}

// Config contains all user-tunable proximity and anti-false-lock policies.
type Config struct {
	ActiveDeviceID          string     `json:"activeDeviceId"`
	LockMode                LockMode   `json:"lockMode"`
	LockMethod              LockMethod `json:"lockMethod"`
	ClassicFallbackEnabled  bool       `json:"classicFallbackEnabled"`
	ClassicProbeIntervalSec int        `json:"classicProbeIntervalSec"`
	GracePeriodSec          int        `json:"gracePeriodSec"`
	UnlockCooldownSec       int        `json:"unlockCooldownSec"`
	RssiThreshold           int        `json:"rssiThreshold"`
	RssiHysteresis          int        `json:"rssiHysteresis"`
	RssiHoldSec             int        `json:"rssiHoldSec"`
	RssiAlpha               float64    `json:"rssiAlpha"`
	HeartbeatIntervalSec    int        `json:"heartbeatIntervalSec"`
	HeartbeatMissLimit      int        `json:"heartbeatMissLimit"`
	LockOnlyAfterConnected  bool       `json:"lockOnlyAfterConnected"`
	LockOnHostBtOff         bool       `json:"lockOnHostBtOff"`
	SleepDisplayOnLock      bool       `json:"sleepDisplayOnLock"`
	DryRun                  bool       `json:"dryRun"`
	LaunchAtLogin           bool       `json:"launchAtLogin"`
	Language                string     `json:"language"` // "zh" or "en"
}

// DefaultConfig returns safe anti-false-lock defaults matching the PRD.
func DefaultConfig() Config {
	return Config{
		LockMode:                LockModeRssiProximity,
		LockMethod:              LockMethodAuto,
		ClassicFallbackEnabled:  false,
		ClassicProbeIntervalSec: 3,
		GracePeriodSec:          10,
		UnlockCooldownSec:       20,
		RssiThreshold:           -65,
		RssiHysteresis:          4,
		RssiHoldSec:             4,
		RssiAlpha:               0.35,
		HeartbeatIntervalSec:    5,
		HeartbeatMissLimit:      4,
		LockOnlyAfterConnected:  true,
		LockOnHostBtOff:         false,
		SleepDisplayOnLock:      true,
		DryRun:                  false,
		LaunchAtLogin:           false,
		Language:                "zh",
	}
}

// Validate checks configuration bounds and enum values.
func (c Config) Validate() error {
	if c.Language != "" && c.Language != "zh" && c.Language != "en" {
		return fmt.Errorf("invalid language: %q (expected zh or en)", c.Language)
	}
	switch c.LockMode {
	case LockModeDisconnectOnly, LockModeRssiProximity:
	default:
		return fmt.Errorf("invalid lockMode: %q", c.LockMode)
	}
	switch c.LockMethod {
	case LockMethodAuto, LockMethodSACImmediate, LockMethodPmsetSleep, LockMethodHotkey, LockMethodLockWorkStation:
	default:
		return fmt.Errorf("invalid lockMethod: %q", c.LockMethod)
	}
	if c.GracePeriodSec < 0 || c.GracePeriodSec > 30 {
		return errors.New("gracePeriodSec must be between 0 and 30")
	}
	if c.UnlockCooldownSec < 5 || c.UnlockCooldownSec > 120 {
		return errors.New("unlockCooldownSec must be between 5 and 120")
	}
	if c.RssiThreshold < -100 || c.RssiThreshold > -40 {
		return errors.New("rssiThreshold must be between -100 and -40 dBm")
	}
	if c.RssiHysteresis < 1 || c.RssiHysteresis > 15 {
		return errors.New("rssiHysteresis must be between 1 and 15 dBm")
	}
	if c.RssiHoldSec < 1 || c.RssiHoldSec > 30 {
		return errors.New("rssiHoldSec must be between 1 and 30")
	}
	if c.RssiAlpha <= 0 || c.RssiAlpha > 1 {
		return errors.New("rssiAlpha must be in (0, 1]")
	}
	if c.ClassicProbeIntervalSec < 2 || c.ClassicProbeIntervalSec > 30 {
		return errors.New("classicProbeIntervalSec must be between 2 and 30")
	}
	if c.HeartbeatIntervalSec < 2 || c.HeartbeatIntervalSec > 30 {
		return errors.New("heartbeatIntervalSec must be between 2 and 30")
	}
	if c.HeartbeatMissLimit < 1 || c.HeartbeatMissLimit > 10 {
		return errors.New("heartbeatMissLimit must be between 1 and 10")
	}
	return nil
}

// EventLog captures state transitions, lock triggers, and diagnostics.
type EventLog struct {
	ID        string         `json:"id"`
	Timestamp time.Time      `json:"timestamp"`
	Level     string         `json:"level"` // info, warn, error, action
	Type      string         `json:"type"`
	Message   string         `json:"message"`
	Metadata  map[string]any `json:"metadata,omitempty"`
}

// StatusSnapshot is the full real-time state pushed via REST and SSE.
type StatusSnapshot struct {
	State                   State        `json:"state"`
	Driver                  string       `json:"driver"`
	Platform                string       `json:"platform"`
	Capabilities            Capabilities `json:"capabilities"`
	BluetoothPowered        bool         `json:"bluetoothPowered"`
	ScreenLocked            bool         `json:"screenLocked"`
	HasConnectedSinceUnlock bool         `json:"hasConnectedSinceUnlock"`
	ActiveDevice            *Device      `json:"activeDevice"`
	PairedDevices           []Device     `json:"pairedDevices"`
	DiscoveredDevices       []Device     `json:"discoveredDevices"`
	GraceRemainingMs        int64        `json:"graceRemainingMs"`
	GraceTotalMs            int64        `json:"graceTotalMs"`
	GraceReason             LockReason   `json:"graceReason"`
	CooldownRemainingMs     int64        `json:"cooldownRemainingMs"`
	PauseRemainingMs        int64        `json:"pauseRemainingMs"`
	PauseIndefinite         bool         `json:"pauseIndefinite"`
	RssiLowForMs            int64        `json:"rssiLowForMs"`
	LockCount               int          `json:"lockCount"`
	SimulatedLockCount      int          `json:"simulatedLockCount"`
	RssiHistory             []RssiSample `json:"rssiHistory"`
	Config                  Config       `json:"config"`
	UpdatedAt               time.Time    `json:"updatedAt"`
}

// BridgeCommand is sent from Go backend to a native platform helper via stdin NDJSON.
type BridgeCommand struct {
	Cmd            string     `json:"cmd"`
	DeviceID       string     `json:"deviceId,omitempty"`
	Address        string     `json:"address,omitempty"`
	TriggerBonding bool       `json:"triggerBonding,omitempty"`
	TimeoutSec     int        `json:"timeoutSec,omitempty"`
	TimeoutMs      int        `json:"timeoutMs,omitempty"`
	Method         LockMethod `json:"method,omitempty"`
	SleepDisplay   bool       `json:"sleepDisplay,omitempty"`
	Enabled        bool       `json:"enabled,omitempty"`
}

// BridgeEvent is emitted by a native platform helper (or simulator) to Go backend.
type BridgeEvent struct {
	Event        string        `json:"event"`
	Platform     string        `json:"platform,omitempty"`
	Capabilities *Capabilities `json:"capabilities,omitempty"`
	Powered      *bool         `json:"powered,omitempty"`
	State        string        `json:"state,omitempty"`
	Device       *Device       `json:"device,omitempty"`
	DeviceID     string        `json:"deviceId,omitempty"`
	Name         string        `json:"name,omitempty"`
	Address      string        `json:"address,omitempty"`
	Service      string        `json:"service,omitempty"`
	Bonded       *bool         `json:"bonded,omitempty"`
	Transport    string        `json:"transport,omitempty"`
	Reason       string        `json:"reason,omitempty"`
	RSSI         *int          `json:"rssi,omitempty"`
	BatteryLevel *int          `json:"batteryLevel,omitempty"`
	Reachable    *bool         `json:"reachable,omitempty"`
	Success      *bool         `json:"success,omitempty"`
	Method       LockMethod    `json:"method,omitempty"`
	Code         string        `json:"code,omitempty"`
	Message      string        `json:"message,omitempty"`
	Timestamp    time.Time     `json:"timestamp,omitempty"`
}

// SimAction represents a simulator injection command from `/api/sim/action`.
type SimAction struct {
	Action  string `json:"action"`
	RSSI    int    `json:"rssi,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Powered *bool  `json:"powered,omitempty"`
	Battery int    `json:"battery,omitempty"`
}
