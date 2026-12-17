import Foundation
import IOBluetooth

/// Classic Bluetooth (BR/EDR) active proximity fallback using IOBluetoothDevice.
/// Used only when enabled in settings as a secondary engine behind BLE GATT bonding.
final class ClassicFallback {
    private let queue = DispatchQueue(label: "com.bluelock.classic.queue")

    func probe(address: String, timeoutMs: Int) {
        queue.async {
            guard let device = IOBluetoothDevice(addressString: address) else {
                EventEmitter.shared.emit(BridgeEvent(
                    event: "classic_probe_result",
                    address: address,
                    reachable: false,
                    timestamp: EventEmitter.shared.nowISO()
                ))
                return
            }

            let clampedTimeout = UInt16(max(500, min(timeoutMs, 5000)))
            let status: IOReturn
            if device.isConnected() {
                status = kIOReturnSuccess
            } else {
                status = device.openConnection(nil, withPageTimeout: clampedTimeout, authenticationRequired: false)
            }

            let reachable = (status == kIOReturnSuccess)
            let rawRssi = Int(device.rawRSSI())

            // Close lightweight probe connection if we opened it transiently to avoid audio interference.
            if reachable && !device.isPaired() {
                _ = device.closeConnection()
            }

            EventEmitter.shared.emit(BridgeEvent(
                event: "classic_probe_result",
                address: address,
                rssi: rawRssi != 127 ? rawRssi : nil,
                reachable: reachable,
                timestamp: EventEmitter.shared.nowISO()
            ))
        }
    }
}
