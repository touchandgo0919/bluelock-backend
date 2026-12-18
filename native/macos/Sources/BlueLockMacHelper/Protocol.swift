import Foundation

struct BridgeCommand: Decodable {
    let cmd: String
    let deviceId: String?
    let address: String?
    let triggerBonding: Bool?
    let timeoutSec: Int?
    let timeoutMs: Int?
    let method: String?
    let sleepDisplay: Bool?
    let enabled: Bool?
}

struct CapabilitiesPayload: Encodable {
    let bleBonding: Bool
    let connectedRssi: Bool
    let classicFallback: Bool
    let screenLock: Bool
    let unlockDetection: Bool
    let simulatorControls: Bool
}

struct DevicePayload: Encodable {
    let id: String
    let name: String
    let address: String
    let isApple: Bool
    let bonded: Bool
    let connected: Bool
    let rssi: Int
    let batteryLevel: Int
    let transport: String
}

struct BridgeEvent: Encodable {
    let event: String
    var platform: String? = nil
    var capabilities: CapabilitiesPayload? = nil
    var powered: Bool? = nil
    var state: String? = nil
    var device: DevicePayload? = nil
    var deviceId: String? = nil
    var name: String? = nil
    var address: String? = nil
    var service: String? = nil
    var bonded: Bool? = nil
    var transport: String? = nil
    var reason: String? = nil
    var rssi: Int? = nil
    var batteryLevel: Int? = nil
    var reachable: Bool? = nil
    var success: Bool? = nil
    var method: String? = nil
    var code: String? = nil
    var message: String? = nil
    var timestamp: String
}

final class EventEmitter {
    static let shared = EventEmitter()
    private let lock = NSLock()
    private let encoder: JSONEncoder
    private let isoFormatter: ISO8601DateFormatter

    private init() {
        encoder = JSONEncoder()
        isoFormatter = ISO8601DateFormatter()
        isoFormatter.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
    }

    func nowISO() -> String {
        lock.lock()
        defer { lock.unlock() }
        return isoFormatter.string(from: Date())
    }

    func emit(_ event: BridgeEvent) {
        lock.lock()
        defer { lock.unlock() }
        guard let data = try? encoder.encode(event),
              let line = String(data: data, encoding: .utf8) else {
            return
        }
        FileHandle.standardOutput.write(Data((line + "\n").utf8))
        fflush(stdout)
    }

    func logStderr(_ msg: String) {
        lock.lock()
        defer { lock.unlock() }
        FileHandle.standardError.write(Data(("[BlueLockMacHelper] " + msg + "\n").utf8))
    }
}
