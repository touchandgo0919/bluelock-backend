import CoreBluetooth
import Foundation

/// CoreBluetooth manager implementing desktop-only iPhone BLE IRK bonding
/// via Apple's native ANCS / Current Time / Battery GATT services.
final class BLEManager: NSObject, CBCentralManagerDelegate, CBPeripheralDelegate {
    private static let ancsServiceUUID = CBUUID(string: "7905F431-B5CE-4E99-A04F-4B1E122D00D0")
    private static let ancsNotifSourceUUID = CBUUID(string: "9FBF120D-6301-42D9-8C58-25E699A21DBD")
    private static let currentTimeServiceUUID = CBUUID(string: "1805")
    private static let currentTimeCharUUID = CBUUID(string: "2A2B")
    private static let batteryServiceUUID = CBUUID(string: "180F")
    private static let batteryLevelCharUUID = CBUUID(string: "2A19")

    private let queue = DispatchQueue(label: "com.bluelock.ble.queue")
    private var central: CBCentralManager!
    private var discoveredPeripherals: [UUID: CBPeripheral] = [:]
    private var lastDiscoveryEmit: [UUID: Date] = [:]
    private var discoveredNames: [UUID: String] = [:]
    private var activePeripheral: CBPeripheral?
    private var batteryCharacteristic: CBCharacteristic?
    private var wantBonding = false
    private var isBonded = false
    private var latestBatteryLevel = -1

    private var rssiTimer: DispatchSourceTimer?
    private var scanTimer: DispatchSourceTimer?
    private var pollTick = 0
    private var screenLocked = false

    var onStandaloneDisconnect: ((String) -> Void)?

    func setScreenLocked(_ locked: Bool) {
        queue.async { [weak self] in
            guard let self else { return }
            self.screenLocked = locked
            if locked {
                self.stopRssiPolling()
            } else if let p = self.activePeripheral, p.state == .connected {
                self.startRssiPolling()
                p.readRSSI()
            }
        }
    }

    override init() {
        super.init()
        central = CBCentralManager(delegate: self, queue: queue, options: [
            CBCentralManagerOptionShowPowerAlertKey: false
        ])
    }

    func startScan(timeoutSec: Int) {
        queue.async { [weak self] in
            guard let self else { return }
            guard self.central.state == .poweredOn else {
                self.emitError(
                    code: "bt_not_ready",
                    message: "macOS 蓝牙尚未就绪 (state=\(self.stateName(self.central.state)))，请检查系统设置 → 隐私与安全性 → 蓝牙授权"
                )
                return
            }

            self.discoveredPeripherals.removeAll()
            self.lastDiscoveryEmit.removeAll()
            self.discoveredNames.removeAll()

            // Surface already system-connected peripherals exposing iPhone native services.
            let connected = self.central.retrieveConnectedPeripherals(withServices: [
                Self.ancsServiceUUID,
                Self.currentTimeServiceUUID,
                Self.batteryServiceUUID
            ])
            for p in connected {
                self.discoveredPeripherals[p.identifier] = p
                self.emitDiscovered(peripheral: p, advertisedName: p.name, rssi: -55, isApple: true, bonded: true)
            }

            // AllowDuplicatesKey=true ensures we receive scan-response names and live RSSI updates
            // while throttling per-peripheral emissions in didDiscover.
            self.central.scanForPeripherals(withServices: nil, options: [
                CBCentralManagerScanOptionAllowDuplicatesKey: true
            ])

            self.scanTimer?.cancel()
            let timer = DispatchSource.makeTimerSource(queue: self.queue)
            timer.schedule(deadline: .now() + .seconds(max(5, timeoutSec)))
            timer.setEventHandler { [weak self] in
                self?.central.stopScan()
            }
            timer.resume()
            self.scanTimer = timer
        }
    }

    func stopScan() {
        queue.async { [weak self] in
            self?.scanTimer?.cancel()
            self?.scanTimer = nil
            self?.central.stopScan()
        }
    }

    func connect(deviceId: String, triggerBonding: Bool) {
        queue.async { [weak self] in
            guard let self else { return }
            guard self.central.state == .poweredOn else {
                self.emitError(code: "bt_not_ready", message: "macOS 蓝牙未开启或未授权")
                return
            }
            guard let uuid = UUID(uuidString: deviceId) else {
                self.emitError(code: "invalid_device_id", message: "设备 ID 不是有效的 macOS CoreBluetooth UUID: \(deviceId)")
                return
            }

            self.wantBonding = triggerBonding
            self.central.stopScan()

            // Retrieve by stable OS-resolved CoreBluetooth UUID (survives 15-min iPhone RPA MAC rotation via IRK).
            let target: CBPeripheral?
            if let known = self.discoveredPeripherals[uuid] {
                target = known
            } else {
                target = self.central.retrievePeripherals(withIdentifiers: [uuid]).first
            }

            guard let peripheral = target else {
                self.emitError(
                    code: "peripheral_not_found",
                    message: "未找到设备 \(deviceId)，请打开 iPhone「设置 → 蓝牙」后重新扫描"
                )
                return
            }

            if self.activePeripheral?.identifier != peripheral.identifier {
                self.isBonded = false
            }
            self.activePeripheral = peripheral
            peripheral.delegate = self
            if peripheral.state == .connected {
                EventEmitter.shared.emit(BridgeEvent(
                    event: "connected",
                    deviceId: peripheral.identifier.uuidString,
                    name: peripheral.name ?? self.discoveredNames[peripheral.identifier] ?? "iPhone",
                    address: peripheral.identifier.uuidString,
                    bonded: self.isBonded,
                    transport: "ble",
                    timestamp: EventEmitter.shared.nowISO()
                ))
                if !self.screenLocked {
                    self.startRssiPolling()
                    peripheral.readRSSI()
                }
                return
            }
            self.central.connect(peripheral, options: [
                CBConnectPeripheralOptionNotifyOnConnectionKey: true,
                CBConnectPeripheralOptionNotifyOnDisconnectionKey: true
            ])
        }
    }

    func disconnect(deviceId: String?) {
        queue.async { [weak self] in
            guard let self else { return }
            self.stopRssiPolling()
            if let p = self.activePeripheral {
                if deviceId == nil || deviceId == "" || p.identifier.uuidString == deviceId {
                    self.central.cancelPeripheralConnection(p)
                    self.activePeripheral = nil
                    self.batteryCharacteristic = nil
                }
            }
        }
    }

    func readRSSI() {
        queue.async { [weak self] in
            guard let self, let p = self.activePeripheral, p.state == .connected else { return }
            p.readRSSI()
        }
    }

    // MARK: - CBCentralManagerDelegate

    func centralManagerDidUpdateState(_ central: CBCentralManager) {
        let powered = central.state == .poweredOn
        EventEmitter.shared.emit(BridgeEvent(
            event: "bt_state",
            powered: powered,
            state: stateName(central.state),
            timestamp: EventEmitter.shared.nowISO()
        ))
        if central.state == .unauthorized {
            emitError(
                code: "bluetooth_unauthorized",
                message: "macOS 蓝牙权限被拒绝：请在「系统设置 → 隐私与安全性 → 蓝牙」中允许当前终端或 BlueLockMacHelper 访问蓝牙"
            )
        }
    }

    func centralManager(
        _ central: CBCentralManager,
        didDiscover peripheral: CBPeripheral,
        advertisementData: [String: Any],
        rssi RSSI: NSNumber
    ) {
        let rssiVal = RSSI.intValue
        if rssiVal == 127 || rssiVal < -95 { return } // Ignore invalid sentinel and very distant noise

        let isConnectable = (advertisementData[CBAdvertisementDataIsConnectable] as? NSNumber)?.boolValue ?? true
        if !isConnectable {
            // Skip passive FindMy/AirTag beacons; iPhone on Settings > Bluetooth is always connectable.
            return
        }

        let isApple = isAppleManufacturer(advertisementData)
        let advName = (advertisementData[CBAdvertisementDataLocalNameKey] as? String)?.trimmingCharacters(in: .whitespacesAndNewlines)
        let resolvedName = (peripheral.name?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty == false ? peripheral.name : nil)
            ?? (advName?.isEmpty == false ? advName : nil)

        if resolvedName == nil && !isApple { return }

        let now = Date()
        let prevName = discoveredNames[peripheral.identifier]
        let nameImproved = (resolvedName != nil && resolvedName != prevName)
        if !nameImproved, let last = lastDiscoveryEmit[peripheral.identifier], now.timeIntervalSince(last) < 1.2 {
            return
        }

        discoveredPeripherals[peripheral.identifier] = peripheral
        lastDiscoveryEmit[peripheral.identifier] = now
        if let resolvedName {
            discoveredNames[peripheral.identifier] = resolvedName
        }

        let displayName = resolvedName ?? describeAppleContinuity(advertisementData, identifier: peripheral.identifier)
        emitDiscovered(peripheral: peripheral, advertisedName: displayName, rssi: rssiVal, isApple: isApple, bonded: false)
    }

    func centralManager(_ central: CBCentralManager, didConnect peripheral: CBPeripheral) {
        activePeripheral = peripheral
        peripheral.delegate = self
        latestBatteryLevel = -1

        EventEmitter.shared.emit(BridgeEvent(
            event: "connected",
            deviceId: peripheral.identifier.uuidString,
            name: peripheral.name ?? discoveredNames[peripheral.identifier] ?? "iPhone",
            address: peripheral.identifier.uuidString,
            bonded: isBonded,
            transport: "ble",
            timestamp: EventEmitter.shared.nowISO()
        ))

        discoveriPhoneServices(peripheral)
        startRssiPolling()
    }

    func centralManager(_ central: CBCentralManager, didFailToConnect peripheral: CBPeripheral, error: Error?) {
        emitError(code: "connect_failed", message: error?.localizedDescription ?? "Failed to connect to peripheral")
        EventEmitter.shared.emit(BridgeEvent(
            event: "disconnected",
            deviceId: peripheral.identifier.uuidString,
            transport: "ble",
            reason: error?.localizedDescription ?? "connect_failed",
            timestamp: EventEmitter.shared.nowISO()
        ))
    }

    func centralManager(_ central: CBCentralManager, didDisconnectPeripheral peripheral: CBPeripheral, error: Error?) {
        stopRssiPolling()
        batteryCharacteristic = nil
        let reason = error?.localizedDescription ?? "link_supervision_timeout"

        EventEmitter.shared.emit(BridgeEvent(
            event: "disconnected",
            deviceId: peripheral.identifier.uuidString,
            transport: "ble",
            reason: reason,
            timestamp: EventEmitter.shared.nowISO()
        ))
        onStandaloneDisconnect?(reason)
    }

    // MARK: - CBPeripheralDelegate

    func peripheralDidUpdateName(_ peripheral: CBPeripheral) {
        guard let name = peripheral.name, !name.isEmpty else { return }
        discoveredNames[peripheral.identifier] = name
        if activePeripheral?.identifier == peripheral.identifier && peripheral.state == .connected {
            EventEmitter.shared.emit(BridgeEvent(
                event: "connected",
                deviceId: peripheral.identifier.uuidString,
                name: name,
                address: peripheral.identifier.uuidString,
                bonded: isBonded,
                transport: "ble",
                timestamp: EventEmitter.shared.nowISO()
            ))
        }
    }

    func peripheral(_ peripheral: CBPeripheral, didModifyServices invalidatedServices: [CBService]) {
        // iOS dynamically exposes ANCS / Current Time immediately after the user taps "Pair".
        discoveriPhoneServices(peripheral)
    }

    func peripheral(_ peripheral: CBPeripheral, didDiscoverServices error: Error?) {
        guard error == nil, let services = peripheral.services else { return }
        for service in services {
            switch service.uuid {
            case Self.ancsServiceUUID:
                peripheral.discoverCharacteristics([Self.ancsNotifSourceUUID], for: service)
            case Self.currentTimeServiceUUID:
                peripheral.discoverCharacteristics([Self.currentTimeCharUUID], for: service)
            case Self.batteryServiceUUID:
                peripheral.discoverCharacteristics([Self.batteryLevelCharUUID], for: service)
            default:
                break
            }
        }
    }

    func peripheral(_ peripheral: CBPeripheral, didDiscoverCharacteristicsFor service: CBService, error: Error?) {
        guard error == nil, let chars = service.characteristics else { return }
        for ch in chars {
            if ch.uuid == Self.ancsNotifSourceUUID {
                // Subscribing to ANCS Notification Source requires encrypted link -> triggers iOS Pairing & IRK exchange.
                peripheral.setNotifyValue(true, for: ch)
            } else if ch.uuid == Self.currentTimeCharUUID {
                peripheral.readValue(for: ch)
            } else if ch.uuid == Self.batteryLevelCharUUID {
                batteryCharacteristic = ch
                peripheral.readValue(for: ch)
            }
        }
    }

    func peripheral(_ peripheral: CBPeripheral, didUpdateNotificationStateFor characteristic: CBCharacteristic, error: Error?) {
        if error == nil && characteristic.uuid == Self.ancsNotifSourceUUID && characteristic.isNotifying {
            markBonded(peripheral: peripheral, service: "ANCS")
        }
    }

    func peripheral(_ peripheral: CBPeripheral, didUpdateValueFor characteristic: CBCharacteristic, error: Error?) {
        guard error == nil, let data = characteristic.value else { return }
        if characteristic.uuid == Self.batteryLevelCharUUID, let first = data.first {
            latestBatteryLevel = Int(first)
            // Successful GATT Battery read proves the BLE link is alive even if readRSSI() returned 127.
            EventEmitter.shared.emit(BridgeEvent(
                event: "heartbeat",
                deviceId: peripheral.identifier.uuidString,
                batteryLevel: latestBatteryLevel,
                timestamp: EventEmitter.shared.nowISO()
            ))
        } else if characteristic.uuid == Self.currentTimeCharUUID {
            markBonded(peripheral: peripheral, service: "CurrentTime(0x1805)")
            EventEmitter.shared.emit(BridgeEvent(
                event: "heartbeat",
                deviceId: peripheral.identifier.uuidString,
                batteryLevel: latestBatteryLevel >= 0 ? latestBatteryLevel : nil,
                timestamp: EventEmitter.shared.nowISO()
            ))
        }
    }

    func peripheral(_ peripheral: CBPeripheral, didReadRSSI RSSI: NSNumber, error: Error?) {
        guard error == nil else { return }
        let val = RSSI.intValue
        if val == 127 {
            // CoreBluetooth sentinel 127 means RSSI temporarily unavailable while peripheral is still connected.
            // Emit a heartbeat so we don't false-trigger heartbeat_timeout on iPhone sleep/low-power intervals.
            if peripheral.state == .connected {
                EventEmitter.shared.emit(BridgeEvent(
                    event: "heartbeat",
                    deviceId: peripheral.identifier.uuidString,
                    batteryLevel: latestBatteryLevel >= 0 ? latestBatteryLevel : nil,
                    timestamp: EventEmitter.shared.nowISO()
                ))
            }
            return
        }
        EventEmitter.shared.emit(BridgeEvent(
            event: "rssi",
            deviceId: peripheral.identifier.uuidString,
            rssi: val,
            batteryLevel: latestBatteryLevel >= 0 ? latestBatteryLevel : nil,
            timestamp: EventEmitter.shared.nowISO()
        ))
    }

    // MARK: - Helpers

    private func discoveriPhoneServices(_ peripheral: CBPeripheral) {
        peripheral.discoverServices([
            Self.ancsServiceUUID,
            Self.currentTimeServiceUUID,
            Self.batteryServiceUUID
        ])
    }

    private func markBonded(peripheral: CBPeripheral, service: String) {
        if isBonded && !wantBonding { return }
        isBonded = true
        wantBonding = false
        EventEmitter.shared.emit(BridgeEvent(
            event: "bonded",
            deviceId: peripheral.identifier.uuidString,
            service: service,
            timestamp: EventEmitter.shared.nowISO()
        ))
    }

    private func startRssiPolling() {
        stopRssiPolling()
        pollTick = 0
        let timer = DispatchSource.makeTimerSource(queue: queue)
        timer.schedule(deadline: .now() + .seconds(1), repeating: .seconds(1))
        timer.setEventHandler { [weak self] in
            guard let self, let p = self.activePeripheral, p.state == .connected else { return }
            p.readRSSI()
            self.pollTick += 1
            if self.pollTick % 5 == 0, let bat = self.batteryCharacteristic {
                p.readValue(for: bat)
            }
        }
        timer.resume()
        rssiTimer = timer
    }

    private func stopRssiPolling() {
        rssiTimer?.cancel()
        rssiTimer = nil
    }

    private func emitDiscovered(peripheral: CBPeripheral, advertisedName: String?, rssi: Int, isApple: Bool, bonded: Bool) {
        let displayName = advertisedName ?? peripheral.name ?? (isApple ? "Apple 设备" : "BLE 设备")
        let payload = DevicePayload(
            id: peripheral.identifier.uuidString,
            name: displayName,
            address: peripheral.identifier.uuidString,
            isApple: isApple,
            bonded: bonded,
            connected: peripheral.state == .connected,
            rssi: rssi,
            batteryLevel: -1,
            transport: "ble"
        )
        EventEmitter.shared.emit(BridgeEvent(
            event: "device_discovered",
            device: payload,
            timestamp: EventEmitter.shared.nowISO()
        ))
    }

    private func isAppleManufacturer(_ advertisementData: [String: Any]) -> Bool {
        guard let mfg = advertisementData[CBAdvertisementDataManufacturerDataKey] as? Data, mfg.count >= 2 else {
            return false
        }
        return mfg[0] == 0x4C && mfg[1] == 0x00
    }

    private func describeAppleContinuity(_ advertisementData: [String: Any], identifier: UUID) -> String {
        let shortId = String(identifier.uuidString.prefix(4))
        guard let mfg = advertisementData[CBAdvertisementDataManufacturerDataKey] as? Data, mfg.count >= 3 else {
            return "Apple 可连接设备 (\(shortId))"
        }
        switch mfg[2] {
        case 0x10: return "Apple 移动设备 · Nearby (\(shortId))"
        case 0x0C: return "Apple 设备 · Handoff (\(shortId))"
        case 0x07: return "Apple 音频配件 (\(shortId))"
        case 0x0F: return "Apple 设备 · Action (\(shortId))"
        default:   return "Apple 可连接设备 (\(shortId))"
        }
    }

    private func stateName(_ s: CBManagerState) -> String {
        switch s {
        case .poweredOn: return "poweredOn"
        case .poweredOff: return "poweredOff"
        case .unauthorized: return "unauthorized"
        case .unsupported: return "unsupported"
        case .resetting: return "resetting"
        default: return "unknown"
        }
    }

    private func emitError(code: String, message: String) {
        EventEmitter.shared.emit(BridgeEvent(
            event: "error",
            code: code,
            message: message,
            timestamp: EventEmitter.shared.nowISO()
        ))
    }
}
