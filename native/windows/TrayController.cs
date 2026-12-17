using System.Diagnostics;
using System.Drawing;
using System.Net.Http;
using System.Text;
using System.Text.Json;

namespace BlueLockWinHelper;

/// <summary>
/// Ultra-lightweight native Windows taskbar tray icon (NotifyIcon) hosting a
/// graphical live RSSI flyout (left-click) and bilingual quick menu (right-click).
/// </summary>
public sealed class TrayController : IDisposable
{
    private static readonly HttpClient Http = new() { Timeout = TimeSpan.FromSeconds(1.5) };
    private readonly string _apiBaseUrl;
    private readonly string _consoleUrl;
    private readonly NotifyIcon _notifyIcon;
    private readonly TrayPopupForm _popup;
    private readonly System.Windows.Forms.Timer _pollTimer;

    private string _lang = "zh";
    private string? _lastConfigJson;
    private string _lastObservedState = "";
    private bool _autoOpenedForGrace;

    private readonly ToolStripMenuItem _statusItem = new("BlueLock · 初始化中...") { Enabled = false };
    private readonly ToolStripMenuItem _webItem = new("打开网页控制台 (home.zhaoyouning.com)");
    private readonly ToolStripMenuItem _localItem = new("打开本地控制面板 (127.0.0.1)");
    private readonly ToolStripMenuItem _langItem = new("Switch to English / 切换英文");
    private readonly ToolStripMenuItem _lockNowItem = new("立即锁屏");
    private readonly ToolStripMenuItem _pause30Item = new("暂停 30 分钟");
    private readonly ToolStripMenuItem _resumeItem = new("恢复监控") { Visible = false };
    private readonly ToolStripMenuItem _quitItem = new("退出 BlueLock");

    public TrayController(string apiBaseUrl, string consoleUrl)
    {
        _apiBaseUrl = apiBaseUrl.TrimEnd('/');
        _consoleUrl = consoleUrl;

        _popup = new TrayPopupForm(
            (path, body) => _ = PostApiAsync(path, body),
            () => _ = ToggleLanguageAsync(),
            () => _ = ToggleModeAsync(),
            () => OpenUrl(_consoleUrl),
            () => OpenUrl(_apiBaseUrl),
            () => Application.Exit()
        );

        var menu = new ContextMenuStrip();
        menu.Items.Add(_statusItem);
        menu.Items.Add(new ToolStripSeparator());
        menu.Items.Add(_webItem);
        menu.Items.Add(_localItem);
        menu.Items.Add(_langItem);
        menu.Items.Add(new ToolStripSeparator());
        menu.Items.Add(_lockNowItem);
        menu.Items.Add(_pause30Item);
        menu.Items.Add(_resumeItem);
        menu.Items.Add(new ToolStripSeparator());
        menu.Items.Add(_quitItem);

        _webItem.Click += (_, _) => OpenUrl(_consoleUrl);
        _localItem.Click += (_, _) => OpenUrl(_apiBaseUrl);
        _langItem.Click += (_, _) => _ = ToggleLanguageAsync();
        _lockNowItem.Click += (_, _) => _ = PostApiAsync("/api/lock/now");
        _pause30Item.Click += (_, _) => _ = PostApiAsync("/api/monitor/pause", """{"durationMinutes":30}""");
        _resumeItem.Click += (_, _) => _ = PostApiAsync("/api/monitor/resume");
        _quitItem.Click += (_, _) => Application.Exit();

        _notifyIcon = new NotifyIcon
        {
            Icon = LoadTrayIcon(),
            Text = "BlueLock",
            Visible = true,
            ContextMenuStrip = menu
        };
        _notifyIcon.MouseClick += (_, e) =>
        {
            if (e.Button == MouseButtons.Left)
            {
                _popup.ToggleNearTray();
                _ = RefreshAsync();
            }
        };

        _pollTimer = new System.Windows.Forms.Timer { Interval = 1200 };
        _pollTimer.Tick += async (_, _) => await RefreshAsync();
        _pollTimer.Start();
        _ = RefreshAsync();
    }

    private string T(string zh, string en) => _lang == "en" ? en : zh;

    private async Task RefreshAsync()
    {
        try
        {
            var json = await Http.GetStringAsync($"{_apiBaseUrl}/api/status");
            using var doc = JsonDocument.Parse(json);
            var root = doc.RootElement;
            var state = root.GetProperty("state").GetString() ?? "idle";
            var cfg = root.GetProperty("config");
            _lastConfigJson = cfg.GetRawText();

            if (cfg.TryGetProperty("language", out var langEl))
            {
                var l = langEl.GetString();
                if (l is "zh" or "en") _lang = l;
            }

            var lockMode = cfg.GetProperty("lockMode").GetString() ?? "disconnect_only";
            var threshold = cfg.GetProperty("rssiThreshold").GetInt32();
            var dryRun = cfg.GetProperty("dryRun").GetBoolean();
            var graceRem = root.GetProperty("graceRemainingMs").GetInt64();

            var devName = "";
            var connected = false;
            var bonded = false;
            var battery = -1;
            double rssi = -100;
            if (root.TryGetProperty("activeDevice", out var devEl) && devEl.ValueKind == JsonValueKind.Object)
            {
                devName = devEl.GetProperty("name").GetString() ?? "iPhone";
                connected = devEl.GetProperty("connected").GetBoolean();
                bonded = devEl.GetProperty("bonded").GetBoolean();
                battery = devEl.GetProperty("batteryLevel").GetInt32();
                var sm = devEl.GetProperty("smoothedRssi").GetDouble();
                rssi = sm != 0 ? sm : devEl.GetProperty("rssi").GetInt32();
            }

            var history = new List<(int Raw, double Smoothed)>();
            if (root.TryGetProperty("rssiHistory", out var histEl) && histEl.ValueKind == JsonValueKind.Array)
            {
                foreach (var item in histEl.EnumerateArray())
                {
                    history.Add((item.GetProperty("raw").GetInt32(), item.GetProperty("smoothed").GetDouble()));
                }
            }

            _statusItem.Text = state switch
            {
                "monitoring" => T($"● 监控中 · {devName}", $"● Monitoring · {devName}"),
                "grace_period" => T("⚠ 即将锁屏...", "⚠ Locking soon..."),
                "paused" => T("⏸ 已暂停监控", "⏸ Paused"),
                _ => T("○ 等待连接", "○ Waiting")
            };
            _webItem.Text = T("打开网页控制台 (home.zhaoyouning.com)", "Open Web Console (home.zhaoyouning.com)");
            _localItem.Text = T("打开本地控制面板 (127.0.0.1)", "Open Local Console (127.0.0.1)");
            _langItem.Text = _lang == "zh" ? "Switch to English" : "切换为中文";
            _lockNowItem.Text = dryRun ? T("演练锁屏", "Test Lock") : T("立即锁屏", "Lock Now");
            _pause30Item.Text = T("暂停 30 分钟", "Pause 30m");
            _resumeItem.Text = T("恢复监控", "Resume");
            _quitItem.Text = T("退出 BlueLock", "Quit BlueLock");
            _pause30Item.Visible = state != "paused";
            _resumeItem.Visible = state == "paused";

            var tip = $"BlueLock - {_statusItem.Text}";
            _notifyIcon.Text = tip[..Math.Min(63, tip.Length)];

            _popup.UpdateSnapshot(
                _lang, state, devName, connected, bonded, battery, rssi,
                threshold, lockMode == "rssi_proximity", dryRun, graceRem, history
            );

            if (state == "grace_period" && _lastObservedState != "grace_period" && !_popup.Visible)
            {
                _autoOpenedForGrace = true;
                _popup.ToggleNearTray();
            }
            else if (_lastObservedState == "grace_period" && state != "grace_period" && _autoOpenedForGrace)
            {
                _autoOpenedForGrace = false;
                if (_popup.Visible) _popup.Hide();
            }
            _lastObservedState = state;
        }
        catch
        {
            // Ignore transient poll errors.
        }
    }

    private async Task ToggleLanguageAsync()
    {
        var next = _lang == "zh" ? "en" : "zh";
        _lang = next;
        await UpdateConfigFieldAsync("language", next);
    }

    private async Task ToggleModeAsync()
    {
        if (string.IsNullOrEmpty(_lastConfigJson)) return;
        var dict = JsonSerializer.Deserialize<Dictionary<string, object>>(_lastConfigJson);
        if (dict == null) return;
        var cur = dict.TryGetValue("lockMode", out var v) ? v?.ToString() : "disconnect_only";
        var next = cur == "rssi_proximity" ? "disconnect_only" : "rssi_proximity";
        await UpdateConfigFieldAsync("lockMode", next);
    }

    private async Task UpdateConfigFieldAsync(string key, object value)
    {
        if (string.IsNullOrEmpty(_lastConfigJson)) return;
        try
        {
            var dict = JsonSerializer.Deserialize<Dictionary<string, object>>(_lastConfigJson);
            if (dict == null) return;
            dict[key] = value;
            using var content = new StringContent(JsonSerializer.Serialize(dict), Encoding.UTF8, "application/json");
            await Http.PutAsync($"{_apiBaseUrl}/api/config", content);
            await RefreshAsync();
        }
        catch
        {
            // Ignore transient errors.
        }
    }

    private async Task PostApiAsync(string path, string? bodyJson = null)
    {
        try
        {
            using var content = new StringContent(bodyJson ?? "{}", Encoding.UTF8, "application/json");
            await Http.PostAsync($"{_apiBaseUrl}{path}", content);
            await RefreshAsync();
        }
        catch
        {
            // Ignore transient errors.
        }
    }

    private static void OpenUrl(string url)
    {
        try
        {
            Process.Start(new ProcessStartInfo(url) { UseShellExecute = true });
        }
        catch
        {
            // Ignore shell launch errors.
        }
    }

    private static Icon LoadTrayIcon()
    {
        try
        {
            var icoPath = Path.Combine(AppContext.BaseDirectory, "BlueLock.ico");
            if (File.Exists(icoPath)) return new Icon(icoPath);
            if (!string.IsNullOrEmpty(Application.ExecutablePath))
            {
                var assoc = Icon.ExtractAssociatedIcon(Application.ExecutablePath);
                if (assoc != null) return assoc;
            }
        }
        catch { }
        return SystemIcons.Shield;
    }

    public void Dispose()
    {
        _pollTimer.Stop();
        _pollTimer.Dispose();
        _popup.Dispose();
        _notifyIcon.Visible = false;
        _notifyIcon.Dispose();
    }
}
