using System.Text.Json;

namespace BlueLockWinHelper;

internal static class Program
{
    [STAThread]
    private static void Main(string[] args)
    {
        var standalone = args.Contains("--standalone");
        var dryRun = args.Contains("--dry-run");
        var enableTray = args.Contains("--menubar") || !standalone;

        string ArgValue(string flag, string fallback)
        {
            var idx = Array.IndexOf(args, flag);
            return idx >= 0 && idx + 1 < args.Length ? args[idx + 1] : fallback;
        }

        var apiUrl = ArgValue("--api-url", "http://127.0.0.1:17890");
        var consoleUrl = ArgValue("--console-url", "https://home.zhaoyouning.com/bluelock/");

        using var ble = new BleManager();
        using var sysEvents = new SystemEventsWatcher();
        using var tray = enableTray ? new TrayController(apiUrl, consoleUrl) : null;

        _ = Task.Run(async () =>
        {
            await ble.InitializeAsync();
            if (standalone)
            {
                EventEmitter.LogStderr($"Running in Windows standalone PoC mode (dryRun={dryRun}).");
                ble.OnStandaloneDisconnect = reason =>
                {
                    EventEmitter.LogStderr($"iPhone disconnected ({reason}); waiting 3s grace period...");
                    _ = Task.Delay(3000).ContinueWith(_ =>
                    {
                        if (dryRun)
                        {
                            EventEmitter.LogStderr("[DRY-RUN] Would call LockWorkStation() now.");
                        }
                        else
                        {
                            var (ok, err) = ScreenLocker.Lock();
                            EventEmitter.LogStderr($"LockWorkStation result: ok={ok} err={err}");
                        }
                    });
                };

                var devIdx = Array.IndexOf(args, "--device");
                if (devIdx >= 0 && devIdx + 1 < args.Length)
                {
                    await ble.ConnectAsync(args[devIdx + 1], triggerBonding: true);
                }
                else
                {
                    await ble.StartScanAsync(20);
                }
                return;
            }

            EmitReady();
            await CommandLoopAsync(ble);
            Application.Exit();
        });

        // Message pump required for WTS_SESSION_LOCK / WTS_SESSION_UNLOCK hidden window.
        Application.Run();
    }

    private static void EmitReady()
    {
        EventEmitter.Emit(new BridgeEvent
        {
            Event = "ready",
            Platform = "windows",
            Capabilities = new CapabilitiesPayload()
        });
    }

    private static async Task CommandLoopAsync(BleManager ble)
    {
        string? line;
        while ((line = await Console.In.ReadLineAsync()) != null)
        {
            if (string.IsNullOrWhiteSpace(line)) continue;
            BridgeCommand? cmd;
            try
            {
                cmd = JsonSerializer.Deserialize<BridgeCommand>(line);
            }
            catch (Exception ex)
            {
                EventEmitter.LogStderr($"Malformed command JSON: {ex.Message}");
                continue;
            }
            if (cmd == null) continue;

            switch (cmd.Cmd)
            {
                case "get_capabilities":
                    EmitReady();
                    break;
                case "start_scan":
                    await ble.StartScanAsync(cmd.TimeoutSec ?? 15);
                    break;
                case "stop_scan":
                    ble.StopScan();
                    break;
                case "connect":
                    if (!string.IsNullOrWhiteSpace(cmd.DeviceId))
                    {
                        await ble.ConnectAsync(cmd.DeviceId, cmd.TriggerBonding);
                    }
                    break;
                case "disconnect":
                    ble.Disconnect();
                    break;
                case "classic_probe":
                    if (!string.IsNullOrWhiteSpace(cmd.Address))
                    {
                        await ClassicFallback.ProbeAsync(cmd.Address);
                    }
                    break;
                case "lock_screen":
                    var (ok, err) = ScreenLocker.Lock(cmd.SleepDisplay ?? true);
                    EventEmitter.Emit(new BridgeEvent
                    {
                        Event = "lock_result",
                        Success = ok,
                        Method = "lock_workstation",
                        Message = string.IsNullOrEmpty(err) ? null : err
                    });
                    break;
                case "set_autostart":
                    var exePath = Environment.ProcessPath ?? "lockd.exe";
                    SystemEventsWatcher.SetAutostart(cmd.Enabled, exePath);
                    break;
                case "shutdown":
                    return;
                default:
                    EventEmitter.LogStderr($"Unknown command: {cmd.Cmd}");
                    break;
            }
        }
    }
}
