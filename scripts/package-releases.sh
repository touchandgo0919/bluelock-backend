#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/../.." && pwd)"
BACKEND_DIR="$ROOT_DIR/backend"
FRONTEND_DIR="$ROOT_DIR/frontend"
DIST_DIR="$ROOT_DIR/dist/releases"
MAC_APP="$DIST_DIR/BlueLock.app"
WIN_STAGE="$DIST_DIR/BlueLock-Windows-x64"

rm -rf "$DIST_DIR"
mkdir -p "$DIST_DIR"

echo "==> 1. Building stripped Go lockd binaries (macOS arm64 + Windows amd64)..."
cd "$BACKEND_DIR"
go test -race ./...
GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o "$DIST_DIR/lockd-darwin-arm64" ./cmd/lockd
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o "$DIST_DIR/lockd-windows-amd64.exe" ./cmd/lockd

echo "==> 2. Compiling Swift macOS Menu Bar + CoreBluetooth helper..."
"$BACKEND_DIR/native/macos/scripts/build.sh"

echo "==> 3. Building local fallback frontend (base=/)..."
cd "$FRONTEND_DIR"
VITE_BASE_PATH="/" npm run build

echo "==> 4. Assembling ultra-lightweight macOS Menu Bar BlueLock.app..."
mkdir -p "$MAC_APP/Contents/MacOS" "$MAC_APP/Contents/Resources/frontend"
cp "$DIST_DIR/lockd-darwin-arm64" "$MAC_APP/Contents/MacOS/BlueLock"
cp "$BACKEND_DIR/native/macos/build/BlueLockMacHelper.app/Contents/MacOS/BlueLockMacHelper" "$MAC_APP/Contents/MacOS/BlueLockMacHelper"
cp "$BACKEND_DIR/native/macos/Resources/AppInfo.plist" "$MAC_APP/Contents/Info.plist"
cp "$BACKEND_DIR/native/macos/Resources/AppIcon.icns" "$MAC_APP/Contents/Resources/AppIcon.icns"
cp -R "$FRONTEND_DIR/dist/." "$MAC_APP/Contents/Resources/frontend/"
chmod +x "$MAC_APP/Contents/MacOS/BlueLock" "$MAC_APP/Contents/MacOS/BlueLockMacHelper"
codesign --force --deep --sign - "$MAC_APP"

ditto -c -k --sequesterRsrc --keepParent "$MAC_APP" "$DIST_DIR/BlueLock-macOS-arm64.zip"

echo "==> 5. Generating 1-line macOS installer script (install-macos.sh)..."
cat > "$DIST_DIR/install-macos.sh" << 'EOF'
#!/usr/bin/env bash
set -euo pipefail

ZIP_URL="https://home.zhaoyouning.com/bluelock/downloads/BlueLock-macOS-arm64.zip"
TMP_ZIP="$(mktemp /tmp/BlueLock-macOS.XXXXXX.zip)"
TMP_DIR="$(mktemp -d /tmp/BlueLock-extract.XXXXXX)"
trap 'rm -rf "$TMP_ZIP" "$TMP_DIR"' EXIT

echo "==> 正在下载 BlueLock macOS 菜单栏轻量版..."
curl -fsSL "$ZIP_URL" -o "$TMP_ZIP"

echo "==> 停止旧版本（如在运行）..."
pkill -f "/Applications/BlueLock.app/Contents/MacOS/BlueLock" 2>/dev/null || true
sleep 0.5

echo "==> 安装到 /Applications/BlueLock.app ..."
ditto -x -k "$TMP_ZIP" "$TMP_DIR"
rm -rf /Applications/BlueLock.app
mv "$TMP_DIR/BlueLock.app" /Applications/BlueLock.app
xattr -dr com.apple.quarantine /Applications/BlueLock.app 2>/dev/null || true
touch /Applications/BlueLock.app

echo "==> 启动 BlueLock（图标将常驻屏幕右上角菜单栏）..."
open /Applications/BlueLock.app
echo "完成！打开 https://home.zhaoyouning.com/bluelock/ 即可绑定 iPhone 并管理锁屏。"
EOF
chmod +x "$DIST_DIR/install-macos.sh"

echo "==> 6. Assembling Windows x64 Tray package (BlueLock-Windows-x64.zip)..."
mkdir -p "$WIN_STAGE/native-src" "$WIN_STAGE/frontend"
cp "$DIST_DIR/lockd-windows-amd64.exe" "$WIN_STAGE/lockd.exe"
cp "$BACKEND_DIR/native/windows/BlueLock.ico" "$WIN_STAGE/BlueLock.ico"
cp -R "$FRONTEND_DIR/dist/." "$WIN_STAGE/frontend/"
cp "$BACKEND_DIR"/native/windows/*.cs "$BACKEND_DIR/native/windows/BlueLockWinHelper.csproj" "$BACKEND_DIR/native/windows/BlueLock.ico" "$WIN_STAGE/native-src/"

cat > "$WIN_STAGE/BlueLock.vbs" << 'EOF'
Set WshShell = CreateObject("WScript.Shell")
Set fso = CreateObject("Scripting.FileSystemObject")
dir = fso.GetParentFolderName(WScript.ScriptFullName)
WshShell.CurrentDirectory = dir
WshShell.Run """" & dir & "\lockd.exe"" --driver=auto --menubar --console-url=https://home.zhaoyouning.com/bluelock/", 0, False
EOF

cat > "$WIN_STAGE/install-windows.ps1" << 'EOF'
$ErrorActionPreference = "Stop"
$Dir = Split-Path -Parent $MyInvocation.MyCommand.Path
Write-Host "==> 检查 .NET 8 SDK 以构建 Windows 原生 BLE + 托盘助手..."
if (Get-Command dotnet -ErrorAction SilentlyContinue) {
  dotnet publish (Join-Path $Dir "native-src\BlueLockWinHelper.csproj") `
    -c Release -r win-x64 --self-contained false -p:PublishSingleFile=true -o $Dir
  Write-Host "==> BlueLockWinHelper.exe 构建完成！"
} else {
  Write-Host "[提示] 未检测到 .NET 8 SDK，请先安装 .NET 8 SDK 后重跑本脚本以启用真实 Windows BLE 驱动。"
}
Write-Host "==> 正在以无窗口模式启动 BlueLock 到任务栏托盘..."
Start-Process "wscript.exe" -ArgumentList "`"$(Join-Path $Dir 'BlueLock.vbs')`""
Start-Process "https://home.zhaoyouning.com/bluelock/"
EOF

cat > "$WIN_STAGE/README-Windows.txt" << 'EOF'
BlueLock Windows 轻量托盘版
===========================
1. 右键 install-windows.ps1 选择「使用 PowerShell 运行」（会自动编译原生 WinRT 蓝牙 + 托盘助手并静默启动）。
2. 启动后可在右下角任务栏托盘看到 BlueLock 盾牌图标，右键即可暂停、立即锁屏或打开网页控制中心。
3. 网页控制中心：https://home.zhaoyouning.com/bluelock/（或本地 http://127.0.0.1:17890）
EOF

(cd "$DIST_DIR" && zip -qr "BlueLock-Windows-x64.zip" "BlueLock-Windows-x64")

rm -f "$DIST_DIR/lockd-darwin-arm64" "$DIST_DIR/lockd-windows-amd64.exe"
ls -lh "$DIST_DIR/BlueLock-macOS-arm64.zip" "$DIST_DIR/BlueLock-Windows-x64.zip" "$DIST_DIR/install-macos.sh"
