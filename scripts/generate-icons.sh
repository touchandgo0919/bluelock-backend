#!/usr/bin/env bash
set -euo pipefail

# Generates high-res PNG, macOS AppIcon.icns, Windows BlueLock.ico, and Web favicons
# directly from design/assets/bluelock-logo.svg using native macOS WebKit/AppKit + iconutil.

ROOT_DIR="$(cd "$(dirname "$0")/../.." && pwd)"
SVG_PATH="$ROOT_DIR/design/assets/bluelock-logo.svg"
TMP_DIR="$(mktemp -d /tmp/bluelock-icons.XXXXXX)"
trap 'rm -rf "$TMP_DIR"' EXIT

MASTER_PNG="$TMP_DIR/icon-1024.png"

# Render crisp 1024x1024 PNG from SVG using Swift + CoreGraphics/WebKit-free NSImage/CGContext vector drawing
cat > "$TMP_DIR/render_icon.swift" << 'SWIFT'
import AppKit
import CoreGraphics
import Foundation

guard CommandLine.arguments.count >= 2 else { exit(1) }
let outPath = CommandLine.arguments[1]
let size = 1024

let colorSpace = CGColorSpaceCreateDeviceRGB()
guard let ctx = CGContext(
    data: nil,
    width: size,
    height: size,
    bitsPerComponent: 8,
    bytesPerRow: 0,
    space: colorSpace,
    bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue
) else { exit(1) }

// Flip coordinate system to match standard SVG top-left origin.
ctx.translateBy(x: 0, y: CGFloat(size))
ctx.scaleBy(x: 1, y: -1)
ctx.setAllowsAntialiasing(true)
ctx.setShouldAntialias(true)

func rgba(_ r: CGFloat, _ g: CGFloat, _ b: CGFloat, _ a: CGFloat = 1.0) -> CGColor {
    CGColor(colorSpace: colorSpace, components: [r/255.0, g/255.0, b/255.0, a])!
}

// 1. macOS Squircle Background
let bgRect = CGRect(x: 64, y: 64, width: 896, height: 896)
let bgPath = CGPath(roundedRect: bgRect, cornerWidth: 210, cornerHeight: 210, transform: nil)
ctx.saveGState()
ctx.addPath(bgPath)
ctx.clip()

let bgColors = [rgba(30, 58, 138), rgba(37, 99, 235), rgba(6, 182, 212)] as CFArray
if let grad = CGGradient(colorsSpace: colorSpace, colors: bgColors, locations: [0.0, 0.48, 1.0]) {
    ctx.drawLinearGradient(grad, start: CGPoint(x: 120, y: 80), end: CGPoint(x: 900, y: 940), options: [])
}

let glowColors = [rgba(147, 197, 253, 0.40), rgba(59, 130, 246, 0.06), rgba(11, 17, 32, 0.0)] as CFArray
if let glow = CGGradient(colorsSpace: colorSpace, colors: glowColors, locations: [0.0, 0.6, 1.0]) {
    ctx.drawRadialGradient(glow, startCenter: CGPoint(x: 300, y: 210), startRadius: 0, endCenter: CGPoint(x: 300, y: 210), endRadius: 640, options: [.drawsBeforeStartLocation, .drawsAfterEndLocation])
}
ctx.restoreGState()

// Subtle inner rim highlight
let rimRect = CGRect(x: 74, y: 74, width: 876, height: 876)
let rimPath = CGPath(roundedRect: rimRect, cornerWidth: 200, cornerHeight: 200, transform: nil)
ctx.addPath(rimPath)
ctx.setStrokeColor(rgba(255, 255, 255, 0.22))
ctx.setLineWidth(10)
ctx.strokePath()

// 2. Proximity Signal Arcs
func strokeArc(from start: CGPoint, to end: CGPoint, control1: CGPoint, control2: CGPoint, alpha: CGFloat, width: CGFloat) {
    let p = CGMutablePath()
    p.move(to: start)
    p.addCurve(to: end, control1: control1, control2: control2)
    ctx.addPath(p)
    ctx.setStrokeColor(rgba(186, 230, 253, alpha))
    ctx.setLineWidth(width)
    ctx.setLineCap(.round)
    ctx.strokePath()
}
strokeArc(from: CGPoint(x: 232, y: 346), to: CGPoint(x: 232, y: 650), control1: CGPoint(x: 186, y: 430), control2: CGPoint(x: 186, y: 566), alpha: 0.36, width: 22)
strokeArc(from: CGPoint(x: 792, y: 346), to: CGPoint(x: 792, y: 650), control1: CGPoint(x: 838, y: 430), control2: CGPoint(x: 838, y: 566), alpha: 0.36, width: 22)
strokeArc(from: CGPoint(x: 168, y: 286), to: CGPoint(x: 168, y: 710), control1: CGPoint(x: 106, y: 406), control2: CGPoint(x: 106, y: 590), alpha: 0.18, width: 18)
strokeArc(from: CGPoint(x: 856, y: 286), to: CGPoint(x: 856, y: 710), control1: CGPoint(x: 918, y: 406), control2: CGPoint(x: 918, y: 590), alpha: 0.18, width: 18)

// 3. Center Shield with soft drop shadow
let shield = CGMutablePath()
shield.move(to: CGPoint(x: 512, y: 192))
shield.addLine(to: CGPoint(x: 754, y: 282))
shield.addQuadCurve(to: CGPoint(x: 776, y: 313), control: CGPoint(x: 774, y: 290))
shield.addLine(to: CGPoint(x: 776, y: 496))
shield.addCurve(to: CGPoint(x: 525, y: 839), control1: CGPoint(x: 776, y: 664), control2: CGPoint(x: 667, y: 788))
shield.addQuadCurve(to: CGPoint(x: 499, y: 839), control: CGPoint(x: 512, y: 844))
shield.addCurve(to: CGPoint(x: 248, y: 496), control1: CGPoint(x: 357, y: 788), control2: CGPoint(x: 248, y: 664))
shield.addLine(to: CGPoint(x: 248, y: 313))
shield.addQuadCurve(to: CGPoint(x: 270, y: 282), control: CGPoint(x: 250, y: 290))
shield.closeSubpath()

ctx.saveGState()
ctx.setShadow(offset: CGSize(width: 0, height: -24), blur: 40, color: rgba(7, 17, 38, 0.45))
ctx.addPath(shield)
ctx.setFillColor(rgba(255, 255, 255, 0.97))
ctx.fillPath()
ctx.restoreGState()

ctx.saveGState()
ctx.addPath(shield)
ctx.clip()
let shieldColors = [rgba(255, 255, 255, 0.99), rgba(219, 234, 254, 0.94)] as CFArray
if let sGrad = CGGradient(colorsSpace: colorSpace, colors: shieldColors, locations: [0.0, 1.0]) {
    ctx.drawLinearGradient(sGrad, start: CGPoint(x: 512, y: 192), end: CGPoint(x: 512, y: 844), options: [])
}
ctx.restoreGState()

// 4. Padlock Shackle
let shackle = CGMutablePath()
shackle.move(to: CGPoint(x: 418, y: 468))
shackle.addLine(to: CGPoint(x: 418, y: 406))
shackle.addArc(center: CGPoint(x: 512, y: 406), radius: 94, startAngle: .pi, endAngle: 0, clockwise: false)
shackle.addLine(to: CGPoint(x: 606, y: 468))
ctx.addPath(shackle)
ctx.setStrokeColor(rgba(30, 64, 175))
ctx.setLineWidth(46)
ctx.setLineCap(.round)
ctx.strokePath()

// 5. Padlock Body
let lockRect = CGRect(x: 364, y: 454, width: 296, height: 248)
let lockPath = CGPath(roundedRect: lockRect, cornerWidth: 54, cornerHeight: 54, transform: nil)
ctx.saveGState()
ctx.addPath(lockPath)
ctx.clip()
let lockColors = [rgba(29, 78, 216), rgba(15, 23, 42)] as CFArray
if let lGrad = CGGradient(colorsSpace: colorSpace, colors: lockColors, locations: [0.0, 1.0]) {
    ctx.drawLinearGradient(lGrad, start: CGPoint(x: 512, y: 454), end: CGPoint(x: 512, y: 702), options: [])
}
ctx.restoreGState()

// 6. Bluetooth Rune inside Padlock
let bt = CGMutablePath()
bt.move(to: CGPoint(x: 472, y: 528))
bt.addLine(to: CGPoint(x: 556, y: 610))
bt.addLine(to: CGPoint(x: 512, y: 650))
bt.addLine(to: CGPoint(x: 512, y: 506))
bt.addLine(to: CGPoint(x: 556, y: 546))
bt.addLine(to: CGPoint(x: 472, y: 628))
ctx.addPath(bt)
ctx.setStrokeColor(rgba(56, 189, 248))
ctx.setLineWidth(26)
ctx.setLineCap(.round)
ctx.setLineJoin(.round)
ctx.strokePath()

// 7. Emerald Active Indicator Dot (cleanly positioned top-right)
ctx.setFillColor(rgba(15, 23, 42, 0.28))
ctx.fillEllipse(in: CGRect(x: 758, y: 176, width: 88, height: 88))
ctx.setFillColor(rgba(16, 185, 129))
ctx.fillEllipse(in: CGRect(x: 774, y: 192, width: 56, height: 56))
ctx.setStrokeColor(rgba(236, 253, 245))
ctx.setLineWidth(10)
ctx.strokeEllipse(in: CGRect(x: 774, y: 192, width: 56, height: 56))

guard let cgImage = ctx.makeImage() else { exit(1) }
let rep = NSBitmapImageRep(cgImage: cgImage)
guard let pngData = rep.representation(using: .png, properties: [:]) else { exit(1) }
try pngData.write(to: URL(fileURLWithPath: outPath))
SWIFT

echo "==> Rendering 1024x1024 master PNG icon..."
swift "$TMP_DIR/render_icon.swift" "$MASTER_PNG"

# Save master PNG in design/assets and Apple Touch Icon in frontend/public
mkdir -p "$ROOT_DIR/frontend/public"
cp "$SVG_PATH" "$ROOT_DIR/frontend/public/logo.svg"
cp "$MASTER_PNG" "$ROOT_DIR/design/assets/bluelock-icon-1024.png"
sips -z 180 180 "$MASTER_PNG" --out "$ROOT_DIR/frontend/public/apple-touch-icon.png" >/dev/null
sips -z 256 256 "$MASTER_PNG" --out "$ROOT_DIR/frontend/public/icon-256.png" >/dev/null

# Build macOS .iconset -> AppIcon.icns
ICONSET="$TMP_DIR/AppIcon.iconset"
mkdir -p "$ICONSET"
for spec in \
  "16 icon_16x16.png" \
  "32 icon_16x16@2x.png" \
  "32 icon_32x32.png" \
  "64 icon_32x32@2x.png" \
  "128 icon_128x128.png" \
  "256 icon_128x128@2x.png" \
  "256 icon_256x256.png" \
  "512 icon_256x256@2x.png" \
  "512 icon_512x512.png" \
  "1024 icon_512x512@2x.png"; do
  px="${spec%% *}"
  name="${spec#* }"
  sips -z "$px" "$px" "$MASTER_PNG" --out "$ICONSET/$name" >/dev/null
done

echo "==> Generating macOS AppIcon.icns..."
iconutil -c icns "$ICONSET" -o "$ROOT_DIR/backend/native/macos/Resources/AppIcon.icns"

# Build Windows multi-size .ico (16, 32, 48, 256 PNG-in-ICO format, supported on Windows Vista/10/11)
echo "==> Generating Windows BlueLock.ico..."
for px in 16 32 48 256; do
  sips -z "$px" "$px" "$MASTER_PNG" --out "$TMP_DIR/win_${px}.png" >/dev/null
done

python3 - "$TMP_DIR" "$ROOT_DIR/backend/native/windows/BlueLock.ico" << 'PY'
import os, struct, sys

tmp_dir, out_ico = sys.argv[1], sys.argv[2]
sizes = [16, 32, 48, 256]
images = []
for s in sizes:
    with open(os.path.join(tmp_dir, f"win_{s}.png"), "rb") as f:
        images.append((s, f.read()))

# ICONDIR header: reserved=0, type=1 (ICO), count=len(images)
header = struct.pack("<HHH", 0, 1, len(images))
entries = []
offset = 6 + 16 * len(images)
for s, data in images:
    dim = 0 if s == 256 else s
    entries.append(struct.pack("<BBBBHHII", dim, dim, 0, 0, 1, 32, len(data), offset))
    offset += len(data)

with open(out_ico, "wb") as f:
    f.write(header)
    for e in entries:
        f.write(e)
    for _, data in images:
        f.write(data)
PY

ls -lh \
  "$ROOT_DIR/design/assets/bluelock-logo.svg" \
  "$ROOT_DIR/design/assets/bluelock-icon-1024.png" \
  "$ROOT_DIR/backend/native/macos/Resources/AppIcon.icns" \
  "$ROOT_DIR/backend/native/windows/BlueLock.ico" \
  "$ROOT_DIR/frontend/public/logo.svg" \
  "$ROOT_DIR/frontend/public/apple-touch-icon.png"
