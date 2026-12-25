# Pi-compatible configuration

Hoshi reads Pi's JSON settings format. The shared user file is `~/.pi/agent/settings.json`; project settings belong in `.pi/settings.json`. Project settings override user settings, and command-line flags override both. Hoshi also accepts a JSON file passed to `--config`. The default Hoshi JSON location `~/.config/hoshi/settings.json` is loaded as an additional user layer.

Copy [settings.example.json](../settings.example.json) to either Pi settings location to start. The file keeps Pi's top-level JSON structure, so the same file can be opened by either program. Hoshi applies supported shared fields and accepts unknown Pi fields without rewriting or rejecting the file. Pi-only settings that Hoshi has not implemented remain inert in Hoshi. Hoshi-specific settings live under `hoshi` so Pi can ignore them. Hoshi never writes runtime choices back into `settings.json`.

## Shared Pi fields Hoshi consumes

| Pi field | Hoshi behavior |
| --- | --- |
| `hoshi.defaultProvider`, `hoshi.defaultModel` in `models.json` | Select a provider and model from Hoshi's Pi-compatible model registry. Model definitions, defaults, endpoints, context sizes, and provider credentials belong in `models.json`; reference environment variables for credentials. |
| `hoshi.configSource` | Choose the model registry used by Hoshi: `pi` reads `~/.pi/agent/models.json`; `hoshi` reads `~/.config/hoshi/models.json`. The Settings menu can switch this choice and creates the selected file when it is missing. |
| `defaultThinkingLevel`, `modelThinkingLevels` | Map Pi thinking levels to Hoshi's supported on/off/auto modes. Provider-specific thinking controls can differ. |
| `steeringMode`, `followUpMode`, legacy `queueMode` | Set busy-time message queue behavior. |
| `defaultTools` | When explicitly set, selects Pi-named tools. `bash` maps to Hoshi's shell implementation. `+name` and `-name` entries merge with the inherited selection. With no explicit field, Hoshi keeps its own default read-only tools. A Pi tool list never changes Hoshi's harness mode. Writes and shell are available only when the user separately selects Hoshi's `full` harness. Shell commands then run like Pi's built-in bash tool; writes outside the workspace still require Hoshi's approval. |
| `sessionDir` | Select the Pi-compatible session directory. |
| `compaction`, `retry` | Configure compaction thresholds and provider retry behavior. |
| `theme`, `tuiMode` | Map supported theme and fullscreen choices. |
| `ui.relative_number` | Display Neovim-style relative line numbers in the modal transcript reader; toggle in Settings or with `:set relativenumber`. |
| `ui.show_scrollbar` | Show the transcript scrollbar (default: true); toggle in Settings. Hiding it does not disable scrolling or affect the draft editor scrollbar. |

`settings.json` contains runtime and Pi-compatible interaction settings; model defaults and definitions live in Hoshi's `models.json`. Pi’s `images.autoResize` and `images.blockImages` fields apply to read-tool images and provider-bound requests. Hoshi retains images in the session when the selected model is text-only, then substitutes Pi’s model-specific placeholder when building the request. The read tool uses a 2000-pixel edge and 4.5 MiB base64 payload budget by default, and loads the selected provider/model `inputLimits.images.resize` overrides from Hoshi’s Pi-compatible `~/.config/hoshi/models.json`. Hoshi keeps its own hard byte and dimension caps. Supported images that already fit are passed through unchanged; images that require resizing are re-encoded, with EXIF orientation applied before output.

Pi configuration fields that Hoshi does not implement, including extensions, package loading, Pi Skills, provider-specific retry tuning, terminal-specific rendering, analytics, and branch-summary prompts, remain valid in the file but have no effect in Hoshi. Custom Pi extension tools are kept in `defaultTools` but cannot run unless Hoshi implements them. Project trust is not inferred from a copied settings file. Hoshi's `hoshi.chat.readOutside` setting can further restrict absolute paths.

## Hoshi-specific fields

Put Hoshi settings under the top-level `hoshi` object. Their nested names use the same camelCase convention as Pi. For example:

```json
{
  "hoshi": {
    "configSource": "pi",
    "chat": {
      "systemPrompt": "Follow the repository conventions.",
      "readOutside": false,
      "harness": "full"
    },
    "openai": {
      "endpoint": "http://localhost:11434/v1/chat/completions",
      "responseTimeout": "10m"
    },
    "ui": {
      "language": "en",
      "theme": "blue"
    }
  }
}
```

Supported Hoshi sections are `aws`, `openai`, `chat`, `history`, `images`, `index`, `search`, `models`, `ui`, `web`, and `npu`. Their field names match the legacy TOML schema after converting snake_case to camelCase. Hoshi-only options must stay under `hoshi`, which lets Pi ignore them while preserving the shared file. Never put API keys, AWS secrets, or passwords in this file.

The old `~/.config/hoshi/config.toml` supplies Hoshi defaults when present. Shared JSON fields and the `hoshi` object can override their corresponding TOML fields. Copying an ordinary Pi file retains Hoshi’s separate path policy. New settings should use Pi's JSON structure. See [the Pi settings reference](https://github.com/badlogic/pi-mono/blob/main/packages/coding-agent/docs/settings.md) for the full upstream schema.

## Context compaction

In NORMAL mode, run `:compact` to summarize older messages. In slash-command mode use `/compact`. If the retention target keeps all messages, try `:compact force`. This relaxes the target for one attempt, keeping the latest turn or splitting a long tool sequence at an assistant message. A tool call stays with its results. A lone user message cannot be split. Compaction appends a checkpoint to the active Pi branch and leaves the original entries in the session file.

Hoshi uses the last valid provider usage and estimates subsequent messages. The footer shows an estimate of the active context. A turn's cumulative input can be much larger because each tool round sends history again.

For a known context window, automatic compaction reserves one third of the window (up to 16,384 tokens) and targets one quarter for recent history (up to 20,000 tokens). With a 32,768-token window the defaults are 10,922 and 8,192. A larger configured output allowance can trigger earlier compaction on local models. An unknown window disables proactive checks and keeps the original retention default.

Explicit settings override these defaults. To tune just one model, add a top-level `compaction` object in `~/.config/hoshi/settings.json`. Replace `llamacpp/local-model` with your provider and model IDs.

```json
{
  "compaction": {
    "enabled": true,
    "modelOverrides": {
      "llamacpp/local-model": {
        "reserveTokens": 10000,
        "keepRecentTokens": 8000
      }
    }
  }
}
```

During a send, automatic compaction summarizes only earlier history. It keeps the current prompt and its images, queued messages, and completed tool calls and results. When a service such as llama.cpp rejects a request for exceeding its context window, Hoshi can relax retention and retry once after a successful summary. If there is no older history to summarize or the retained messages still exceed the window, Hoshi reports the context limit and keeps the session. If a single file or tool result is too large, request smaller sections or start a new session. Set `compaction.enabled` to `false` to disable automatic compaction and recovery. Manual compaction remains available.

## Output token limits

Hoshi does not add a default output-token ceiling to local or cloud model requests. When `max_output_tokens` is unset (or `0`), the provider applies its model default. `--max-output-tokens` and `chat.max_output_tokens` remain optional explicit overrides. Provider maximums, model context windows, and service-side truncation still apply.

Local workspace requests omit the changing directory listing from the system prompt. Tool schemas use a stable order and short descriptions. Prefix reuse depends on the inference server and its chat template. A standalone greeting in an empty session can skip tool schemas. Follow-ups retain the configured tools.
