import AppKit
import Foundation

// Entry point for BlueLock macOS Native Helper.
// Supports both NDJSON bridge mode (managed by Go `lockd`) and `--standalone` PoC CLI mode.

let args = CommandLine.arguments
let standalone = args.contains("--standalone")
let dryRun = args.contains("--dry-run")
let menubarEnabled = args.contains("--menubar")

func argValue(_ flag: String, default fallback: String) -> String {
    if let idx = args.firstIndex(of: flag), idx + 1 < args.count {
        return args[idx + 1]
    }
    return fallback
}

let apiURL = argValue("--api-url", default: "http://127.0.0.1:17890")
let consoleURL = argValue("--console-url", default: "https://home.zhaoyouning.com/bluelock/")

let bleManager = BLEManager()
let classicFallback = ClassicFallback()
let systemEvents = SystemEvents()
systemEvents.onScreenLockChanged = { locked in
    bleManager.setScreenLocked(locked)
}
systemEvents.start()

var menuBarController: MenuBarController?
if menubarEnabled {
    let ctrl = MenuBarController(apiBaseURL: apiURL, consoleURL: consoleURL)
    ctrl.start()
    menuBarController = ctrl
}

func emitReady() {
    EventEmitter.shared.emit(BridgeEvent(
        event: "ready",
        platform: "darwin",
        capabilities: CapabilitiesPayload(
            bleBonding: true,
            connectedRssi: true,
            classicFallback: true,
            screenLock: true,
            unlockDetection: true,
            simulatorControls: false
        ),
        timestamp: EventEmitter.shared.nowISO()
    ))
}

if standalone {
    EventEmitter.shared.logStderr("Running in standalone PoC mode (dryRun=\(dryRun)). Open iPhone Settings > Bluetooth to discover and bond.")
    var targetDevice: String? = nil
    if let idx = args.firstIndex(of: "--device"), idx + 1 < args.count {
        targetDevice = args[idx + 1]
    }
    bleManager.onStandaloneDisconnect = { reason in
        EventEmitter.shared.logStderr("iPhone disconnected (\(reason)); grace countdown 3s...")
        DispatchQueue.main.asyncAfter(deadline: .now() + 3.0) {
            if dryRun {
                EventEmitter.shared.logStderr("[DRY-RUN] Would invoke SACLockScreenImmediate() now.")
            } else {
                let (ok, err) = ScreenLocker.lock(method: "sac_immediate")
                EventEmitter.shared.logStderr("SACLockScreenImmediate result: ok=\(ok) err=\(err)")
            }
        }
    }
    DispatchQueue.main.asyncAfter(deadline: .now() + 1.0) {
        if let id = targetDevice {
            bleManager.connect(deviceId: id, triggerBonding: true)
        } else {
            bleManager.startScan(timeoutSec: 20)
        }
    }
} else {
    emitReady()
    DispatchQueue.global(qos: .userInitiated).async {
        let decoder = JSONDecoder()
        while let line = readLine(strippingNewline: true) {
            let trimmed = line.trimmingCharacters(in: .whitespacesAndNewlines)
            if trimmed.isEmpty { continue }
            guard let data = trimmed.data(using: .utf8),
                  let cmd = try? decoder.decode(BridgeCommand.self, from: data) else {
                EventEmitter.shared.logStderr("Malformed command JSON: \(trimmed)")
                continue
            }

            switch cmd.cmd {
            case "get_capabilities":
                emitReady()
            case "start_scan":
                bleManager.startScan(timeoutSec: cmd.timeoutSec ?? 15)
            case "stop_scan":
                bleManager.stopScan()
            case "connect":
                if let id = cmd.deviceId {
                    bleManager.connect(deviceId: id, triggerBonding: cmd.triggerBonding ?? false)
                }
            case "disconnect":
                bleManager.disconnect(deviceId: cmd.deviceId)
            case "read_rssi":
                bleManager.readRSSI()
            case "classic_probe":
                if let addr = cmd.address {
                    classicFallback.probe(address: addr, timeoutMs: cmd.timeoutMs ?? 1800)
                }
            case "lock_screen":
                let method = cmd.method ?? "sac_immediate"
                let sleepDisplay = cmd.sleepDisplay ?? true
                let (ok, err) = ScreenLocker.lock(method: method, sleepDisplay: sleepDisplay)
                EventEmitter.shared.emit(BridgeEvent(
                    event: "lock_result",
                    success: ok,
                    method: method,
                    message: err.isEmpty ? nil : err,
                    timestamp: EventEmitter.shared.nowISO()
                ))
            case "set_autostart":
                let execPath = CommandLine.arguments.first ?? "/usr/local/bin/lockd"
                SystemEvents.setAutostart(enabled: cmd.enabled ?? false, daemonExecutable: execPath)
            case "shutdown":
                DispatchQueue.main.async {
                    exit(0)
                }
                return
            default:
                EventEmitter.shared.logStderr("Unknown command: \(cmd.cmd)")
            }
        }
        // EOF on stdin means parent Go daemon exited; exit cleanly.
        DispatchQueue.main.async {
            exit(0)
        }
    }
}

if menubarEnabled {
    NSApplication.shared.run()
} else {
    RunLoop.main.run()
}
