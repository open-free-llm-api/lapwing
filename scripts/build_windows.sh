#!/bin/bash
set -e

DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$DIR"

# shellcheck source=scripts/version.sh
source "$DIR/scripts/version.sh"
LDFLAGS="-H windowsgui ${LAPWING_LDFLAGS}"

if [ "$1" != "--no-frontend" ]; then
  echo "Building frontend assets..."
  cd web && npm run build
  cd "$DIR"
fi

echo "Building Windows desktop binary (x86_64, v$VERSION)..."
rm -rf dist/windows
mkdir -p dist/windows
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -ldflags="$LDFLAGS" -o "dist/windows/Lapwing.exe" ./cmd/desktop

if [ -f "build/test.ico" ]; then
  cp "build/test.ico" "dist/windows/lapwing.ico"
elif [ -f "build/icons/icon.ico" ]; then
  cp "build/icons/icon.ico" "dist/windows/lapwing.ico"
fi

# Strip local machine fields from bundled config template.
grep -Ev '^[[:space:]]*project_id[[:space:]]*=' config.toml > "dist/windows/config.toml"

echo "Windows build complete: dist/windows/Lapwing.exe"

