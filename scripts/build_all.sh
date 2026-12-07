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
echo "[4/4] Packaging release archives and checksums..."
mkdir -p dist/release
rm -rf dist/release/*

# macOS archive (preserve symlinks and permissions)
if [ -d "dist/Lapwing.app" ]; then
  if command -v ditto >/dev/null 2>&1; then
    ditto -c -k --sequesterRsrc --keepParent "dist/Lapwing.app" "dist/release/lapwing-desktop-macos.zip"
  else
    tar -czf "dist/release/lapwing-desktop-macos.tar.gz" -C dist "Lapwing.app"
  fi
fi

if [ -d "dist/windows" ]; then
  if command -v zip >/dev/null 2>&1; then
    (cd dist/windows && zip -r "../../dist/release/lapwing-desktop-windows-x64.zip" .)
  else
    tar -czf "dist/release/lapwing-desktop-windows-x64.tar.gz" -C dist/windows .
  fi
fi

if [ -d "dist/linux" ]; then
  tar -czf "dist/release/lapwing-desktop-linux-x64.tar.gz" -C dist/linux .
fi

if command -v shasum >/dev/null 2>&1; then
  (cd dist/release && shasum -a 256 *.zip *.tar.gz 2>/dev/null > checksums.sha256 || true)
elif command -v sha256sum >/dev/null 2>&1; then
  (cd dist/release && sha256sum *.zip *.tar.gz 2>/dev/null > checksums.sha256 || true)
fi

echo ""
echo "=========================================="
echo "Release build complete:"
echo "=========================================="
ls -lh dist/release/

