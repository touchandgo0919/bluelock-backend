using System.Drawing;
using System.Drawing.Drawing2D;

namespace BlueLockWinHelper;

/// <summary>
/// Borderless dark-glass Windows taskbar flyout displaying live status,
/// GDI+ real-time RSSI waveform chart, threshold line, bilingual ZH/EN switcher, and quick controls.
/// </summary>
public sealed class TrayPopupForm : Form
{
    private readonly Action<string, string?> _postAction;
    private readonly Action _toggleLanguage;
    private readonly Action _toggleMode;
    private readonly Action _openWeb;
    private readonly Action _openLocal;
    private readonly Action _quitApp;

    private string _lang = "zh";
    private string _state = "idle";
    private string _deviceName = "";
    private bool _connected;
    private bool _bonded;
    private int _battery = -1;
    private double _currentRssi = -100;
    private int _threshold = -65;
    private bool _rssiModeActive = true;
    private bool _dryRun;
    private long _graceRemMs;
    private readonly List<(int Raw, double Smoothed)> _samples = new();

    private readonly Label _statusBadge = new();
    private readonly Button _langBtn = new();
    private readonly Label _deviceLabel = new();
    private readonly Label _rssiLabel = new();
    private readonly Panel _chartPanel = new();
    private readonly Button _cancelGraceBtn = new();
    private readonly Button _pauseBtn = new();
    private readonly Button _modeBtn = new();
    private readonly Button _lockBtn = new();
    private readonly Button _webBtn = new();
    private readonly Button _quitBtn = new();

    public TrayPopupForm(
        Action<string, string?> postAction,
        Action toggleLanguage,
        Action toggleMode,
        Action openWeb,
        Action openLocal,
        Action quitApp)
    {
        _postAction = postAction;
        _toggleLanguage = toggleLanguage;
        _toggleMode = toggleMode;
        _openWeb = openWeb;
        _openLocal = openLocal;
        _quitApp = quitApp;

        FormBorderStyle = FormBorderStyle.None;
        StartPosition = FormStartPosition.Manual;
        ShowInTaskbar = false;
        TopMost = true;
        DoubleBuffered = true;
        Size = new Size(340, 396);
        BackColor = Color.FromArgb(15, 22, 36);
        ForeColor = Color.FromArgb(248, 250, 252);
        Padding = new Padding(14);

        BuildLayout();
        Deactivate += (_, _) => Hide();
    }

    private string T(string zh, string en) => _lang == "en" ? en : zh;

    private void BuildLayout()
    {
        var title = new Label
        {
            Text = "BlueLock",
            Font = new Font("Segoe UI", 12, FontStyle.Bold),
            ForeColor = Color.White,
            Location = new Point(14, 14),
            AutoSize = true
        };
        Controls.Add(title);

        _statusBadge.Font = new Font("Segoe UI", 8.5f, FontStyle.Bold);
        _statusBadge.Location = new Point(98, 16);
        _statusBadge.AutoSize = true;
        _statusBadge.Padding = new Padding(6, 2, 6, 2);
        Controls.Add(_statusBadge);

        _langBtn.Size = new Size(42, 24);
        _langBtn.Location = new Point(284, 13);
        _langBtn.FlatStyle = FlatStyle.Flat;
        _langBtn.FlatAppearance.BorderColor = Color.FromArgb(70, 90, 120);
        _langBtn.BackColor = Color.FromArgb(28, 38, 58);
        _langBtn.ForeColor = Color.White;
        _langBtn.Font = new Font("Segoe UI", 8.5f, FontStyle.Bold);
        _langBtn.Click += (_, _) => _toggleLanguage();
        Controls.Add(_langBtn);

        _deviceLabel.Font = new Font("Segoe UI", 10.5f, FontStyle.Bold);
        _deviceLabel.Location = new Point(14, 52);
        _deviceLabel.Size = new Size(210, 22);
        Controls.Add(_deviceLabel);

        _rssiLabel.Font = new Font("Consolas", 13, FontStyle.Bold);
        _rssiLabel.ForeColor = Color.FromArgb(96, 165, 250);
        _rssiLabel.Location = new Point(225, 50);
        _rssiLabel.Size = new Size(100, 26);
        _rssiLabel.TextAlign = ContentAlignment.MiddleRight;
        Controls.Add(_rssiLabel);

        _chartPanel.Location = new Point(14, 86);
        _chartPanel.Size = new Size(312, 132);
        _chartPanel.BackColor = Color.FromArgb(22, 31, 48);
        _chartPanel.Paint += PaintChart;
        Controls.Add(_chartPanel);

        _cancelGraceBtn.Location = new Point(14, 226);
        _cancelGraceBtn.Size = new Size(312, 32);
        _cancelGraceBtn.FlatStyle = FlatStyle.Flat;
        _cancelGraceBtn.BackColor = Color.FromArgb(220, 38, 38);
        _cancelGraceBtn.ForeColor = Color.White;
        _cancelGraceBtn.Visible = false;
        _cancelGraceBtn.Click += (_, _) => _postAction("/api/monitor/cancel-grace", null);
        Controls.Add(_cancelGraceBtn);

        StyleBtn(_pauseBtn, new Point(14, 266), new Size(152, 34), Color.FromArgb(30, 41, 59));
        _pauseBtn.Click += (_, _) =>
        {
            if (_state == "paused") _postAction("/api/monitor/resume", null);
            else _postAction("/api/monitor/pause", """{"durationMinutes":30}""");
        };
        Controls.Add(_pauseBtn);

        StyleBtn(_modeBtn, new Point(174, 266), new Size(152, 34), Color.FromArgb(30, 58, 118));
        _modeBtn.Click += (_, _) => _toggleMode();
        Controls.Add(_modeBtn);

        StyleBtn(_lockBtn, new Point(14, 308), new Size(312, 34), Color.FromArgb(127, 29, 29));
        _lockBtn.Click += (_, _) => _postAction("/api/lock/now", null);
        Controls.Add(_lockBtn);

        StyleBtn(_webBtn, new Point(14, 350), new Size(216, 30), Color.FromArgb(24, 34, 53));
        _webBtn.Click += (_, _) => _openWeb();
        Controls.Add(_webBtn);

        StyleBtn(_quitBtn, new Point(238, 350), new Size(88, 30), Color.FromArgb(45, 25, 32));
        _quitBtn.Click += (_, _) => _quitApp();
        Controls.Add(_quitBtn);
    }

    private static void StyleBtn(Button b, Point loc, Size size, Color bg)
    {
        b.Location = loc;
        b.Size = size;
        b.FlatStyle = FlatStyle.Flat;
        b.FlatAppearance.BorderColor = Color.FromArgb(56, 72, 98);
        b.BackColor = bg;
        b.ForeColor = Color.White;
        b.Font = new Font("Segoe UI", 9, FontStyle.Regular);
    }

    public void UpdateSnapshot(
        string lang, string state, string deviceName, bool connected, bool bonded,
        int battery, double rssi, int threshold, bool rssiModeActive, bool dryRun,
        long graceRemMs, IReadOnlyList<(int Raw, double Smoothed)> history)
    {
        if (InvokeRequired)
        {
            BeginInvoke(() => UpdateSnapshot(lang, state, deviceName, connected, bonded, battery, rssi, threshold, rssiModeActive, dryRun, graceRemMs, history));
            return;
        }

        _lang = lang == "en" ? "en" : "zh";
        _state = state;
        _deviceName = deviceName;
        _connected = connected;
        _bonded = bonded;
        _battery = battery;
        _currentRssi = rssi;
        _threshold = threshold;
        _rssiModeActive = rssiModeActive;
        _dryRun = dryRun;
        _graceRemMs = graceRemMs;
        _samples.Clear();
        _samples.AddRange(history);

        _langBtn.Text = _lang == "zh" ? "EN" : "中";
        (_statusBadge.Text, _statusBadge.ForeColor) = state switch
        {
            "monitoring" => (T("● 正常监控中", "● Monitoring"), Color.FromArgb(16, 185, 129)),
            "grace_period" => (T("⚠ 即将锁屏", "⚠ Locking"), Color.FromArgb(239, 68, 68)),
            "paused" => (T("⏸ 已暂停", "⏸ Paused"), Color.FromArgb(245, 158, 11)),
            "unlock_cooldown" => (T("🛡 解锁保护", "🛡 Cooldown"), Color.FromArgb(56, 189, 248)),
            _ => (T("○ 等待连接", "○ Waiting"), Color.FromArgb(148, 163, 184))
        };

        var batStr = _battery >= 0 ? $" · {_battery}%" : "";
        var bondStr = _bonded ? " · IRK" : "";
        _deviceLabel.Text = string.IsNullOrEmpty(_deviceName)
            ? T("尚未绑定 iPhone", "No iPhone Paired")
            : $"{_deviceName}{bondStr}{batStr}";
        _rssiLabel.Text = _connected ? $"{_currentRssi:0} dBm" : "-- dBm";

        _cancelGraceBtn.Visible = state == "grace_period";
        _cancelGraceBtn.Text = T($"取消锁屏 ({_graceRemMs / 1000.0:0.0}s)", $"Cancel Lock ({_graceRemMs / 1000.0:0.0}s)");
        _pauseBtn.Text = state == "paused" ? T("恢复监控", "Resume") : T("暂停 30 分钟", "Pause 30m");
        _modeBtn.Text = _rssiModeActive ? T("切到：严格断连", "Mode: Disconnect") : T("切到：近距 RSSI", "Mode: RSSI");
        _lockBtn.Text = _dryRun ? T("演练锁屏（不真锁）", "Simulated Lock") : T("立即锁屏", "Lock Now");
        _webBtn.Text = T("打开网页控制台", "Open Web Console");
        _quitBtn.Text = T("退出", "Quit");

        _chartPanel.Invalidate();
    }

    private void PaintChart(object? sender, PaintEventArgs e)
    {
        var g = e.Graphics;
        g.SmoothingMode = SmoothingMode.AntiAlias;
        var w = _chartPanel.Width;
        var h = _chartPanel.Height;

        float YFor(double dbm)
        {
            var clamped = Math.Clamp(dbm, -100.0, -35.0);
            var ratio = (clamped + 100.0) / 65.0;
            return (float)(h - 18 - ratio * (h - 36));
        }

        using var gridPen = new Pen(Color.FromArgb(36, 148, 163, 184), 1);
        foreach (var tick in new[] { -50.0, -70.0, -90.0 })
        {
            var y = YFor(tick);
            g.DrawLine(gridPen, 8, y, w - 8, y);
        }

        var ty = YFor(_threshold);
        using var threshPen = new Pen(_rssiModeActive ? Color.FromArgb(210, 239, 68, 68) : Color.FromArgb(90, 148, 163, 184), 1.3f)
        {
            DashStyle = DashStyle.Dash
        };
        g.DrawLine(threshPen, 8, ty, w - 8, ty);

        using var labelFont = new Font("Consolas", 8f);
        using var labelBrush = new SolidBrush(_rssiModeActive ? Color.FromArgb(252, 165, 165) : Color.FromArgb(148, 163, 184));
        var modeTitle = _rssiModeActive
            ? T($"实时 RSSI · 阈值 {_threshold} dBm", $"RSSI · Lock <= {_threshold} dBm")
            : T("实时 RSSI · 严格断连模式", "RSSI · Disconnect Mode");
        g.DrawString(modeTitle, labelFont, labelBrush, 8, 4);

        if (_samples.Count > 1)
        {
            var pts = new PointF[_samples.Count];
            for (var i = 0; i < _samples.Count; i++)
            {
                var x = 8f + (float)i / (_samples.Count - 1) * (w - 16f);
                pts[i] = new PointF(x, YFor(_samples[i].Smoothed));
            }
            var below = _rssiModeActive && _samples[^1].Smoothed <= _threshold;
            using var linePen = new Pen(below ? Color.FromArgb(239, 68, 68) : Color.FromArgb(59, 130, 246), 2.2f);
            g.DrawLines(linePen, pts);
        }
        else
        {
            using var mutedBrush = new SolidBrush(Color.FromArgb(130, 148, 163, 184));
            g.DrawString(T("等待蓝牙信号...", "Waiting for BLE signal..."), labelFont, mutedBrush, 90, h / 2f - 6);
        }
    }

    public void ToggleNearTray()
    {
        if (Visible)
        {
            Hide();
            return;
        }
        var area = Screen.PrimaryScreen?.WorkingArea ?? new Rectangle(0, 0, 1280, 720);
        Location = new Point(area.Right - Width - 12, area.Bottom - Height - 12);
        Show();
        Activate();
    }
}
