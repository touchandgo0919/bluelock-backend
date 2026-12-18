using System.Runtime.InteropServices;

namespace BlueLockWinHelper;

/// <summary>
/// Native Windows workstation lock using official user32.dll LockWorkStation(),
/// optionally followed by WM_SYSCOMMAND SC_MONITORPOWER (2) to turn off the display.
/// </summary>
public static class ScreenLocker
{
    private static readonly IntPtr HWND_BROADCAST = new(0xFFFF);
    private const uint WM_SYSCOMMAND = 0x0112;
    private static readonly IntPtr SC_MONITORPOWER = new(0xF170);
    private static readonly IntPtr MONITOR_OFF = new(2);

    [DllImport("user32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool LockWorkStation();

    [DllImport("user32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool PostMessage(IntPtr hWnd, uint msg, IntPtr wParam, IntPtr lParam);

    public static (bool Success, string Error) Lock(bool sleepDisplay = true)
    {
        if (!LockWorkStation())
        {
            var err = Marshal.GetLastWin32Error();
            return (false, $"LockWorkStation failed with Win32 error {err}");
        }

        if (sleepDisplay)
        {
            _ = Task.Delay(800).ContinueWith(_ =>
            {
                PostMessage(HWND_BROADCAST, WM_SYSCOMMAND, SC_MONITORPOWER, MONITOR_OFF);
            }, TaskScheduler.Default);
        }

        return (true, "");
    }
}
