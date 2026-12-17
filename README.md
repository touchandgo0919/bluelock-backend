# bluelock-backend

Cross-platform Go core daemon and native macOS (Swift) + Windows (C#) Bluetooth proximity & screen-lock helpers for **BlueLock**.

## Architecture

- **`cmd/lockd/` & `internal/` (Go 1.25, zero external dependencies)**
  - Anti-false-lock finite state machine (grace countdown, 20s unlock/wake cooldown, anti-deadlock `lock_only_after_connected`, host BT off isolation, dry-run mode)
  - EWMA RSSI filter with hysteresis & heartbeat keepalive supervision
  - Atomic JSON persistence + 200-entry ring buffer audit log
  - Loopback REST + SSE server (`127.0.0.1:17890`) with CORS & Private Network Access headers
  - Built-in virtual iPhone simulator (`--driver=sim`)
- **`native/macos/` (Swift / AppKit / SwiftUI / CoreBluetooth / IOBluetooth)**
  - Native `NSStatusBar` + SwiftUI `NSPopover` dropdown status card with live RSSI waveform & ZH/EN switcher
  - iPhone BLE IRK bonding via ANCS / Current Time (`0x1805`) / Battery (`0x180F`) + `peripheral.readRSSI()`
  - Instant lock via `login.framework` `SACLockScreenImmediate()` (+ `pmset` / hotkey fallbacks)
  - `DistributedNotificationCenter` screen lock/unlock & sleep/wake listeners + LaunchAgent autostart
- **`native/windows/` (C# .NET 8 WinRT + Win32 + WinForms)**
  - Native `NotifyIcon` taskbar tray + GDI+ live RSSI waveform flyout + ZH/EN switcher
  - WinRT `BluetoothLEDevice` + `GattSession.MaintainConnection = true` + passive advertisement watcher
  - Winsock `WSALookupServiceBegin` (`LUP_FLUSHCACHE`) classic probe fallback + `user32.dll LockWorkStation()` + `WTS_SESSION_UNLOCK`

## Build & Test

```bash
go test -v -race ./...
go build -o bin/lockd ./cmd/lockd

# Build macOS signed Swift helper
./native/macos/scripts/build.sh

# Package macOS BlueLock.app (.zip) + Windows x64 tray (.zip)
./scripts/package-releases.sh
```
