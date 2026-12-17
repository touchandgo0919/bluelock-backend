using System.Runtime.InteropServices;

namespace BlueLockWinHelper;

/// <summary>
/// Native Windows workstation lock using official user32.dll LockWorkStation().
/// </summary>
public static class ScreenLocker
{
    [DllImport("user32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool LockWorkStation();

    public static (bool Success, string Error) Lock()
    {
        if (LockWorkStation())
        {
            return (true, "");
        }
        var err = Marshal.GetLastWin32Error();
        return (false, $"LockWorkStation failed with Win32 error {err}");
    }
}
