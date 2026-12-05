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

echo "Building Linux desktop binary (x86_64, v$VERSION)..."
rm -rf dist/linux
mkdir -p dist/linux
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="$LDFLAGS" -o "dist/linux/lapwing" ./cmd/desktop

if [ -f "build/app_icon_512.png" ]; then
  cp "build/app_icon_512.png" "dist/linux/lapwing.png"
fi

# Strip local machine fields from bundled config template.
grep -Ev '^[[:space:]]*project_id[[:space:]]*=' config.toml > "dist/linux/config.toml"

cat << 'EOF' > "dist/linux/lapwing.desktop"
[Desktop Entry]
Type=Application
Name=Lapwing
Comment=Local Multi-Protocol AI Gateway for Coding Agents
Exec=/usr/local/bin/lapwing %u
Icon=lapwing
Terminal=false
Categories=Development;Utility;
MimeType=x-scheme-handler/lapwing;
StartupNotify=true
StartupWMClass=Lapwing
EOF

cat << 'EOF' > "dist/linux/install.sh"
#!/bin/bash
set -e
cd "$(dirname "$0")"
echo "Installing Lapwing..."
sudo cp lapwing /usr/local/bin/
sudo chmod +x /usr/local/bin/lapwing
if [ -f lapwing.png ]; then
  sudo mkdir -p /usr/share/icons/hicolor/512x512/apps/
  sudo cp lapwing.png /usr/share/icons/hicolor/512x512/apps/lapwing.png
fi
sudo cp lapwing.desktop /usr/share/applications/
sudo update-desktop-database 2>/dev/null || true
xdg-mime default lapwing.desktop x-scheme-handler/lapwing 2>/dev/null || true
echo "Installation complete. Launch 'Lapwing' from your application launcher."
EOF
chmod +x "dist/linux/install.sh"

echo "Linux build complete: dist/linux/lapwing"

