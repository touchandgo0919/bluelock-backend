#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
MAC_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
OUT_DIR="$MAC_DIR/build"
APP_BUNDLE="$OUT_DIR/BlueLockMacHelper.app"

echo "==> Compiling BlueLockMacHelper (Swift release via swiftc)..."
mkdir -p "$APP_BUNDLE/Contents/MacOS" "$APP_BUNDLE/Contents/Resources"

swiftc -O \
  -framework CoreBluetooth \
  -framework IOBluetooth \
  -framework AppKit \
  -framework SwiftUI \
  -framework Combine \
  -framework Foundation \
  "$MAC_DIR"/Sources/BlueLockMacHelper/*.swift \
  -o "$APP_BUNDLE/Contents/MacOS/BlueLockMacHelper"

echo "==> Packaging Info.plist and AppIcon.icns..."
cp "$MAC_DIR/Resources/Info.plist" "$APP_BUNDLE/Contents/Info.plist"
if [[ -f "$MAC_DIR/Resources/AppIcon.icns" ]]; then
  cp "$MAC_DIR/Resources/AppIcon.icns" "$APP_BUNDLE/Contents/Resources/AppIcon.icns"
fi

echo "==> Ad-hoc code signing bundle for local macOS TCC Bluetooth permissions..."
codesign --force --deep --sign - "$APP_BUNDLE"

echo "==> Done: $APP_BUNDLE/Contents/MacOS/BlueLockMacHelper"
