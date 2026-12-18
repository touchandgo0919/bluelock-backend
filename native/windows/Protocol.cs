using System.Text.Json;
using System.Text.Json.Serialization;

namespace BlueLockWinHelper;

public sealed class BridgeCommand
{
    [JsonPropertyName("cmd")]
    public string Cmd { get; set; } = "";

    [JsonPropertyName("deviceId")]
    public string? DeviceId { get; set; }

    [JsonPropertyName("address")]
    public string? Address { get; set; }

    [JsonPropertyName("triggerBonding")]
    public bool TriggerBonding { get; set; }

    [JsonPropertyName("timeoutSec")]
    public int? TimeoutSec { get; set; }

    [JsonPropertyName("timeoutMs")]
    public int? TimeoutMs { get; set; }

    [JsonPropertyName("method")]
    public string? Method { get; set; }

    [JsonPropertyName("sleepDisplay")]
    public bool? SleepDisplay { get; set; }

    [JsonPropertyName("enabled")]
    public bool Enabled { get; set; }
}

public sealed class CapabilitiesPayload
{
    [JsonPropertyName("bleBonding")]
    public bool BleBonding { get; init; } = true;

    // WinRT does not expose a connected-state ReadRssi() API; passive advertisement watcher provides best-effort RSSI.
    [JsonPropertyName("connectedRssi")]
    public bool ConnectedRssi { get; init; } = false;

    [JsonPropertyName("classicFallback")]
    public bool ClassicFallback { get; init; } = true;

    [JsonPropertyName("screenLock")]
    public bool ScreenLock { get; init; } = true;

    [JsonPropertyName("unlockDetection")]
    public bool UnlockDetection { get; init; } = true;

    [JsonPropertyName("simulatorControls")]
    public bool SimulatorControls { get; init; } = false;
}

public sealed class DevicePayload
{
    [JsonPropertyName("id")]
    public string Id { get; init; } = "";

    [JsonPropertyName("name")]
    public string Name { get; init; } = "";

    [JsonPropertyName("address")]
    public string Address { get; init; } = "";

    [JsonPropertyName("isApple")]
    public bool IsApple { get; init; }

    [JsonPropertyName("bonded")]
    public bool Bonded { get; init; }

    [JsonPropertyName("connected")]
    public bool Connected { get; init; }

    [JsonPropertyName("rssi")]
    public int Rssi { get; init; }

    [JsonPropertyName("batteryLevel")]
    public int BatteryLevel { get; init; } = -1;

    [JsonPropertyName("transport")]
    public string Transport { get; init; } = "ble";
}

public sealed class BridgeEvent
{
    [JsonPropertyName("event")]
    public string Event { get; init; } = "";

    [JsonPropertyName("platform")]
    public string? Platform { get; init; }

    [JsonPropertyName("capabilities")]
    public CapabilitiesPayload? Capabilities { get; init; }

    [JsonPropertyName("powered")]
    public bool? Powered { get; init; }

    [JsonPropertyName("state")]
    public string? State { get; init; }

    [JsonPropertyName("device")]
    public DevicePayload? Device { get; init; }

    [JsonPropertyName("deviceId")]
    public string? DeviceId { get; init; }

    [JsonPropertyName("name")]
    public string? Name { get; init; }

    [JsonPropertyName("address")]
    public string? Address { get; init; }

    [JsonPropertyName("service")]
    public string? Service { get; init; }

    [JsonPropertyName("bonded")]
    public bool? Bonded { get; init; }

    [JsonPropertyName("transport")]
    public string? Transport { get; init; }

    [JsonPropertyName("reason")]
    public string? Reason { get; init; }

    [JsonPropertyName("rssi")]
    public int? Rssi { get; init; }

    [JsonPropertyName("batteryLevel")]
    public int? BatteryLevel { get; init; }

    [JsonPropertyName("reachable")]
    public bool? Reachable { get; init; }

    [JsonPropertyName("success")]
    public bool? Success { get; init; }

    [JsonPropertyName("method")]
    public string? Method { get; init; }

    [JsonPropertyName("code")]
    public string? Code { get; init; }

    [JsonPropertyName("message")]
    public string? Message { get; init; }

    [JsonPropertyName("timestamp")]
    public string Timestamp { get; init; } = DateTime.UtcNow.ToString("O");
}

public static class EventEmitter
{
    private static readonly object WriteLock = new();
    private static readonly JsonSerializerOptions JsonOptions = new()
    {
        DefaultIgnoreCondition = JsonIgnoreCondition.WhenWritingNull
    };

    public static void Emit(BridgeEvent ev)
    {
        var json = JsonSerializer.Serialize(ev, JsonOptions);
        lock (WriteLock)
        {
            Console.Out.WriteLine(json);
            Console.Out.Flush();
        }
    }

    public static void LogStderr(string message)
    {
        lock (WriteLock)
        {
            Console.Error.WriteLine($"[BlueLockWinHelper] {message}");
        }
    }
}
