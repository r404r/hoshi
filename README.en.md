<div align="center">

<h1>hoshi</h1>

<strong>Cross-platform Terminal AI Chat Tool</strong>

Linux · macOS · Windows

[![Release](https://img.shields.io/github/v/release/iamcheyan/hoshi)](https://github.com/iamcheyan/hoshi/releases)
[![Go](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)](go.mod)
[![License](https://img.shields.io/badge/License-MIT-blue)](LICENSE)

[Install](#install) · [Quick Start](#quick-start) · [Features](#features) · [Commands](#commands) · [Docs](#docs)

</div>

Launches straight into an input prompt, streams Markdown in real time, and shows usage and cost in the status bar. Supports AWS Bedrock, OpenAI-compatible APIs (including local Ollama), Anthropic native protocol, and Intel NPU local inference.

## Experimental Features

### Codex Subscription

Sign in with `hoshi auth codex login` (or `:login` in Hoshi), then select Codex via `:model`. You can also start directly with `hoshi --provider openai-codex --model <model>`.

Use `hoshi auth codex status` to check login state and `hoshi auth codex logout` to remove Hoshi's own credentials. No proxy or imported CLI credentials needed.

> Real-account verification is still pending. Subscription eligibility and model availability depend on OpenAI. See [Codex OAuth](docs/codex-oauth.md) for limitations.

### xAI Subscription

Run `hoshi auth xai login` or `:login xai`, then select xAI in `:model`, or start with `--provider xai-oauth --model <model>`. Use `hoshi auth xai status` and `hoshi auth xai logout` to manage local credentials. No proxy required.

> Real-account verification is pending. Account eligibility and model availability depend on xAI. See [xAI OAuth](docs/xai-oauth.md).

## Reading Mode

The terminal (CLI) defaults to NORMAL mode with Vim-style conversation browsing:

- `h/j/k/l` — basic navigation
- `g/G` — jump to top/bottom
- `/` — search down, `?` — search up
- `n` / `N` — find next/previous match

Press `:` to enter [command mode](docs/command-mode.md), e.g. type `:model` then Enter to switch models. Press Space to open the command menu. Web chat does not use these terminal modes.

Press Enter, `i`, or click the input area to enter INSERT mode. Both `/` and `:` are sent as plain text, except skill calls starting with `/skill:`. Press Esc to return to NORMAL, preserving your draft.

In INSERT mode, press `Alt+Z` to expand or collapse the input box. Long drafts can be scrolled with the mouse wheel in the input area, with a scrollbar on the right. These work during generation too. `Ctrl+A/E` move to line start/end, `Ctrl+C` preserves the original clear-draft or interrupt behavior. Scrolling to the bottom only restores following the latest content, without switching modes.

More key bindings: [Modal Interaction](docs/modal-interaction.md) and [Vim Session Browsing Guide](https://hoshi.iamcheyan.com/vim.html).

## HX90 Benchmark · Qwen4

Hoshi and Pi 1.4.0 both call mlx-community/Qwen4-35B-A3B-6bit on a MacBook M1 Max. Each task runs three times with alternating client order. Both sides use the same system prompt and user prompt, with thinking, tools, and history disabled, and output capped at 8192 tokens.

Values are ordered as Hoshi / Pi, medians across three runs.

| Task | Input tokens | Output tokens | Wall time (s) | End-to-end output tok/s |
| --- | ---: | ---: | ---: | ---: |
| Casual chat | 57 / 75 | 69 / 75 | 1.72 / 2.15 | 39.46 / 34.86 |
| Explain docs | 84 / 102 | 127 / 167 | 2.37 / 3.58 | 55.59 / 45.62 |
| Explain code | 92 / 110 | 212 / 303 | 3.54 / 4.54 | 61.70 / 66.70 |

In this benchmark, Hoshi uses 18 fewer input tokens per request and has shorter median wall times across all three tasks. Response lengths also differ; Pi has higher end-to-end output speed on the code explanation task. End-to-end speed is calculated as output tokens divided by total command runtime, including process startup and network time. First-token latency was not compared.

<details>
<summary>Reproduction prompts and client settings</summary>

System prompt: Answer in Chinese. Use at most five lines. Use the supplied context and do not call tools.

- Casual chat: Explain in two sentences why the night sky is dark.
- Explain docs: Summarize in three points this manual: the service listens only on 127.0.0.1, and Tailscale Serve provides tailnet-only HTTPS access.
- Explain code: Explain whether this Go function modifies the caller's slice length or backing array, and give a minimal fix to isolate the backing array. func add(s []int, v int) []int { return append(s, v) }

These benchmarks use the build and parameters at the time. Hoshi uses `--prompt --no-history --thinking off --max-input-tokens 6000 --max-output-tokens 8192`; the 6000-token input budget is below the threshold for registering file-read tools in this build. Pi uses `--print --mode json --no-session --no-tools --no-extensions --no-mcp --no-skills --no-prompt-templates --no-context-files --offline --thinking off`, with model maxTokens set to 8192.

</details>

## Waiting for a Response

After sending a message in the interactive terminal, a "Generating response…" animation appears after approximately 120 ms of waiting. When the first non-blank content arrives, the animation clears and is replaced in-place by the Markdown preview. With `--stream=false`, the animation persists until the full response is returned. Press Ctrl+C during the wait to interrupt; the animation clears on error or interruption.

The animation still appears with `NO_COLOR=1`. When output is redirected or `TERM=dumb` is set, plain text is output instead. When the backend provides usage data, the average output speed for the entire request is shown at the end of the response, including time waiting for the first content segment.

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

Upgrading from v0.0.44 or earlier: install via [v0.0.45](https://github.com/iamcheyan/hoshi/releases/tag/v0.0.45) first, then run `hoshi update`. v0.0.45 is the transition release from old asset names to Hoshi asset names.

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

On first launch without a configured model, an interactive selection menu appears. Type `:model` at any time to switch models.

### Collecting Startup Diagnostics

Put `--debug-startup` before other options, e.g. `hoshi --debug-startup --provider openai --model qwen2.5:1.5b`. Reproduce the issue and quit normally or let startup fail. Hoshi prints `Hoshi startup logs:` and the directory path after restoring the terminal.

If the terminal is closed, look for the matching `diagnostics/run-*` directory by time in the Hoshi state directory. The usual location is `~/.local/state/hoshi` (`.local\state\hoshi` under your Windows user directory), or `hoshi` under an absolute `XDG_STATE_HOME`. Existing installations may use the legacy `hanashi` state directory.

Attach the `.log` files from that run to your report. The frontend, newly started workspace owner, and tab children write separate files with startup timing, connection waits, locks, failure categories, and exits. When attaching to an existing owner, the new directory contains the frontend log and the owner keeps its original settings. Logs use private permissions and contain fixed event names and statistics. They exclude prompts, conversations, environment values, credentials, raw errors, and private paths. Hoshi continues starting if logs cannot be created or written.

## Features

| | | |
|---|---|---|
| **Workspace Tabs** | Interactive full-screen sessions launch a multi-tab host when history is enabled, a model is configured, and no specific session/positional input is given; pass `--no-tabs` for the single-session UI. Closing a tab hides it while its process keeps running |
| **Tool Modes** | `chat` (conversation only) · `readonly` (default: ls / find / grep / read) · `full` (+ write / edit / shell) |
| **Cost Tracking** | Per-token pricing, cache hit rate, context usage, cumulative cost |
| **Streaming Markdown** | Renders as it generates, history preserves original format |
| **Reading Mode** | NORMAL is a Vim-style conversation view (`h/j/k/l`, `g/G`) |
| **Task Queue** | Keep typing while generating; queued messages are injected at tool boundaries (steer / follow-up timing) |
| **Session Persistence** | Pi v3 JSONL with branching, fork, and `:history` search-and-resume |
| **Web Chat** | Use `Space w` or `:web start` to start a local background service, `:web status` to see its address and `:web stop` to stop it. Browse chats across workspaces and open one to see its directory. No tools are enabled. |
| **Provider Auto-discovery** | Detects API keys in environment variables, queries model lists in parallel |
| **Web Search** | Tavily · Brave · SearXNG |
| **Self-update** | `hoshi update` or `:update`, SHA-256 verified |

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
| `:model` | Select or download a model (Ollama auto-detection) |
| `:think on\|off\|auto` | Reasoning mode (default: off) |
| `:style brief\|normal\|detailed` | Response style (`chat-only` only via `--style`) |
| `:harness chat\|readonly\|full` | Tool permissions |
| `:queue` | Manage queued messages (`steer` / `later` / `drop` / `clear`) |
| `:session` · `:history` | Session info · search and resume sessions |
| `:new` · `:fork` · `:tree` | New session · branch · switch branches |
| `:tabnew` · `:tabfork [task]` · `:tabs` · `:tabclose` · `:tabdiff` | Tab mode: new tab · fork tab (with optional task) · tab list · hide tab · show tab diff |
| `:compact [force]` | Summarize history. Use [force](docs/configuration.md#context-compaction) to retain less history if needed. |
| `:tokens` · `:changes` | Token usage · file changes this turn |
| `:export` · `:update` · `:lang` | Export · update · language |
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

Push to `main` → tests → build 6-platform binaries → auto-create Release.
Manual `workflow_dispatch` with bump type also available.

## Docs

| Document | Content |
|----------|---------|
| [Configuration](docs/configuration.md) | Full config reference |
| [Tool Modes](docs/harness.md) | Security boundaries and permissions |
| [Terminal Interaction](docs/terminal-interaction.md) | Interaction spec, tab host, and task queue |
| [Tool Activity](docs/tool-activity-design.md) | Output and expansion rules |
| [Session Compat](docs/session-compatibility.md) | Pi JSONL compatibility |
| [Themes](docs/theme.md) | Color themes |

---

<div align="center">

[English](README.en.md) · [日本語](README.ja.md) · [中文](README.md)

</div>