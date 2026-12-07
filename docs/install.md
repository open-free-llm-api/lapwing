# Lapwing Installation Guide

This guide covers downloading, installing, and first-launch permissions for Lapwing on macOS, Windows, and Linux. For day-to-day use after installation, see the [Usage Guide](usage.md). For headless/server configuration in depth, see the [Headless CLI Configuration Guide](cli-guide.md).

**简体中文**: [安装指南（中文）](install.zh.md)

## 1. Pick ONE file for your system

Every release ships exactly six files — a desktop app and a headless CLI per system. All names are lowercase and follow the pattern `lapwing-<desktop|cli>-<system>`.

| Your system | Desktop app (window + tray) | Headless CLI (terminal / server) |
|---|---|---|
| macOS | `lapwing-desktop-macos.dmg` | `lapwing-cli-macos` |
| Windows (x86_64) | `lapwing-desktop-windows-x64.exe` | `lapwing-cli-windows-x64.exe` |
| Linux (x86_64) | `lapwing-desktop-linux-x64.deb` | `lapwing-cli-linux-x64` |

- **Most users want the desktop app.** The CLI is a headless server: it opens no window and is driven from the terminal and the web dashboard.
- **macOS files are Universal** — one file runs natively on both Apple Silicon (M1–M4) and Intel Macs. There is nothing to choose.
- **Windows and Linux ship x86_64 builds.** Windows on ARM runs the x64 build through the built-in emulation. There is no Linux ARM build.
- `checksums.sha256` on the release page is only for verifying downloads (see §5). The "Source code" archives at the bottom of the release page are the raw source code, not the app.

Download from the [latest release](https://github.com/open-free-llm-api/lapwing/releases/latest).

## 2. macOS

### Desktop app

1. Download `lapwing-desktop-macos.dmg` and open it.
2. Drag **Lapwing.app** into **Applications**.
3. **First launch only — remove the Gatekeeper quarantine flag.** Lapwing is open-source and ad-hoc signed (not yet Apple-notarized), so macOS blocks the first launch with "Lapwing is damaged and can't be opened" or "cannot be verified". The file is not damaged. Run this once in Terminal:

```bash
xattr -dr com.apple.quarantine /Applications/Lapwing.app
```

4. Open Lapwing from Applications or Launchpad. The dashboard opens in the app window, and Lapwing stays available from the menu-bar tray.

If you run it before moving it to Applications, adjust the path (e.g. `~/Downloads/Lapwing.app`).

### Headless CLI

```bash
curl -fSL -o lapwing-cli-macos https://github.com/open-free-llm-api/lapwing/releases/latest/download/lapwing-cli-macos
chmod +x ./lapwing-cli-macos
xattr -d com.apple.quarantine ./lapwing-cli-macos
./lapwing-cli-macos
```

Then open the dashboard at `http://127.0.0.1:8399`.

## 3. Windows

### Desktop app

1. Download `lapwing-desktop-windows-x64.exe`.
2. Double-click it — there is nothing to install or extract, and no administrator rights are needed.
3. **First launch only — SmartScreen.** Because the open-source build has no commercial code-signing certificate yet, Windows may show "Windows protected your PC". Click **More info** → **Run anyway**.

### Headless CLI

Download `lapwing-cli-windows-x64.exe` and run it from PowerShell or Terminal:

```powershell
.\lapwing-cli-windows-x64.exe
```

Then open the dashboard at `http://127.0.0.1:8399`.

## 4. Linux

### Desktop app

The desktop app ships as a `.deb` package for Ubuntu, Debian, and Linux Mint. Install it through the package manager so the WebKitGTK runtime dependency is resolved automatically:

```bash
curl -fSL -O https://github.com/open-free-llm-api/lapwing/releases/latest/download/lapwing-desktop-linux-x64.deb
sudo apt install ./lapwing-desktop-linux-x64.deb
```

You can also double-click the `.deb` in your file manager. Afterwards, launch **Lapwing** from your application menu. Do not install with `dpkg -i` alone — it cannot download missing dependencies. On other distributions, use the headless CLI below, which has no GUI dependency.

### Headless CLI

```bash
curl -fSL -o lapwing https://github.com/open-free-llm-api/lapwing/releases/latest/download/lapwing-cli-linux-x64
chmod +x ./lapwing
./lapwing
```

Then open the dashboard at `http://127.0.0.1:8399`. For running the CLI as a background service (systemd), SSH dashboard tunneling, and API-based configuration, see the [Headless CLI Configuration Guide](cli-guide.md).

## 5. Verify your download (optional)

```bash
curl -fSL -o checksums.sha256 https://github.com/open-free-llm-api/lapwing/releases/latest/download/checksums.sha256
# macOS
shasum -a 256 -c checksums.sha256 --ignore-missing
# Linux
sha256sum -c checksums.sha256 --ignore-missing
```

## 6. Updating

Download the newest file for your system from the [latest release](https://github.com/open-free-llm-api/lapwing/releases/latest) and replace the old app/binary. Your settings, providers, and keys are stored separately (see the Usage Guide, "Your data") and survive updates. The desktop app and dashboard also surface in-app update notices when a newer release is available.

## 7. Uninstalling

- **Desktop**: quit Lapwing and delete the app (macOS: remove `Lapwing.app` from Applications; Windows/Linux: delete the executable).
- **CLI**: stop the process and delete the binary.
- **All data**: also delete the `~/.lapwing/` directory (database, config, logs, and backups). On Windows this is `%USERPROFILE%\.lapwing\`.

## 8. Troubleshooting

- **macOS says "damaged" or "cannot be verified"** — Gatekeeper quarantine; run the `xattr` command in §2. This is expected for ad-hoc signed open-source builds and does not mean the download is corrupt (verify with §5 if in doubt).
- **Windows SmartScreen warning** — click **More info** → **Run anyway** (§3).
- **Linux/macOS CLI says "Permission denied"** — the CLI file needs execute permission: `chmod +x <file>` (§2/§4).
- **Port 8399 already in use** — another Lapwing instance (or another app) is holding the port; quit it first, or set the `PORT` environment variable for the CLI.

## 9. Build from source

See "Build from Source" in the [README](../README.md#build-from-source) — prerequisites are Go (matching `go.mod`) and Node.js 20+.
