# Contributing to Lapwing

> [中文版本](#为-lapwing-做贡献)

Thank you for your interest in contributing to **Lapwing**!

## Before You Start

- **Small bug fixes, docs, and tests**: Feel free to open a Pull Request directly.
- **New features or architectural changes**: Please open an [Issue](https://github.com/open-free-llm-api/lapwing/issues/new/choose) first to discuss the design and scope so your effort aligns with Lapwing's lightweight, local-first philosophy.
- **Security vulnerabilities**: Do **not** open a public issue. Report privately according to [SECURITY.md](SECURITY.md).

## Development Setup

**Prerequisites**:
- [Go](go.mod) (`1.27+`, matching `go.mod`)
- [Node.js](https://nodejs.org/) (`20+`)

```bash
# 1. Fork the repository on GitHub, then clone your fork
git clone https://github.com/<your-username>/lapwing.git
cd lapwing

# 2. Add upstream remote and install frontend dependencies
git remote add upstream https://github.com/open-free-llm-api/lapwing.git
cd web && npm ci && cd ..
```

### Common Commands

```bash
# Development mode (backend on :8399 + Vite HMR on :5173)
make dev

# Build and run native desktop app
make desktop
make run-desktop

# Build and run headless CLI server
make build
make run

# Cross-platform release packaging (macOS Universal, Windows, Linux)
./scripts/build_all.sh
```

## Pull Request Workflow

1. **Sync & create a topic branch** from `main`:
   ```bash
   git fetch upstream
   git checkout -b fix/your-topic upstream/main
   ```
2. **Keep PRs small and focused**: One bug fix or feature per PR; avoid unrelated refactors or formatting churn.
3. **Follow [Conventional Commits](https://www.conventionalcommits.org/)**:
   ```text
   feat(router): add weighted round-robin option
   fix(providers): sync toggle state after healthy model probe
   docs(readme): clarify macOS quarantine command
   test(metrics): cover playground request logging
   ```
4. **Fill out the PR template completely** — including the **Human Note**, summary, related issue (`Fixes #...`), and before/after screenshots for UI changes.

## Pre-PR Verification Checklist

Run the same checks as CI locally before opening your PR:

1. **Frontend i18n parity & production build**:
   ```bash
   cd web && npm run check:i18n && npm run build && cd ..
   ```
2. **Backend unit tests with race detector**:
   ```bash
   go test -race ./internal/...
   ```
3. **Bilingual parity**: Any UI copy change must update both `web/src/i18n/locales/en.json` and `web/src/i18n/locales/zh.json` (plus `cmd/desktop/locales.json` for tray strings).
4. **Test isolation & security hygiene**:
   - Tests touching configs, SQLite, or agent files must isolate paths via `t.TempDir()`, `GATEWAY_DATA_DIR`, `HOME`, and `XDG_CONFIG_HOME`—never touch the developer's real home configs.
   - Never commit real API keys, GCP project IDs, personal home paths, or `.db` files.

## AI-Assisted Contributions

Coding agents are welcome (read [AGENTS.md](AGENTS.md) / [CLAUDE.md](CLAUDE.md) first), **but responsibility stays with you**:

1. **Understand every line**: You must be able to explain every change in your PR.
2. **Verify locally**: Every change must be personally tested—not just assumed to work.
3. **Write the Human Note yourself**: Explain your intent in your own words in the PR template's *Human Note* section. Drive-by, unreviewed AI PRs with no prior discussion may be closed without review.

## Scope & Security Guardrails

To protect users and keep Lapwing safe and compliant, PRs that violate any of the following will be rejected:

- **Official APIs only**: No consumer-subscription OAuth hijacking, cookie scraping, or account-sharing reverse proxies.
- **No unverified third-party relay/affiliate presets**: Built-in presets are limited to official model vendors, cloud platforms, and established multi-model platforms. Any OpenAI / Anthropic / Gemini-compatible service can already be added via Custom Provider.
- **Strict security review on sensitive paths**: Changes touching `.github/workflows/`, release scripts, outbound network endpoints, credential storage (`gateway.db` / `config.toml`), SSRF guards, or agent config writers receive extra scrutiny.

---

# 为 Lapwing 做贡献

感谢你关注并愿意参与 **Lapwing** 的共建！

## 开始之前

- **小幅 Bug 修复、文档勘误、补充测试**：欢迎直接提交 Pull Request。
- **新功能或架构调整**：请先开一个 [Issue](https://github.com/open-free-llm-api/lapwing/issues/new/choose) 讨论方案与边界，避免投入精力后与项目轻量、本地优先的定位冲突。
- **安全漏洞**：请**不要**公开提 Issue，按照 [SECURITY.md](SECURITY.md) 私密上报。

## 本地开发环境

**环境要求**：Go `1.27+`（与 `go.mod` 一致）、Node.js `20+`。

```bash
# 1. 先在 GitHub 上 Fork 本仓库，再克隆你的 Fork
git clone https://github.com/<你的用户名>/lapwing.git
cd lapwing

# 2. 添加上游仓库并安装前端依赖
git remote add upstream https://github.com/open-free-llm-api/lapwing.git
cd web && npm ci && cd ..

# 启动开发模式（后端 :8399 + 前端 Vite 热更新 :5173）
make dev
```

## 提交 PR 流程

1. **从最新 `main` 切出独立分支**（例如 `fix/provider-status`、`feat/new-adapter`）。
2. **保持 PR 小而聚焦**：一个 PR 只解决一件事，避免夹带无关格式化或大范围重构。
3. **遵循 Conventional Commits 规范**：如 `feat(...)`、`fix(...)`、`docs(...)`、`test(...)`、`chore(...)`。
4. **完整填写 PR 模板**：务必用自己的话填写顶部「本人说明」，涉及界面改动请附修改前后截图。

## 提交前必跑检查

```bash
# 1. 前端双语 i18n 一致性检查 + TypeScript & 生产构建
cd web && npm run check:i18n && npm run build && cd ..

# 2. Go 后端全量单测 + 竞态检测
go test -race ./internal/...
```

同时请确认：
- 修改用户可见文案时，同步更新 `web/src/i18n/locales/en.json` 和 `zh.json`（托盘菜单文案同步更新 `cmd/desktop/locales.json`）；
- 所有涉及配置、SQLite 或 Agent 文件的测试均使用 `t.TempDir()` / `GATEWAY_DATA_DIR` / `HOME` 隔离，不读写本机真实配置；
- 绝不包含真实 API Key、GCP 项目 ID、本机绝对路径或 `.db` 数据库文件。

## AI 辅助贡献规范

我们欢迎使用 AI 编程助手参与开发（请先让 Agent 阅读 [AGENTS.md](AGENTS.md) / [CLAUDE.md](CLAUDE.md)），但**提交者需对每一行代码负责**：

1. **读懂每一行改动**并能回答审阅问题；
2. **本人已在本地实际验证通过**，而非仅凭生成结果提交；
3. **亲手填写「本人说明 / Human Note」**；未经讨论、缺乏上下文或明显未经核查的纯 AI 灌水 PR，维护者可直接关闭。

## 准入与安全红线

- **仅支持官方 API 凭据**：不接受消费者订阅反代、OAuth/Cookie 劫持等违反厂商 ToS 的功能；
- **拒绝中转站/返佣预设 PR**：内置预设仅收录官方模型厂商、云平台及主流聚合平台；其他 OpenAI / Anthropic / Gemini 兼容服务用户均可通过「自定义渠道」直接接入；
- **敏感路径从严审查**：涉及 `.github/workflows/`、发布脚本、外发网络请求、凭据存储、SSRF 防护及 Agent 配置文件写入的改动，必须经过维护者逐行安全审阅。
