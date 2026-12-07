<div align="center">

<img src="web/public/icon.png" width="96" alt="Lapwing" />

# Lapwing

### The Local Multi-Protocol AI Gateway & Unified Manager for Coding Agents

**Run Claude Code, Codex, OpenCode, Pi, Antigravity CLI, Hermes Agent, and OpenClaw on any model**<br>
with lossless cross-protocol translation, custom routing chains, prompt-cache sticky affinity, automatic failover, and one-click takeover & safe restore.

[![Release](https://img.shields.io/github/v/release/open-free-llm-api/lapwing?color=6d28d9&label=release)](https://github.com/open-free-llm-api/lapwing/releases)
[![Downloads](https://img.shields.io/github/downloads/open-free-llm-api/lapwing/total?color=10b981&label=downloads)](https://github.com/open-free-llm-api/lapwing/releases)
[![Platform](https://img.shields.io/badge/platform-macOS%20%7C%20Windows%20%7C%20Linux-111111)](https://github.com/open-free-llm-api/lapwing/releases)
[![Go](https://img.shields.io/badge/Go-1.27+-00ADD8?logo=go&logoColor=white)](go.mod)
[![React](https://img.shields.io/badge/React%2019-TypeScript-61DAFB?logo=react&logoColor=black)](web/package.json)
[![License](https://img.shields.io/badge/license-MIT-111111)](LICENSE)

**English** · [简体中文](README_ZH.md)

**[Why Lapwing?](#why-lapwing) · [Screenshots](#screenshots) · [Providers](#supported-providers) · [Download](#download--installation) · [Compare](#how-lapwing-compares) · [FAQ](#faq)**

</div>

---

## Why Lapwing?

Every coding agent stores its models, API keys, and base URLs in its own format (JSON, JSONC, TOML, YAML) and speaks its own wire protocol (OpenAI Chat, OpenAI Responses, Anthropic Messages, or Gemini Native). Switching providers, using Gemini or DeepSeek inside Claude Code, or recovering from `429` rate limits usually means hand-editing config files across every CLI.

**Lapwing** puts a lightweight, single-binary local gateway (`127.0.0.1:8399`) and native desktop dashboard between your coding agents and your model providers:

- **One App, Seven Coding Agents** — Manage **Claude Code, Codex, OpenCode, Pi, Antigravity CLI (`agy`), Hermes Agent, and OpenClaw** from one place. Non-destructive patching preserves your plugins, hooks, MCP servers, and comments, archives originals before the first write, and restores cleanly on exit.
- **Gateway Routing or Direct Mode — Your Choice** — Route cross-protocol models (e.g., Gemini or DeepSeek in Claude Code, Claude in Codex) through the local gateway, or switch to **Protocol-Matched Direct Mode** to bypass the proxy whenever an upstream natively speaks the agent's protocol.
- **Lossless Cross-Protocol Translation** — Bidirectional translation across OpenAI Chat, OpenAI Responses, Anthropic Messages, and Gemini Native—preserving multi-turn tool calls, Gemini `thoughtSignature` caches, reasoning/thinking streams, and JSON schemas.
- **Custom Routing Chains & Smart Auto Pool** — Define virtual model IDs (like `coding-primary` or `fast-free`) with ordered priority failover or round-robin balancing. Enabled routes appear directly in `/v1/models` so any IDE or CLI can select them.
- **Prompt-Cache Sticky Affinity & Smart Failover** — Fingerprints sessions (system prompt + first user message) to keep prompt caches warm on the same upstream, and fails over cleanly on `429` or upstream errors.
- **Native Desktop + Official Headless CLI** — Pure-Go, zero-CGO single binary with an embedded React dashboard. Ships both a native desktop window + system tray (`lapwing-desktop`) and an official headless CLI server (`lapwing`) for Linux servers, SSH, and containers.
- **Official APIs Only — No Subscription-Proxying Ban Risk** — Lapwing strictly uses your own official/third-party API keys (and official GCP ADC / Service Account auth) over documented API endpoints. It **never** hijacks or reverse-proxies consumer subscriptions (Claude Pro/Max, ChatGPT Plus/Pro, Copilot), routes all traffic directly from your own machine with no shared-IP relay, and runs **zero background health polling** that could trigger vendor anti-bot bans.
- **Local-First Security & Privacy** — All API keys live strictly in your local SQLite database (`~/.lapwing/gateway.db`, zero plaintext secrets in `config.toml`), with password-encrypted `.lapwing-backup` exports (PBKDF2-SHA256 + AES-256-GCM).

---

## Screenshots

<table>
<tr>
<td align="center" width="50%">
  <img src="assets/screenshots/overview-en.png" alt="Lapwing Overview Dashboard: KPI cards, 24h traffic trend, connected agents, and active upstreams" width="440"><br>
  <strong>Overview Dashboard</strong> — Traffic, Cache Hit Rate &amp; Connected Agents
</td>
<td align="center" width="50%">
  <img src="assets/screenshots/routes-en.png" alt="Lapwing Routing Chains: smart auto pool and custom priority failover chains" width="440"><br>
  <strong>Routing Chains</strong> — Smart Auto Pool &amp; Priority Failover
</td>
</tr>
<tr>
<td align="center" width="50%">
  <img src="assets/screenshots/agents-en.png" alt="Lapwing Agent Integrations: one-click takeover, direct mode, and safe restore for 7 coding agents" width="440"><br>
  <strong>Agent Integrations</strong> — One-Click Takeover &amp; Direct Mode
</td>
<td align="center" width="50%">
  <img src="assets/screenshots/usage-en.png" alt="Lapwing Usage Analytics: hourly token consumption, TTFT, throughput speed, and request logs" width="440"><br>
  <strong>Usage Analytics</strong> — Token Trends, TTFT, Speed &amp; Request Logs
</td>
</tr>
</table>

---

## Supported Agents

| Agent | Native Protocol | Config Takeover & Restore | Protocol-Matched Direct | Local Session Sync |
| :--- | :--- | :---: | :---: | :---: |
| **Claude Code** | Anthropic Messages (`/v1/messages`) | Yes | Yes | Yes |
| **Codex** | OpenAI Responses (`/v1/responses`) | Yes | Yes | Yes |
| **OpenCode** | OpenAI Compatible (`/v1/chat/completions`) | Yes | Yes | Yes |
| **Pi** | OpenAI / Responses / Anthropic | Yes | Yes | Yes |
| **Antigravity CLI (`agy`)** | Gemini / Vertex AI (`/v1beta/models`) | Official OAuth / Key Config | Yes | Yes |
| **Hermes Agent** | OpenAI / Anthropic | Yes | Yes | — |
| **OpenClaw** | OpenAI / Anthropic | Yes | Yes | — |

---

## Supported Providers

Lapwing supports 5 upstream adapter types, letting you combine official pay-as-you-go APIs, free-tier pools, and local models in one gateway:

| Adapter Type | Auth Methods | Supported Services & Examples |
| :--- | :--- | :--- |
| **Google Cloud Vertex AI** (`gcp_vertex_ai`) | API Key · Service Account JSON · Local `gcloud` ADC | Google Cloud Vertex AI (works with GCP credits & enterprise quotas) |
| **Google AI Studio** (`google_ai_studio`) | API Key | Google AI Studio (free tier & Google AI Pro / Ultra monthly API credits) |
| **Anthropic Messages** (`anthropic_messages`) | API Key | Anthropic API & any Anthropic-compatible endpoint |
| **OpenAI Responses** (`openai_responses`) | API Key | OpenAI API & `/v1/responses`-compatible endpoints |
| **OpenAI Compatible** (`openai_compatible`) | API Key · None (local) | OpenRouter, DeepSeek, NVIDIA NIM, Groq, Cerebras, Mistral, Together, SiliconFlow, Ollama, LM Studio & any OpenAI-compatible URL |

> [!TIP]
> **Google AI Pro & Ultra Subscribers: Claim Official Credits for Both Google Cloud & Google AI Studio (Zero Ban Risk)**
>
> Personal subscribers on [Google AI Pro / Google AI Ultra](https://one.google.com/about/google-ai-plans/) unlock recurring monthly developer credits (**\$10/mo** on AI Pro, **\$40/mo** on AI Ultra 5x, **\$100/mo** on AI Ultra 20x; monthly grants typically remain valid for 12 months—check official pages for current regional terms). You can claim and use them across **two separate channels** in Lapwing:
>
> 1. **Google Cloud Credits → Lapwing `Google Vertex AI` (`gcp_vertex_ai`)**
>    - **Monthly subscriber credits**: Sign in to [Google Developer Program — My Benefits](https://developers.google.com/program/my-benefits) with the same `@gmail.com` account holding your AI Pro / Ultra plan, claim your monthly Google Cloud credits, and link them to your Cloud Billing account (enable auto-apply for future months).
>    - **New-account bonus**: First-time GCP users can also claim the [Google Cloud Free Trial](https://cloud.google.com/free) (\$300 credit for 90 days) for Vertex AI.
>    - **Connect in Lapwing**: Open the [Google Cloud Vertex AI Console](https://console.cloud.google.com/vertex-ai), then add a **`Google Vertex AI`** provider in Lapwing using an API Key, Service Account JSON, or local `gcloud` ADC.
>
> 2. **Google AI Studio Credits → Lapwing `Google AI Studio` (`google_ai_studio`)**
>    - **Claim in AI Studio**: Sign in to [Google AI Studio](https://aistudio.google.com/) with your subscription account, open **Billing** (or click **"Claim free API credits"** in the sidebar) to connect your Cloud Billing account and apply your monthly Gemini API credits (see the [Gemini API Billing Guide](https://ai.google.dev/gemini-api/docs/billing); activating prepaid billing typically requires a minimum \$5 deposit, and usage draws from credits first). AI Studio also offers a free tier with no card required.
>    - **Connect in Lapwing**: Create an API key on [Google AI Studio API Keys](https://aistudio.google.com/apikey) and add a **`Google AI Studio`** provider in Lapwing—then use both official credit pools safely across **Claude Code, Codex, OpenCode, and Pi**.

---

## Download & Installation

### Prebuilt Releases (Recommended)

All prebuilt desktop packages and headless CLI binaries are published automatically on **[GitHub Releases](https://github.com/open-free-llm-api/lapwing/releases/latest)** (including [`checksums.sha256`](https://github.com/open-free-llm-api/lapwing/releases/latest/download/checksums.sha256)).

| Platform | Desktop App (Window + System Tray) | Headless CLI Server |
| :--- | :--- | :--- |
| **macOS** (Apple Silicon & Intel Universal) | [`lapwing-desktop-macos.zip`](https://github.com/open-free-llm-api/lapwing/releases/latest/download/lapwing-desktop-macos.zip) | [`lapwing-cli-macos-arm64`](https://github.com/open-free-llm-api/lapwing/releases/latest/download/lapwing-cli-macos-arm64) (M1–M4)<br>[`lapwing-cli-macos-intel`](https://github.com/open-free-llm-api/lapwing/releases/latest/download/lapwing-cli-macos-intel) (Intel) |
| **Windows** (`x86_64`) | [`lapwing-desktop-windows-x64.zip`](https://github.com/open-free-llm-api/lapwing/releases/latest/download/lapwing-desktop-windows-x64.zip) | [`lapwing-cli-windows-x64.exe`](https://github.com/open-free-llm-api/lapwing/releases/latest/download/lapwing-cli-windows-x64.exe) |
| **Linux** (`x86_64`) | [`lapwing-desktop-linux-x64.tar.gz`](https://github.com/open-free-llm-api/lapwing/releases/latest/download/lapwing-desktop-linux-x64.tar.gz) | [`lapwing-cli-linux-x64`](https://github.com/open-free-llm-api/lapwing/releases/latest/download/lapwing-cli-linux-x64) |

#### macOS

1. Download [`lapwing-desktop-macos.zip`](https://github.com/open-free-llm-api/lapwing/releases/latest/download/lapwing-desktop-macos.zip) (Universal binary supporting both Apple Silicon and Intel Macs).
2. Unzip and move `Lapwing.app` into `/Applications`.
3. **Remove the macOS Gatekeeper quarantine flag before first launch** (required because open-source builds are ad-hoc signed and not yet Apple-notarized):

```bash
xattr -dr com.apple.quarantine /Applications/Lapwing.app
```

> **Headless CLI on macOS**:
> ```bash
> # Apple Silicon (replace arm64 with amd64 on Intel Macs)
> curl -fSL -o lapwing https://github.com/open-free-llm-api/lapwing/releases/latest/download/lapwing-cli-macos-arm64
> chmod +x lapwing
> xattr -d com.apple.quarantine ./lapwing 2>/dev/null || true
> ./lapwing
> ```

#### Windows

1. Download [`lapwing-desktop-windows-x64.zip`](https://github.com/open-free-llm-api/lapwing/releases/latest/download/lapwing-desktop-windows-x64.zip).
2. Extract the archive and double-click `Lapwing.exe`.
3. If Windows SmartScreen warns about an unrecognized app, click **More info** → **Run anyway**.

> **Headless CLI on Windows**: Download [`lapwing-cli-windows-x64.exe`](https://github.com/open-free-llm-api/lapwing/releases/latest/download/lapwing-cli-windows-x64.exe) and run `.\lapwing-cli-windows-x64.exe` in PowerShell or Terminal.

#### Linux

**Desktop App** (installs `/usr/local/bin/lapwing`, app icon, `.desktop` entry, and `lapwing://` URL handler):

```bash
curl -fSL -o lapwing-desktop-linux-x64.tar.gz https://github.com/open-free-llm-api/lapwing/releases/latest/download/lapwing-desktop-linux-x64.tar.gz
mkdir -p lapwing-linux && tar -xzf lapwing-desktop-linux-x64.tar.gz -C lapwing-linux
cd lapwing-linux && ./install.sh
```

**Headless CLI** (for servers, SSH, or containers):

```bash
curl -fSL -o lapwing https://github.com/open-free-llm-api/lapwing/releases/latest/download/lapwing-cli-linux-x64
chmod +x lapwing
./lapwing
```

See the **[Headless CLI Configuration Guide](docs/cli-guide.md)** for SSH dashboard tunneling, `curl`/HTTP API setup, encrypted backup migration, and `systemd` service units.

<details>
<summary><strong>Verify Download Integrity (SHA256, Optional)</strong></summary>

```bash
curl -fSL -o checksums.sha256 https://github.com/open-free-llm-api/lapwing/releases/latest/download/checksums.sha256
# macOS
shasum -a 256 -c checksums.sha256 --ignore-missing
# Linux
sha256sum -c checksums.sha256 --ignore-missing
```

</details>

### Build from Source

**Prerequisites**: [Go](go.mod) (`1.27+`, matching `go.mod`) and [Node.js](https://nodejs.org/) (`20+`).

```bash
# 1. Clone and install frontend dependencies
git clone https://github.com/open-free-llm-api/lapwing.git
cd lapwing
cd web && npm ci && cd ..

# 2. Desktop App (builds frontend + native desktop binary -> bin/lapwing-desktop)
make desktop
make run-desktop

# 3. Headless CLI Server (builds frontend + CLI binary -> bin/lapwing)
make build
make run

# 4. Dev Mode (Vite HMR on :5173 proxied to :8399) & Tests
make dev
go test -race ./internal/...
```

---

## Features

### Multi-Protocol Gateway & Upstream Adapters
- **4 Inbound Protocols**: OpenAI Chat Completions, OpenAI Responses, Anthropic Messages (including `count_tokens`), and Google Gemini Native (`generateContent` & `streamGenerateContent`).
- **5 Upstream Adapter Types**: `openai_compatible`, `openai_responses`, `anthropic_messages`, `google_ai_studio`, and `gcp_vertex_ai` (supporting API Keys, Service Account JSON JWT, and automatic local `gcloud` ADC discovery).
- **Zero-Loss Edge Handling**: Preserves tool calls, reasoning streams, prompt caching metadata, and Gemini `thoughtSignature` across multi-turn agent loops, plus SSE keep-alive heartbeats and SSRF-safe media handling.

### Routing Chains, Sticky Affinity & Failover
- **Virtual Route IDs**: Create reusable chains (e.g., `coding-primary`, `fast-free`) with `priority` failover or `round_robin` balancing across any combination of providers and models.
- **Smart `auto` Pool**: Dynamically scores active upstreams by session affinity, quota headroom, latency, and cooldown state.
- **Explicit Pinning (`provider/model`)**: Target any upstream directly with syntax like `gcp/gemini-2.5-pro` or `deepseek/deepseek-reasoner`.
- **Cache-Friendly Sticky Routing**: Keeps multi-turn conversations anchored to the same upstream to protect prompt-cache hit rates, failing over automatically on `429` or upstream errors.

### Agent Takeover, Direct Mode & Safe Restore
- **Surgical Config Patching**: Updates only connection fields (endpoint, key, model) while keeping existing plugins, hooks, comments, and unrelated settings intact.
- **First-Write Safety Archive**: Automatically snapshots each agent's untouched original config before the first modification, with one-click restore and clean restore on shutdown.
- **Running Session Awareness**: Detects active CLI sessions and reminds you when an agent needs a restart to pick up config changes.

### Observability & Usage Analytics
- **Unified Local Metrics**: Tracks requests, input/output tokens, cached tokens & cache hit rate, TTFT, generation speed (tok/s), and success rate per agent, provider, and model.
- **Local Session Log Sync**: Reads local session logs from supported CLIs in read-only mode so your dashboard reflects full usage even when agents run in Direct Mode.
- **Built-in Playground & Probe**: Test chat/responses endpoints, inspect streaming output, and verify provider model health without leaving the app.

### Security, Encrypted Backups & Integrations
- **Two-Tier Local Storage**: Non-sensitive device preferences stay in `config.toml`; provider credentials and gateway keys are isolated in `~/.lapwing/gateway.db` (pure-Go SQLite, WAL mode, `0600` permissions).
- **Encrypted Backup & Restore**: Export and migrate your full setup as a password-protected `.lapwing-backup` archive (PBKDF2-SHA256 + AES-256-GCM) with pre-import preview.
- **Deep Link Import (`lapwing://v1/import`)**: Any website can trigger a local-confirmation one-click provider import into Lapwing, creating a locally managed offline provider without echoing or inheriting existing keys.
- **Optional FreeLLM Account Sync**: Lapwing runs 100% offline with zero account required. Optionally, sign in from the bottom-left sidebar to import selected keys from your FreeLLM Vault or claim a provider directory snapshot; auto-sync is off by default and signing out never removes local providers.

<details>
<summary><strong>Deep Link Parameter Spec (for site integrators)</strong></summary>

Open `lapwing://v1/import` with `URLSearchParams`-encoded query parameters: `name`, `provider_type` (default `openai_chat`), `base_url` (valid HTTP(S) URL without embedded credentials, query string, or fragment), comma-separated `models`, and optional `api_key` (`apiKey`). Links carrying an `api_key` are sensitive—generate them only on explicit user action and never publish, log, or track them (URL encoding is not encryption).

</details>

---

## API Endpoints

Default local listen address: `http://127.0.0.1:8399`

| Endpoint | Protocol | Description |
| :--- | :--- | :--- |
| `POST /v1/chat/completions` | OpenAI Chat | Streaming & non-streaming chat completions |
| `POST /v1/responses` | OpenAI Responses | Streaming & non-streaming Responses API |
| `POST /v1/messages` | Anthropic Messages | Messages API (`POST /v1/messages/count_tokens` supported) |
| `POST /v1beta/models/{model}:generateContent` | Gemini Native | Standard & `:streamGenerateContent?alt=sse` |
| `GET /v1/models` | OpenAI Models | Aggregated active models & enabled virtual routes |

---

## How Lapwing Compares

Lapwing shares the same coding-agent ecosystem as [CC Switch](https://github.com/farion1231/cc-switch) and [Magpie](https://github.com/yetone/magpie), but each tool optimizes for a different workflow. Rather than trying to replace all of them, Lapwing focuses on being a minimal, rock-solid local API gateway:

| Project | Primary Focus | Best Choice If You Want… |
| :--- | :--- | :--- |
| **[CC Switch](https://github.com/farion1231/cc-switch)** | All-in-one Agent config & ecosystem manager | Centralized management for **MCP servers, Skills, Prompts, session reading view, and subscription balance tracking** across 12+ tools. |
| **[Magpie](https://github.com/yetone/magpie)** | Multi-subscription account pool & privacy gateway | Pooling multiple paid subscriptions (**ChatGPT Pro, Claude Max, Copilot, Coding Plans**) across agents, plus built-in **local prompt secret masking**. |
| **[Lapwing](https://github.com/open-free-llm-api/lapwing)** | Lightweight pure-Go multi-protocol API gateway | A fast, single-binary (**zero-CGO**) gateway built strictly for **official & free-tier API keys**—avoiding subscription-proxying ToS/ban risks while focusing on lossless 4-protocol translation (including Gemini `thoughtSignature`), **prompt-cache sticky affinity**, custom **failover routing chains**, and both a **native desktop app + official headless CLI**. |

---

## FAQ

<details>
<summary><strong>macOS says "Lapwing is damaged and can't be opened" or "cannot be verified" — how do I fix it?</strong></summary>

This is macOS Gatekeeper blocking apps downloaded from the internet that are ad-hoc signed without a paid Apple Developer notarization certificate—the file is **not** damaged.

After moving `Lapwing.app` to `/Applications`, clear the quarantine attribute in Terminal:

```bash
xattr -dr com.apple.quarantine /Applications/Lapwing.app
```

If you haven't moved it out of Downloads yet, run `xattr -dr com.apple.quarantine ~/Downloads/Lapwing.app` instead. For the headless CLI binary, run:

```bash
chmod +x ./lapwing-cli-macos-arm64
xattr -d com.apple.quarantine ./lapwing-cli-macos-arm64
```

You can always verify the downloaded file against `checksums.sha256` on the [Releases](https://github.com/open-free-llm-api/lapwing/releases/latest) page or build directly from source with `make desktop`.

</details>

<details>
<summary><strong>Windows shows a SmartScreen warning, or Linux says "Permission denied"</strong></summary>

- **Windows**: Because the open-source executable does not carry a commercial EV code-signing certificate yet, Microsoft Defender SmartScreen may show a warning on first run. Click **More info** → **Run anyway**, or verify the binary hash against `checksums.sha256`.
- **Linux**: Downloaded binaries need execute permission (`chmod +x ./lapwing-cli-linux-x64`). For the desktop archive (`lapwing-desktop-linux-x64.tar.gz`), extract it and run `./install.sh` to install the binary, icon, desktop entry, and `lapwing://` protocol handler.

</details>

<details>
<summary><strong>Will using Lapwing get my account banned?</strong></summary>

Lapwing is designed from day one to avoid the two most common causes of vendor bans:

1. **No consumer-subscription reverse proxying**: Lapwing only calls documented, official API endpoints using your own API keys (or official GCP ADC / Service Account credentials). It does **not** extract, share, or reverse-proxy consumer subscription tokens (such as Claude Pro/Max, ChatGPT Plus/Pro, or GitHub Copilot) outside their official clients.
2. **Direct from your machine & no background polling**: Every request goes directly from your own local IP to the upstream API (never through a shared relay IP pool), and Lapwing uses passive health tracking with **zero background probing timers**—it only probes a model when you explicitly click Test.

As long as you follow each upstream provider's standard API terms of service, Lapwing adds no extra ban risk compared to calling the provider's API directly.

</details>

<details>
<summary><strong>Will taking over an agent overwrite my plugins, hooks, MCP servers, or comments?</strong></summary>

No. Lapwing performs non-destructive, field-level patching and only updates the connection fields needed for routing (endpoint, API key, and model). Before modifying any agent config file for the first time, Lapwing archives a pristine copy locally so you can restore your original setup cleanly at any time—and quitting the gateway restores taken-over configs automatically.

</details>

<details>
<summary><strong>Can I use Gemini, DeepSeek, or OpenRouter models inside Claude Code or Codex?</strong></summary>

Yes. Keep the agent in **Gateway Mode** (pointing to `http://127.0.0.1:8399`), select any model or custom routing chain (such as `coding-primary` or `gcp/gemini-2.5-pro`), and Lapwing automatically translates between Anthropic Messages, OpenAI Responses, OpenAI Chat, and Gemini Native—including multi-turn tool calls and reasoning/thought signatures.

</details>

<details>
<summary><strong>When should I use Direct Mode vs. Local Gateway Mode?</strong></summary>

- **Local Gateway Mode**: Best when you want cross-protocol models, custom failover chains (`coding-primary`), automatic `429` fallback, prompt-cache sticky affinity, or real-time request logs.
- **Protocol-Matched Direct Mode**: Best when your chosen upstream already natively speaks the agent's protocol and you want the CLI to talk directly to the upstream with zero local proxy hop.

</details>

<details>
<summary><strong>Where are my API keys and usage data stored? Is anything sent to the cloud?</strong></summary>

By default, everything stays 100% on your machine under `~/.lapwing/` (or the directory set by `GATEWAY_DATA_DIR`):
- `gateway.db` (SQLite): provider credentials, routing metadata, and local request metrics
- `config.toml`: non-sensitive device settings (port, affinity policy, retention days)
- `backups/`: automatic original config archives and DB snapshots

Inference requests always go directly from your machine to your configured upstream providers. Cloud sign-in (FreeLLM) is completely optional and never required. Optional anonymous usage telemetry (never prompts, API keys, or Base URLs) can be disabled in **Settings → Anonymous Telemetry** or via `DO_NOT_TRACK=1` / `LAPWING_TELEMETRY=0`.

</details>

<details>
<summary><strong>Does switching providers or failover break prompt caching?</strong></summary>

Lapwing defaults to **Sticky Affinity** (`affinity_policy = "sticky"`), which hashes your session fingerprint (system prompt + initial context) to keep consecutive turns pinned to the same upstream provider. It only switches upstreams if the pinned provider hits a `429` rate limit or fails, maximizing cache hit rates while still protecting reliability.

</details>

<details>
<summary><strong>Can I run Lapwing on a headless Linux server or over SSH?</strong></summary>

Yes. Alongside the native desktop app (`lapwing-desktop`), Lapwing ships an official single-binary headless CLI server (`lapwing`) for macOS, Linux, and Windows. It embeds the exact same web dashboard, API gateway, and agent tooling without requiring a desktop GUI—see the [Headless CLI Configuration Guide](docs/cli-guide.md) for setup details.

</details>

---

## Tech Stack

| Layer | Technology |
| :--- | :--- |
| **Gateway & CLI** | Go 1.27+ (`net/http`, zero-CGO single binary, `embed.FS`) |
| **Native Desktop & Tray** | [`mygo`](https://github.com/egoist/mygo) (native OS WebView + system tray, no Electron) |
| **Storage & Metrics** | Pure-Go SQLite ([`modernc.org/sqlite`](https://pkg.go.dev/modernc.org/sqlite), WAL mode) · TOML |
| **Web Dashboard** | React 19 · TypeScript · Tailwind CSS 4 · Vite 8 · i18next |
| **Backup Security** | PBKDF2-SHA256 + AES-256-GCM (`.lapwing-backup`) |

---

## Contributing

Issues, bug reports, and pull requests are welcome! See [CONTRIBUTING.md](CONTRIBUTING.md) for development setup and PR guidelines, [AGENTS.md](AGENTS.md) (or [CLAUDE.md](CLAUDE.md)) for AI coding-agent conventions, and [SECURITY.md](SECURITY.md) to report security vulnerabilities privately.

---

## Star History

<a href="https://www.star-history.com/#open-free-llm-api/lapwing&Date">
 <picture>
   <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/svg?repos=open-free-llm-api/lapwing&type=Date&theme=dark" />
   <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/svg?repos=open-free-llm-api/lapwing&type=Date" />
   <img alt="Star History Chart" src="https://api.star-history.com/svg?repos=open-free-llm-api/lapwing&type=Date" />
 </picture>
</a>

---

## License

[MIT](LICENSE)
