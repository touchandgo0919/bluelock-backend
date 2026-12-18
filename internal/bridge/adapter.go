package bridge

import (
	"context"

	"bluelock/internal/model"
)

// EventHandler receives hardware/OS events from a PlatformAdapter.
type EventHandler func(ev model.BridgeEvent)

// PlatformAdapter abstracts macOS CoreBluetooth/IOBluetooth, Windows WinRT/Win32,
// and the in-process Simulator driver behind one unified contract.
type PlatformAdapter interface {
	DriverName() string
	PlatformName() string
	Capabilities() model.Capabilities
	Start(ctx context.Context, onEvent EventHandler) error
	StartScan(timeoutSec int) error
	StopScan() error
	Connect(deviceID string, triggerBonding bool) error
	Disconnect(deviceID string) error
	ReadRSSI(deviceID string) error
	ClassicProbe(address string, timeoutMs int) error
	LockScreen(method model.LockMethod, sleepDisplay bool) error
	SetAutostart(enabled bool) error
	Close() error
}

// SimulatorController is an optional interface implemented only by SimulatorAdapter.
type SimulatorController interface {
	TriggerAction(action model.SimAction) error
}
