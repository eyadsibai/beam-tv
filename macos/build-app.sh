#!/usr/bin/env bash
# Builds Beam.app (the menu-bar app) from this folder: ./build-app.sh [--install]
# --install copies it to ~/Applications. Needs Xcode's command-line tools (swift).
set -euo pipefail
cd "$(dirname "$0")"

version=$(git describe --tags --always 2>/dev/null || echo 0.1)
# Universal (Apple silicon and Intel) if it can; else for this Mac only. The
# binary is taken from the build that worked, never a stale one from before.
universal=(--arch arm64 --arch x86_64)
if swift build -c release "${universal[@]}"; then
  bin=$(swift build -c release "${universal[@]}" --show-bin-path)
else
  echo "build-app: the universal build failed (see above); building for this Mac only" >&2
  swift build -c release
  bin=$(swift build -c release --show-bin-path)
fi
[[ -x $bin/Beam ]] || { echo "build-app: no Beam binary in $bin" >&2; exit 1; }

app=build/Beam.app
rm -rf "$app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
cp "$bin/Beam" "$app/Contents/MacOS/Beam"

# The icon, from the logo
iconset=$(mktemp -d)/AppIcon.iconset
mkdir -p "$iconset"
for s in 16 32 128 256 512; do
  sips -z $s $s AppIcon.png --out "$iconset/icon_${s}x${s}.png" >/dev/null
  sips -z $((s * 2)) $((s * 2)) AppIcon.png --out "$iconset/icon_${s}x${s}@2x.png" >/dev/null
done
iconutil -c icns "$iconset" -o "$app/Contents/Resources/AppIcon.icns"

cat > "$app/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleName</key><string>Beam</string>
  <key>CFBundleDisplayName</key><string>Beam</string>
  <key>CFBundleIdentifier</key><string>tv.beam.Beam</string>
  <key>CFBundleExecutable</key><string>Beam</string>
  <key>CFBundleIconFile</key><string>AppIcon</string>
  <key>CFBundlePackageType</key><string>APPL</string>
  <key>CFBundleShortVersionString</key><string>${version#v}</string>
  <key>CFBundleVersion</key><string>${version#v}</string>
  <key>LSMinimumSystemVersion</key><string>13.0</string>
  <key>LSUIElement</key><true/>
  <key>NSHighResolutionCapable</key><true/>
  <key>CFBundleURLTypes</key>
  <array><dict>
    <key>CFBundleURLName</key><string>tv.beam.Beam</string>
    <key>CFBundleURLSchemes</key><array><string>rimokon</string><string>beam</string></array>
  </dict></array>
  <key>NSAppleEventsUsageDescription</key><string>Beam opens Terminal to run beam setup.</string>
</dict>
</plist>
PLIST

# Ad-hoc signed, so it runs on this Mac (others: right-click > Open the first time)
codesign --force --sign - "$app" >/dev/null 2>&1 || true
echo "built $app"

if [[ ${1:-} == --install ]]; then
  mkdir -p ~/Applications
  rm -rf ~/Applications/Beam.app
  cp -R "$app" ~/Applications/
  echo "installed ~/Applications/Beam.app"
fi
