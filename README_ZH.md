<div align="center">

<img src="web/public/icon.png" width="96" alt="Lapwing" />

# Lapwing

### 为 Coding Agent 打造的本地多协议 AI 网关与统一控制台

**在一个地方统一驱动 Claude Code、Codex、OpenCode、Pi、Antigravity CLI、Hermes Agent 与 OpenClaw**<br>
支持无损跨协议转换、自定义路由链、Prompt 缓存亲缘路由、配额耗尽自动容灾，以及一键接管与安全还原配置。

[![Release](https://img.shields.io/github/v/release/open-free-llm-api/lapwing?color=6d28d9&label=release)](https://github.com/open-free-llm-api/lapwing/releases)
[![Downloads](https://img.shields.io/github/downloads/open-free-llm-api/lapwing/total?color=10b981&label=downloads)](https://github.com/open-free-llm-api/lapwing/releases)
[![Platform](https://img.shields.io/badge/platform-macOS%20%7C%20Windows%20%7C%20Linux-111111)](https://github.com/open-free-llm-api/lapwing/releases)
[![Go](https://img.shields.io/badge/Go-1.27+-00ADD8?logo=go&logoColor=white)](go.mod)
[![React](https://img.shields.io/badge/React%2019-TypeScript-61DAFB?logo=react&logoColor=black)](web/package.json)
[![License](https://img.shields.io/badge/license-MIT-111111)](LICENSE)

[English](README.md) · **简体中文**

**[为什么选择 Lapwing](#为什么选择-lapwing) · [界面预览](#界面预览) · [支持上游](#支持的上游渠道) · [下载与安装](#下载与安装) · [同类对比](#与同类项目的区别) · [常见问题](#常见问题)**

</div>

---

## 为什么选择 Lapwing？

主流 Coding Agent 各自使用不同的配置格式（JSON、JSONC、TOML、YAML）与接口协议（OpenAI Chat、OpenAI Responses、Anthropic Messages、Gemini Native）。想要在 Claude Code 里用 Gemini / DeepSeek、在多个免费与付费上游间自动切换，或者遇到 `429` 限流时无感容灾，往往不得不反复手改配置文件。

**Lapwing** 在本机提供一个轻量、单文件的统一 AI 网关（`127.0.0.1:8399`）与原生桌面控制台：

- **一套工具，统管 7 大 Coding Agent** — 统一接入 **Claude Code、Codex、OpenCode、Pi、Antigravity CLI (`agy`)、Hermes Agent 与 OpenClaw**。非破坏性字段级修改，保留原有插件、Hooks、MCP 与注释，首次修改前自动归档原件，退出网关自动安全还原。
- **网关跨协议路由 & 协议直连自由切换** — 跨协议模型（如在 Claude Code 中使用 Gemini / DeepSeek，在 Codex 中使用 Claude）走本地网关无损转换；当上游与 Agent 协议原生一致时，也可一键切换 **直连模式（Direct Mode）** 零中转直连。
- **无损 4 协议全互通** — 完整打通 OpenAI Chat、OpenAI Responses、Anthropic Messages 与 Gemini Native，精准保留多轮工具调用、Gemini `thoughtSignature` 跨轮签名缓存、思考链（Reasoning）流与复杂 JSON Schema。
- **自定义路由链 & 智能自动池** — 创建 `coding-primary`、`fast-free` 等虚拟路由 ID，支持多上游有序故障转移（Priority Failover）或轮询均衡（Round Robin），并直接暴露到 `/v1/models` 供任意 IDE 与 CLI 选择。
- **Prompt 缓存亲缘路由 & 自动容灾** — 基于系统提示词与首条用户消息指纹维持会话粘性（`sticky`），避免轮询击穿上游缓存；遇到 `429` 或上游异常自动平滑切流。
- **原生桌面端 + 官方无头 CLI 双形态** — 纯 Go 零 CGO 单文件，内嵌 React 控制台；既提供 macOS / Windows / Linux 原生桌面窗口与系统托盘（`lapwing-desktop`），也官方自带无头 CLI 服务端（`lapwing`），适配 Linux 服务器、SSH 与容器环境。
- **纯正规 API 调用，远离订阅反代封号风险** — 只通过官方公开 API 接口调用你自己的正规 / 免费层 API Key（及官方 GCP ADC / Service Account），**绝不逆向或反代 Claude / ChatGPT / Copilot 等个人消费订阅账号**；全部请求由本机直连上游（无共享中转 IP 池），且**不做后台定时探活轮询**，从架构上规避 ToS 违规与风控封号风险。
- **本地优先、密钥物理隔离** — API Key 仅存储在本机 SQLite（`~/.lapwing/gateway.db`，`config.toml` 不含明文密钥），支持密码加密备份与跨机迁移（`.lapwing-backup`，PBKDF2-SHA256 + AES-256-GCM）。

---

## 界面预览

<table>
<tr>
<td align="center" width="50%">
  <img src="assets/screenshots/overview-zh.png" alt="Lapwing 总览仪表盘：核心指标卡片、24 小时流量趋势、已连接 Agents 与活跃上游" width="440"><br>
  <strong>总览仪表盘</strong> — 实时流量、缓存命中率与已连接 Agents
</td>
<td align="center" width="50%">
  <img src="assets/screenshots/routes-zh.png" alt="Lapwing 路由管理：内置智能自动池与自定义多目标优先级回退路由链" width="440"><br>
  <strong>路由管理</strong> — 智能自动池与自定义优先级容灾链
</td>
</tr>
<tr>
<td align="center" width="50%">
  <img src="assets/screenshots/agents-zh.png" alt="Lapwing Agents 集成：7 大 Coding Agent 一键接管、直连模式与安全还原" width="440"><br>
  <strong>Agents 集成</strong> — 一键接管、协议直连与安全还原
</td>
<td align="center" width="50%">
  <img src="assets/screenshots/usage-zh.png" alt="Lapwing 用量统计：按小时 Token 消耗曲线、首字延迟 TTFT、生成速度与请求日志" width="440"><br>
  <strong>用量统计</strong> — Token 趋势、首字延迟、速度与请求明细
</td>
</tr>
</table>

---

## 支持接入的 Agent

| Agent | 原生协议 | 一键接管与安全还原 | 协议一致直连 | 本地会话日志同步 |
| :--- | :--- | :---: | :---: | :---: |
| **Claude Code** | Anthropic Messages (`/v1/messages`) | 支持 | 支持 | 支持 |
| **Codex** | OpenAI Responses (`/v1/responses`) | 支持 | 支持 | 支持 |
| **OpenCode** | OpenAI Compatible (`/v1/chat/completions`) | 支持 | 支持 | 支持 |
| **Pi** | OpenAI / Responses / Anthropic | 支持 | 支持 | 支持 |
| **Antigravity CLI (`agy`)** | Gemini / Vertex AI (`/v1beta/models`) | 官方 OAuth / Key 配置 | 支持 | 支持 |
| **Hermes Agent** | OpenAI / Anthropic | 支持 | 支持 | — |
| **OpenClaw** | OpenAI / Anthropic | 支持 | 支持 | — |

---

## 支持的上游渠道

Lapwing 内置 5 类上游适配器，可将官方按量付费 API、免费额度池与本机本地模型统一汇聚到同一网关中调度：

| 适配器类型 | 认证方式 | 典型上游与生态示例 |
| :--- | :--- | :--- |
| **Google Cloud Vertex AI** (`gcp_vertex_ai`) | API Key · Service Account JSON · 本机 `gcloud` ADC | Google Cloud Vertex AI（支持 GCP 赠金与企业配额） |
| **Google AI Studio** (`google_ai_studio`) | API Key | Google AI Studio（免费层 & Google AI Pro / Ultra 每月官方 API 赠金） |
| **Anthropic Messages** (`anthropic_messages`) | API Key | Anthropic 官方及任意兼容 Anthropic 协议的上游 |
| **OpenAI Responses** (`openai_responses`) | API Key | OpenAI 官方及兼容 `/v1/responses` 的上游 |
| **OpenAI Compatible** (`openai_compatible`) | API Key · 无认证（本地模型） | OpenRouter、DeepSeek、NVIDIA NIM、Groq、Cerebras、Mistral、Together、SiliconFlow、Ollama、LM Studio 及任意 OpenAI 兼容服务 |

> [!TIP]
> **Google AI Pro / Ultra 会员福利：领取 Google Cloud 与 Google AI Studio 两类官方赠金（零封号风险）**
>
> 个人版 [Google AI Pro / Google AI Ultra](https://one.google.com/about/google-ai-plans/) 会员每月可领取官方开发者赠金（参考额度：AI Pro **\$10/月**、AI Ultra 5x **\$40/月**、AI Ultra 20x **\$100/月**，单笔通常有效 12 个月，具体地区资格与规则以官方最新页面为准），并可分别对应接入 Lapwing 的**两个官方渠道**：
>
> 1. **Google Cloud 赠金 → 接入 Lapwing 的 `Google Vertex AI`（`gcp_vertex_ai`）**
>    - **每月会员赠金**：用开通了 AI Pro / Ultra 的同一个个人 `@gmail.com` 账号登录 [Google Developer Program 我的权益页](https://developers.google.com/program/my-benefits)，领取每月 Google Cloud 赠金并绑定到你的 Cloud Billing 结算账号（建议开启后续月份自动应用）。
>    - **新用户额外福利**：首次开通 [Google Cloud 免费试用](https://cloud.google.com/free) 还可额外获赠 **\$300**（90 天有效），同样可直接用于 Vertex AI。
>    - **接入 Lapwing**：前往 [Google Cloud Vertex AI 控制台](https://console.cloud.google.com/vertex-ai)，在 Lapwing 的 **渠道（Providers）** 中添加 **`Google Vertex AI`**（支持 API Key、Service Account JSON 或本机 `gcloud` ADC）。
>
> 2. **Google AI Studio 赠金 → 接入 Lapwing 的 `Google AI Studio`（`google_ai_studio`）**
>    - **在 AI Studio 内领取**：用同一账号登录 [Google AI Studio](https://aistudio.google.com/)，在左侧菜单或 **Billing（账单）** 中点击 **"Claim free API credits"**（领取免费 API 赠金），按引导绑定 Cloud Billing 即可抵扣每月 Gemini API 额度（详见 [Gemini API 计费官方文档](https://ai.google.dev/gemini-api/docs/billing)；首次开通预付账单通常需最低 \$5 预存以启用付费通道，调用时优先抵扣赠金）。此外 AI Studio 本身也提供免绑卡的免费层额度。
>    - **接入 Lapwing**：前往 [Google AI Studio API Keys](https://aistudio.google.com/apikey) 创建密钥，填入 Lapwing 的 **`Google AI Studio`** 渠道，即可在 **Claude Code、Codex、OpenCode、Pi** 等任意 Agent 中安全用满两类官方赠金。

---

## 下载与安装

### 下载预编译安装包（推荐）

各平台桌面端安装包与无头 CLI 二进制文件均自动发布在 **[GitHub Releases](https://github.com/open-free-llm-api/lapwing/releases/latest)**（同时附带 [`checksums.sha256`](https://github.com/open-free-llm-api/lapwing/releases/latest/download/checksums.sha256) 校验文件）：

| 平台 | 桌面端应用（窗口 + 系统托盘） | 无头 CLI 服务端 |
| :--- | :--- | :--- |
| **macOS**（Apple Silicon & Intel 通用） | [`lapwing-desktop-macos.zip`](https://github.com/open-free-llm-api/lapwing/releases/latest/download/lapwing-desktop-macos.zip) | [`lapwing-cli-macos-arm64`](https://github.com/open-free-llm-api/lapwing/releases/latest/download/lapwing-cli-macos-arm64)（M1–M4）<br>[`lapwing-cli-macos-intel`](https://github.com/open-free-llm-api/lapwing/releases/latest/download/lapwing-cli-macos-intel)（Intel） |
| **Windows**（`x86_64`） | [`lapwing-desktop-windows-x64.zip`](https://github.com/open-free-llm-api/lapwing/releases/latest/download/lapwing-desktop-windows-x64.zip) | [`lapwing-cli-windows-x64.exe`](https://github.com/open-free-llm-api/lapwing/releases/latest/download/lapwing-cli-windows-x64.exe) |
| **Linux**（`x86_64`） | [`lapwing-desktop-linux-x64.tar.gz`](https://github.com/open-free-llm-api/lapwing/releases/latest/download/lapwing-desktop-linux-x64.tar.gz) | [`lapwing-cli-linux-x64`](https://github.com/open-free-llm-api/lapwing/releases/latest/download/lapwing-cli-linux-x64) |

#### macOS 安装指南

1. 下载 [`lapwing-desktop-macos.zip`](https://github.com/open-free-llm-api/lapwing/releases/latest/download/lapwing-desktop-macos.zip)（Universal 通用包，同时原生支持 Apple Silicon 与 Intel Mac）。
2. 解压后将 `Lapwing.app` 拖入 `/Applications`（应用程序）目录。
3. **首次运行前解除 macOS Gatekeeper 隔离属性**（开源版暂未购买 Apple 商业公证，直接双击会被系统拦截）：

```bash
xattr -dr com.apple.quarantine /Applications/Lapwing.app
```

> **macOS 无头 CLI 安装与赋权**：
> ```bash
> # Apple Silicon (M1-M4)；Intel Mac 请将 arm64 改为 amd64
> curl -fSL -o lapwing https://github.com/open-free-llm-api/lapwing/releases/latest/download/lapwing-cli-macos-arm64
> chmod +x lapwing
> xattr -d com.apple.quarantine ./lapwing 2>/dev/null || true
> ./lapwing
> ```

#### Windows 安装指南

1. 下载 [`lapwing-desktop-windows-x64.zip`](https://github.com/open-free-llm-api/lapwing/releases/latest/download/lapwing-desktop-windows-x64.zip)。
2. 解压后双击运行 `Lapwing.exe`。
3. 如弹出 Windows SmartScreen 拦截提示（「Windows 已保护你的电脑」），点击 **「更多信息」→「仍要运行」** 即可。

> **Windows 无头 CLI**：下载 [`lapwing-cli-windows-x64.exe`](https://github.com/open-free-llm-api/lapwing/releases/latest/download/lapwing-cli-windows-x64.exe)，在 PowerShell 或终端中运行 `.\lapwing-cli-windows-x64.exe`。

#### Linux 安装指南

**桌面端**（自动安装 `/usr/local/bin/lapwing`、应用图标、桌面快捷方式及 `lapwing://` 协议）：

```bash
curl -fSL -o lapwing-desktop-linux-x64.tar.gz https://github.com/open-free-llm-api/lapwing/releases/latest/download/lapwing-desktop-linux-x64.tar.gz
mkdir -p lapwing-linux && tar -xzf lapwing-desktop-linux-x64.tar.gz -C lapwing-linux
cd lapwing-linux && ./install.sh
```

**无头 CLI**（适合服务器、SSH 与容器环境）：

```bash
curl -fSL -o lapwing https://github.com/open-free-llm-api/lapwing/releases/latest/download/lapwing-cli-linux-x64
chmod +x lapwing
./lapwing
```

SSH 隧道访问控制台、`curl`/HTTP API 配置、加密备份迁移与 `systemd` 后台服务配置详见 **[无头 CLI 配置指南](docs/cli-guide.zh.md)**。

<details>
<summary><strong>校验下载文件完整性（SHA256，可选）</strong></summary>

```bash
curl -fSL -o checksums.sha256 https://github.com/open-free-llm-api/lapwing/releases/latest/download/checksums.sha256
# macOS
shasum -a 256 -c checksums.sha256 --ignore-missing
# Linux
sha256sum -c checksums.sha256 --ignore-missing
```

</details>

### 从源码构建

**环境要求**：[Go](go.mod)（`1.27+`，以 `go.mod` 为准）与 [Node.js](https://nodejs.org/)（`20+`）。

```bash
# 1. 克隆仓库并安装前端依赖
git clone https://github.com/open-free-llm-api/lapwing.git
cd lapwing
cd web && npm ci && cd ..

# 2. 桌面端（构建前端并编译原生桌面应用 -> bin/lapwing-desktop）
make desktop
make run-desktop

# 3. 无头 CLI 服务端（构建前端并输出单文件 -> bin/lapwing）
make build
make run

# 4. 开发模式（Vite 热更新 :5173 代理至 :8399）与测试
make dev
go test -race ./internal/...
```

---

## 核心功能

### 多协议网关与上游适配器
- **4 大入站协议全覆盖**：OpenAI Chat Completions、OpenAI Responses、Anthropic Messages（含 `count_tokens`）、Google Gemini Native（`generateContent` 与 `streamGenerateContent`）。
- **5 类上游适配器**：`openai_compatible`、`openai_responses`、`anthropic_messages`、`google_ai_studio`、`gcp_vertex_ai`（支持 API Key、Service Account JSON JWT 及本机 `gcloud` ADC 自动发现）。
- **无损协议细节**：完整处理多轮 Tool Calls、思考链输出、Prompt 缓存统计、Gemini `thoughtSignature` 持久化桥接、SSE 思考期心跳保活与 SSRF 安全媒体加载。

### 路由链、会话粘性与自动容灾
- **虚拟路由 ID**：自由编排如 `coding-primary`、`fast-free` 等多上游链条，支持 `priority` 优先级回退与 `round_robin` 轮询均衡。
- **内置 `auto` 智能自动池**：结合会话亲缘、配额余量、实时延迟与冷却状态自动择优。
- **显式钉选（`provider/model`）**：支持直接指定如 `gcp/gemini-2.5-pro` 或 `deepseek/deepseek-reasoner`。
- **缓存友好型亲缘路由**：同一会话优先复用同一上游以最大化 Prompt 缓存命中率，仅在限流或异常时无缝切往备选上游。

### Agent 无损接管、直连与安全还原
- **外科手术式补丁**：只修改连接所需的关键字段（Endpoint、Key、Model），保留用户原有的插件、Hooks、注释与自定义项。
- **首次写入自动归档**：首次改动任意 Agent 配置前自动归档原始文件，支持随时一键还原，网关退出时自动清理接管状态。
- **运行中会话感知**：自动探测正在运行的 CLI 进程，需要重启生效时给出明确提示。

### 用量统计与可观测性
- **本地多维监控大盘**：精确统计请求数、新增输入/输出 Token、缓存命中 Token 与命中率、首字延迟（TTFT）、生成速度（tok/s）与成功率，支持按 Agent / 渠道 / 模型下钻筛选。
- **本地 CLI 会话日志同步**：以只读方式同步受支持 CLI 的本地会话日志，即使在直连模式下也能在面板中统一查看用量。
- **内置测试台与连通性探测**：可直接在界面内调试 Chat / Responses 接口与批量探测模型延迟与可用性。

### 安全隔离、加密备份与扩展集成
- **双层本地存储架构**：非敏感设备配置位于 `config.toml`，所有上游 API Key 与网关密钥隔离存储在 `~/.lapwing/gateway.db`（纯 Go SQLite，WAL 模式，`0600` 权限）。
- **加密备份导出与导入**：支持将全部配置与密钥打包为带密码加密的 `.lapwing-backup` 文件（PBKDF2-SHA256 + AES-256-GCM），导入前可预览变更。
- **Deep Link 一键导入（`lapwing://v1/import`）**：支持任意网站唤起本机确认弹窗一键导入渠道；界面不回传明文 Key、不继承旧密钥，导入结果完全归属本地离线管理。
- **可选 FreeLLM 云端账号集成**：Lapwing 默认 100% 离线运行、无需登录任何账号。如有需要，可在侧边栏左下角按需登录 FreeLLM 预览导入个人 Vault 密钥或领取公开目录快照；自动同步默认关闭，退出登录不会删除本地渠道。

<details>
<summary><strong>Deep Link 协议参数说明（第三方站点接入）</strong></summary>

通过 `lapwing://v1/import` 传入经 `URLSearchParams` 编码的查询参数：`name`、`provider_type`（默认 `openai_chat`）、`base_url`（合法 HTTP(S) 地址，不可包含用户名密码、查询参数或片段）、逗号分隔的 `models` 及可选 `api_key`（也接受 `apiKey`）。含密钥的链接仅应在用户主动点击导入时即时生成，切勿公开、记录日志或统计追踪（URL 编码并非加密）。

</details>

---

## API 端点

默认本机监听地址：`http://127.0.0.1:8399`

| 端点 | 协议 | 说明 |
| :--- | :--- | :--- |
| `POST /v1/chat/completions` | OpenAI Chat | 支持流式与非流式对话 |
| `POST /v1/responses` | OpenAI Responses | 支持流式与非流式 Responses API |
| `POST /v1/messages` | Anthropic Messages | 支持 Messages API 与 `POST /v1/messages/count_tokens` |
| `POST /v1beta/models/{model}:generateContent` | Gemini Native | 支持普通与 `:streamGenerateContent?alt=sse` |
| `GET /v1/models` | OpenAI Models | 聚合所有已启用上游模型与自定义路由 ID |

---

## 与同类项目的区别

Lapwing 与 [CC Switch](https://github.com/farion1231/cc-switch)、[Magpie](https://github.com/yetone/magpie) 同处 Coding Agent 本地工具生态，但三者的核心侧重点明显不同。Lapwing 并非试图取代它们，而是面向更轻量、专注 API 路由层的垂直选择：

| 项目 | 核心定位 | 更适合你的场景 |
| :--- | :--- | :--- |
| **[CC Switch](https://github.com/farion1231/cc-switch)** | All-in-One Agent 配置管家 | 需要一站式管理 12+ 款工具的 **MCP 服务器、Skills、Prompts、会话阅读器与订阅余额查询**。 |
| **[Magpie](https://github.com/yetone/magpie)** | 多订阅账号池 + 隐私脱敏网关 | 购买了多个付费订阅（**ChatGPT Pro、Claude Max、Copilot、Coding Plan**）希望跨工具混用，或强需求内置 **Prompt 本地敏感信息脱敏（Privacy Masking）**。 |
| **[Lapwing](https://github.com/open-free-llm-api/lapwing)** | 轻量纯 Go 多协议 API 网关与容灾路由 | 坚持走 **正规 API Key 与免费额度池**、**不碰消费订阅反代以规避封号风险**；想要一个 **纯 Go 零 CGO 单文件**、专注 4 协议无损转换（含 Gemini `thoughtSignature`）、**Prompt 缓存粘性**、自定义 **容灾路由链**，并原生自带 **桌面端 + 官方无头 CLI** 的极简网关。 |

---

## 常见问题

<details>
<summary><strong>macOS 打开提示「“Lapwing”已损坏，无法打开」或「无法验证开发者」怎么办？</strong></summary>

这是 macOS Gatekeeper 对未购买 Apple 付费商业公证的开源应用触发的默认拦截提示，**并非文件损坏**。

将 `Lapwing.app` 拖入「应用程序」目录后，在终端执行以下命令清除隔离标记即可正常打开：

```bash
xattr -dr com.apple.quarantine /Applications/Lapwing.app
```

如果还在下载目录尚未移动，可执行 `xattr -dr com.apple.quarantine ~/Downloads/Lapwing.app`。使用无头 CLI 版本时执行：

```bash
chmod +x ./lapwing-cli-macos-arm64
xattr -d com.apple.quarantine ./lapwing-cli-macos-arm64
```

如需进一步核验安全，可对照 [Releases](https://github.com/open-free-llm-api/lapwing/releases/latest) 中的 `checksums.sha256` 校验文件哈希，或直接通过 `make desktop` 从源码本机构建。

</details>

<details>
<summary><strong>Windows 弹出 SmartScreen 警告，或 Linux 提示无执行权限怎么办？</strong></summary>

- **Windows**：由于开源版本暂未购买商业 EV 代码签名证书，首次运行可能触发 Microsoft Defender SmartScreen 提示，点击 **「更多信息」→「仍要运行」** 即可（也可先核对 `checksums.sha256`）。
- **Linux**：直接下载的无头二进制需要先赋予可执行权限（`chmod +x ./lapwing-cli-linux-x64`）；桌面版压缩包（`lapwing-desktop-linux-x64.tar.gz`）解压后运行内置的 `./install.sh` 即可自动完成赋权、桌面入口与 `lapwing://` 协议注册。

</details>

<details>
<summary><strong>使用 Lapwing 会导致账号被封吗？</strong></summary>

Lapwing 在设计上专门避开了最容易触发上游封号的两大雷区：

1. **绝不反代个人消费订阅账号**：仅使用你自己的正规 API Key（或官方 GCP ADC / Service Account）调用厂商公开的标准 API 接口，**不提取、不共享、不反代** Claude Pro/Max、ChatGPT Plus/Pro、GitHub Copilot 等个人订阅会话 Token，避免触碰厂商 ToS 封号红线。
2. **本机直连 + 零后台定时探活**：所有推理请求 100% 从你的本机网络直接发往上游官方接口（不经过多人共用的中转 IP 池），且采用被动健康度监测，**没有任何后台定时轮询探活请求**（仅在你手动点击「测试」时发起单次验证），不会消耗额度或被风控误判为恶意 Bot。

只要遵守各模型厂商的常规 API 使用条款，通过 Lapwing 调用与你直接请求官方 API 一样安全。

</details>

<details>
<summary><strong>接管 Agent 后会覆盖我原有的插件、Hooks、MCP 或注释吗？</strong></summary>

不会。Lapwing 采用非破坏性字段级修改，仅更新接入网关所需的连接字段（地址、密钥、模型），保留文件内其他所有配置与注释。首次修改任何 Agent 配置文件前都会自动保存原始归档，随时可一键还原；退出网关时也会自动恢复原配置。

</details>

<details>
<summary><strong>可以在 Claude Code 里用 Gemini / DeepSeek，或在 Codex 里用 Claude 吗？</strong></summary>

可以。保持 Agent 处于 **本地网关模式**（指向 `http://127.0.0.1:8399`），选择对应模型或路由链（例如 `coding-primary`、`gcp/gemini-2.5-pro`），Lapwing 会自动在 Anthropic Messages、OpenAI Responses、OpenAI Chat 与 Gemini Native 之间完成无损转换，完整保留多轮工具调用与思考链签名。

</details>

<details>
<summary><strong>「本地网关模式」和「协议直连模式」应该怎么选？</strong></summary>

- **本地网关模式**：适合跨协议调用模型、使用自定义容灾路由链（`coding-primary`）、开启 `429` 自动切换、保护 Prompt 缓存粘性以及查看实时请求日志。
- **协议一致直连模式**：当上游服务本身原生支持该 Agent 协议，且你希望 CLI 零中转直接连接上游时，可一键切换为直连模式。

</details>

<details>
<summary><strong>我的 API Key 和统计数据存在哪里？会上传到云端吗？</strong></summary>

默认 100% 存储在你的本机 `~/.lapwing/` 目录（或由 `GATEWAY_DATA_DIR` 指定的目录）：
- `gateway.db`（SQLite）：渠道密钥、路由配置与请求统计指标
- `config.toml`：设备级非敏感参数（端口、亲缘策略、日志保留天数等）
- `backups/`：Agent 原始配置归档与数据库备份快照

所有推理请求均由你本机直接发往你配置的上游服务商。FreeLLM 云端账号完全可选，不登录即可完整使用全部本地功能。可选的匿名用量遥测（绝不采集提示词、API 密钥或 Base URL）可在 **设置 → 匿名遥测** 中一键关闭，也可通过 `DO_NOT_TRACK=1` / `LAPWING_TELEMETRY=0` 环境变量禁用。

</details>

<details>
<summary><strong>多上游容灾会不会把我的 Prompt 缓存打穿？</strong></summary>

Lapwing 默认启用 **会话粘性（`affinity_policy = "sticky"`）**，会根据系统提示词和会话首条上下文将连续对话锚定在同一上游，确保高缓存命中率；只有当前上游返回 `429` 限流或异常时，才会平滑切换到备选渠道。

</details>

<details>
<summary><strong>支持在没有桌面环境的 Linux 服务器或 SSH 下运行吗？</strong></summary>

支持。除原生桌面客户端（`lapwing-desktop`）外，Lapwing 官方原生提供三端单文件无头 CLI 服务端（`lapwing`），内嵌完整的 Web 控制台与全部网关功能，开箱即用于服务器、SSH 与容器环境；完整配置与部署说明请参见 [无头 CLI 配置指南](docs/cli-guide.zh.md)。

</details>

---

## 技术栈

| 层级 | 技术选型 |
| :--- | :--- |
| **核心网关与 CLI** | Go 1.27+（`net/http`、零 CGO 单文件二进制、`embed.FS`） |
| **原生桌面与托盘** | [`mygo`](https://github.com/egoist/mygo)（系统原生 WebView + 托盘，无 Electron 内存开销） |
| **存储与指标统计** | 纯 Go SQLite（[`modernc.org/sqlite`](https://pkg.go.dev/modernc.org/sqlite)，WAL 模式）· TOML |
| **内嵌 Web 控制台** | React 19 · TypeScript · Tailwind CSS 4 · Vite 8 · i18next |
| **加密备份** | PBKDF2-SHA256 + AES-256-GCM（`.lapwing-backup`） |

---

## 参与贡献

欢迎提交 Issue、建议和 Pull Request！开发环境配置与提交流程请见 [CONTRIBUTING.md](CONTRIBUTING.md)，AI 编程助手协作规范请见 [AGENTS.md](AGENTS.md)（或 [CLAUDE.md](CLAUDE.md)），安全漏洞请按 [SECURITY.md](SECURITY.md) 私密上报。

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

## 开源协议

[MIT](LICENSE)
