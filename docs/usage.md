# Lapwing Usage Guide

Lapwing is a local AI gateway that sits between your coding agents and your model providers. You connect your own provider accounts once, point your agents at Lapwing, and it translates protocols, routes requests, and fails over when a provider hits its limits — all on your own machine at `127.0.0.1:8399`.

New here? Start with the [Installation Guide](install.md). Running the headless CLI on a server? See the [Headless CLI Configuration Guide](cli-guide.md) for flags, environment variables, the HTTP API, and systemd units.

**简体中文**: [使用指南（中文）](usage.zh.md)

## How it fits together

```
Claude Code / Codex / OpenCode / Pi / agy / Hermes / OpenClaw
                          │
                          ▼
              Lapwing gateway (127.0.0.1:8399)
        protocol translation · routing · failover
                          │
                          ▼
   Vertex AI · AI Studio · Anthropic · OpenAI · OpenAI-compatible
```

Your agents keep their own interfaces; Lapwing rewrites their connection settings (safely, see Step 3) so their model traffic flows through the gateway, where cross-protocol translation happens — for example, using Gemini or DeepSeek models inside Claude Code, or Claude models inside Codex.

## Step 1 — Add a provider

Open Lapwing (desktop app window, or `http://127.0.0.1:8399` for the CLI) and add at least one provider with **your own** API key or credentials. Lapwing supports five adapter types:

| Adapter | Typical use |
|---|---|
| Google Cloud Vertex AI | GCP credits, enterprise quotas; API key, Service Account JSON, or local `gcloud` ADC |
| Google AI Studio | Gemini API free tier and Google AI Pro / Ultra monthly API credits |
| Anthropic Messages | Anthropic API and Anthropic-compatible endpoints |
| OpenAI Responses | OpenAI API and `/v1/responses`-compatible endpoints |
| OpenAI Compatible | OpenRouter, NVIDIA NIM, DeepSeek, Groq, Cerebras, Mistral, Together, SiliconFlow, Ollama, LM Studio, and any OpenAI-compatible URL |

**Starting at $0:** create a free Google AI Studio key, or add an OpenAI-compatible provider pointing at OpenRouter's free models (IDs ending in `:free`) or NVIDIA's free model APIs. Google AI Pro / Ultra subscribers can also claim monthly developer credits for both Vertex AI and AI Studio — the README's [Providers section](../README.md#supported-providers) walks through claiming them.

API keys are stored only in the local SQLite database (`~/.lapwing/gateway.db`, file permission `0600`) — never in plaintext config files.

## Step 2 — Test the provider and load its models

Use the provider's **Test** action in the dashboard to run a one-off connectivity probe and fetch its model list. Lapwing never polls providers in the background — health is learned from your real traffic and from tests you trigger, which keeps you clear of vendor anti-bot systems.

## Step 3 — Connect your coding agents

In the dashboard's **Agents** page, Lapwing detects installed agents (Claude Code, Codex, OpenCode, Pi, Antigravity CLI, Hermes Agent, OpenClaw) and offers two modes:

- **Take over (Gateway Mode)** — the agent's config is patched to talk to the local gateway, so it can use any connected provider and protocol. Patching is non-destructive: only connection fields change; your plugins, hooks, MCP servers, and comments stay untouched, and the untouched original is archived before the first write.
- **Protocol-Matched Direct Mode** — when an upstream natively speaks the agent's own protocol, the agent connects to that provider directly, bypassing the gateway.

**Restore** returns an agent to its archived original configuration at any time. You can mix modes per agent.

## Step 4 — (Optional) Build routing chains

Routing chains give you virtual model IDs — for example `coding-primary` — backed by an ordered list of real providers/models:

- **Priority failover**: requests try the first target; on a `429` or upstream error they move to the next.
- **Round-robin**: requests balance across targets.
- **Smart auto pool**: Lapwing scores available targets and picks for you.

Chains appear as models in `/v1/models`, so any agent or tool can select them like a normal model. Combined with **prompt-cache sticky affinity** (sessions are fingerprinted so follow-up requests stick to the same upstream and keep prompt caches warm), chains are how you ride out one provider's quota exhaustion without touching your agents.

## Day-to-day use

- **Overview** — traffic, cache hit rate, connected agents, and active providers at a glance.
- **Usage analytics** — token consumption, time-to-first-token, throughput, and per-request logs for debugging.
- **Tray / menu bar** (desktop) — the gateway keeps running in the background; open the dashboard from the tray icon.
- **Updates** — the app surfaces update notices; installing an update never touches your data (see the Installation Guide, §6).

## Your data

Everything lives locally under `~/.lapwing/` (Windows: `%USERPROFILE%\.lapwing\`):

- `gateway.db` — providers, API keys, routing, and metrics (SQLite, `0600`).
- `config.toml` — device preferences only; never contains plaintext secrets.
- `backups/` — archived original agent configs and database snapshots.

To move machines, export a password-encrypted `.lapwing-backup` file (PBKDF2-SHA256 + AES-256-GCM) from the dashboard and import it on the new machine — the import previews changes before applying and never overwrites an existing provider's key silently.

## Safety model

- The gateway listens on **localhost only**; admin and config endpoints sit behind the localhost/auth guard.
- Requests go **only** to the providers you configured, with your own keys. Lapwing does not relay traffic through third-party servers and never reverse-proxies consumer subscriptions (Claude Pro/Max, ChatGPT Plus/Pro, Copilot) — only documented official APIs.
- There is **no background health polling** of upstream inference endpoints.
