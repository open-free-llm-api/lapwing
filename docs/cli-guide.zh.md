# Lapwing 无头 CLI 配置指南

[English](cli-guide.md) · **简体中文** · [返回 README](../README_ZH.md)

Lapwing 无头 CLI 服务端（`lapwing`）内嵌了与原生桌面端（`lapwing-desktop`）完全一致的多协议 AI 网关、SQLite 密钥库、Coding Agent 配置管理器和 React Web 控制台——以纯 Go、零 CGO 单文件形式交付，开箱即用于 Linux 服务器、SSH 会话、macOS 终端与容器环境。

---

## 快速开始

```bash
# Linux (x86_64) — 下载并启动
curl -fSL -o lapwing https://github.com/open-free-llm-api/lapwing/releases/latest/download/lapwing-cli-linux-x64
chmod +x lapwing
./lapwing
```

默认监听 `http://127.0.0.1:8399`，所有运行时文件保存在 `~/.lapwing/`（`0700` 权限）：

- `~/.lapwing/config.toml` — 设备级非敏感配置（`0600`）
- `~/.lapwing/gateway.db` — SQLite 凭证库、活跃渠道、路由元数据与本地请求统计（`0600`）
- `~/.lapwing/gateway.log` — 网关运行日志（`0600`）
- `~/.lapwing/backups/` — Agent 首次接管前的原始配置归档与渠道快照备份（`0700`）

> [!NOTE]
> **在没有本地代理的服务器上直连上游**：如果 `config.toml` 未设置 `proxy_url` 且未设置 `HTTP_PROXY_URL` 环境变量，Lapwing 默认将 `proxy_url` 设为 `http://127.0.0.1:7890`。在没有 7890 端口本地代理的 Linux 服务器 / VPS 上，请在 `~/.lapwing/config.toml` 中显式设置 `proxy_url = ""`（或调用 `POST /api/config` 提交 `{"proxy_url": ""}`），使网关直连上游（或自动回退到系统标准的 `HTTP_PROXY` / `HTTPS_PROXY` 环境变量）。

### 命令行参数

| 参数 | 说明 |
| :--- | :--- |
| `-c <path>`, `--config <path>` | 指定 `config.toml` 路径（默认为 `~/.lapwing/config.toml`，或由 `GATEWAY_CONFIG` 指定的路径）。 |
| `-v`, `--version` | 打印 `Lapwing v<version> (<os>/<arch>)` 并退出。 |

示例：

```bash
./lapwing --version
./lapwing -c /etc/lapwing/config.toml
./lapwing --config /srv/lapwing/config.toml
```

### 环境变量

| 环境变量 | 说明 |
| :--- | :--- |
| `GATEWAY_DATA_DIR` | 自定义数据目录（默认 `~/.lapwing`）。也支持 `GATEWAY_HOME`，两者同时设置时 `GATEWAY_HOME` 优先。 |
| `GATEWAY_CONFIG` | 直接指定 `config.toml` 文件路径。 |
| `DB_PATH` | 直接指定 SQLite 数据库路径（默认 `<data_dir>/gateway.db`）。 |
| `HOST` / `PORT` | 覆盖监听地址（默认 `127.0.0.1`）与端口（默认 `8399`）。 |
| `ALLOW_LAN` | 设为 `true` 时绑定 `0.0.0.0:<port>` 开放局域网推理端点（`/v1/*`、`/v1beta/*`）。非本机推理调用必须配置网关主密钥 `api_key`。 |
| `HTTP_PROXY_URL` | 覆盖上游出站代理地址（如 `http://127.0.0.1:7890` 或 `socks5://127.0.0.1:1080`）。 |
| `DEFAULT_MODEL` | 覆盖 `config.toml` 中的 `default_model`。 |
| `GATEWAY_API_KEY` | 覆盖保护推理端点的网关主密钥（优先级高于 SQLite）。 |
| `DO_NOT_TRACK=1` | 彻底关闭匿名遥测（同时识别 `true`；优先级高于 `config.toml`）。 |
| `LAPWING_TELEMETRY=0` | 彻底关闭匿名遥测（同时识别 `false`、`off`；优先级高于 `config.toml`）。 |
| `LAPWING_TELEMETRY_DEBUG=1` | 遥测干跑调试模式：仅将完整外发 JSON 打印到日志，不发送任何 HTTP 请求（同时识别 `true`）。 |
| `LAPWING_TELEMETRY_ENDPOINT` | 运行时覆盖遥测接收端基础地址（任意 `https://...`，或用于本机测试的 `http://127.0.0.1:<port>`）。 |

---

## 配置渠道（Providers）与 API Key 的 4 种方式

初始化完成后，Lapwing 将所有渠道密钥严格保存在 `~/.lapwing/gateway.db`（`config.toml` 中不保存明文密钥）。请根据你的使用环境选择以下 4 种方式之一：

---

### 方式一：内嵌 Web 控制台（推荐）

无头版 `lapwing` 原生内嵌完整的 React Web 控制台，默认访问地址为 `http://127.0.0.1:8399/`。

- **本机终端运行**：运行 `./lapwing` 后直接在浏览器打开 `http://127.0.0.1:8399/`。
- **远程 Linux 服务器 / VPS**：在本地电脑通过 SSH 本地端口转发映射 `8399` 端口：

```bash
ssh -L 8399:127.0.0.1:8399 user@your-server
```

然后在本地浏览器打开 `http://127.0.0.1:8399/` 即可像桌面端一样可视化配置渠道、路由链与 Agent。

> [!IMPORTANT]
> **为何必须通过 SSH 隧道访问控制台（本机管理守卫）**：Lapwing 对 Web 控制台（`/`）及所有 `/api/*` 管理接口强制执行回环地址校验（`127.0.0.1` / `::1`），并辅以 `Host` 头 DNS 重绑定防护与同源 `Origin` 校验。来自非本机的管理请求一律返回 HTTP `403 Forbidden`——**即使开启了 `allow_lan = true` 也不例外**。切勿将管理接口反向代理或暴露到公网，始终使用 SSH 端口转发。

---

### 方式二：本机 HTTP API（`curl` / 自动化脚本）

所有管理接口监听在 `http://127.0.0.1:8399`（可直接在服务器上运行 `curl`，或在本地配合 SSH 隧道调用）。

#### 1. 配置渠道与密钥（`POST /api/config`）

`POST /api/config` 会将渠道与密钥原子写入 `~/.lapwing/gateway.db`，将非敏感设备项写入 `config.toml`，并立即热更新路由器和网络传输（除非修改了 `port` 或 `allow_lan`/`host`，否则无需重启）。

下方示例涵盖**全部 5 种内置渠道 `type`**（包含 Vertex AI 的两种认证方式，以及免密钥的本地 Ollama）：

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

**`POST /api/config` 关键行为说明：**

- **传入 `providers` 会整体替换列表，省略则保留现有列表**：请求体中包含 `providers` 时会替换已保存的全部渠道，因此请同时提交需要保留的全部渠道及按优先级排序的 `active_providers`。若仅需修改设备设置（如 `proxy_url`、`default_model`、`affinity_policy`、`telemetry_enabled`），直接省略 `providers` 即可保留现有渠道不变。
- **编辑同名渠道时留空密钥可保留原密钥**：当 `providers` 中某一项的 `name` 与已保存渠道匹配（忽略大小写）时，传入 `"api_key": ""` 或脱敏占位符（`••••`）会**自动保留 SQLite 中原有密钥**，不会清空；同理，对已保存的 `auth_type: "credentials_json"` 渠道传入空字符串或脱敏值也会保留原有凭证 JSON。
- **本机 GCP ADC 辅助接口**：若服务器已登录 `gcloud auth application-default login`，可通过 `GET /api/providers/gcp-local-adc` 探测或通过 `POST /api/providers/gcp-local-adc` 读取本机 ADC 凭证。
- **免认证本地模型服务**：对接 Ollama、LM Studio 等本地 `openai_compatible` 端点时，将 `"api_key"` 置为空字符串 `""` 即可（空密钥时 Lapwing 不附加 `Authorization` 请求头）。

#### 2. 查看配置、测试渠道与拉取模型列表

```bash
# 查看当前配置（所有 api_key 与 credentials_json 均脱敏返回）
curl -sS http://127.0.0.1:8399/api/config

# 对指定已保存渠道发起单次连通性探测（provider 需精确匹配渠道 name）
curl -sS -X POST http://127.0.0.1:8399/api/providers/test \
  -H 'Content-Type: application/json' \
  -d '{"provider": "aistudio"}'

# 使用已保存渠道的存储密钥拉取上游模型列表
curl -sS -X POST http://127.0.0.1:8399/api/providers/fetch-models \
  -H 'Content-Type: application/json' \
  -d '{"name": "aistudio"}'

# 或在保存渠道前直接拉取模型列表
curl -sS -X POST http://127.0.0.1:8399/api/providers/fetch-models \
  -H 'Content-Type: application/json' \
  -d '{
    "type": "openai_compatible",
    "base_url": "https://api.deepseek.com/v1",
    "api_key": "sk-YOUR-DEEPSEEK-KEY"
  }'
```

> [!TIP]
> 对于 `openai_compatible` 和 `openai_responses`，`/api/providers/fetch-models` 要求传入非空 `api_key`。如果对接免密钥的本地 Ollama，可以直接手动填写 `models` 数组，或在调用 `fetch-models` 时临时传入占位值（如 `"ollama"`）。

#### 3. 接管与还原 Coding Agents（`/api/agents*`）

标准 `agent` ID：`claude`、`codex`、`opencode`、`pi`、`agy`、`hermes`、`openclaw`。

```bash
# 检测已安装的 Agent、当前模式与配置文件路径
curl -sS http://127.0.0.1:8399/api/agents

# 以本地网关模式接管指定 Agent（model 可选，省略时使用 default_model）
curl -sS -X POST http://127.0.0.1:8399/api/agents/apply \
  -H 'Content-Type: application/json' \
  -d '{"agent": "claude", "model": "gemini-2.5-pro"}'

# 可选：切换为协议一致直连模式（绕过本地网关直连指定已保存渠道）
curl -sS -X POST http://127.0.0.1:8399/api/agents/apply-provider \
  -H 'Content-Type: application/json' \
  -d '{"agent": "claude", "provider": "anthropic", "model": "claude-sonnet-4-5"}'

# 还原指定 Agent 的首次接管前原始配置
curl -sS -X POST http://127.0.0.1:8399/api/agents/restore \
  -H 'Content-Type: application/json' \
  -d '{"agent": "claude"}'
```

#### 4. 创建与管理虚拟路由链（`/api/routes`）

已启用的路由会直接出现在 `GET /v1/models` 中，可供任意 CLI 或客户端作为 `model` 参数调用。

```bash
# 查看所有路由（含内置 "auto" 与自定义路由）及各目标可用状态
curl -sS http://127.0.0.1:8399/api/routes

# 创建自定义优先级容灾路由（返回 HTTP 201 Created）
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

# 更新已有路由（也可用于更新内置 "auto" 路由）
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

# 删除自定义路由（内置 "auto" 不可删除）
curl -sS -X DELETE 'http://127.0.0.1:8399/api/routes?id=coding-primary'
```

自定义路由支持的 `strategy` 为 `"priority"`（默认）或 `"round_robin"`（`"auto_pool"` 仅用于内置 `"auto"` 路由）。省略 `targets[].provider` 时会自动匹配任意提供该模型的已启用渠道。

---

### 方式三：加密备份迁移（`.lapwing-backup`）

如果你已在 **Lapwing 桌面端** 配好了所有渠道与路由链，可以通过密码加密备份（PBKDF2-SHA256 + AES-256-GCM）一键迁移到服务器：

1. **在桌面端导出加密备份**：
   - 在 Lapwing 桌面端打开 **设置 → 备份与恢复 → 导出备份**，勾选 **包含 API 密钥 / 凭证**，并设置密码（包含密钥时密码至少 4 个字符）。
   - *（或通过 API 导出）*：
     ```bash
     curl -sS -X POST http://127.0.0.1:8399/api/backup/export \
       -H 'Content-Type: application/json' \
       -d '{"passphrase": "your-strong-passphrase", "include_secrets": true}' \
       | jq -r '.content' > lapwing-backup.lapwing-backup
     chmod 600 lapwing-backup.lapwing-backup
     ```
2. **安全传输到服务器**：
   ```bash
   scp lapwing-backup.lapwing-backup user@your-server:~/
   ```
3. **在服务器导入**：
   - **选项 A（SSH Web 控制台）**：通过 `ssh -L 8399:127.0.0.1:8399 user@your-server` 打开本地浏览器 `http://127.0.0.1:8399/`，在 **设置 → 备份与恢复** 中导入。
   - **选项 B（本机 HTTP API）**：`/api/backup/preview` 与 `/api/backup/import` 接收 **JSON** 请求体，其中 `content` 字段为 `.lapwing-backup` 文件的完整文本字符串：

   ```bash
   # 可选：导入前先解密预览渠道清单
   jq -n \
     --rawfile content ~/lapwing-backup.lapwing-backup \
     --arg passphrase "your-strong-passphrase" \
     '{content: $content, passphrase: $passphrase}' \
   | curl -sS -X POST http://127.0.0.1:8399/api/backup/preview \
     -H 'Content-Type: application/json' \
     --data-binary @-

   # 执行导入（mode 可选 "merge" 或 "replace"）
   # 建议保持 apply_device_settings: false，避免桌面端的代理/端口配置覆盖服务器配置
   jq -n \
     --rawfile content ~/lapwing-backup.lapwing-backup \
     --arg passphrase "your-strong-passphrase" \
     '{content: $content, passphrase: $passphrase, mode: "merge", apply_device_settings: false}' \
   | curl -sS -X POST http://127.0.0.1:8399/api/backup/import \
     -H 'Content-Type: application/json' \
     --data-binary @-

   # 校验无误后清理临时传输的备份文件
   rm -f ~/lapwing-backup.lapwing-backup
   ```

- `mode`：`"merge"`（默认——按名称合并/更新渠道，若导入不含密钥的脱敏备份则保留本地已有密钥）或 `"replace"`（完整替换渠道、活跃列表、路由与相关设置）。
- `apply_device_settings`：从桌面端迁移到 Linux 服务器时建议设为 `false`，以保留服务器的 `host`、`port`、`proxy_url` 与 `allow_lan`。

---

### 方式四：首次启动前一次性 `config.toml` 引导

在全新容器镜像或首次初始化服务器时，你可以在**第一次运行 `lapwing` 之前**预先写入 `~/.lapwing/config.toml`（权限 `chmod 600`）。

> [!WARNING]
> **仅限首次启动一次性迁移（`SyncStoreOnBoot` / `providers_migrated = "1"`）**：
> 在全新 `~/.lapwing/gateway.db` 的**首次启动**时，Lapwing 会自动将 `config.toml` 中的 `[[providers]]`、`active_providers` 与顶层 `api_key` 迁移至 SQLite（`0600` 权限），在 `~/.lapwing/backups/config.pre-sqlite.toml.bak` 留存一份迁移前备份，在 SQLite 写入 `providers_migrated = "1"` 标记，并**自动将所有 `[[providers]]`、`active_providers` 与 `api_key` 从 `config.toml` 中清除**。
>
> **首次启动之后**（`providers_migrated == "1"`），SQLite 即成为渠道与密钥的唯一事实来源（SSOT）。之后再手动往 `config.toml` 里添加或修改 `[[providers]]` / `api_key`，**下次启动时会被直接忽略并清除**！初始化完成后，请始终使用 **方式一（Web 控制台）**、**方式二（`POST /api/config`）** 或 **方式三（加密备份）** 管理渠道。

首次启动前的 `~/.lapwing/config.toml` 示例：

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

# 可选：取消注释以使用网关主密钥保护局域网或本地推理请求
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

首次启动前先收紧文件权限：

```bash
mkdir -p ~/.lapwing && chmod 700 ~/.lapwing
chmod 600 ~/.lapwing/config.toml
./lapwing
```

---

## 设备级配置项参考（`~/.lapwing/config.toml`）

首次启动后，`~/.lapwing/config.toml` 仅保留非敏感设备参数（及可选的 `[[routes]]`）。在运行期间修改磁盘上的这些键值后，可执行 `curl -sS -X POST http://127.0.0.1:8399/api/gateway/reload` 立即热重载（仅 `host`、`port`、`allow_lan` 需要重启进程生效）。

| 配置键 | 类型 | 默认值 | 环境变量覆盖 | 说明 |
| :--- | :--- | :--- | :--- | :--- |
| `host` | `string` | `"127.0.0.1"` | `HOST` | 监听绑定地址。设为 `"0.0.0.0"` 等同于开启局域网绑定（`allow_lan = true`）。修改需重启。 |
| `port` | `string` | `"8399"` | `PORT` | TCP 监听端口。修改需重启。 |
| `allow_lan` | `bool` | `false` | `ALLOW_LAN=true` | 绑定 `0.0.0.0:<port>` 以开放局域网推理与模型端点（`/v1/*`、`/v1beta/*`）。非本机调用需配置网关主密钥 `api_key`；控制台与 `/api/*` 始终仅限本机访问。修改需重启。 |
| `proxy_url` | `string` | `"http://127.0.0.1:7890"` | `HTTP_PROXY_URL` | 请求上游 API 使用的 HTTP/SOCKS5 代理地址。显式设为 `proxy_url = ""` 可直连上游（或自动回退到 `HTTP_PROXY`/`HTTPS_PROXY` 环境变量）。支持热重载。 |
| `default_model` | `string` | `"gemini-3.8-flash"` | `DEFAULT_MODEL` | 请求或 Agent 接管未指定模型时使用的默认模型。支持热重载。 |
| `fallback_model` | `string` | `""`（回退至 `default_model`） | — | 开启 `auto_fallback` 时的备选回退模型（留空或为 `"auto"` 时回退至 `default_model`，再回退至 `"gemini-3.8-flash"`）。支持热重载。 |
| `affinity_policy` | `string` | `"sticky"` | — | 多渠道匹配同一模型时的调度策略：`"sticky"`（Prompt 缓存会话粘性）、`"lowest_latency"`（最低延迟优先）或 `"round_robin"`（轮询）。支持热重载。 |
| `auto_fallback` | `bool` | `true` | — | 遇到 `429` 限流或上游异常时是否自动故障转移至备选渠道/模型。支持热重载。 |
| `log_retention_days` | `int` | `365` | — | SQLite 请求日志保留天数（设为 `0` 表示禁用自动清理、永久保留）。支持热重载。 |
| `verbose_logging` | `bool` | `false` | — | 是否输出详细路由与请求调试日志（同时写入 stderr 与 `~/.lapwing/gateway.log`）。支持热重载。 |
| `telemetry_enabled` | `bool` | `true` | `DO_NOT_TRACK=1` / `LAPWING_TELEMETRY=0` | 是否启用可选的匿名产品遥测。环境变量禁用项优先级更高。 |

---

## 作为后台服务运行

Lapwing 优雅处理 `SIGINT` 与 `SIGTERM`（5 秒内完成关闭 SQLite、停止遥测并自动还原已接管的 Agent 配置）。也可以通过本机接口 `POST http://127.0.0.1:8399/api/gateway/stop` 触发优雅停机。

### 方案 A：`systemd` 用户级服务（Linux 推荐）

将二进制安装到 `/usr/local/bin/lapwing`，然后创建 `~/.config/systemd/user/lapwing.service`：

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
# 可选环境变量覆盖：
# Environment=GATEWAY_DATA_DIR=%h/.lapwing
# Environment=DO_NOT_TRACK=1

[Install]
WantedBy=default.target
```

启用并启动服务：

```bash
systemctl --user daemon-reload
systemctl --user enable --now lapwing

# 允许退出 SSH 后继续保持用户级后台服务运行（可选）
sudo loginctl enable-linger "$USER"

# 查看服务状态与实时日志
systemctl --user status lapwing
journalctl --user -u lapwing -f
```

<details>
<summary><strong>系统级 <code>systemd</code> 服务（<code>/etc/systemd/system/lapwing.service</code>）</strong></summary>

如需以独立系统用户运行：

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

### 方案 B：使用 `tmux` 快速后台托管

适用于无 `systemd` 的临时远程服务器或容器：

```bash
# 在后台 tmux 会话中启动 Lapwing
tmux new-session -d -s lapwing '/usr/local/bin/lapwing'

# 连接查看实时日志（按 Ctrl+B 后按 D 退出前台而不终止服务）
tmux attach -t lapwing

# 通过本机 API 触发优雅停机
curl -sS -X POST http://127.0.0.1:8399/api/gateway/stop
```

---

## 匿名遥测与隐私保护

Lapwing 包含可选的匿名用量遥测（绝不采集提示词、API 密钥或 Base URL），可通过 `GET http://127.0.0.1:8399/api/telemetry/preview` 实时预览完整上报 JSON（也可使用 `LAPWING_TELEMETRY_DEBUG=1` 干跑调试，或调用 `POST /api/telemetry/reset-id` 重置本地随机 UUIDv4）。
如需彻底关闭遥测，请在 `~/.lapwing/config.toml` 中设置 `telemetry_enabled = false`，或设置环境变量 `DO_NOT_TRACK=1` / `LAPWING_TELEMETRY=0`。
