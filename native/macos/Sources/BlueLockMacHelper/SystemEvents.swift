import AppKit
import Foundation

/// Listens to macOS screen lock/unlock and sleep/wake notifications,
/// and manages LaunchAgent login autostart.
final class SystemEvents {
    private var tokens: [NSObjectProtocol] = []
    var onScreenLockChanged: ((Bool) -> Void)?

    func start() {
        let dnc = DistributedNotificationCenter.default()
        tokens.append(dnc.addObserver(
            forName: Notification.Name("com.apple.screenIsLocked"),
            object: nil,
            queue: .main
        ) { [weak self] _ in
            self?.onScreenLockChanged?(true)
            EventEmitter.shared.emit(BridgeEvent(
                event: "screen_locked",
                timestamp: EventEmitter.shared.nowISO()
            ))
        })

        tokens.append(dnc.addObserver(
            forName: Notification.Name("com.apple.screenIsUnlocked"),
            object: nil,
            queue: .main
        ) { [weak self] _ in
            self?.onScreenLockChanged?(false)
            EventEmitter.shared.emit(BridgeEvent(
                event: "screen_unlocked",
                timestamp: EventEmitter.shared.nowISO()
            ))
        })

        let wnc = NSWorkspace.shared.notificationCenter
        tokens.append(wnc.addObserver(
            forName: NSWorkspace.willSleepNotification,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            self?.onScreenLockChanged?(true)
            EventEmitter.shared.emit(BridgeEvent(
                event: "system_sleep",
                timestamp: EventEmitter.shared.nowISO()
            ))
        })

        tokens.append(wnc.addObserver(
            forName: NSWorkspace.didWakeNotification,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            self?.onScreenLockChanged?(false)
            EventEmitter.shared.emit(BridgeEvent(
                event: "system_wake",
                timestamp: EventEmitter.shared.nowISO()
            ))
        })
    }

    static func setAutostart(enabled: Bool, daemonExecutable: String) {
        let agentsDir = FileManager.default.homeDirectoryForCurrentUser
            .appendingPathComponent("Library/LaunchAgents", isDirectory: true)
        let plistURL = agentsDir.appendingPathComponent("com.bluelock.daemon.plist")

        if !enabled {
            try? FileManager.default.removeItem(at: plistURL)
            return
        }

        try? FileManager.default.createDirectory(at: agentsDir, withIntermediateDirectories: true)
        let programArgs: [String]
        if daemonExecutable.contains(".app/Contents/MacOS/") {
            let appBinary = (daemonExecutable as NSString).deletingLastPathComponent + "/BlueLock"
            if FileManager.default.fileExists(atPath: appBinary) {
                programArgs = [appBinary]
            } else {
                programArgs = [daemonExecutable, "--driver=macos"]
            }
        } else {
            programArgs = [daemonExecutable, "--driver=macos"]
        }
        let plist: [String: Any] = [
            "Label": "com.bluelock.daemon",
            "ProgramArguments": programArgs,
            "RunAtLoad": true,
            "KeepAlive": false
        ]
        if let data = try? PropertyListSerialization.data(fromPropertyList: plist, format: .xml, options: 0) {
            try? data.write(to: plistURL, options: .atomic)
        }
    }
}
