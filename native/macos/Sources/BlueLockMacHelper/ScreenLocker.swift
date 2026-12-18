import CoreGraphics
import Darwin
import Foundation

/// Native macOS screen lock executor supporting:
/// 1. `sac_immediate` (default): dynamically loads login.framework SACLockScreenImmediate()
/// 2. `pmset_sleep`: invokes `pmset displaysleepnow`
/// 3. `hotkey`: synthesizes Control + Command + Q via CGEvent
///
/// When `sleepDisplay` is enabled, automatically turns the display off ~0.8s after locking
/// via `/usr/bin/pmset displaysleepnow` (same visual result as pressing Esc on the lock screen,
/// without requiring Accessibility permissions or putting background tasks to sleep).
final class ScreenLocker {
    private typealias SACLockScreenImmediateFn = @convention(c) () -> Void

    static func lock(method: String, sleepDisplay: Bool = true) -> (Bool, String) {
        let result: (Bool, String)
        switch method {
        case "pmset_sleep":
            return lockViaPmset()
        case "hotkey":
            result = lockViaHotkey()
        default:
            let (ok, err) = lockViaSAC()
            if ok {
                result = (true, "")
            } else {
                EventEmitter.shared.logStderr("SACLockScreenImmediate unavailable (\(err)); falling back to pmset displaysleepnow")
                return lockViaPmset()
            }
        }

        if result.0 && sleepDisplay {
            DispatchQueue.global(qos: .userInitiated).asyncAfter(deadline: .now() + 0.8) {
                let (ok, err) = lockViaPmset()
                if !ok {
                    EventEmitter.shared.logStderr("Post-lock display sleep failed: \(err)")
                }
            }
        }
        return result
    }

    private static func lockViaSAC() -> (Bool, String) {
        let path = "/System/Library/PrivateFrameworks/login.framework/login"
        guard let handle = dlopen(path, RTLD_LAZY) else {
            return (false, "dlopen failed for login.framework")
        }
        defer { dlclose(handle) }

        guard let sym = dlsym(handle, "SACLockScreenImmediate") else {
            return (false, "dlsym SACLockScreenImmediate not found")
        }
        let fn = unsafeBitCast(sym, to: SACLockScreenImmediateFn.self)
        fn()
        return (true, "")
    }

    private static func lockViaPmset() -> (Bool, String) {
        let proc = Process()
        proc.executableURL = URL(fileURLWithPath: "/usr/bin/pmset")
        proc.arguments = ["displaysleepnow"]
        do {
            try proc.run()
            proc.waitUntilExit()
            return (proc.terminationStatus == 0, proc.terminationStatus == 0 ? "" : "pmset exited with \(proc.terminationStatus)")
        } catch {
            return (false, error.localizedDescription)
        }
    }

    private static func lockViaHotkey() -> (Bool, String) {
        // Virtual key code 12 = 'Q' on US layout; Control + Command + Q locks screen on macOS.
        guard let src = CGEventSource(stateID: .hidSystemState),
              let keyDown = CGEvent(keyboardEventSource: src, virtualKey: 12, keyDown: true),
              let keyUp = CGEvent(keyboardEventSource: src, virtualKey: 12, keyDown: false) else {
            return (false, "Unable to construct CGEvent (Accessibility permission may be required)")
        }
        let flags: CGEventFlags = [.maskControl, .maskCommand]
        keyDown.flags = flags
        keyUp.flags = flags
        keyDown.post(tap: .cghidEventTap)
        keyUp.post(tap: .cghidEventTap)
        return (true, "")
    }
}
