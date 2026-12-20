# Hoshi color themes

A theme defines colors for the composer, status bar, menus, notifications, Markdown, diffs, and the selected row in reading mode.

## Choose a theme

```sh
hoshi --theme kanagawa
```

In NORMAL, run `:theme` to open the theme picker, or enter `:theme kanagawa` to switch directly. Hoshi saves this choice in runtime preferences when history is enabled. The `--theme` flag overrides the saved choice for the current run.

In `settings.json`, set `hoshi.ui.theme` to `"kanagawa"`. For TOML configuration, use the `theme` key under `[ui]`.

```toml
[ui]
theme = "kanagawa"
```

Unknown built-in and custom names fall back to `default`. An explicit missing `nvim:` selection reports an error. A missing saved scheme falls back to `default`.

## Available themes

- **default** uses white text on a black full-screen background, with Hoshi's original magenta prompt, cyan tool names, and gray secondary text. The status bar shares the full-screen background.
- **blue** adapts Vim's built-in `blue` scheme with a deep blue background, cyan links, and yellow status text.
- **kanagawa** uses an ink-dark background, warm white text, blue and violet accents, and dark green and red diff backgrounds. It uses 24-bit terminal color. [Kanagawa.nvim Wave palette](https://github.com/rebelot/kanagawa.nvim/blob/master/lua/kanagawa/colors.lua)

## Color roles

| Role | UI element |
| --- | --- |
| `Foreground` / `Background` | Full-screen text and background |
| `CursorFG` / `CursorBG` | Stationary document cursor shown while the composer is focused |
| `VisualFG` / `VisualBG` | Visual-mode and mouse text selection |
| `OverlayFG` | Floating cards such as context details |
| `BadgeFG` / `BadgeBG` | Reading-mode label at the bottom edge |
| `Prompt` / `Accent` | Input prompt, titles, and emphasis |
| `UserMessage` | Sent user messages |
| `Info` / `Muted` | Selection hints, placeholders, timings, and secondary text |
| `Success` / `Error` / `Warning` | Tool success, errors, and context usage warnings |
| `Tool` / `ToolAccent` | Tool names and semantic search progress |
| `MarkdownMuted` / `MarkdownMarker` / `MarkdownHeading` / `MarkdownLink` / `MarkdownCode` / `MarkdownString` | Markdown blocks, lists, headings, links, and code |
| `DiffAdded` / `DiffRemoved` / `DiffContext` | File changes in `write` and `edit` previews |
| `MenuFG` / `MenuBG` / `MenuSelectedFG` / `MenuSelectedBG` | Menu text, background, and selected rows |
| `TabInactiveFG` / `TabInactiveBG` / `TabActiveFG` / `TabActiveBG` | Inactive and active tabs, independent of menu selection |
| `TabControlFG` / `TabControlBG` | Tab list and new-tab button |
| `TabFillFG` / `TabFillBG` | Unused space on the tab bar |
| `FocusBG` | Current row in reading mode |
| `ComposerBG` / `ComposerFocusBG` | Composer background and focused background |
| `ScrollbarTrackBG` / `ScrollbarThumbBG` | Reading viewport scrollbar track and thumb |
| `NoticeFG` / `NoticeBG` | Floating notifications |
| `FooterFG` / `FooterBG` | Pinned status bar |

## Discover installed Neovim themes

Run `hoshi theme list` or filter with `hoshi theme list --source nvim` (also `builtin` or `custom`). Discovery reads filenames without starting Neovim. It checks the user's Neovim colors directory, Lazy.nvim plugins under the Neovim data directory, site colors and native pack start/opt packages. Standard XDG paths and single-component NVIM_APPNAME values are supported. The first matching root wins, with plugins sorted by directory name. Lua and Vimscript files sharing a name appear once. A candidate may require additional dependencies to load.

Select `nvim:retro-82` in **Space u t**, run `:theme nvim:retro-82` in NORMAL, or start with `hoshi --theme nvim:retro-82`. You can also use `{"hoshi":{"ui":{"theme":"nvim:retro-82"}}}` in your user settings. The prefix distinguishes installed themes from built-in `blue` and manually exported JSON files. The name after the prefix is case-sensitive. Hoshi remembers the selection independently of your current editor theme.

Only choose plugins you trust. Import runs the selected scheme as your user in a clean headless Neovim process with a five-second timeout. It does not load your init.lua or initiate continuous synchronization. Project .pi/settings.json cannot request a plugin import. If your theme requires other plugins or personal overrides, use the manual snapshot workflow below. A failed interactive import leaves the active selection intact.

Imported palettes are stored separately under the OS user cache directory (`~/.cache/hoshi/themes/nvim/` on Linux by default). An unchanged installed theme works without the Neovim executable on PATH. Hoshi checks the selected root and the content of regular Lua/Vimscript files in colors, lua and autoload on the next selection or startup. A moved, modified or corrupt entry is reimported. Hoshi can still apply a theme when the cache directory is read-only, but future selections will require Neovim.

### Manage imported palettes

```sh
hoshi theme list --source nvim
hoshi theme refresh nvim:retro-82
hoshi theme refresh
hoshi theme clear-cache nvim:retro-82
hoshi theme clear-cache
```

A named refresh explicitly loads the selected plugin. A bulk refresh reloads only previously cached palettes and removes entries for uninstalled themes. Failed imports preserve the previous file. Clearing removes only generated `*.hoshi.json` entries in the dedicated cache directory, never user themes or preferences. Reselect a theme or restart to pick up updated colors. Restart after adding or removing plugins to rebuild an open session's candidate list.

When a variant such as `bamboo-light` fails, Hoshi tries the base colorscheme in the same plugin and retries the variant. A missing Lua module can be resolved from another discovered theme plugin with the same name as the module, such as `aether` for `hackerman`. Its source files also participate in cache invalidation. This is not a general-purpose plugin manager.

## External themes

Save a regular JSON file in `$XDG_CONFIG_HOME/hoshi/themes` (default `~/.config/hoshi/themes`). For example, save this as `ocean.json` and select it with `hoshi --theme ocean`, `:theme ocean` or `Space u t`.

```json
{
  "name": "ocean",
  "extends": "kanagawa",
  "highlights": {
    "Normal": {"fg": "#DADCEA", "bg": "#00172E"},
    "Function": {"fg": "#FAA968"},
    "Title": {"link": "Function"},
    "Visual": {"fg": "#FFF1DA", "bg": "#134E5A"}
  },
  "overrides": {"Prompt": {"fg": "#FAA968", "bold": true}}
}
```

The name must match the filename stem. Use 1–64 lowercase ASCII letters, digits, underscores or hyphens, starting with a letter or digit. Built-in names are reserved. Files over 256 KiB, malformed definitions, missing parents and cycles are skipped with a startup warning. Symlinks are skipped.

The optional `extends` inherits a complete built-in or external palette (default `default`). The `highlights` map uses Neovim group names. Each group supports `fg` and `bg` as `#RRGGBB` or `NONE`, boolean `reverse`, and `bold` on combined text styles. A `link` uses another group in the same file. Explicit `NONE` on Normal.bg leaves the terminal background transparent. Missing groups inherit the parent role. Finally `overrides` sets individual Hoshi roles from the table above, including `SearchHighlight`, using the same attributes except links. For split roles such as MenuFG or MenuBG only the corresponding color is used.

The [complete mapping](../internal/theme/highlight.go) includes Normal for the document, Function for tools and prompts, Pmenu and PmenuSel for menus, StatusLine for the footer, TabLine variants for tabs and DiffAdd/DiffDelete for changes. Hoshi reads data only. It does not run Lua or Vimscript from the theme directory.

## Top tabs

The tab bar follows a compact Neovim bufferline layout: a list button at the left, an icon and title for each open tab, a close button on the active or hovered tab, and a padded `+` button at the right. Hover reveal needs two spare columns; in a crowded bar, select the tab to close it rather than shifting other hit targets under the pointer. Closing hides a tab; its session remains available from the list. Titles longer than 21 display cells use middle `...` truncation, preserving both ends of Unicode names. No bold text or separators are added.

The bar shows titles without lifecycle suffixes. The tab list shows full status and messages, including running, initializing, and failed sessions. Selected-tab colors have their own roles, so changing menu selection colors does not change the tab bar. In `default`, the active tab shares the document's white text (`#FFFFFF`) and black background (`#000000`). Inactive tabs use gray text (`#AAAAAA`) on the same dark gray (`#303030`) as the fill and controls. In `blue`, the selected tab uses cyan text on deep blue; inactive tabs, unused space, and the two controls use Neovim's blue tabline background.

## Reading-mode selection

Visual selection (`v`/`V`) and mouse drags copy on release, like `y`, and keep the highlighted range active so `h j k l` can extend it. Press `Esc` or `v` again to clear it. Selection colors come from `VisualFG`/`VisualBG`, and the reading cursor uses `CursorFG`/`CursorBG`.

## Terminal behavior

In full-screen mode, Hoshi uses the terminal's alternate screen with a fixed header, composer, and status bar. Changing the theme repaints the visible transcript and controls. In inline mode, earlier output keeps its original colors in terminal scrollback.

Use `--no-fullscreen` or set `ui.fullscreen = false` to use inline mode. `NO_COLOR=1` and non-terminal output disable color.

## Import a Neovim colorscheme

Use Neovim 0.10 or newer and the [Lua exporter](../scripts/export-nvim-theme.lua). From an editor with your chosen colorscheme and overrides already applied, run the following command, replacing the script path with the path in your checkout.

```vim
:lua dofile("/path/to/hoshi/scripts/export-nvim-theme.lua").export("my-theme")
```

For a one-time export of a built-in Vimscript theme from the Hoshi source directory, run:

```sh
nvim --clean --headless +'set termguicolors' +'colorscheme blue' \
  +'lua dofile("scripts/export-nvim-theme.lua").export("nvim-blue")' +qa
hoshi --theme nvim-blue
```

The editor resolves Lua and Vimscript themes and links. The exporter reads global RGB highlights, bold and reverse attributes, then atomically replaces the chosen JSON file. Keep manual overrides in a separate child theme. The default export name is `nvim`. Use an editor with the plugin loaded for third-party schemes. A clean headless instance only sees themes on its runtime path. Loading an exported JSON file requires no editor process. Buffer-local highlights, terminal-index-only colors and plugin-specific rendering are outside this format.

## Live updates

Interactive Hoshi checks the theme directory about once per second while its input loop is idle, including during generation. Editing the active theme or its parent updates the visible palette in the host and its tabs. Reopen the theme picker to see new names. An invalid edit keeps the last good palette until repaired. Removing the active file falls back to default. Restarting with an invalid file reports the issue at startup. Save with a new modification time or replace the file atomically so the change is detected.

## Follow Neovim

To opt in, add the following after your colorscheme setup in Neovim. Use a trusted local path to the exporter.

```lua
dofile("/path/to/hoshi/scripts/export-nvim-theme.lua").setup()
```

This creates `nvim.json` on the next event-loop turn and updates it after each `ColorScheme` event. Select `:theme nvim` once in Hoshi. Choosing another theme stops Hoshi following changes. To stop writing snapshots, remove the setup line and restart Neovim. Multiple editors share this file, so the last export wins.

### Optional Omarchy hook

If your Omarchy setup already changes the colorscheme in an open editor, the Neovim callback above can handle that event. To also sync when no editor is running, install the optional hook from the checkout on Linux:

```sh
install -Dm644 scripts/export-nvim-theme.lua "${XDG_CONFIG_HOME:-$HOME/.config}/hoshi/export-nvim-theme.lua"
omarchy hook install theme-set scripts/hoshi-omarchy-theme
bash scripts/hoshi-omarchy-theme
```

Select `:theme nvim` in Hoshi. The hook starts headless Neovim from your home directory with your normal configuration and a 20-second timeout. Use it only if that configuration loads your desired colorscheme in headless mode. It does not install Neovim plugins. The script ignores the desktop theme slug because plugin names and colorscheme IDs can differ. To disable it, move `~/.config/omarchy/hooks/theme-set.d/hoshi-omarchy-theme` out of the hook directory.
