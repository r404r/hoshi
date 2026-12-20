<div align="center">

<h1>hoshi</h1>

<strong>Cross-platform Terminal AI Chat Tool</strong>

Linux · macOS · Windows

[![Release](https://img.shields.io/github/v/release/iamcheyan/hoshi)](https://github.com/iamcheyan/hoshi/releases)
[![Go](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)](go.mod)
[![License](https://img.shields.io/badge/License-MIT-blue)](LICENSE)

[Install](#install) · [Quick Start](#quick-start) · [Features](#features) · [Commands](#commands) · [Docs](#docs)

</div>

Launches straight into an input prompt, streams Markdown in real time, and shows usage and cost in the status bar.
Supports AWS Bedrock · OpenAI-compatible APIs (incl. local Ollama) · Anthropic native protocol · Intel NPU local inference.

## Experimental Codex subscription

Sign in with `hoshi auth codex login` (or `/login` in Hoshi), then select Codex in `/model` or start with `hoshi --provider openai-codex --model <model>`. Use `hoshi auth codex status` or `hoshi auth codex logout` to manage Hoshi's separate credentials. No proxy or imported CLI credentials are needed. Subscription eligibility and model availability depend on OpenAI; real-account verification is still pending. See [Codex OAuth](docs/codex-oauth.md) for limitations.

## Experimental xAI subscription

Run `hoshi auth xai login` or `/login xai`, then select xAI in `/model`, or start with `--provider xai-oauth --model <model>`. Use `hoshi auth xai status` and `hoshi auth xai logout` to manage local credentials. No proxy is required. Real-account verification is pending; account eligibility and model availability depend on xAI. See [xAI OAuth](docs/xai-oauth.md).

## Install

```bash
# Download from GitHub Releases (replace with your platform)
asset=hoshi-linux-amd64
awk -v f="$asset" '$2 == f { print }' SHA256SUMS | sha256sum --check - &&
  install -D -m 755 "$asset" "$HOME/.local/bin/hoshi"
hoshi --version
```

```bash
# Build from source
git clone -b main https://github.com/iamcheyan/hoshi.git
cd hoshi && go test ./... && go build -o ./dist/hoshi ./cmd/hoshi
```

## Quick Start

```bash
# AWS Bedrock (default backend)
aws sso login --profile work-sso
hoshi --profile work-sso --region us-east-1 --model amazon.nova-lite-v1:0

# OpenAI-compatible / Ollama
hoshi --provider openai --model qwen2.5:1.5b

# Single-shot query
hoshi -p "Explain this log" < input.log

# With file attachment
hoshi --name "Reading Notes" @notes.md "Summarize chapter 3"
```

On first launch without a configured model, an interactive selection menu appears.
Type `/model` at any time to switch models.

### Collecting startup diagnostics

Put `--debug-startup` before other options, for example `hoshi --debug-startup --provider openai --model qwen2.5:1.5b`. Reproduce the issue and quit normally or let startup fail. Hoshi prints `Hoshi startup logs:` and the directory path after restoring the terminal. If the terminal is closed, look for the matching `diagnostics/run-*` directory by time in the Hoshi state directory. The usual location is `~/.local/state/hoshi` (`.local\state\hoshi` under your Windows user directory), or `hoshi` under an absolute `XDG_STATE_HOME`. Existing installations may use the legacy `hanashi` state directory.

Attach the `.log` files from that run to your report. The frontend, newly started workspace owner, and tab children write separate files with startup timing, connection waits, locks, failure categories, and exits. When attaching to an existing owner, the new directory contains the frontend log and the owner keeps its original settings. Logs use private permissions and contain fixed event names and statistics. They exclude prompts, conversations, environment values, credentials, raw errors, and private paths. Hoshi continues starting if logs cannot be created or written.

## Features

| | |
|---|---|
| **Workspace Tabs** | Interactive full-screen sessions launch a multi-tab host when history is enabled, a model is configured, and no specific session/positional input is given; pass `--no-tabs` for the single-session UI. Closing a tab hides it while its process keeps running |
| **Tool Modes** | `chat` (conversation only) · `readonly` (default: ls / find / grep / read) · `full` (+ write / edit / shell) |
| **Cost Tracking** | Per-token pricing, cache hit rate, context usage, cumulative cost |
| **Streaming Markdown** | Renders as it generates, history preserves original format |
| **Reading Mode** | NORMAL is a Vim-style conversation view (`h/j/k/l`, `g/G`) |
| **Task Queue** | Keep typing while generating; queued messages are injected at tool boundaries (steer / follow-up timing) |
| **Plugin System** | JSON manifest, ships with `xerj` |
| **Session Persistence** | Pi v3 JSONL with branching, fork, and `/history` search-and-resume |
| **Web Chat** | Use `Space w` or `/web start` to start a local background service, `/web status` to see its address and `/web stop` to stop it. Browse chats across workspaces and open one to see its directory. No tools are enabled. |
| **Provider Auto-discovery** | Detects API keys in environment variables, queries model lists in parallel |
| **Web Search** | Tavily · Brave · SearXNG |
| **Self-update** | `hoshi update` or `/update`, SHA-256 verified |

### Key Bindings

| Key | Behavior |
|-----|----------|
| `Esc` | Return from INSERT to NORMAL or dismiss the active popup; never interrupts generation |
| `Ctrl+C` | Interrupt generation; press twice on an empty prompt to quit |
| `Enter` | Send; queues the message while generating |
| `/` · `@file` | Command completion · attach a local file (text / PNG / JPEG, ≤ 16 MiB) |
| `Alt+N` · `Alt+F` | Tabs: open a new blank tab · fork the current tab |
| `Alt+T` · `Alt+Left/Right` | Tabs: toggle tab list (includes closed tabs; Enter or click to reopen) · switch open tabs |
| `Alt+W` · `Alt+D` | Tabs: hide the current tab (process keeps running in background) · show tab diff against fork baseline |
| `Alt+S` · `Alt+R` · `Alt+Q` | Tabs: stop current tab process · retry/restart current tab · quit tab host |
| Top bar mouse | Click left menu icon for list, tab to switch, active/hovered tab close icon to hide, `+` on the right for a new tab |

## Commands

| Command | Description |
|---------|-------------|
| `/model` | Select or download a model (Ollama auto-detection) |
| `/think on\|off\|auto` | Reasoning mode (default: off) |
| `/style brief\|normal\|detailed` | Response style (`chat-only` only via `--style`) |
| `/harness chat\|readonly\|full` | Tool permissions |
| `/queue` | Manage queued messages (`steer` / `later` / `drop` / `clear`) |
| `/session` · `/history` | Session info · search and resume sessions |
| `/new` · `/fork` · `/tree` | New session · branch · switch branches |
| `/tabnew` · `/tabfork [task]` · `/tabs` · `/tabclose` · `/tabdiff` | Tab mode: new tab · fork tab (with optional task) · tab list · hide tab · show tab diff |
| `/compact [force]` | Summarize history. Use [force](docs/configuration.md#context-compaction) to retain less history if needed. |
| `/tokens` · `/changes` | Token usage · file changes this turn |
| `/index` | Workspace search (XERJ) |
| `/export` · `/update` · `/lang` | Export · update · language |
| `:theme` · `Space u t` | Choose a built-in, custom JSON or installed Neovim theme |

## Color themes

In NORMAL mode, press `Space u t`, type to filter and press `Enter` to apply a theme. Hoshi remembers your choice when history is enabled. Use `hoshi --theme kanagawa` to override it for one run.

### Use an installed Neovim theme

Run `hoshi theme list --source nvim` to see the colorschemes Hoshi found. If you see `nvim:retro-82`, enter `:theme nvim:retro-82` in NORMAL mode. Hoshi keeps its own selection. Changing themes in Neovim leaves Hoshi unchanged by default.

**Only choose plugins you trust.** On first import and after plugin updates, Hoshi runs the colorscheme in headless Neovim, skips your `init.lua` and caches the palette. To include your personal tweaks, [export a snapshot from Neovim](docs/theme.md#import-a-neovim-colorscheme).

### Create a JSON theme

Save the following as `~/.config/hoshi/themes/ocean.json` and enter `:theme ocean`. This example inherits `kanagawa` and sets the text and background colors using Neovim’s `Normal` highlight group.

```json
{
  "name": "ocean",
  "extends": "kanagawa",
  "highlights": {
    "Normal": {"fg": "#DADCEA", "bg": "#00172E"}
  }
}
```

JSON themes work without Neovim. Hoshi automatically reloads changes to the active JSON theme or its parent. See the [theme guide](docs/theme.md) for more examples.

## Providers

| Type | Backend |
|------|---------|
| **Default** | AWS Bedrock (SSO / Profile / IAM) |
| **OpenAI-compatible** | Anthropic · OpenAI · Gemini · DeepSeek · OpenRouter · Groq · Mistral · xAI · Moonshot · Together · Fireworks · Cerebras · NVIDIA · SiliconFlow · DashScope · Z.AI · Ollama |
| **Local Inference** | Intel NPU (OpenVINO GenAI) |

Auto-detected via environment variables (e.g. `ANTHROPIC_API_KEY`, `OPENAI_API_KEY`).
See **[Configuration Docs](docs/configuration.md)** for details.

## Configuration

| Path | Format | Purpose |
|------|--------|---------|
| `~/.config/hoshi/settings.json` | JSON | User settings, including `hoshi.ui.theme` |
| `~/.config/hoshi/themes/*.json` | JSON | Custom color themes |
| `~/.config/hoshi/config.toml` | TOML | User config |
| `~/.pi/agent/settings.json` | JSON | Pi-compatible config |
| `.pi/settings.json` | JSON | Project config |
| `~/.local/state/hoshi/runtime-preferences.json` | JSON | Runtime preferences (auto-saved) |

Examples: [config.example.toml](config.example.toml) · [settings.example.json](settings.example.json)

## Releases

Push to `main` → tests → build 6-platform binaries + plugin packages → auto-create Release.
Manual `workflow_dispatch` with bump type also available.

## Docs

| Document | Content |
|----------|---------|
| [Configuration](docs/configuration.md) | Full config reference |
| [Tool Modes](docs/harness.md) | Security boundaries and permissions |
| [Plugins](docs/plugins.md) | Install, packaging, and management |
| [Terminal Interaction](docs/terminal-interaction.md) | Interaction spec, tab host, and task queue |
| [Tool Activity](docs/tool-activity-design.md) | Output and expansion rules |
| [Session Compat](docs/session-compatibility.md) | Pi JSONL compatibility |
| [Themes](docs/theme.md) | Color themes |

---

<div align="center">

[English](README.en.md) · [日本語](README.ja.md) · [中文](README.md)

</div>