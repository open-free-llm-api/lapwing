#!/bin/bash
set -e

DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$DIR"

echo "=========================================="
echo "Building Lapwing release artifacts (macOS / Windows / Linux)"
echo "=========================================="

chmod +x scripts/build_app.sh scripts/build_windows.sh scripts/build_linux.sh

echo "[0/4] Building frontend assets..."
cd web && npm run build
cd "$DIR"

echo ""
echo "[1/4] Building macOS application bundle..."
./scripts/build_app.sh --no-frontend

echo ""
echo "[2/4] Building Windows desktop binary..."
./scripts/build_windows.sh --no-frontend

echo ""
echo "[3/4] Building Linux desktop binary..."
./scripts/build_linux.sh --no-frontend

echo ""
echo "[4/4] Packaging release files and checksums..."
mkdir -p dist/release
rm -rf dist/release/*

# macOS: single-file DMG with a drag-to-Applications layout
if [ -d "dist/Lapwing.app" ]; then
  if command -v hdiutil >/dev/null 2>&1; then
    rm -rf dist/dmg-staging && mkdir -p dist/dmg-staging
    cp -R "dist/Lapwing.app" dist/dmg-staging/
    ln -s /Applications dist/dmg-staging/Applications
    hdiutil create -volname "Lapwing" -srcfolder dist/dmg-staging -ov -format UDZO "dist/release/lapwing-desktop-macos.dmg"
    rm -rf dist/dmg-staging
  elif command -v ditto >/dev/null 2>&1; then
    ditto -c -k --sequesterRsrc --keepParent "dist/Lapwing.app" "dist/release/lapwing-desktop-macos.zip"
  else
    tar -czf "dist/release/lapwing-desktop-macos.tar.gz" -C dist "Lapwing.app"
  fi
fi

# Windows: single-file executable (built-in config defaults; nothing to extract)
if [ -f "dist/windows/Lapwing.exe" ]; then
  cp "dist/windows/Lapwing.exe" "dist/release/lapwing-desktop-windows-x64.exe"
fi

# Linux desktop ships as a .deb package (built by the release workflow via
# nfpm from dist/linux/lapwing, see packaging/nfpm.yaml) so the package
# manager resolves the WebKitGTK dependency automatically. The bare binary
# stays in dist/linux/ as the packaging input and is not published.

if command -v shasum >/dev/null 2>&1; then
  (cd dist/release && shasum -a 256 lapwing-* > checksums.sha256 || true)
elif command -v sha256sum >/dev/null 2>&1; then
  (cd dist/release && sha256sum lapwing-* > checksums.sha256 || true)
fi

echo ""
echo "=========================================="
echo "Release build complete:"
echo "=========================================="
ls -lh dist/release/

