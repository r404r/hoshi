# Hoshi Agent 指南

本仓库是 [hoshi](https://github.com/iamcheyan/hoshi) 的源码仓库——跨平台（Linux / macOS / Windows）终端 AI 聊天工具，Go 语言编写。

## 基本信息

- **模块**：`github.com/iamcheyan/hoshi`，Go 1.26
- **入口**：`cmd/hoshi/main.go`
- **构建**：`go build -o ./dist/hoshi ./cmd/hoshi`
- **测试**：`go test ./...`
- **远程仓库**：`https://github.com/iamcheyan/hoshi.git`（公开仓库）

## 目录结构

```
cmd/hoshi/          ← 主命令及所有功能模块（82 个 .go 文件）
  main.go           ← CLI 入口与标志解析
  harness.go        ← 工具调度（chat / readonly / full 模式）
  commands.go       ← /session /resume /show 等斜杠命令
  full_tools.go     ← write/edit/shell 工具实现
  footer.go         ← 状态栏（用量、模型、上下文占比）
  markdown.go       ← Markdown 流式渲染
  authorization.go  ← 工作区外写入确认逻辑
  ...

internal/            ← 核心库（145 个 .go 文件）
  chat/             ← 对话逻辑、工具注册
  terminal/         ← TUI 渲染、全屏模式、Vim 浏览、编辑器
  store/            ← 会话持久化（Pi v3 JSONL）、compaction
  session/          ← 会话管理
  images/           ← 图片处理
  webchat/          ← 本地 Web 聊天服务
  theme/            ← 配色主题
  update/           ← 自更新逻辑
  pimsg/            ← Pi 消息格式兼容

scripts/             ← 构建与维护脚本
  test-chat-window.py
  update-bedrock-prices.py

docs/                ← 项目文档
  configuration.md   ← 配置参考
  harness.md         ← harness 模式与安全边界
  pi-harness-compatibility.md
  pi-tool-ui-compatibility.md
  session-compatibility.md
  theme.md
  ui-feedback-guidelines.md
  maintenance-review.md
```

## 后端提供者

| 提供者 | 说明 |
|---|---|
| **AWS Bedrock** | 默认；支持 SSO、跨区域、内置价目表 |
| **OpenAI 兼容** | `config.toml` 中 `[openai]` 配置 endpoint/model |
| **Intel NPU** | OpenVINO 本地推理 |

## 工具模式（Harness）

| 模式 | 工具范围 | 说明 |
|---|---|---|
| `chat` | 无 | 纯对话 |
| `readonly`（默认） | ls / find / grep / read | 只读，可访问工作区外文件 |
| `full` | + write / edit / shell | 显式启用；工作区内写入直接执行，外写入逐次确认 |

`full` 模式不是沙箱；shell 以当前用户权限直接执行。

## 发布流程

- 推送到 `main` 触发 `.github/workflows/go-release.yml`
- 自动构建 Linux / macOS / Windows × amd64 / arm64 二进制
- 生成 `SHA256SUMS`，创建 GitHub Release
- 也可通过 `workflow_dispatch` 手动触发并选择 bump 类型（patch / minor / major）
- 当前最新 tag：`v0.0.70`（GitHub Release 比本地 tag 更新）

## 分支惯例

- `main` — 稳定分支，触发自动发布
- `issue-*` — issue 驱动的 worktree 分支
- `handoff/*` — 机器间交接快照

## 提交规范

使用 conventional commits 前缀：

- `feat:` 新功能
- `fix:` 修复
- `chore:` 维护 / 依赖更新
- `test:` 测试
- `docs:` 文档
- `refactor:` 重构

## 配置

用户配置位于 `~/.config/hoshi/config.toml`，参考仓库内 `config.example.toml`。不在仓库中存放任何密钥或凭据。

## 终端图标与字体

- 终端界面需要图标时，优先使用 Nerd Font 图标，不使用 emoji 图标；例如搜索使用 Nerd Font `U+F002`（``）。
- 图标用于辅助识别，状态和操作应有文字说明，不能只依赖图标或颜色传达重要信息。
- 考虑用户终端未安装 Nerd Font 的情况：提供可读的文本或字符回退，或者至少确保图标缺失不会影响操作和理解；不要假定所有平台都能显示私有区字符。
- 排版和截断按终端显示宽度处理，不按字节长度计算；修改图标后检查窄终端、换行、对齐及展开交互，并补充相关测试。

## 注意事项

- 仓库是 **公开的**，不要提交密钥、token 或个人路径
- `.gitignore` 排除 `__pycache__/`、`.venv/` 等
- `dist/` 下有本地构建产物，不入库
- 测试覆盖终端交互（`scripts/test-chat-window.py`）和 Go 单元测试