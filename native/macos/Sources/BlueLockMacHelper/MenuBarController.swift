import AppKit
import Combine
import Darwin
import Foundation
import SwiftUI

// MARK: - API Models for Menu Bar Popover

private struct PopoverRssiSample: Decodable, Identifiable {
    let timestamp: String
    let raw: Int
    let smoothed: Double
    var id: String { timestamp }
}

private struct PopoverDevice: Decodable {
    let id: String
    let name: String
    let address: String
    let bonded: Bool
    let connected: Bool
    let rssi: Int
    let smoothedRssi: Double
    let batteryLevel: Int
    let irkRotations: Int
}

private struct PopoverConfig: Codable {
    var activeDeviceId: String
    var lockMode: String
    var lockMethod: String
    var classicFallbackEnabled: Bool
    var classicProbeIntervalSec: Int
    var gracePeriodSec: Int
    var unlockCooldownSec: Int
    var rssiThreshold: Int
    var rssiHysteresis: Int
    var rssiHoldSec: Int
    var rssiAlpha: Double
    var heartbeatIntervalSec: Int
    var heartbeatMissLimit: Int
    var lockOnlyAfterConnected: Bool
    var lockOnHostBtOff: Bool
    var sleepDisplayOnLock: Bool?
    var dryRun: Bool
    var launchAtLogin: Bool
    var language: String?
}

private struct PopoverSnapshot: Decodable {
    let state: String
    let driver: String
    let platform: String
    let bluetoothPowered: Bool
    let activeDevice: PopoverDevice?
    let graceRemainingMs: Int64
    let graceTotalMs: Int64
    let graceReason: String
    let cooldownRemainingMs: Int64
    let pauseRemainingMs: Int64
    let pauseIndefinite: Bool
    let rssiLowForMs: Int64
    let lockCount: Int
    let simulatedLockCount: Int
    let rssiHistory: [PopoverRssiSample]
    let config: PopoverConfig
}

// MARK: - Shared ViewModel

private final class MenuBarStore: ObservableObject {
    @Published var snapshot: PopoverSnapshot?
    @Published var lang: String = "zh"
    @Published var busy: Bool = false

    let apiBaseURL: String
    let consoleURL: String
    var onStatusBarUpdate: ((PopoverSnapshot) -> Void)?
    var onQuit: (() -> Void)?

    private var timer: Timer?

    init(apiBaseURL: String, consoleURL: String) {
        self.apiBaseURL = apiBaseURL.trimmingCharacters(in: CharacterSet(charactersIn: "/"))
        self.consoleURL = consoleURL
    }

    func startPolling() {
        fetchStatus()
        timer?.invalidate()
        timer = Timer.scheduledTimer(withTimeInterval: 1.0, repeats: true) { [weak self] _ in
            self?.fetchStatus()
        }
    }

    func fetchStatus() {
        guard let url = URL(string: "\(apiBaseURL)/api/status") else { return }
        var req = URLRequest(url: url)
        req.timeoutInterval = 1.0
        URLSession.shared.dataTask(with: req) { [weak self] data, _, _ in
            guard let self, let data,
                  let snap = try? JSONDecoder().decode(PopoverSnapshot.self, from: data) else {
                return
            }
            DispatchQueue.main.async {
                self.snapshot = snap
                if let cfgLang = snap.config.language, cfgLang == "zh" || cfgLang == "en" {
                    self.lang = cfgLang
                }
                self.onStatusBarUpdate?(snap)
            }
        }.resume()
    }

    func t(_ zh: String, _ en: String) -> String {
        lang == "en" ? en : zh
    }

    func post(_ path: String, body: [String: Any]? = nil) {
        guard let url = URL(string: "\(apiBaseURL)\(path)") else { return }
        busy = true
        var req = URLRequest(url: url)
        req.httpMethod = "POST"
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        if let body, let data = try? JSONSerialization.data(withJSONObject: body) {
            req.httpBody = data
        }
        URLSession.shared.dataTask(with: req) { [weak self] _, _, _ in
            DispatchQueue.main.async {
                self?.busy = false
                self?.fetchStatus()
            }
        }.resume()
    }

    func updateConfig(_ mutate: (inout PopoverConfig) -> Void) {
        guard var cfg = snapshot?.config,
              let url = URL(string: "\(apiBaseURL)/api/config") else { return }
        mutate(&cfg)
        busy = true
        var req = URLRequest(url: url)
        req.httpMethod = "PUT"
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        req.httpBody = try? JSONEncoder().encode(cfg)
        URLSession.shared.dataTask(with: req) { [weak self] _, _, _ in
            DispatchQueue.main.async {
                self?.busy = false
                self?.fetchStatus()
            }
        }.resume()
    }

    func toggleLanguage() {
        let next = lang == "zh" ? "en" : "zh"
        lang = next
        updateConfig { $0.language = next }
    }

    func toggleLockMode() {
        updateConfig { cfg in
            cfg.lockMode = cfg.lockMode == "rssi_proximity" ? "disconnect_only" : "rssi_proximity"
        }
    }

    func toggleDryRun() {
        updateConfig { cfg in
            cfg.dryRun.toggle()
        }
    }

    func openWebConsole() {
        if let url = URL(string: consoleURL) {
            NSWorkspace.shared.open(url)
        }
    }

    func openLocalConsole() {
        if let url = URL(string: apiBaseURL) {
            NSWorkspace.shared.open(url)
        }
    }
}

// MARK: - SwiftUI Visual Status Popover

private struct RssiWaveformView: View {
    let samples: [PopoverRssiSample]
    let threshold: Int
    let rssiModeActive: Bool
    let lang: String

    private let minDbm: Double = -100
    private let maxDbm: Double = -35

    private func yNorm(_ dbm: Double) -> CGFloat {
        let clamped = max(minDbm, min(maxDbm, dbm))
        let ratio = (clamped - minDbm) / (maxDbm - minDbm)
        return CGFloat(1.0 - ratio)
    }

    var body: some View {
        let latest = samples.last
        let below = rssiModeActive && (latest?.smoothed ?? 0) <= Double(threshold)
        let lineColor: Color = below ? Color(red: 0.94, green: 0.27, blue: 0.27) : Color(red: 0.23, green: 0.51, blue: 0.96)

        VStack(alignment: .leading, spacing: 6) {
            HStack {
                Text(lang == "en" ? "Live RSSI Signal" : "实时 RSSI 信号波形")
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundColor(.white.opacity(0.85))
                Spacer()
                Text(
                    rssiModeActive
                        ? (lang == "en" ? "Lock ≤ \(threshold) dBm" : "锁屏阈值 \(threshold) dBm")
                        : (lang == "en" ? "Disconnect Mode" : "严格断连模式")
                )
                .font(.system(size: 10, weight: .medium, design: .monospaced))
                .padding(.horizontal, 6)
                .padding(.vertical, 2)
                .background(rssiModeActive ? Color.red.opacity(0.22) : Color.white.opacity(0.10))
                .foregroundColor(rssiModeActive ? Color(red: 0.99, green: 0.65, blue: 0.65) : Color.white.opacity(0.7))
                .cornerRadius(5)
            }

            GeometryReader { geo in
                let w = geo.size.width
                let h = geo.size.height
                let threshY = yNorm(Double(threshold)) * h

                ZStack {
                    // Subtle grid lines (-50, -70, -90 dBm)
                    ForEach([-50.0, -70.0, -90.0], id: \.self) { tick in
                        let ty = yNorm(tick) * h
                        Path { p in
                            p.move(to: CGPoint(x: 0, y: ty))
                            p.addLine(to: CGPoint(x: w, y: ty))
                        }
                        .stroke(Color.white.opacity(0.08), lineWidth: 0.8)
                    }

                    // Threshold dashed line
                    Path { p in
                        p.move(to: CGPoint(x: 0, y: threshY))
                        p.addLine(to: CGPoint(x: w, y: threshY))
                    }
                    .stroke(
                        rssiModeActive ? Color.red.opacity(0.75) : Color.white.opacity(0.28),
                        style: StrokeStyle(lineWidth: 1.2, dash: [4, 3])
                    )

                    if samples.count > 1 {
                        // Area gradient under EWMA curve
                        Path { p in
                            for (i, s) in samples.enumerated() {
                                let x = CGFloat(i) / CGFloat(samples.count - 1) * w
                                let y = yNorm(s.smoothed) * h
                                if i == 0 {
                                    p.move(to: CGPoint(x: x, y: h))
                                    p.addLine(to: CGPoint(x: x, y: y))
                                } else {
                                    p.addLine(to: CGPoint(x: x, y: y))
                                }
                            }
                            p.addLine(to: CGPoint(x: w, y: h))
                            p.closeSubpath()
                        }
                        .fill(
                            LinearGradient(
                                colors: [lineColor.opacity(0.32), lineColor.opacity(0.01)],
                                startPoint: .top,
                                endPoint: .bottom
                            )
                        )

                        // Raw RSSI faint line
                        Path { p in
                            for (i, s) in samples.enumerated() {
                                let x = CGFloat(i) / CGFloat(samples.count - 1) * w
                                let y = yNorm(Double(s.raw)) * h
                                if i == 0 { p.move(to: CGPoint(x: x, y: y)) }
                                else { p.addLine(to: CGPoint(x: x, y: y)) }
                            }
                        }
                        .stroke(Color.cyan.opacity(0.35), style: StrokeStyle(lineWidth: 1, dash: [2, 2]))

                        // EWMA Smoothed line
                        Path { p in
                            for (i, s) in samples.enumerated() {
                                let x = CGFloat(i) / CGFloat(samples.count - 1) * w
                                let y = yNorm(s.smoothed) * h
                                if i == 0 { p.move(to: CGPoint(x: x, y: y)) }
                                else { p.addLine(to: CGPoint(x: x, y: y)) }
                            }
                        }
                        .stroke(lineColor, style: StrokeStyle(lineWidth: 2.2, lineCap: .round, lineJoin: .round))

                        if let last = samples.last {
                            Circle()
                                .fill(lineColor)
                                .frame(width: 7, height: 7)
                                .position(x: w - 1, y: yNorm(last.smoothed) * h)
                        }
                    } else {
                        Text(lang == "en" ? "Waiting for BLE signal..." : "等待 iPhone 蓝牙信号样本...")
                            .font(.system(size: 11))
                            .foregroundColor(.white.opacity(0.45))
                    }
                }
            }
            .frame(height: 84)

            HStack {
                if let last = latest {
                    Text(
                        lang == "en"
                            ? String(format: "EWMA %.1f · Raw %d dBm", last.smoothed, last.raw)
                            : String(format: "平滑 %.1f · 原始 %d dBm", last.smoothed, last.raw)
                    )
                    .font(.system(size: 10, design: .monospaced))
                    .foregroundColor(.white.opacity(0.55))
                } else {
                    Text("-- dBm")
                        .font(.system(size: 10, design: .monospaced))
                        .foregroundColor(.white.opacity(0.45))
                }
                Spacer()
                Text("-100 ~ -35 dBm")
                    .font(.system(size: 9.5, design: .monospaced))
                    .foregroundColor(.white.opacity(0.35))
            }
        }
        .padding(11)
        .background(Color.white.opacity(0.05))
        .overlay(RoundedRectangle(cornerRadius: 12).stroke(Color.white.opacity(0.10), lineWidth: 1))
        .cornerRadius(12)
    }
}

private struct PopoverContentView: View {
    @ObservedObject var store: MenuBarStore

    private func appIconImage() -> NSImage? {
        if let url = Bundle.main.url(forResource: "AppIcon", withExtension: "icns"),
           let img = NSImage(contentsOf: url) {
            return img
        }
        let sibling = URL(fileURLWithPath: CommandLine.arguments[0])
            .deletingLastPathComponent()
            .deletingLastPathComponent()
            .appendingPathComponent("Resources/AppIcon.icns")
        return NSImage(contentsOf: sibling)
    }

    private func stateStyle(_ state: String) -> (String, Color) {
        switch state {
        case "monitoring":
            return (store.t("正常监控中", "Monitoring"), Color(red: 0.06, green: 0.73, blue: 0.51))
        case "grace_period", "locking":
            return (store.t("即将锁屏", "Locking"), Color(red: 0.94, green: 0.27, blue: 0.27))
        case "unlock_cooldown":
            return (store.t("解锁保护期", "Cooldown"), Color(red: 0.22, green: 0.74, blue: 0.97))
        case "paused":
            return (store.t("已暂停", "Paused"), Color(red: 0.96, green: 0.62, blue: 0.04))
        case "bluetooth_off":
            return (store.t("蓝牙已关闭", "BT Off"), Color.gray)
        default:
            return (store.t("等待连接", "Waiting"), Color(red: 0.58, green: 0.64, blue: 0.72))
        }
    }

    private func distanceText(_ rssi: Double) -> String {
        if rssi >= -64 { return store.t("贴近电脑 (<1m)", "Very Close (<1m)") }
        if rssi >= -74 { return store.t("工位附近 (1~2m)", "At Desk (1~2m)") }
        if rssi >= -82 { return store.t("稍远 / 放口袋", "Pocket / 2~3.5m") }
        return store.t("已离身范围", "Away (4m+)")
    }

    var body: some View {
        let snap = store.snapshot
        let st = stateStyle(snap?.state ?? "idle")
        let dev = snap?.activeDevice
        let connected = dev?.connected ?? false
        let currentRssi = dev.map { $0.smoothedRssi != 0 ? $0.smoothedRssi : Double($0.rssi) } ?? -100
        let gaugeFrac = connected ? max(0.08, min(1.0, (currentRssi + 100.0) / 60.0)) : 0.0

        VStack(spacing: 12) {
            // 1. Header Bar
            HStack(spacing: 8) {
                if let icon = appIconImage() {
                    Image(nsImage: icon)
                        .resizable()
                        .frame(width: 24, height: 24)
                        .cornerRadius(6)
                } else {
                    Image(systemName: "lock.shield.fill")
                        .font(.system(size: 18))
                        .foregroundColor(.blue)
                }
                Text("BlueLock")
                    .font(.system(size: 14.5, weight: .bold))
                    .foregroundColor(.white)

                HStack(spacing: 5) {
                    Circle().fill(st.1).frame(width: 7, height: 7)
                    Text(st.0)
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundColor(st.1)
                }
                .padding(.horizontal, 8)
                .padding(.vertical, 3)
                .background(st.1.opacity(0.18))
                .cornerRadius(999)

                Spacer()

                Button(action: { store.toggleLanguage() }) {
                    Text(store.lang == "zh" ? "EN" : "中")
                        .font(.system(size: 11, weight: .bold))
                        .foregroundColor(.white.opacity(0.88))
                        .padding(.horizontal, 8)
                        .padding(.vertical, 4)
                        .background(Color.white.opacity(0.10))
                        .cornerRadius(7)
                }
                .buttonStyle(.plain)
            }

            // 2. Grace Period Alert Banner
            if let snap, snap.state == "grace_period" {
                let sec = String(format: "%.1fs", Double(snap.graceRemainingMs) / 1000.0)
                let pct = snap.graceTotalMs > 0 ? max(0, min(1, Double(snap.graceRemainingMs) / Double(snap.graceTotalMs))) : 0
                VStack(spacing: 8) {
                    HStack {
                        Text(store.t("⚠ 即将自动锁屏", "⚠ Locking Screen Soon"))
                            .font(.system(size: 12, weight: .bold))
                            .foregroundColor(Color(red: 0.99, green: 0.65, blue: 0.65))
                        Spacer()
                        Text(sec)
                            .font(.system(size: 14, weight: .bold, design: .monospaced))
                            .foregroundColor(.white)
                    }
                    GeometryReader { g in
                        ZStack(alignment: .leading) {
                            Capsule().fill(Color.white.opacity(0.12))
                            Capsule().fill(Color.red).frame(width: g.size.width * pct)
                        }
                    }
                    .frame(height: 5)

                    Button(action: { store.post("/api/monitor/cancel-grace") }) {
                        Text(store.t("立即取消本次锁屏", "Cancel Screen Lock"))
                            .font(.system(size: 12, weight: .semibold))
                            .frame(maxWidth: .infinity)
                            .padding(.vertical, 6)
                            .background(Color.blue.opacity(0.85))
                            .foregroundColor(.white)
                            .cornerRadius(8)
                    }
                    .buttonStyle(.plain)
                }
                .padding(10)
                .background(Color.red.opacity(0.18))
                .overlay(RoundedRectangle(cornerRadius: 11).stroke(Color.red.opacity(0.5), lineWidth: 1))
                .cornerRadius(11)
            }

            // 3. Device Signal Gauge Card
            HStack(spacing: 14) {
                ZStack {
                    Circle()
                        .stroke(Color.white.opacity(0.10), lineWidth: 5)
                    Circle()
                        .trim(from: 0, to: gaugeFrac)
                        .stroke(st.1, style: StrokeStyle(lineWidth: 5, lineCap: .round))
                        .rotationEffect(.degrees(-90))
                    VStack(spacing: 0) {
                        Text(connected ? "\(Int(round(currentRssi)))" : "--")
                            .font(.system(size: 16, weight: .bold, design: .monospaced))
                            .foregroundColor(.white)
                        Text("dBm")
                            .font(.system(size: 9))
                            .foregroundColor(.white.opacity(0.55))
                    }
                }
                .frame(width: 58, height: 58)

                VStack(alignment: .leading, spacing: 4) {
                    Text(dev?.name ?? store.t("尚未绑定 iPhone", "No iPhone Paired"))
                        .font(.system(size: 14, weight: .semibold))
                        .foregroundColor(.white)
                        .lineLimit(1)

                    HStack(spacing: 6) {
                        if dev?.bonded == true {
                            Text(store.t("IRK 已绑定", "IRK Bonded"))
                                .font(.system(size: 10, weight: .semibold))
                                .padding(.horizontal, 6)
                                .padding(.vertical, 2)
                                .background(Color.blue.opacity(0.22))
                                .foregroundColor(Color(red: 0.58, green: 0.77, blue: 0.99))
                                .cornerRadius(5)
                        }
                        if let bat = dev?.batteryLevel, bat >= 0 {
                            Label("\(bat)%", systemImage: "battery.75")
                                .font(.system(size: 10.5, design: .monospaced))
                                .foregroundColor(Color(red: 0.43, green: 0.91, blue: 0.72))
                        }
                    }

                    Text(
                        connected
                            ? distanceText(currentRssi)
                            : store.t("打开控制台扫描并配对 iPhone", "Open Web Console to pair iPhone")
                    )
                    .font(.system(size: 11))
                    .foregroundColor(.white.opacity(0.6))
                }
                Spacer()
            }
            .padding(12)
            .background(Color.white.opacity(0.06))
            .overlay(RoundedRectangle(cornerRadius: 12).stroke(Color.white.opacity(0.10), lineWidth: 1))
            .cornerRadius(12)

            // 4. Live RSSI Waveform Graph
            RssiWaveformView(
                samples: snap?.rssiHistory ?? [],
                threshold: snap?.config.rssiThreshold ?? -65,
                rssiModeActive: (snap?.config.lockMode ?? "rssi_proximity") == "rssi_proximity",
                lang: store.lang
            )

            // 5. Dry-Run / Cooldown / Pause quick info strip
            if let snap, snap.config.dryRun {
                HStack {
                    Text(store.t("演练模式：仅模拟不真锁", "Dry-Run: Simulated Lock"))
                        .font(.system(size: 11, weight: .medium))
                        .foregroundColor(Color(red: 0.85, green: 0.71, blue: 0.99))
                    Spacer()
                    Button(action: { store.toggleDryRun() }) {
                        Text(store.t("启用真锁屏", "Enable Real Lock"))
                            .font(.system(size: 10.5, weight: .semibold))
                            .padding(.horizontal, 8)
                            .padding(.vertical, 3)
                            .background(Color.purple.opacity(0.45))
                            .foregroundColor(.white)
                            .cornerRadius(6)
                    }
                    .buttonStyle(.plain)
                }
                .padding(.horizontal, 10)
                .padding(.vertical, 7)
                .background(Color.purple.opacity(0.16))
                .cornerRadius(9)
            }

            // 6. Quick Action Grid
            let isPaused = snap?.state == "paused"
            VStack(spacing: 8) {
                HStack(spacing: 8) {
                    if isPaused {
                        ActionButton(
                            title: store.t("立即恢复监控", "Resume Monitoring"),
                            systemImage: "play.fill",
                            tint: Color(red: 0.06, green: 0.73, blue: 0.51)
                        ) { store.post("/api/monitor/resume") }
                    } else {
                        ActionButton(
                            title: store.t("暂停 30 分钟", "Pause 30m"),
                            systemImage: "pause.fill",
                            tint: .white.opacity(0.12)
                        ) { store.post("/api/monitor/pause", body: ["durationMinutes": 30]) }

                        ActionButton(
                            title: store.t("暂停 2 小时", "Pause 2h"),
                            systemImage: "clock.fill",
                            tint: .white.opacity(0.12)
                        ) { store.post("/api/monitor/pause", body: ["durationMinutes": 120]) }
                    }
                }

                HStack(spacing: 8) {
                    ActionButton(
                        title: snap?.config.lockMode == "rssi_proximity"
                            ? store.t("切换：严格断连", "Mode: Disconnect")
                            : store.t("切换：近距 RSSI", "Mode: RSSI"),
                        systemImage: "wave.3.right",
                        tint: Color.blue.opacity(0.24)
                    ) { store.toggleLockMode() }

                    ActionButton(
                        title: snap?.config.dryRun == true
                            ? store.t("演练锁屏", "Test Lock")
                            : store.t("立即锁屏", "Lock Now"),
                        systemImage: "lock.fill",
                        tint: Color.red.opacity(0.30)
                    ) { store.post("/api/lock/now") }
                }
            }

            Divider().background(Color.white.opacity(0.12))

            // 7. Footer Links
            HStack(spacing: 10) {
                Button(action: { store.openWebConsole() }) {
                    Label(store.t("网页控制台", "Web Console"), systemImage: "safari")
                        .font(.system(size: 11.5, weight: .medium))
                        .foregroundColor(Color(red: 0.58, green: 0.77, blue: 0.99))
                }
                .buttonStyle(.plain)

                Button(action: { store.openLocalConsole() }) {
                    Text(store.t("本地页", "Local"))
                        .font(.system(size: 11.5))
                        .foregroundColor(.white.opacity(0.6))
                }
                .buttonStyle(.plain)

                Spacer()

                Button(action: { store.onQuit?() }) {
                    Label(store.t("退出", "Quit"), systemImage: "power")
                        .font(.system(size: 11.5, weight: .medium))
                        .foregroundColor(Color(red: 0.99, green: 0.65, blue: 0.65))
                }
                .buttonStyle(.plain)
            }
        }
        .padding(14)
        .frame(width: 344)
        .fixedSize(horizontal: false, vertical: true)
        .background(
            LinearGradient(
                colors: [Color(red: 0.07, green: 0.09, blue: 0.15), Color(red: 0.05, green: 0.07, blue: 0.11)],
                startPoint: .topLeading,
                endPoint: .bottomTrailing
            )
        )
        .preferredColorScheme(.dark)
    }
}

private struct ActionButton: View {
    let title: String
    let systemImage: String
    let tint: Color
    let action: () -> Void

    var body: some View {
        Button(action: action) {
            HStack(spacing: 6) {
                Image(systemName: systemImage)
                    .font(.system(size: 11))
                Text(title)
                    .font(.system(size: 11.5, weight: .medium))
                    .lineLimit(1)
            }
            .foregroundColor(.white)
            .frame(maxWidth: .infinity)
            .padding(.vertical, 8)
            .background(tint)
            .overlay(RoundedRectangle(cornerRadius: 9).stroke(Color.white.opacity(0.12), lineWidth: 1))
            .cornerRadius(9)
        }
        .buttonStyle(.plain)
    }
}

// MARK: - AppKit NSStatusItem + NSPopover Host

final class MenuBarController: NSObject {
    private let store: MenuBarStore
    private var statusItem: NSStatusItem!
    private var popover: NSPopover!
    private var lastObservedState: String = ""
    private var autoOpenedForGrace: Bool = false

    init(apiBaseURL: String, consoleURL: String) {
        self.store = MenuBarStore(apiBaseURL: apiBaseURL, consoleURL: consoleURL)
        super.init()
    }

    func start() {
        let app = NSApplication.shared
        app.setActivationPolicy(.accessory)

        statusItem = NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
        if let button = statusItem.button {
            button.imagePosition = .imageLeading
            applyStatusIcon(symbol: "lock.shield", title: "")
            button.target = self
            button.action = #selector(togglePopover(_:))
        }

        let hosting = NSHostingController(rootView: PopoverContentView(store: store))
        hosting.sizingOptions = .preferredContentSize

        popover = NSPopover()
        popover.behavior = .transient
        popover.animates = true
        popover.contentViewController = hosting

        store.onStatusBarUpdate = { [weak self] snap in
            self?.updateStatusButton(snap)
        }
        store.onQuit = { [weak self] in
            self?.quitApp()
        }
        store.startPolling()
    }

    @objc private func togglePopover(_ sender: AnyObject?) {
        guard let button = statusItem.button else { return }
        if popover.isShown {
            popover.performClose(sender)
        } else {
            store.fetchStatus()
            // NSStatusBarButton is flipped: .maxY anchors the popover cleanly BELOW the menu bar.
            popover.show(relativeTo: button.bounds, of: button, preferredEdge: .maxY)
            NSApplication.shared.activate(ignoringOtherApps: true)
        }
    }

    private func updateStatusButton(_ snap: PopoverSnapshot) {
        let dev = snap.activeDevice
        let rssiVal = dev != nil && dev!.connected
            ? Int(round(dev!.smoothedRssi != 0 ? dev!.smoothedRssi : Double(dev!.rssi)))
            : nil

        switch snap.state {
        case "monitoring":
            applyStatusIcon(symbol: "lock.shield.fill", title: rssiVal != nil ? " \(rssiVal!)" : "")
        case "grace_period":
            let sec = String(format: "%.1fs", Double(snap.graceRemainingMs) / 1000.0)
            applyStatusIcon(symbol: "exclamationmark.shield.fill", title: " \(sec)")
        case "paused":
            applyStatusIcon(symbol: "pause.circle.fill", title: store.lang == "en" ? " Paused" : " 暂停")
        case "unlock_cooldown":
            applyStatusIcon(symbol: "clock.badge.checkmark", title: "")
        case "bluetooth_off":
            applyStatusIcon(symbol: "shield.slash", title: "")
        default:
            applyStatusIcon(symbol: "lock.open", title: "")
        }

        // Auto-open dropdown countdown card when entering grace_period so user can see & cancel momentary dips.
        if snap.state == "grace_period" && lastObservedState != "grace_period" {
            if let button = statusItem.button, !popover.isShown {
                autoOpenedForGrace = true
                popover.show(relativeTo: button.bounds, of: button, preferredEdge: .maxY)
            }
        } else if lastObservedState == "grace_period" && snap.state != "grace_period" && autoOpenedForGrace {
            autoOpenedForGrace = false
            if popover.isShown {
                popover.performClose(nil)
            }
        }
        lastObservedState = snap.state
    }

    private func applyStatusIcon(symbol: String, title: String) {
        guard let button = statusItem?.button else { return }
        if let img = NSImage(systemSymbolName: symbol, accessibilityDescription: "BlueLock") {
            img.isTemplate = true
            button.image = img
        }
        button.title = title
        button.toolTip = "BlueLock"
    }

    private func quitApp() {
        popover?.performClose(nil)
        let ppid = getppid()
        if ppid > 1 {
            kill(ppid, SIGTERM)
        }
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.15) {
            NSApplication.shared.terminate(nil)
            exit(0)
        }
    }
}
