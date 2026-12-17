using System.Runtime.InteropServices;
using Microsoft.Win32;

namespace BlueLockWinHelper;

/// <summary>
/// Listens to Windows session lock/unlock (WTSRegisterSessionNotification) and
/// sleep/wake power transitions, and manages HKCU\...\Run login autostart.
/// </summary>
public sealed class SystemEventsWatcher : IDisposable
{
    private const int WM_WTSSESSION_CHANGE = 0x02B1;
    private const int WTS_SESSION_LOCK = 0x7;
    private const int WTS_SESSION_UNLOCK = 0x8;
    private const int NOTIFY_FOR_THIS_SESSION = 0;

    [DllImport("wtsapi32.dll", SetLastError = true)]
    private static extern bool WTSRegisterSessionNotification(IntPtr hWnd, int dwFlags);

    [DllImport("wtsapi32.dll", SetLastError = true)]
    private static extern bool WTSUnRegisterSessionNotification(IntPtr hWnd);

    private readonly SessionMessageWindow _window;

    public SystemEventsWatcher()
    {
        _window = new SessionMessageWindow();
        WTSRegisterSessionNotification(_window.Handle, NOTIFY_FOR_THIS_SESSION);
        SystemEvents.PowerModeChanged += OnPowerModeChanged;
    }

    private static void OnPowerModeChanged(object sender, PowerModeChangedEventArgs e)
    {
        switch (e.Mode)
        {
            case PowerModes.Suspend:
                EventEmitter.Emit(new BridgeEvent { Event = "system_sleep" });
                break;
            case PowerModes.Resume:
                EventEmitter.Emit(new BridgeEvent { Event = "system_wake" });
                break;
        }
    }

    public static void SetAutostart(bool enabled, string executablePath)
    {
        const string runKeyPath = @"Software\Microsoft\Windows\CurrentVersion\Run";
        using var key = Registry.CurrentUser.OpenSubKey(runKeyPath, writable: true);
        if (key == null) return;

        if (enabled)
        {
            key.SetValue("BlueLock", $"\"{executablePath}\" --driver=windows");
        }
        else
        {
            key.DeleteValue("BlueLock", throwOnMissingValue: false);
        }
    }

    public void Dispose()
    {
        SystemEvents.PowerModeChanged -= OnPowerModeChanged;
        WTSUnRegisterSessionNotification(_window.Handle);
        _window.DestroyHandle();
    }

    private sealed class SessionMessageWindow : NativeWindow
    {
        public SessionMessageWindow()
        {
            CreateHandle(new CreateParams());
        }

        protected override void WndProc(ref Message m)
        {
            if (m.Msg == WM_WTSSESSION_CHANGE)
            {
                var eventCode = m.WParam.ToInt32();
                if (eventCode == WTS_SESSION_LOCK)
                {
                    EventEmitter.Emit(new BridgeEvent { Event = "screen_locked" });
                }
                else if (eventCode == WTS_SESSION_UNLOCK)
                {
                    EventEmitter.Emit(new BridgeEvent { Event = "screen_unlocked" });
                }
            }
            base.WndProc(ref m);
        }
    }
}
