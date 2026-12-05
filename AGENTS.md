# AGENTS.md — Guidelines for Coding Agents

This file is the canonical guide for AI coding agents (Codex, Claude Code, OpenCode, Pi, Antigravity CLI, Cursor, etc.) and human contributors working on **Lapwing**.

## Project Overview

**Lapwing** is a lightweight, pure-Go (zero-CGO) local multi-protocol AI gateway and native desktop manager for coding agents (Claude Code, Codex, OpenCode, Pi, Antigravity CLI `agy`, Hermes Agent, and OpenClaw).

- **Binaries**:
  - `cmd/server` — Official headless CLI gateway server (`lapwing`)
  - `cmd/desktop` — Native desktop window + system tray (`lapwing-desktop`, powered by `github.com/egoist/mygo`)
- **Frontend**: `web/` — React 19, TypeScript, Tailwind CSS 4, Vite 8, i18next, embedded into the Go binary via `web/embed.go`
- **Backend packages (`internal/`)**:
  - `adapter/` — Bidirectional protocol translation (OpenAI Chat, OpenAI Responses, Anthropic Messages, Google Gemini Native / Vertex AI), `thoughtSignature` persistence, outbound header sanitization, SSRF-safe media fetching
  - `agent/` — Coding agent CLI detection, non-destructive config patching (JSON/JSONC/TOML/YAML), protocol-matched Direct Mode, `live-first-write` archival, safe restore, running session detection
  - `config/` — Two-tier config store (`config.toml` device preferences + SQLite `gateway.db` secrets SSOT), virtual routing chains (`routes.go`), encrypted backup/restore (`backup.go`, PBKDF2-SHA256 + AES-256-GCM)
  - `router/` — Session-fingerprint sticky affinity, smart `auto` pool scoring, custom priority/round-robin route chains, automatic `429`/error failover
  - `server/` — HTTP API handlers, SSE streaming, localhost admin guard, CORS enforcement, SemVer update check
  - `metrics/` — Pure-Go SQLite (`modernc.org/sqlite`, WAL mode) request analytics, TTFT/TPS, cache hit rate, read-only local CLI session log sync
  - `cloud/` — Optional FreeLLM account sync and `lapwing://v1/import` deep-link import handler
  - `gateway/` — Gateway startup lifecycle and safe port reclaim
  - `eventbus/` & `trace/` — Internal event bus and optional tracing utilities

## Architectural Invariants (Must Never Be Violated)

1. **Zero plaintext secrets in `config.toml` or Git**:
   - Provider API keys, GCP Service Account JSON, and gateway master keys must live strictly in SQLite (`~/.lapwing/gateway.db`, `0600` permissions), never written back to `config.toml`.
   - Never commit real API keys, project IDs, personal home paths, or `.db` files.
2. **Official APIs only & passive health tracking**:
   - Lapwing only talks to documented official/third-party API endpoints with user-owned credentials. Never add consumer-subscription OAuth hijacking or reverse-proxying.
   - Never add background timers that poll upstream inference endpoints for health checks; update health passively from real traffic or on explicit manual Test actions.
3. **Fail-closed, non-destructive agent config writes**:
   - Always validate existing agent config files before writing; fail closed on malformed files without mutating them.
   - Archive the untouched original file on first write (`live-first-write`) and patch only connection-related fields so user plugins, hooks, MCP entries, and comments remain intact.
4. **Localhost-first security boundaries**:
   - Admin, backup, config-write, and agent-control endpoints must stay protected by the localhost/auth guard.
   - Deep-link (`lapwing://v1/import`) imports must require explicit local confirmation, validate HTTP(S) URLs strictly, never echo secrets back to the UI, and never overwrite or inherit an existing provider's key.
   - Do not break SSRF protections on remote media URL fetching or outbound header sanitization.
5. **Test isolation**:
   - Tests touching configs, SQLite, or agent files must isolate paths via `t.TempDir()`, `GATEWAY_DATA_DIR`, `HOME`, and `XDG_CONFIG_HOME`. Never read or mutate the developer's real home configs.
   - Unit tests must never make live upstream LLM calls unless gated behind `LIVE_PROVIDER_TESTS=1`.
6. **Bilingual i18n parity**:
   - Any UI copy addition or change must update both `web/src/i18n/locales/en.json` and `web/src/i18n/locales/zh.json` (and `cmd/desktop/locales.json` for tray strings), verified by `npm run check:i18n`.

## Build & Verification Commands

Before finishing any change or opening a PR, run:

```bash
# Frontend i18n parity + TypeScript + production bundle
cd web && npm run check:i18n && npm run build && cd ..

# Backend unit tests with race detector
go test -race ./internal/...
```

Useful local targets (see `Makefile`):
- `make desktop` / `make run-desktop` — Build and launch the native desktop app
- `make build` / `make run` — Build and launch the headless CLI server
- `make dev` — Run backend + Vite HMR dev server (`:5173` proxied to `:8399`)
- `./scripts/build_all.sh` — Build macOS Universal, Windows, and Linux release packages locally
