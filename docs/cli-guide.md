# Lapwing Headless CLI Configuration Guide

**English** · [简体中文](cli-guide.zh.md) · [Back to README](../README.md)

The Lapwing headless CLI binary (`lapwing`) embeds the exact same multi-protocol AI gateway, SQLite credential store, agent config manager, and React web dashboard as the native desktop app (`lapwing-desktop`)—packaged as a pure-Go, zero-CGO single binary for Linux servers, SSH sessions, macOS terminals, and containers.

---

## Quick Start

```bash
# Linux (x86_64) — download and run
curl -fSL -o lapwing https://github.com/open-free-llm-api/lapwing/releases/latest/download/lapwing-cli-linux-x64
chmod +x lapwing
./lapwing
```

By default, Lapwing listens on `http://127.0.0.1:8399` and stores all runtime files under `~/.lapwing/` (`0700` permissions):

- `~/.lapwing/config.toml` — non-sensitive device settings (`0600`)
- `~/.lapwing/gateway.db` — SQLite credential store, active providers, routing metadata, and local request metrics (`0600`)
- `~/.lapwing/gateway.log` — gateway stderr/file log (`0600`)
- `~/.lapwing/backups/` — automatic agent original config archives and provider snapshots (`0700`)

> [!NOTE]
> **Direct outbound connections on servers without a local proxy**: When `config.toml` does not set `proxy_url` and `HTTP_PROXY_URL` is unset, Lapwing defaults `proxy_url` to `http://127.0.0.1:7890`. On a Linux server/VPS without a local proxy on port `7890`, explicitly set `proxy_url = ""` in `~/.lapwing/config.toml` (or send `{"proxy_url": ""}` to `POST /api/config`) so Lapwing connects directly (or uses standard `HTTP_PROXY` / `HTTPS_PROXY` environment variables).

### CLI Flags

| Flag | Description |
| :--- | :--- |
| `-c <path>`, `--config <path>` | Path to `config.toml` (defaults to `~/.lapwing/config.toml`, or `$GATEWAY_CONFIG` if set). |
| `-v`, `--version` | Print `Lapwing v<version> (<os>/<arch>)` and exit. |

Examples:

```bash
./lapwing --version
./lapwing -c /etc/lapwing/config.toml
./lapwing --config /srv/lapwing/config.toml
```

### Environment Variables

| Variable | Description |
| :--- | :--- |
| `GATEWAY_DATA_DIR` | Override the data directory (default `~/.lapwing`). `GATEWAY_HOME` is also accepted and takes precedence if both are set. |
| `GATEWAY_CONFIG` | Override the `config.toml` file path directly. |
| `DB_PATH` | Override the SQLite database file path directly (default `<data_dir>/gateway.db`). |
| `HOST` / `PORT` | Override listen host (default `127.0.0.1`) and port (default `8399`). |
| `ALLOW_LAN` | Set to `true` to bind `0.0.0.0:<port>` for LAN inference endpoints (`/v1/*`, `/v1beta/*`). Requires a gateway master `api_key` for non-loopback callers. |
| `HTTP_PROXY_URL` | Override outbound proxy URL (e.g., `http://127.0.0.1:7890` or `socks5://127.0.0.1:1080`). |
| `DEFAULT_MODEL` | Override `default_model` from `config.toml`. |
| `GATEWAY_API_KEY` | Override the gateway master API key protecting inference endpoints (takes precedence over SQLite). |
| `DO_NOT_TRACK=1` | Disable anonymous telemetry completely (`true` also accepted; overrides `config.toml`). |
| `LAPWING_TELEMETRY=0` | Disable anonymous telemetry completely (`false` and `off` also accepted; overrides `config.toml`). |
| `LAPWING_TELEMETRY_DEBUG=1` | Dry-run telemetry debug mode: prints exact outgoing JSON payloads to logs without sending HTTP requests (`true` also accepted). |
| `LAPWING_TELEMETRY_ENDPOINT` | Override the telemetry receiver base URL (`https://...` anywhere, or `http://127.0.0.1:<port>` for local testing). |

---

## 4 Ways to Configure Providers & API Keys

Because Lapwing stores provider credentials exclusively in `~/.lapwing/gateway.db` (never as plaintext in `config.toml` after initialization), choose whichever of the four methods below best fits your workflow.

---

### Method 1: Built-in Web Dashboard (Recommended)

The headless `lapwing` binary serves the complete React dashboard at `http://127.0.0.1:8399/`.

- **Running locally**: Start `./lapwing` and open `http://127.0.0.1:8399/` in your browser.
- **Running on a remote Linux server / VPS**: Forward port `8399` over SSH from your local workstation:

```bash
ssh -L 8399:127.0.0.1:8399 user@your-server
```

Then open `http://127.0.0.1:8399/` in your local browser.

> [!IMPORTANT]
> **Why SSH port forwarding is required (Localhost Admin Guard)**: Lapwing enforces a strict loopback guard on the dashboard UI (`/`) and all `/api/*` admin endpoints, along with `Host`-header DNS rebinding protection and same-origin `Origin` checks. Non-loopback requests to `/` or `/api/*` are always rejected with HTTP `403 Forbidden`—**even when `allow_lan = true`**. Never reverse-proxy or expose Lapwing's admin endpoints to the public internet; always tunnel over SSH.

---

### Method 2: Localhost HTTP API (`curl` / Automation)

All admin endpoints listen on `http://127.0.0.1:8399` (run `curl` on the server itself, or locally through an active SSH tunnel).

#### 1. Configure Providers (`POST /api/config`)

`POST /api/config` saves provider credentials atomically to `~/.lapwing/gateway.db`, writes non-sensitive device settings to `config.toml`, and hot-reloads the router immediately (no restart needed unless `port` or `allow_lan`/`host` changed).

The example below demonstrates **all 5 built-in provider `type` values** (including both Vertex AI auth methods and a keyless local Ollama endpoint):

```bash
curl -sS -X POST http://127.0.0.1:8399/api/config \
  -H 'Content-Type: application/json' \
  -d '{
    "proxy_url": "",
    "default_model": "gemini-2.5-pro",
    "active_providers": [
      "aistudio",
      "vertex-apikey",
      "vertex-sa",
      "anthropic",
      "openai",
      "deepseek",
      "ollama"
    ],
    "providers": [
      {
        "name": "aistudio",
        "label": "Google AI Studio",
        "type": "google_ai_studio",
        "api_key": "AIzaSy-YOUR-AISTUDIO-KEY",
        "models": ["gemini-2.5-pro", "gemini-2.5-flash"]
      },
      {
        "name": "vertex-apikey",
        "label": "Vertex AI (API Key)",
        "type": "gcp_vertex_ai",
        "auth_type": "api_key",
        "project_id": "your-gcp-project-id",
        "location": "global",
        "api_key": "YOUR-VERTEX-API-KEY",
        "models": ["gemini-2.5-pro", "gemini-2.5-flash"]
      },
      {
        "name": "vertex-sa",
        "label": "Vertex AI (Service Account JSON)",
        "type": "gcp_vertex_ai",
        "auth_type": "credentials_json",
        "project_id": "your-gcp-project-id",
        "location": "us-central1",
        "credentials_json": "{\"type\":\"service_account\",\"project_id\":\"your-gcp-project-id\",\"client_email\":\"bot@your-gcp-project-id.iam.gserviceaccount.com\",\"private_key\":\"-----BEGIN PRIVATE KEY-----\\n...\\n-----END PRIVATE KEY-----\\n\"}",
        "models": ["gemini-2.5-pro", "gemini-2.5-flash"]
      },
      {
        "name": "anthropic",
        "label": "Anthropic",
        "type": "anthropic_messages",
        "base_url": "https://api.anthropic.com",
        "api_key": "sk-ant-YOUR-ANTHROPIC-KEY",
        "models": ["claude-sonnet-4-5", "claude-opus-4-1"]
      },
      {
        "name": "openai",
        "label": "OpenAI Responses",
        "type": "openai_responses",
        "base_url": "https://api.openai.com/v1",
        "api_key": "sk-YOUR-OPENAI-KEY",
        "models": ["gpt-5", "gpt-5-mini"]
      },
      {
        "name": "deepseek",
        "label": "DeepSeek",
        "type": "openai_compatible",
        "base_url": "https://api.deepseek.com/v1",
        "api_key": "sk-YOUR-DEEPSEEK-KEY",
        "models": ["deepseek-chat", "deepseek-reasoner"]
      },
      {
        "name": "ollama",
        "label": "Local Ollama",
        "type": "openai_compatible",
        "base_url": "http://127.0.0.1:11434/v1",
        "api_key": "",
        "models": ["qwen2.5-coder:32b"]
      }
    ]
  }'
```

**Important `POST /api/config` rules:**

- **Replacing vs. preserving `providers`**: Passing a `providers` array **replaces** the entire saved provider list—always include every provider you want to keep along with `active_providers` listing their `name`s in priority order. **Omitting** `providers` preserves all existing providers (handy when updating only device settings such as `proxy_url`, `default_model`, `affinity_policy`, or `telemetry_enabled`).
- **Retaining stored secrets on edits**: When updating an existing provider (matched case-insensitively by `name`), passing `"api_key": ""` or a masked string (`••••`) **retains** its existing stored API key in SQLite rather than clearing it. Likewise, an empty or masked `credentials_json` on an existing `auth_type: "credentials_json"` provider retains its stored credentials JSON.
- **GCP local ADC helper**: If `gcloud auth application-default login` is already configured on the host, you can inspect or read local ADC credentials via `GET /api/providers/gcp-local-adc` and `POST /api/providers/gcp-local-adc`.
- **Keyless local endpoints**: For `openai_compatible` upstreams like local Ollama or LM Studio, leave `"api_key": ""` (Lapwing omits the `Authorization` header when `api_key` is blank).

#### 2. Inspect Config, Test Providers & Fetch Models

```bash
# Read current config (all API keys and credentials_json are returned masked)
curl -sS http://127.0.0.1:8399/api/config

# Run a single lightweight connectivity probe against a saved provider (exact name match)
curl -sS -X POST http://127.0.0.1:8399/api/providers/test \
  -H 'Content-Type: application/json' \
  -d '{"provider": "aistudio"}'

# Fetch upstream model IDs using an already-saved provider's stored credentials
curl -sS -X POST http://127.0.0.1:8399/api/providers/fetch-models \
  -H 'Content-Type: application/json' \
  -d '{"name": "aistudio"}'

# Or fetch model IDs before saving a provider
curl -sS -X POST http://127.0.0.1:8399/api/providers/fetch-models \
  -H 'Content-Type: application/json' \
  -d '{
    "type": "openai_compatible",
    "base_url": "https://api.deepseek.com/v1",
    "api_key": "sk-YOUR-DEEPSEEK-KEY"
  }'
```

> [!TIP]
> For `openai_compatible` and `openai_responses`, `/api/providers/fetch-models` requires a non-empty `api_key` field. For keyless local servers such as Ollama, either configure the `models` array directly or pass a placeholder key (for example `"ollama"`) when calling `fetch-models`.

#### 3. Manage Coding Agents (`/api/agents*`)

Canonical `agent` IDs: `claude`, `codex`, `opencode`, `pi`, `agy`, `hermes`, `openclaw`.

```bash
# Detect installed agents, active modes, and config paths
curl -sS http://127.0.0.1:8399/api/agents

# Take over an agent in Gateway Mode (model is optional; defaults to default_model)
curl -sS -X POST http://127.0.0.1:8399/api/agents/apply \
  -H 'Content-Type: application/json' \
  -d '{"agent": "claude", "model": "gemini-2.5-pro"}'

# Optional: switch an agent to Protocol-Matched Direct Mode against a saved provider
curl -sS -X POST http://127.0.0.1:8399/api/agents/apply-provider \
  -H 'Content-Type: application/json' \
  -d '{"agent": "claude", "provider": "anthropic", "model": "claude-sonnet-4-5"}'

# Restore an agent's archived original configuration
curl -sS -X POST http://127.0.0.1:8399/api/agents/restore \
  -H 'Content-Type: application/json' \
  -d '{"agent": "claude"}'
```

#### 4. Create & Manage Virtual Routing Chains (`/api/routes`)

Enabled routes appear in `GET /v1/models` and can be used as the `model` parameter by any client or agent.

```bash
# List routes (built-in "auto" plus custom routes) and target availability
curl -sS http://127.0.0.1:8399/api/routes

# Create a custom priority-failover route (HTTP 201 Created)
curl -sS -X POST http://127.0.0.1:8399/api/routes \
  -H 'Content-Type: application/json' \
  -d '{
    "id": "coding-primary",
    "description": "Primary Claude with Gemini fallback",
    "strategy": "priority",
    "enabled": true,
    "targets": [
      {"provider": "anthropic", "model": "claude-sonnet-4-5", "enabled": true},
      {"provider": "aistudio", "model": "gemini-2.5-pro", "enabled": true}
    ]
  }'

# Update an existing route (including the built-in "auto" route)
curl -sS -X PUT http://127.0.0.1:8399/api/routes \
  -H 'Content-Type: application/json' \
  -d '{
    "original_id": "coding-primary",
    "route": {
      "id": "coding-primary",
      "strategy": "round_robin",
      "enabled": true,
      "targets": [
        {"provider": "anthropic", "model": "claude-sonnet-4-5", "enabled": true},
        {"provider": "aistudio", "model": "gemini-2.5-pro", "enabled": true}
      ]
    }
  }'

# Delete a custom route ("auto" cannot be deleted)
curl -sS -X DELETE 'http://127.0.0.1:8399/api/routes?id=coding-primary'
```

Allowed `strategy` values: `"priority"` (default) or `"round_robin"` for custom routes (`"auto_pool"` is valid on the built-in `"auto"` route). Omit `targets[].provider` to match any active provider offering that model.

---

### Method 3: Encrypted Backup Migration (`.lapwing-backup`)

If you already configured providers and routes on **Lapwing Desktop**, you can migrate your full setup to a headless server with password-encrypted PBKDF2-SHA256 + AES-256-GCM backups:

1. **Export on your desktop machine**:
   - In Lapwing Desktop, open **Settings → Backup & Restore → Export Backup**, enable **Include API Keys / Secrets**, and choose a passphrase (minimum 4 characters when including secrets).
   - *(Or via API)*:
     ```bash
     curl -sS -X POST http://127.0.0.1:8399/api/backup/export \
       -H 'Content-Type: application/json' \
       -d '{"passphrase": "your-strong-passphrase", "include_secrets": true}' \
       | jq -r '.content' > lapwing-backup.lapwing-backup
     chmod 600 lapwing-backup.lapwing-backup
     ```
2. **Transfer to the server**:
   ```bash
   scp lapwing-backup.lapwing-backup user@your-server:~/
   ```
3. **Import on the server**:
   - **Option A (SSH Web Dashboard)**: Tunnel port `8399` (`ssh -L 8399:127.0.0.1:8399 user@your-server`), open `http://127.0.0.1:8399/`, and import under **Settings → Backup & Restore**.
   - **Option B (Localhost HTTP API)**: `/api/backup/preview` and `/api/backup/import` accept a **JSON** body where `content` is the raw text of the `.lapwing-backup` file:

   ```bash
   # Optional: preview decrypted providers before applying
   jq -n \
     --rawfile content ~/lapwing-backup.lapwing-backup \
     --arg passphrase "your-strong-passphrase" \
     '{content: $content, passphrase: $passphrase}' \
   | curl -sS -X POST http://127.0.0.1:8399/api/backup/preview \
     -H 'Content-Type: application/json' \
     --data-binary @-

   # Import providers & routes (mode: "merge" or "replace")
   # Keep apply_device_settings: false so your desktop proxy/port settings do not overwrite server settings
   jq -n \
     --rawfile content ~/lapwing-backup.lapwing-backup \
     --arg passphrase "your-strong-passphrase" \
     '{content: $content, passphrase: $passphrase, mode: "merge", apply_device_settings: false}' \
   | curl -sS -X POST http://127.0.0.1:8399/api/backup/import \
     -H 'Content-Type: application/json' \
     --data-binary @-

   # Clean up the transferred backup file once verified
   rm -f ~/lapwing-backup.lapwing-backup
   ```

- `mode`: `"merge"` (default — upserts providers by name and preserves existing local keys if the backup omitted secrets) or `"replace"` (replaces providers, active list, routes, and settings).
- `apply_device_settings`: Set `false` when migrating from Desktop to a Linux server so `host`, `port`, `proxy_url`, and `allow_lan` stay tailored to the server.

---

### Method 4: First-Boot One-Time `config.toml` Bootstrap

For brand-new container images or fresh server provisioning, you can seed `~/.lapwing/config.toml` (with `chmod 600`) **before running `lapwing` for the very first time**.

> [!WARNING]
> **One-time migration only (`SyncStoreOnBoot` / `providers_migrated = "1"`)**:
> On the **first boot** against a fresh `~/.lapwing/gateway.db`, Lapwing imports `[[providers]]`, `active_providers`, and top-level `api_key` into SQLite (`0600` permissions), writes a one-time backup copy to `~/.lapwing/backups/config.pre-sqlite.toml.bak`, marks `providers_migrated = "1"` in SQLite, and **automatically scrubs all `[[providers]]`, `active_providers`, and `api_key` entries from `config.toml`**.
>
> On **every subsequent boot** (`providers_migrated == "1"`), SQLite is the single source of truth. Any `[[providers]]` or `api_key` you manually add back to `config.toml` later will be **ignored and scrubbed** on startup! After initial boot, always manage providers using **Method 1 (Web Dashboard)**, **Method 2 (`POST /api/config`)**, or **Method 3 (Encrypted Backup)**.

Example pre-first-boot `~/.lapwing/config.toml`:

```toml
host = "127.0.0.1"
port = "8399"
allow_lan = false
proxy_url = ""
default_model = "gemini-2.5-pro"
fallback_model = "gemini-2.5-flash"
affinity_policy = "sticky"
auto_fallback = true
log_retention_days = 365
verbose_logging = false
telemetry_enabled = true

# Optional: uncomment to protect LAN or local inference requests with a gateway master key
# api_key = "lpw-your-gateway-master-key"

active_providers = ["aistudio", "anthropic", "ollama"]

[[providers]]
name = "aistudio"
label = "Google AI Studio"
type = "google_ai_studio"
api_key = "AIzaSy-YOUR-AISTUDIO-KEY"
models = ["gemini-2.5-pro", "gemini-2.5-flash"]

[[providers]]
name = "anthropic"
label = "Anthropic"
type = "anthropic_messages"
base_url = "https://api.anthropic.com"
api_key = "sk-ant-YOUR-ANTHROPIC-KEY"
models = ["claude-sonnet-4-5"]

[[providers]]
name = "ollama"
label = "Local Ollama"
type = "openai_compatible"
base_url = "http://127.0.0.1:11434/v1"
api_key = ""
models = ["qwen2.5-coder:32b"]
```

Make sure the file is readable only by your user before first boot:

```bash
mkdir -p ~/.lapwing && chmod 700 ~/.lapwing
chmod 600 ~/.lapwing/config.toml
./lapwing
```

---

## Device Settings Reference (`~/.lapwing/config.toml`)

After first boot, `~/.lapwing/config.toml` holds only non-sensitive device preferences (plus optional `[[routes]]`). If you edit these keys on disk while Lapwing is running, trigger a hot reload with `curl -sS -X POST http://127.0.0.1:8399/api/gateway/reload` (only `host`, `port`, and `allow_lan` changes require restarting the process).

| Key | Type | Default | Env Override | Description |
| :--- | :--- | :--- | :--- | :--- |
| `host` | `string` | `"127.0.0.1"` | `HOST` | Bind address. Setting `"0.0.0.0"` enables LAN binding (same effect as `allow_lan = true`). Restart required. |
| `port` | `string` | `"8399"` | `PORT` | TCP listen port. Restart required. |
| `allow_lan` | `bool` | `false` | `ALLOW_LAN=true` | Bind `0.0.0.0:<port>` for inference & model endpoints (`/v1/*`, `/v1beta/*`). Requires a gateway master `api_key` for non-loopback callers; dashboard & `/api/*` remain strictly localhost-only. Restart required. |
| `proxy_url` | `string` | `"http://127.0.0.1:7890"` | `HTTP_PROXY_URL` | Outbound HTTP/SOCKS5 proxy URL for upstream API calls. Set `proxy_url = ""` explicitly for direct connections (or standard `HTTP_PROXY`/`HTTPS_PROXY` fallback). Hot-reloadable. |
| `default_model` | `string` | `"gemini-3.8-flash"` | `DEFAULT_MODEL` | Default model used when requests or agent takeovers do not specify one. Hot-reloadable. |
| `fallback_model` | `string` | `""` (falls back to `default_model`) | — | Secondary model used when `auto_fallback` is enabled (if unset or `"auto"`, falls back to `default_model`, then `"gemini-3.8-flash"`). Hot-reloadable. |
| `affinity_policy` | `string` | `"sticky"` | — | Provider selection policy across matching upstreams: `"sticky"` (prompt-cache session affinity), `"lowest_latency"`, or `"round_robin"`. Hot-reloadable. |
| `auto_fallback` | `bool` | `true` | — | Automatically fail over to backup providers/models on `429` rate limits or upstream errors. Hot-reloadable. |
| `log_retention_days` | `int` | `365` | — | Days to keep request logs in SQLite (`0` disables automatic pruning and retains logs indefinitely). Hot-reloadable. |
| `verbose_logging` | `bool` | `false` | — | Emit detailed routing and request debug logs to stderr and `~/.lapwing/gateway.log`. Hot-reloadable. |
| `telemetry_enabled` | `bool` | `true` | `DO_NOT_TRACK=1` / `LAPWING_TELEMETRY=0` | Enable or disable optional anonymous product telemetry. Environment opt-out variables take precedence. |

---

## Running as a Background Service

Lapwing handles `SIGINT` and `SIGTERM` gracefully (within 5 seconds it flushes SQLite, closes telemetry, and restores taken-over agent configs). You can also trigger a graceful stop over localhost via `POST http://127.0.0.1:8399/api/gateway/stop`.

### Option A: `systemd` User Service (Recommended for Linux)

Install the binary to `/usr/local/bin/lapwing`, then create `~/.config/systemd/user/lapwing.service`:

```ini
[Unit]
Description=Lapwing Local Multi-Protocol AI Gateway
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=/usr/local/bin/lapwing
Restart=on-failure
RestartSec=3
KillSignal=SIGTERM
TimeoutStopSec=10
# Optional environment overrides:
# Environment=GATEWAY_DATA_DIR=%h/.lapwing
# Environment=DO_NOT_TRACK=1

[Install]
WantedBy=default.target
```

Enable and start the service:

```bash
systemctl --user daemon-reload
systemctl --user enable --now lapwing

# Keep the user service running after SSH logout (optional, requires sudo or polkit)
sudo loginctl enable-linger "$USER"

# Inspect status and logs
systemctl --user status lapwing
journalctl --user -u lapwing -f
```

<details>
<summary><strong>System-wide <code>systemd</code> Service (<code>/etc/systemd/system/lapwing.service</code>)</strong></summary>

If you run Lapwing under a dedicated service user instead of a user session:

```ini
[Unit]
Description=Lapwing Local Multi-Protocol AI Gateway
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=lapwing
Group=lapwing
Environment=GATEWAY_DATA_DIR=/var/lib/lapwing
ExecStart=/usr/local/bin/lapwing
Restart=on-failure
RestartSec=3
KillSignal=SIGTERM
TimeoutStopSec=10

[Install]
WantedBy=multi-user.target
```

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now lapwing
```

</details>

### Option B: Quick Background Session with `tmux`

For ad-hoc remote servers or containers without `systemd`:

```bash
# Start Lapwing in a detached tmux session
tmux new-session -d -s lapwing '/usr/local/bin/lapwing'

# Attach to view live logs (Ctrl+B then D to detach)
tmux attach -t lapwing

# Gracefully stop Lapwing (sends SIGINT/stop via localhost API)
curl -sS -X POST http://127.0.0.1:8399/api/gateway/stop
```

---

## Telemetry & Privacy

Lapwing includes optional anonymous usage telemetry (never prompts, API keys, or Base URLs) that you can inspect live via `GET http://127.0.0.1:8399/api/telemetry/preview` (or dry-run with `LAPWING_TELEMETRY_DEBUG=1`, and rotate your random local UUIDv4 via `POST /api/telemetry/reset-id`).
To disable telemetry completely, set `telemetry_enabled = false` in `~/.lapwing/config.toml` or export `DO_NOT_TRACK=1` / `LAPWING_TELEMETRY=0`.
