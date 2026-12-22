# Terminal interaction conventions

Hoshi is a CLI first. Interactive choices should read like part of the terminal conversation, not like a collection of unrelated dialogs.

## Transcript alignment

Use a two-cell left gutter: place prompt, assistant, activity and status icons in the first column, leave the second column blank, and start their text in the third column. Unmarked text and continuation rows retain the gutter; nested details may indent further. Interactive headers remain clickable after wrapping. Use Nerd Font icons sparingly with accompanying text; never rely on glyphs or color alone.

## Chat focus

Interactive chat starts in NORMAL. Press Enter or `i` to enter INSERT; press Escape to return to NORMAL without losing the draft. A menu, picker, or search can handle Escape first. Scrolling to the bottom does not change modes. Ctrl+C first clears the composer draft; when it is empty, Ctrl+C interrupts generation, even if a menu or search has focus. It does not exit the application. See [modal interaction](modal-interaction.md) for the full behavior.

## Settings, models and sessions

Space in NORMAL opens the same command menu on ordinary and blank tabs; unavailable commands remain in place, marked gray and `×`, and cannot be selected. Press Space again (`Space Space`) to open the model picker, or `Space u` for all UI options: language, theme, relative line numbers, transcript scrollbar, tab bar, clean mode, and application settings. `Space Tab` opens tab actions. Slash commands can still be typed in INSERT. Settings, models, sessions and their submenus use the same temporary floating card above the composer. Type to filter; the selected item's details wrap within the card. The active theme styles the card and the current choice is marked. Each submenu pins a Back entry at the top. Select it or press Escape to return one level; backing out of a top-level command picker can reopen the Space menu. Menus are not part of conversation history or exports; a completed action reports its result in the terminal.

In the model picker, type a model or provider name in the search field. Press Ctrl+F on a highlighted model to toggle its favorite; ★ marks favorites. Favorites sort first without changing the filter. Favorites are shared across workspaces and persist when runtime preferences are enabled; otherwise they last for the current process.

Use the same interaction vocabulary everywhere:

- Up/Down (or Ctrl+P/Ctrl+N) moves through choices.
- Typing filters where the picker supports search; Backspace edits the query.
- Enter confirms; Escape cancels. Page Up/Down moves by a page when useful.
- Show the current task, current value/status, and available controls in the list itself.
- If the choice set is large, keep a stable-height viewport and scroll it rather than changing layout.

## Messages while the model is working

Press Enter to steer after the current assistant response and tool batch, or Alt+Enter to send a follow-up after the current task. Pending messages use Pi’s `Steering:` and `Follow-up:` rows; Alt+Up restores all queued messages to the editor. Delivered messages appear in the conversation. Ctrl+C first clears any composer draft; with an empty draft it interrupts generation and restores pending messages to the editor.

## Confirmations

Confirmations are ordinary transcript rows, not modal dialogs. State the action and its consequence before accepting input. `y` explicitly approves; `n`, Enter, Escape, Ctrl+C, or Ctrl+D cancels. For destructive or security-sensitive actions, default to cancel and do not make approval persist beyond the operation.


## Tab host

When started interactively in a full-screen terminal with history enabled and a model configured—and without `--no-tabs`, `--no-fullscreen`, `--no-history`, `--no-session`, `hoshi model`, session-selection/name flags, positional arguments, or `TERM=dumb`—Hoshi launches a multi-tab workspace host. Pass `--no-tabs` to stay in the single-session interface.

Each tab runs its own Hoshi child PTY process. New blank tabs and fork tabs create their isolated Git worktree and session on first submission (or immediately when `/tabfork <task>` supplies an explicit task). Initial snapshots may wait for a running task in the source checkout; ready tabs can run independently.

Windows opened in the same workspace share the tab list, conversation, running tasks, and theme. Selecting a tab only changes that window. Closing a tab hides it in all windows without stopping the task. Windows viewing the closed tab fall back to an open tab; other windows stay where they are. Reconnecting opens a fresh view of the live workspace, not a restoration of the disconnected window's draft or selection.

The first window to use a tab's native editor keeps its keyboard, mouse, menus, and approvals. Other windows see the conversation and a **Private draft** text composer (up to 64 KiB). Enter submits the text literally: slash commands, file references, and terminal control keys are not interpreted as native input. Backspace deletes the last character; Ctrl+C clears an unsubmitted private draft without interrupting the shared task. A submitted draft is locked until the child reports completion or failure. Private prompts wait in FIFO order for the child to be idle and its native composer empty; they do not steer a running request. The host never automatically retries a failed or uncertain submission. Check the conversation before resubmitting.

If the native window disconnects, its editor is not handed to another window: that could expose a draft or transfer an open approval. The remaining windows can still send private prompts. A pending native draft or modal can prevent those prompts from running; when safe, use `Alt+s` then `Alt+r` to restart the child and establish a fresh editor. This interrupts a running task and discards the old native editor state. Private drafts and pending submissions are in memory, not crash recovery data.

Bracketed paste is handled as a single input and is ignored while a host overlay is open. Ctrl+C still reaches the native child through a host overlay when the window owns that editor.

### Host shortcuts

- `Alt+n`: open a new blank tab.
- `Alt+f`: fork the current tab into a new tab.
- `Alt+t`: toggle the tab list overlay (open and closed tabs with status).
- `Alt+Left` / `Alt+Right`: switch between open tabs.
- `Alt+w`: close (hide) the current tab from the tab bar; its child process continues running in the background.
- `Alt+d`: show the current tab's Git diff against its fork baseline in a scrollable overlay.
- `Alt+s`: stop the current tab's child process (or cancel pending initialization).
- `Alt+r`: retry initialization or restart a stopped/interrupted tab.
- `Alt+q`: detach this window, or quit the host and close its children if this is the only window.

### Mouse and overlays

- Top bar: click the left menu icon to toggle the tab list, click a tab to switch to it, click the active or hovered tab's close icon to hide it, and click `+` on the right to open a new tab.
- Tab list overlay: move with `Up`/`Down` or `j`/`k` (or mouse wheel), press `Enter` or click a row to select or reopen a closed tab, and press `Esc` to close the overlay.
- Diff and message overlays: scroll with `Up`/`Down`, `j`/`k`, `PgUp`/`PgDn`, `Space`, `Home`/`End`, `g`/`G`, or the mouse wheel; press `Esc` to dismiss and return focus to the active tab.
- Mouse clicks and drags below the top bar are forwarded only from the tab's native editor window.

### Tab slash commands

Inside a tab host session, `/tabnew`, `/tabfork [task]`, `/tabs`, `/tabclose`, and `/tabdiff` trigger the corresponding host actions (including while the model is busy, without entering the prompt queue). Exiting a child session cleanly (such as `/quit` or `Ctrl+D` on an empty prompt) closes that tab; when the last open tab exits cleanly, the host exits.

## Implementation and review

Use `Space v f` or `/clean` to toggle clean mode, which compacts tool activity in both the chat and reader. The choice is remembered per workspace; disabling it restores the existing tool expansion state. `/` searches the visible transcript, highlighting every occurrence while typing; `n`/`N` move between matches while search is active. Collapsed tool activity is separated by a blank line and marked `✓` when every call succeeded or `✗` when any call failed or was stopped; failures stay folded too. Without a search, `n`/`N` move between user questions and assistant answers; the selected message is highlighted and `y` copies it. Tool activity is collapsed locally by rule and never invokes the model.

Use the shared terminal selector and transcript integration rather than creating one-off panels. Keep non-interactive/pipe behavior textual. Tests should cover the PTY interaction, transcript retention, filtering and selection, a long list, narrow terminals, and both ordinary and full-screen modes. Slash-command menus and their pickers share the same floating card.
