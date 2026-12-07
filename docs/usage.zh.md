# Lapwing 使用指南

Lapwing 是一个运行在你本机的 AI 网关，位于你的编码 Agent 与模型服务商之间。你只需把自己的服务商账号接进来一次，再让 Agent 指向 Lapwing，它就负责协议翻译、请求路由，并在某家触发限额时自动切换——全部在本机完成，地址 `127.0.0.1:8399`。

第一次用？先看[安装指南](install.zh.md)。在服务器上跑无头 CLI？标志位、环境变量、HTTP API 和 systemd 配置见 [CLI 配置指南](cli-guide.zh.md)。

**English**: [Usage Guide](usage.md)

## 整体结构

```
Claude Code / Codex / OpenCode / Pi / agy / Hermes / OpenClaw
                          │
                          ▼
              Lapwing 网关（127.0.0.1:8399）
            协议翻译 · 路由 · 自动故障切换
                          │
                          ▼
   Vertex AI · AI Studio · Anthropic · OpenAI · OpenAI 兼容接口
```

Agent 的界面和用法不变；Lapwing 会安全地改写它们的连接配置（见第 3 步），让模型流量经过网关完成跨协议翻译——比如在 Claude Code 里用 Gemini 或 DeepSeek 的模型，或在 Codex 里用 Claude 的模型。

## 第 1 步 — 添加服务商

打开 Lapwing（桌面版窗口，或 CLI 版的 `http://127.0.0.1:8399`），用**你自己的** API Key 或凭证添加至少一个服务商。Lapwing 支持五种上游适配类型：

| 适配类型 | 典型用途 |
|---|---|
| Google Cloud Vertex AI | GCP 额度、企业配额；支持 API Key、Service Account JSON、本地 `gcloud` ADC |
| Google AI Studio | Gemini API 免费档，以及 Google AI Pro / Ultra 每月 API 额度 |
| Anthropic Messages | Anthropic API 及 Anthropic 兼容端点 |
| OpenAI Responses | OpenAI API 及 `/v1/responses` 兼容端点 |
| OpenAI Compatible | OpenRouter、NVIDIA NIM、DeepSeek、Groq、Cerebras、Mistral、Together、SiliconFlow、Ollama、LM Studio 及任意 OpenAI 兼容地址 |

**零成本起步：** 申请一个免费的 Google AI Studio Key；或添加一个 OpenAI 兼容服务商，指向 OpenRouter 的免费模型（ID 以 `:free` 结尾）或 NVIDIA 的免费模型 API。Google AI Pro / Ultra 订阅用户还可领取每月开发者额度，同时用于 Vertex AI 和 AI Studio 两个渠道——领取方法见 README 的[服务商一节](../README_ZH.md#supported-providers)。

API Key 只存储在本机 SQLite 数据库（`~/.lapwing/gateway.db`，文件权限 `0600`），绝不明文写入配置文件。

## 第 2 步 — 测试服务商并加载模型

在仪表盘里对服务商点 **Test**，做一次连通性探测并拉取它的模型列表。Lapwing 从不在后台轮询服务商——健康状态来自你的真实流量和你手动触发的测试，避免触发厂商的反机器人机制。

## 第 3 步 — 接入编码 Agent

在仪表盘的 **Agents** 页面，Lapwing 会检测已安装的 Agent（Claude Code、Codex、OpenCode、Pi、Antigravity CLI、Hermes Agent、OpenClaw），并提供两种模式：

- **接管（网关模式）**——把 Agent 的配置改指向本地网关，它就能用任意已接入的服务商和协议。改写是非破坏性的：只改连接相关字段，你的插件、hooks、MCP 服务和注释都原样保留，且首次写入前会先归档原始文件。
- **协议匹配直连模式**——当某家上游原生说 Agent 自己的协议时，Agent 直连该服务商，绕过网关。

随时可用 **Restore** 把 Agent 恢复到归档的原始配置。不同 Agent 可以混用不同模式。

## 第 4 步 —（可选）搭建路由链

路由链让你定义虚拟模型 ID（例如 `coding-primary`），背后挂一串真实的服务商/模型：

- **优先级故障切换**：请求先走第一个目标，遇到 `429` 或上游错误自动切到下一个。
- **轮询均衡**：请求在多个目标间分摊。
- **智能自动池**：Lapwing 对可用目标打分，自动替你选。

路由链会作为模型出现在 `/v1/models` 里，任何 Agent 或工具都能像选普通模型一样选它。再配合**提示缓存粘性**（按会话指纹让后续请求固定走同一家上游、保住提示缓存），某家额度用完时你完全不用动 Agent 的配置，链会自己切过去。

## 日常使用

- **总览**——流量、缓存命中率、已接入的 Agent 和活跃服务商一目了然。
- **用量分析**——Token 消耗、首 Token 延迟、吞吐速度和逐条请求日志，方便排查问题。
- **托盘/菜单栏**（桌面版）——网关在后台常驻，从托盘图标即可打开仪表盘。
- **更新**——应用内会提示新版本；更新不会动你的数据（见安装指南 §6）。

## 你的数据

所有数据都在本机的 `~/.lapwing/` 目录（Windows 为 `%USERPROFILE%\.lapwing\`）：

- `gateway.db`——服务商、API Key、路由与指标（SQLite，`0600` 权限）。
- `config.toml`——仅设备偏好设置，绝不含明文密钥。
- `backups/`——Agent 原始配置归档与数据库快照。

换机器时，在仪表盘导出一个带密码加密的 `.lapwing-backup` 文件（PBKDF2-SHA256 + AES-256-GCM），到新机器导入即可——导入前会预览变更，且不会静默覆盖已有服务商的密钥。

## 安全模型

- 网关**只监听本机（localhost）**；管理与配置接口有 localhost/鉴权守卫。
- 请求**只发往你配置的服务商**、用你自己的 Key。Lapwing 不经任何第三方服务器中转，也绝不反向代理消费级订阅（Claude Pro/Max、ChatGPT Plus/Pro、Copilot）——只走官方文档化的 API。
- **不在后台轮询**上游推理接口做健康检查。
