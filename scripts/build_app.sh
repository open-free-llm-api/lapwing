#!/bin/bash
set -e

DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$DIR"

# shellcheck source=scripts/version.sh
source "$DIR/scripts/version.sh"
LDFLAGS="${LAPWING_LDFLAGS}"

if [ "$1" != "--no-frontend" ]; then
  echo "Building frontend assets..."
  cd web && npm run build
  cd "$DIR"
fi

mkdir -p build
HOST_ARCH="$(go env GOARCH)"
LOCAL_BIN="build/Lapwing"
if command -v lipo >/dev/null 2>&1; then
  echo "Building macOS Universal desktop binary (arm64 + amd64, v$VERSION)..."
  CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -ldflags="$LDFLAGS" -o "build/Lapwing-arm64" ./cmd/desktop
  CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 go build -ldflags="$LDFLAGS" -o "build/Lapwing-amd64" ./cmd/desktop
  lipo -create -output "build/Lapwing" "build/Lapwing-arm64" "build/Lapwing-amd64"
  if [ -f "build/Lapwing-${HOST_ARCH}" ]; then
    LOCAL_BIN="build/Lapwing-${HOST_ARCH}"
  fi
else
  echo "Building Go desktop binary (v$VERSION)..."
  CGO_ENABLED=0 go build -ldflags="$LDFLAGS" -o "build/Lapwing" ./cmd/desktop
fi

echo "Creating macOS app bundle (Lapwing.app v$VERSION)..."
APP_DIR="dist/Lapwing.app"
rm -rf "$APP_DIR"
mkdir -p "$APP_DIR/Contents/MacOS"
mkdir -p "$APP_DIR/Contents/Resources"

cp "build/Lapwing" "$APP_DIR/Contents/MacOS/Lapwing"
chmod +x "$APP_DIR/Contents/MacOS/Lapwing"

if [ -f "build/AppIcon.icns" ]; then
  cp "build/AppIcon.icns" "$APP_DIR/Contents/Resources/AppIcon.icns"
fi

cat << EOF > "$APP_DIR/Contents/Info.plist"
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>CFBundleExecutable</key>
    <string>Lapwing</string>
    <key>CFBundleIconFile</key>
    <string>AppIcon</string>
    <key>CFBundleIdentifier</key>
    <string>net.freellm.lapwing</string>
    <key>CFBundleName</key>
    <string>Lapwing</string>
    <key>CFBundleDisplayName</key>
    <string>Lapwing</string>
    <key>CFBundlePackageType</key>
    <string>APPL</string>
    <key>CFBundleShortVersionString</key>
    <string>${SHORT_VERSION}</string>
    <key>CFBundleVersion</key>
    <string>${BUNDLE_BUILD}</string>
    <key>LSMinimumSystemVersion</key>
    <string>11.0</string>
    <key>NSHighResolutionCapable</key>
    <true/>
    <key>CFBundleURLTypes</key>
    <array>
        <dict>
            <key>CFBundleURLName</key>
            <string>net.freellm.lapwing</string>
            <key>CFBundleURLSchemes</key>
            <array>
                <string>lapwing</string>
            </array>
        </dict>
    </array>
</dict>
</plist>
EOF

# Ad-hoc sign to bind CFBundleIdentifier and Info.plist so macOS retains permissions.
if command -v codesign >/dev/null 2>&1; then
  codesign --force --deep --sign - "$APP_DIR" >/dev/null 2>&1 || true
fi

# Remove before copying to allocate a fresh inode and avoid Apple Silicon SIGKILL (137) from cached code signatures.
# Copy the single-arch host binary so subsequent `go build -o bin/lapwing-desktop` never rejects a universal fat binary.
mkdir -p bin
rm -f "bin/lapwing-desktop"
cp "$LOCAL_BIN" "bin/lapwing-desktop"
rm -f "build/Lapwing-arm64" "build/Lapwing-amd64"

echo "Build complete: dist/Lapwing.app"

