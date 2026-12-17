using System.Runtime.InteropServices;

namespace BlueLockWinHelper;

/// <summary>
/// Classic Bluetooth (BR/EDR) active probe fallback using Winsock2 WSALookupServiceBegin
/// with LUP_FLUSHCACHE to force a live over-the-air radio check (bypassing cached state).
/// </summary>
public static class ClassicFallback
{
    private const uint NS_BTH = 16;
    private const uint LUP_CONTAINERS = 0x0002;
    private const uint LUP_RETURN_NAME = 0x0010;
    private const uint LUP_RETURN_ADDR = 0x0100;
    private const uint LUP_FLUSHCACHE = 0x1000;

    [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)]
    private struct WSAQUERYSET
    {
        public uint dwSize;
        public string? lpszServiceInstanceName;
        public IntPtr lpServiceClassId;
        public IntPtr lpVersion;
        public string? lpszComment;
        public uint dwNameSpace;
        public IntPtr lpNSProviderId;
        public string? lpszContext;
        public uint dwNumberOfProtocols;
        public IntPtr lpafpProtocols;
        public string? lpszQueryString;
        public uint dwNumberOfCsAddrs;
        public IntPtr lpcsaBuffer;
        public uint dwOutputFlags;
        public IntPtr lpBlob;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct WSADATA
    {
        public ushort wVersion;
        public ushort wHighVersion;
        [MarshalAs(UnmanagedType.ByValArray, SizeConst = 257)]
        public byte[] szDescription;
        [MarshalAs(UnmanagedType.ByValArray, SizeConst = 129)]
        public byte[] szSystemStatus;
        public ushort iMaxSockets;
        public ushort iMaxUdpDg;
        public IntPtr lpVendorInfo;
    }

    [DllImport("ws2_32.dll", SetLastError = true)]
    private static extern int WSAStartup(ushort wVersionRequested, out WSADATA lpWSAData);

    [DllImport("ws2_32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    private static extern int WSALookupServiceBegin(ref WSAQUERYSET lpqsRestrictions, uint dwControlFlags, out IntPtr lphLookup);

    [DllImport("ws2_32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    private static extern int WSALookupServiceNext(IntPtr hLookup, uint dwControlFlags, ref uint lpdwBufferLength, IntPtr lpqsResults);

    [DllImport("ws2_32.dll", SetLastError = true)]
    private static extern int WSALookupServiceEnd(IntPtr hLookup);

    public static Task ProbeAsync(string address)
    {
        return Task.Run(() =>
        {
            var reachable = ProbeSync(address);
            EventEmitter.Emit(new BridgeEvent
            {
                Event = "classic_probe_result",
                Address = address,
                Reachable = reachable
            });
        });
    }

    private static bool ProbeSync(string address)
    {
        if (WSAStartup(0x0202, out _) != 0)
        {
            return false;
        }

        var query = new WSAQUERYSET
        {
            dwSize = (uint)Marshal.SizeOf<WSAQUERYSET>(),
            dwNameSpace = NS_BTH,
            lpszContext = $"({address.ToUpperInvariant()})"
        };

        const uint flags = LUP_CONTAINERS | LUP_FLUSHCACHE | LUP_RETURN_NAME | LUP_RETURN_ADDR;
        if (WSALookupServiceBegin(ref query, flags, out var handle) != 0)
        {
            return false;
        }

        try
        {
            uint bufLen = 4096;
            var buffer = Marshal.AllocHGlobal((int)bufLen);
            try
            {
                return WSALookupServiceNext(handle, flags, ref bufLen, buffer) == 0;
            }
            finally
            {
                Marshal.FreeHGlobal(buffer);
            }
        }
        finally
        {
            WSALookupServiceEnd(handle);
        }
    }
}
