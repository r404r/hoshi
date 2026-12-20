<div align="center">

<h1>hoshi</h1>

<strong>跨平台终端 AI 聊天工具</strong>

Linux · macOS · Windows

[![Release](https://img.shields.io/github/v/release/iamcheyan/hoshi)](https://github.com/iamcheyan/hoshi/releases)
[![Go](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)](go.mod)
[![License](https://img.shields.io/badge/License-MIT-blue)](LICENSE)

[安装](#安装) · [快速开始](#快速开始) · [功能](#功能) · [命令](#常用命令) · [文档](#文档)

</div>

终端启动后默认进入 NORMAL，按 `i` 开始输入，流式渲染 Markdown，状态栏实时显示用量与费用。
支持 AWS Bedrock · OpenAI 兼容 API（含本地 Ollama）· Anthropic 原生协议 · Intel NPU 本地推理。

### Codex 订阅（实验性）

运行 `hoshi auth codex login` 或在终端 NORMAL 中输入 `:login` 登录，再通过 `:model` 选择 Codex；也可使用 `hoshi --provider openai-codex --model <模型 ID>`。使用 `hoshi auth codex status` 查看登录状态、`hoshi auth codex logout` 删除 Hoshi 自己的凭证，无需代理或导入其他 CLI 的凭证。尚未完成真实账号联调，订阅资格及模型可用性取决于 OpenAI；限制详见 [实现文档](docs/codex-oauth.md)。

### xAI 订阅（实验性）

运行 `hoshi auth xai login` 或在终端 NORMAL 中输入 `:login xai`，再从 `:model` 选择 xAI；也可以指定 `--provider xai-oauth --model <模型 ID>`。状态和登出命令为 `hoshi auth xai status` / `hoshi auth xai logout`。无需代理；尚未进行真实账号联调，订阅资格和模型可用性由 xAI 决定。[实现与限制](docs/xai-oauth.md)。

### 阅读模式

终端（CLI）默认进入 NORMAL，可用 Vim 风格按键浏览对话。按 `:` 进入[命令模式](docs/command-mode.md)，例如输入 `:model` 后按 Enter 切换模型。按 Space 打开命令菜单。用 `/` 向下搜索对话，`?` 向上搜索；`n` 沿原方向查找下一处匹配，`N` 反向查找。Web 聊天不使用这些终端模式。

按 Enter、`i` 或点击输入区进入 INSERT。`/` 和 `:` 都按原文发送，只有以 `/skill:` 开头的技能调用例外。按 Esc 回到 NORMAL，保留草稿。INSERT 中按 `Alt+Z` 展开或收起输入框；长草稿可在输入区用鼠标滚轮滚动，右侧显示滚动条。生成期间也可使用这些操作。`Ctrl+A/E` 仍分别移到行首/行尾，`Ctrl+C` 保持原有清空草稿或中断行为。滚到末尾只恢复跟随最新内容，不切换模式。更多按键见 [模式说明](docs/modal-interaction.md) 和 [Vim 会话浏览手册](https://hoshi.iamcheyan.com/vim.html)。

## HX90 实测 · Qwen4

HX90 上的 Hoshi 与 Pi 1.4.0 调用同一台 MacBook M1 Max 上的 mlx-community/Qwen4-35B-A3B-6bit。每类任务各运行三次，轮换客户端顺序。两边使用同样的系统指令和用户提示，关闭思考、工具及历史，将输出上限设为 8192 token。

表中按 Hoshi / Pi 排列，数值为三轮中位数。

| 任务 | 输入 token | 输出 token | 总耗时（秒） | 端到端输出 token/s |
| --- | ---: | ---: | ---: | ---: |
| 日常对话 | 57 / 75 | 69 / 75 | 1.72 / 2.15 | 39.46 / 34.86 |
| 解释文档 | 84 / 102 | 127 / 167 | 2.37 / 3.58 | 55.59 / 45.62 |
| 解释代码 | 92 / 110 | 212 / 303 | 3.54 / 4.54 | 61.70 / 66.70 |

这组测试中，Hoshi 每次少用 18 个输入 token，三类任务的总耗时中位数都较短。答复长度也有差异，解释代码时 Pi 的端到端输出速度更高。端到端速度按每次请求的输出 token 数除以整个命令的运行时间计算，包含进程启动及网络耗时。首 token 延迟未做对比。

<details>
<summary>复现提示词与客户端设置</summary>

系统指令：Answer in Chinese. Use at most five lines. Use the supplied context and do not call tools.

- 日常对话：用两句话解释为什么夜空是黑的。
- 解释文档：用三条要点解释这段手册：服务只监听 127.0.0.1，Tailscale Serve 提供仅限 tailnet 的 HTTPS 访问。
- 解释代码：解释这个 Go 函数是否会修改调用者切片的长度或底层数组，并给出隔离底层数组的最小改法。func add(s []int, v int) []int { return append(s, v) }

这次测速使用的是当时的构建和参数。Hoshi 使用 --prompt --no-history --thinking off --max-input-tokens 6000 --max-output-tokens 8192，6000 的输入预算低于这一构建注册读文件工具的门槛。Pi 使用 --print --mode json --no-session --no-tools --no-extensions --no-mcp --no-skills --no-prompt-templates --no-context-files --offline --thinking off，模型配置的 maxTokens 为 8192。

</details>

## 等待回复

在交互终端发送消息后，等待正文约 120 毫秒会出现「正在生成回答…」动画。首段非空白正文到达时，动画清除，原地切换为 Markdown 预览。使用 `--stream=false` 时，动画持续到完整回答返回。等待期间可按 Ctrl+C 中断，出错或中断时会清除动画。

`NO_COLOR=1` 下仍会显示动画。重定向输出或使用 `TERM=dumb` 时直接输出普通文本。后端提供用量时，回复末尾显示整次请求的平均输出速度，其中包含等待首段正文的时间。

## 安装与升级

从 [GitHub Releases](https://github.com/iamcheyan/hoshi/releases/latest) 下载与你的系统和架构匹配的二进制，以及 `SHA256SUMS`。当前发布 Linux、Windows、macOS 的 amd64 和 arm64 构建。在下载目录中先验证文件，再安装到用户目录，例如：

从 v0.0.44 或更早的版本升级时，先通过 [v0.0.45](https://github.com/iamcheyan/hoshi/releases/tag/v0.0.45) 安装 Hoshi，再运行 hoshi update。v0.0.45 是旧资产名到 Hoshi 资产名的过渡版本。

```bash
# 从 GitHub Releases 下载（替换为对应平台）
asset=hoshi-linux-amd64
awk -v f="$asset" '$2 == f { print }' SHA256SUMS | sha256sum --check - &&
  install -D -m 755 "$asset" "$HOME/.local/bin/hoshi"
hoshi --version
```

```bash
# 从源码构建
git clone -b main https://github.com/iamcheyan/hoshi.git
cd hoshi && go test ./... && go build -o ./dist/hoshi ./cmd/hoshi
```

## 快速开始

```bash
# AWS Bedrock（默认后端）
aws sso login --profile work-sso
hoshi --profile work-sso --region us-east-1 --model amazon.nova-lite-v1:0

# OpenAI 兼容 / Ollama
hoshi --provider openai --model qwen2.5:1.5b

# 单次提问
hoshi -p "解释这段日志" < input.log

# 带文件附件
hoshi --name "读书笔记" @notes.md "概括第三章"
```

首次启动时若未设置模型，自动进入交互式选择菜单。
在 NORMAL 中输入 `:model` 切换模型。

### 收集启动诊断日志

将 `--debug-startup` 放在其他选项前，例如 `hoshi --debug-startup --provider openai --model qwen2.5:1.5b`。复现问题后正常退出，或等待启动报错。Hoshi 会在终端恢复后显示 `Hoshi startup logs:` 和目录路径。若终端已关闭，可在 Hoshi 状态目录的 `diagnostics/run-*` 中按时间查找本次目录。状态目录通常为 `~/.local/state/hoshi`（Windows 上为用户目录下的 `.local\state\hoshi`），设置绝对路径 `XDG_STATE_HOME` 时使用其下的 `hoshi`，已有旧数据的安装也可能使用 `hanashi`。

反馈问题时可附上本次目录中的 `.log` 文件。日志记录当前窗口及其标签子进程的启动阶段、耗时、失败类别和退出。日志使用当前用户私有权限，只记录固定事件和统计信息。提示词、会话内容、环境变量、凭据、原始错误及私人路径均不会写入日志。日志无法创建或写入时，Hoshi 仍会继续启动。

## 功能

| | |
|---|---|
| **多标签工作区** | 每次启动独立管理标签、输入、尺寸和滚动位置，同一目录也互不连接。`Alt+N` 在当前目录新建独立会话。用 `:resume` 打开历史，若另一交互式 Hoshi 已打开同一会话，后打开者只能浏览已保存的历史，不显示实时画面。原窗口释放会话后重新打开即可继续。`--no-tabs` 使用单会话界面。 |
| **工具模式** | `chat`（纯对话）· `readonly`（默认，ls / find / grep / read）· `full`（+ write / edit / shell） |
| **费用追踪** | 按 token 计价，缓存命中率、上下文占比、累计金额 |
| **流式 Markdown** | 边生成边排版，历史保留原始格式 |
| **阅读模式** | NORMAL 中用 Vim 风格按键浏览对话（`h/j/k/l`、`g/G`） |
| **任务队列** | 生成中可继续输入，消息排队后在工具边界自动插入（插话 / 后续两种时机） |
| **插件系统** | JSON manifest，提供 `xerj` |
| **会话持久化** | Pi v3 JSONL，支持分支、fork 与 `:history` 搜索恢复 |
| **网页聊天** | 在终端用 `Space w` 或 `:web start` 启动本机后台服务，`:web status` 查看地址，`:web stop` 停止。左栏汇集各工作区会话，打开后显示所属目录。仅聊天，不调用工具。 |
| **供应商自动发现** | 环境变量中的 API Key 自动识别，并行查询模型列表 |
| **联网搜索** | Tavily · Brave · SearXNG |
| **自更新** | `hoshi update` 或 `:update`，SHA-256 校验 |

### 按键约定

| 按键 | 行为 |
|------|------|
| `Esc` | 从 INSERT 返回 NORMAL，或先关闭弹层；生成中**不**中断 |
| `Ctrl+C` | 生成中中断回复；输入框为空时连按两次退出程序 |
| NORMAL `:` | 进入命令模式，Enter 执行，Esc 取消 |
| INSERT `Enter` · `Alt+Enter` | 发送消息；生成中分别为插话、排队 |
| INSERT `@文件` | 附加本地文件（文本 / PNG / JPEG，≤ 16 MiB） |
| `Alt+N` · `Alt+F` | 多标签：新建空白标签页 · 分叉当前标签页 |
| `Alt+T` · `Alt+Left/Right` | 多标签：打开/关闭标签列表（含已隐藏标签，可回车或点击重开）· 在已打开标签间切换 |
| `Alt+W` · `Alt+D` | 多标签：隐藏当前标签页（进程仍在后台运行）· 查看当前标签相对分叉基线的 diff |
| `Alt+S` · `Alt+R` · `Alt+Q` | 多标签：停止当前标签进程 · 重试/重启当前标签 · 退出当前窗口及其标签进程，不影响其他窗口 |
| 顶栏鼠标操作 | 点左侧菜单图标切换列表、点标签切换、点当前/悬停标签关闭图标隐藏、点右侧 `+` 新建标签 |

## 常用命令

| 终端命令（从 NORMAL 输入） | 说明 |
|------|------|
| `:model` | 选择或下载模型（支持 Ollama 自动发现） |
| `:think on\|off\|auto` | 推理模式（默认 off）；`on` 和 `auto` 会在终端单独显示 API 返回的推理文本或摘要 |
| `:style brief\|normal\|detailed` | 回答风格（`chat-only` 仅可经 `--style` 传入） |
| `:harness chat\|readonly\|full` | 工具权限 |
| `:queue` | 查看与管理排队消息（`steer` / `later` / `drop` / `clear`） |
| `:session` · `:history` | 会话信息 · 搜索并恢复历史会话 |
| `:new` · `:fork` · `:tree` | 新建会话 · 分支 · 切换分支 |
| `:tabnew` · `:tabfork [任务]` · `:tabs` · `:tabclose` · `:tabdiff` | 多标签模式：新建标签 · 分叉标签（可选直接附带任务）· 标签列表 · 隐藏标签 · 查看标签 diff |
| `:compact [force]` | 压缩历史。若默认保留范围覆盖整个会话，使用 [force](docs/configuration.md#context-compaction) 尝试缩小保留范围 |
| `:tokens` · `:changes` | Token 用量 · 本轮文件变更 |
| `:index` | 工作区检索（XERJ） |
| `:export` · `:update` · `:lang` | 导出 · 更新 · 语言 |
| `:theme` · `Space u t` | 选择内置、自定义 JSON 或本机 Neovim 主题 |

## 配色主题

在 NORMAL 模式按 `Space u t`，输入主题名筛选，按 `Enter` 应用。开启历史记录时，Hoshi 会记住你的选择。用 `hoshi --theme kanagawa` 可以只为本次启动指定主题。

### 使用本机 Neovim 主题

运行 `hoshi theme list --source nvim` 查看已发现的配色。如果列表中有 `nvim:retro-82`，可在 NORMAL 模式输入 `:theme nvim:retro-82`。Hoshi 独立保存选择，默认不跟随 Neovim 切换主题。

**只选择你信任的插件。** 首次导入或插件更新后，Hoshi 会在无界面 Neovim 中执行配色脚本并缓存结果，跳过你的 `init.lua`。若要保留个人配色调整，请参考[从 Neovim 导出快照](docs/theme.md#import-a-neovim-colorscheme)。

### 自定义 JSON 主题

将以下内容保存到 `~/.config/hoshi/themes/ocean.json`，然后输入 `:theme ocean`。这个示例继承 `kanagawa`，用 Neovim 的 `Normal` 高亮组设置正文颜色和背景。

```json
{
  "name": "ocean",
  "extends": "kanagawa",
  "highlights": {
    "Normal": {"fg": "#DADCEA", "bg": "#00172E"}
  }
}
```

使用 JSON 主题无需安装 Neovim。编辑当前主题或其父主题的 JSON 文件后，Hoshi 会自动重新加载。更多示例见[主题指南](docs/theme.md)。

## 供应商

| 类型 | 后端 |
|------|------|
| **默认** | AWS Bedrock（SSO / Profile / IAM） |
| **OpenAI 兼容** | Anthropic · OpenAI · Gemini · DeepSeek · OpenRouter · Groq · Mistral · xAI · Moonshot · Together · Fireworks · Cerebras · NVIDIA · SiliconFlow · DashScope · Z.AI · Ollama |
| **本地推理** | Intel NPU（OpenVINO GenAI） |

通过环境变量自动识别（如 `ANTHROPIC_API_KEY`、`OPENAI_API_KEY`）。
详见 **[配置文档](docs/configuration.md)**。

## 配置

| 路径 | 格式 | 用途 |
|------|------|------|
| `~/.config/hoshi/settings.json` | JSON | 用户设置，含 `hoshi.ui.theme` |
| `~/.config/hoshi/themes/*.json` | JSON | 自定义配色主题 |
| `~/.config/hoshi/config.toml` | TOML | 用户配置 |
| `~/.pi/agent/settings.json` | JSON | Pi 兼容配置 |
| `.pi/settings.json` | JSON | 项目配置 |
| `~/.local/state/hoshi/runtime-preferences.json` | JSON | 运行时偏好（自动保存） |

示例：[config.example.toml](config.example.toml) · [settings.example.json](settings.example.json)

## 发布

推送 `main` → 测试 → 构建六平台二进制与插件包 → 自动创建 Release。
也可手动触发 `workflow_dispatch` 选择 bump 类型。

## 文档

| 文档 | 内容 |
|------|------|
| [配置参考](docs/configuration.md) | 完整配置项说明 |
| [工具模式](docs/harness.md) | 安全边界与权限 |
| [插件系统](docs/plugins.md) | 安装、打包与管理 |
| [终端交互](docs/terminal-interaction.md) | 交互规范、多标签宿主与排队机制 |
| [工具活动显示](docs/tool-activity-design.md) | 输出与展开规则 |
| [会话兼容性](docs/session-compatibility.md) | Pi JSONL 兼容 |
| [配色主题](docs/theme.md) | 主题列表 |

---

<div align="center">

[English](README.en.md) · [日本語](README.ja.md) · [中文](README.md)

</div>