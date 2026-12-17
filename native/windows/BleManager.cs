using System.Globalization;
using System.Runtime.InteropServices.WindowsRuntime;
using Windows.Devices.Bluetooth;
using Windows.Devices.Bluetooth.Advertisement;
using Windows.Devices.Bluetooth.GenericAttributeProfile;
using Windows.Devices.Enumeration;
using Windows.Devices.Radios;

namespace BlueLockWinHelper;

/// <summary>
/// WinRT BLE manager implementing desktop-only iPhone IRK bonding + GattSession.MaintainConnection
/// with periodic Battery Service (0x180F) keepalive and optional passive advertisement RSSI monitoring.
/// </summary>
public sealed class BleManager : IDisposable
{
    private static readonly Guid AncsServiceUuid = new("7905F431-B5CE-4E99-A04F-4B1E122D00D0");
    private static readonly Guid CurrentTimeServiceUuid = new("00001805-0000-1000-8000-00805F9B34FB");
    private static readonly Guid BatteryServiceUuid = new("0000180F-0000-1000-8000-00805F9B34FB");
    private static readonly Guid BatteryLevelCharUuid = new("00002A19-0000-1000-8000-00805F9B34FB");

    private BluetoothLEAdvertisementWatcher? _scanWatcher;
    private BluetoothLEAdvertisementWatcher? _passiveRssiWatcher;
    private BluetoothLEDevice? _activeDevice;
    private GattSession? _activeSession; // Must be kept referenced so MaintainConnection stays alive!
    private GattCharacteristic? _batteryChar;
    private Radio? _btRadio;
    private CancellationTokenSource? _heartbeatCts;
    private ulong _activeAddress;
    private int _latestBattery = -1;

    public Action<string>? OnStandaloneDisconnect { get; set; }

    public async Task InitializeAsync()
    {
        try
        {
            var adapter = await BluetoothAdapter.GetDefaultAsync();
            if (adapter == null)
            {
                EventEmitter.Emit(new BridgeEvent
                {
                    Event = "bt_state",
                    Powered = false,
                    State = "unsupported"
                });
                return;
            }
            _btRadio = await adapter.GetRadioAsync();
            if (_btRadio != null)
            {
                _btRadio.StateChanged += OnRadioStateChanged;
                EmitRadioState(_btRadio.State);
            }
        }
        catch (Exception ex)
        {
            EventEmitter.Emit(new BridgeEvent
            {
                Event = "error",
                Code = "bt_init_failed",
                Message = ex.Message
            });
        }
    }

    private void OnRadioStateChanged(Radio sender, object args) => EmitRadioState(sender.State);

    private static void EmitRadioState(RadioState state)
    {
        EventEmitter.Emit(new BridgeEvent
        {
            Event = "bt_state",
            Powered = state == RadioState.On,
            State = state.ToString()
        });
    }

    public async Task StartScanAsync(int timeoutSec)
    {
        StopScan();

        // First surface already paired Windows BLE devices (including IRK-bonded iPhones).
        var selector = BluetoothLEDevice.GetDeviceSelectorFromPairingState(true);
        var paired = await DeviceInformation.FindAllAsync(selector);
        foreach (var info in paired)
        {
            try
            {
                using var dev = await BluetoothLEDevice.FromIdAsync(info.Id);
                if (dev == null) continue;
                var addrStr = FormatAddress(dev.BluetoothAddress);
                EventEmitter.Emit(new BridgeEvent
                {
                    Event = "device_discovered",
                    Device = new DevicePayload
                    {
                        Id = addrStr,
                        Name = string.IsNullOrWhiteSpace(dev.Name) ? info.Name : dev.Name,
                        Address = addrStr,
                        IsApple = (dev.Name ?? "").Contains("iPhone", StringComparison.OrdinalIgnoreCase),
                        Bonded = true,
                        Connected = dev.ConnectionStatus == BluetoothConnectionStatus.Connected,
                        Rssi = -60,
                        Transport = "ble"
                    }
                });
            }
            catch
            {
                // Skip unavailable cached devices.
            }
        }

        _scanWatcher = new BluetoothLEAdvertisementWatcher
        {
            ScanningMode = BluetoothLEScanningMode.Active
        };
        _scanWatcher.Received += (_, args) =>
        {
            var isApple = args.Advertisement.ManufacturerData.Any(m => m.CompanyId == 0x004C);
            var localName = args.Advertisement.LocalName;
            if (string.IsNullOrWhiteSpace(localName) && !isApple) return;

            var addrStr = FormatAddress(args.BluetoothAddress);
            EventEmitter.Emit(new BridgeEvent
            {
                Event = "device_discovered",
                Device = new DevicePayload
                {
                    Id = addrStr,
                    Name = string.IsNullOrWhiteSpace(localName) ? "Apple Device" : localName,
                    Address = addrStr,
                    IsApple = isApple,
                    Bonded = false,
                    Connected = false,
                    Rssi = args.RawSignalStrengthInDBm,
                    Transport = "ble"
                }
            });
        };
        _scanWatcher.Start();

        _ = Task.Delay(TimeSpan.FromSeconds(Math.Clamp(timeoutSec, 3, 60)))
            .ContinueWith(_ => StopScan(), TaskScheduler.Default);
    }

    public void StopScan()
    {
        if (_scanWatcher != null)
        {
            try { _scanWatcher.Stop(); } catch { }
            _scanWatcher = null;
        }
    }

    public async Task ConnectAsync(string deviceId, bool triggerBonding)
    {
        StopScan();
        Disconnect();

        if (!TryParseAddress(deviceId, out var btAddr))
        {
            EventEmitter.Emit(new BridgeEvent
            {
                Event = "error",
                Code = "invalid_address",
                Message = $"Expected Windows Bluetooth MAC address (XX:XX:XX:XX:XX:XX), got {deviceId}"
            });
            return;
        }

        _activeAddress = btAddr;
        _latestBattery = -1;

        var device = await BluetoothLEDevice.FromBluetoothAddressAsync(btAddr);
        if (device == null)
        {
            EventEmitter.Emit(new BridgeEvent
            {
                Event = "disconnected",
                DeviceId = deviceId,
                Transport = "ble",
                Reason = "device_unreachable"
            });
            return;
        }

        _activeDevice = device;
        device.ConnectionStatusChanged += OnConnectionStatusChanged;

        // Trigger Windows OS-level pairing (IRK exchange) if requested and not yet paired.
        if (triggerBonding && !device.DeviceInformation.Pairing.IsPaired && device.DeviceInformation.Pairing.CanPair)
        {
            var pairResult = await device.DeviceInformation.Pairing.PairAsync(DevicePairingProtectionLevel.Encryption);
            if (pairResult.Status is DevicePairingResultStatus.Paired or DevicePairingResultStatus.AlreadyPaired)
            {
                EventEmitter.Emit(new BridgeEvent
                {
                    Event = "bonded",
                    DeviceId = deviceId,
                    Service = "WinRT-SMP-IRK"
                });
            }
        }

        // Critical for Windows: keep persistent BLE link alive via GattSession.MaintainConnection = true!
        _activeSession = await GattSession.FromDeviceIdAsync(device.BluetoothDeviceId);
        if (_activeSession != null)
        {
            _activeSession.MaintainConnection = true;
        }

        // Query uncached GATT services (ANCS / CurrentTime / Battery) to force live link establishment.
        var servicesResult = await device.GetGattServicesAsync(BluetoothCacheMode.Uncached);
        if (servicesResult.Status != GattCommunicationStatus.Success)
        {
            EventEmitter.Emit(new BridgeEvent
            {
                Event = "disconnected",
                DeviceId = deviceId,
                Transport = "ble",
                Reason = $"gatt_status_{servicesResult.Status}"
            });
            return;
        }

        foreach (var svc in servicesResult.Services)
        {
            if (svc.Uuid == BatteryServiceUuid)
            {
                var chars = await svc.GetCharacteristicsForUuidAsync(BatteryLevelCharUuid, BluetoothCacheMode.Uncached);
                if (chars.Status == GattCommunicationStatus.Success && chars.Characteristics.Count > 0)
                {
                    _batteryChar = chars.Characteristics[0];
                }
            }
            else if (triggerBonding && (svc.Uuid == AncsServiceUuid || svc.Uuid == CurrentTimeServiceUuid))
            {
                // Accessing an encrypted characteristic ensures iOS completes IRK bonding.
                _ = await svc.GetCharacteristicsAsync(BluetoothCacheMode.Uncached);
            }
        }

        EventEmitter.Emit(new BridgeEvent
        {
            Event = "connected",
            DeviceId = deviceId,
            Name = string.IsNullOrWhiteSpace(device.Name) ? "iPhone" : device.Name,
            Address = deviceId,
            Bonded = device.DeviceInformation.Pairing.IsPaired,
            Transport = "ble"
        });

        StartHeartbeatLoop(deviceId);
        StartPassiveRssiWatcher(btAddr, deviceId);
    }

    private void OnConnectionStatusChanged(BluetoothLEDevice sender, object args)
    {
        var addrStr = FormatAddress(sender.BluetoothAddress);
        if (sender.ConnectionStatus == BluetoothConnectionStatus.Disconnected)
        {
            EventEmitter.Emit(new BridgeEvent
            {
                Event = "disconnected",
                DeviceId = addrStr,
                Transport = "ble",
                Reason = "connection_status_changed_disconnected"
            });
            OnStandaloneDisconnect?.Invoke("connection_status_changed_disconnected");
        }
        else
        {
            EventEmitter.Emit(new BridgeEvent
            {
                Event = "connected",
                DeviceId = addrStr,
                Name = string.IsNullOrWhiteSpace(sender.Name) ? "iPhone" : sender.Name,
                Address = addrStr,
                Bonded = sender.DeviceInformation.Pairing.IsPaired,
                Transport = "ble"
            });
        }
    }

    private void StartHeartbeatLoop(string deviceId)
    {
        _heartbeatCts?.Cancel();
        _heartbeatCts = new CancellationTokenSource();
        var ct = _heartbeatCts.Token;

        _ = Task.Run(async () =>
        {
            while (!ct.IsCancellationRequested)
            {
                try
                {
                    await Task.Delay(TimeSpan.FromSeconds(5), ct);
                    if (_batteryChar != null)
                    {
                        var read = await _batteryChar.ReadValueAsync(BluetoothCacheMode.Uncached);
                        if (read.Status == GattCommunicationStatus.Success && read.Value != null && read.Value.Length > 0)
                        {
                            _latestBattery = read.Value.ToArray()[0];
                            EventEmitter.Emit(new BridgeEvent
                            {
                                Event = "rssi",
                                DeviceId = deviceId,
                                Rssi = -60, // Baseline heartbeat alive when advertisement RSSI is unavailable
                                BatteryLevel = _latestBattery
                            });
                        }
                        else
                        {
                            EventEmitter.Emit(new BridgeEvent
                            {
                                Event = "disconnected",
                                DeviceId = deviceId,
                                Transport = "ble",
                                Reason = "gatt_heartbeat_failed"
                            });
                        }
                    }
                }
                catch (OperationCanceledException)
                {
                    break;
                }
                catch (Exception ex)
                {
                    EventEmitter.LogStderr($"Heartbeat read error: {ex.Message}");
                }
            }
        }, ct);
    }

    private void StartPassiveRssiWatcher(ulong btAddr, string deviceId)
    {
        StopPassiveRssiWatcher();
        _passiveRssiWatcher = new BluetoothLEAdvertisementWatcher
        {
            ScanningMode = BluetoothLEScanningMode.Passive
        };
        _passiveRssiWatcher.Received += (_, args) =>
        {
            if (args.BluetoothAddress != btAddr) return;
            EventEmitter.Emit(new BridgeEvent
            {
                Event = "rssi",
                DeviceId = deviceId,
                Rssi = args.RawSignalStrengthInDBm,
                BatteryLevel = _latestBattery >= 0 ? _latestBattery : null
            });
        };
        try { _passiveRssiWatcher.Start(); } catch { }
    }

    private void StopPassiveRssiWatcher()
    {
        if (_passiveRssiWatcher != null)
        {
            try { _passiveRssiWatcher.Stop(); } catch { }
            _passiveRssiWatcher = null;
        }
    }

    public void Disconnect()
    {
        _heartbeatCts?.Cancel();
        _heartbeatCts = null;
        StopPassiveRssiWatcher();
        _batteryChar = null;
        if (_activeSession != null)
        {
            _activeSession.MaintainConnection = false;
            _activeSession.Dispose();
            _activeSession = null;
        }
        if (_activeDevice != null)
        {
            _activeDevice.ConnectionStatusChanged -= OnConnectionStatusChanged;
            _activeDevice.Dispose();
            _activeDevice = null;
        }
    }

    public void Dispose()
    {
        StopScan();
        Disconnect();
        if (_btRadio != null)
        {
            _btRadio.StateChanged -= OnRadioStateChanged;
            _btRadio = null;
        }
    }

    private static string FormatAddress(ulong address)
    {
        var hex = address.ToString("X12");
        return string.Join(":", Enumerable.Range(0, 6).Select(i => hex.Substring(i * 2, 2)));
    }

    private static bool TryParseAddress(string input, out ulong address)
    {
        var cleaned = input.Replace(":", "").Replace("-", "").Trim();
        return ulong.TryParse(cleaned, NumberStyles.HexNumber, CultureInfo.InvariantCulture, out address);
    }
}
