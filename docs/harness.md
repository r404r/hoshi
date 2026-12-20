# Hoshi harness：现状、授权与安全边界

## 已有能力（当前工作树）

| 领域 | 已实现 | 边界 |
| --- | --- | --- |
| 模式 | `chat`（无工具）、`readonly`（默认）、`full`（显式启用） | `full` 按启动 Hoshi 的用户权限运行；逐次确认不是沙箱。 |
| 只读工具 | `ls`、`find`、`grep`、`read`，按配置提供语义搜索及联网搜索 | `readonly` 默认可读工作区外文件；`--no-read-outside` / `chat.read_outside=false` 可收紧范围。 |
| 修改与执行 | `write`、`edit`、`shell` 只在 `full` 宣告/调度；修改与 shell 串行化，纯只读批量调用可并发；shell 有默认超时（300 秒）、中断及输出/日志上限 | shell 按 Pi 的内置工具方式直接执行，不逐条弹授权；工作区内写入直接执行，工作区外写入逐次确认。 |
| 子代理 | 终端和 CLI 的模型可并行调用 `subagent` 委派只读调查 | 子代理使用独立的内存上下文，由 Go 调度器强制执行工具白名单、父请求权限和预算；达到工具轮次上限时在最后一轮移除工具促使收敛总结。 |
| 差异展示 | `write/edit` 用修改前后内容生成有界 diff，Git 仓库外也能用；新增行绿、删除行红、上下文灰，遵循 Pi 的工具 diff 配色 | 仅在工作树实现；改动成功后展示，不是事前审批。 |
| 终端交互 | 工具调用/结果摘要、后台进度、会话编辑器、插件入口；`/resume` 默认合并当前项目的 Hoshi 会话和只读 Pi 会话 | Pi 会话不可由 Hoshi 写回；网页端 Pi 列表开关不影响终端 `/resume`。 |

## 工具子进程的环境

Hoshi 启动 Shell、编辑器、MCP 服务等外部程序时，会移除标签页内部通信参数和启动日志的运行标识，保留普通用户环境变量。这样，在 Shell 中运行 Hoshi 自身的测试时，测试进程就不会把主题切换请求发回外层标签页。真正的标签页仍由宿主显式传入通信参数。

MCP 配置在展开环境变量或设置子进程环境时也会过滤这些内部参数。此措施只防止意外继承。`full` 模式下的程序仍可按当前用户权限访问文件和其他环境变量。

## 逐操作授权（当前工作树）

`readonly` 保持用户要求的语义：工具可只读访问其他目录；用 `--no-read-outside` 或 `chat.read_outside=false` 收紧到工作区。

`full` 的文件写入规则：当前工作目录内的 `write/edit` 不弹确认；目标在目录外时每次单独确认。判定前解析现有符号链接，防止工作区内的链接把写操作导向外部。无法解析的悬空符号链接会被拒绝，包括指向尚不存在目标的链接。

路径检查与实际文件操作并非原子操作：其他进程可在检查或确认后替换链接或目录，造成 TOCTOU 绕过；进程内互斥锁不能阻止外部进程。不要将此确认机制当作安全隔离。

`shell` 不再运行 Hoshi 自己的命令分类和逐次授权；与 Pi 一样，full 模式下由模型发出的 shell 命令直接交给当前用户的 shell 执行。Hoshi 仍保留默认只读模式，且工作区外的 `write`/`edit` 仍逐次确认。这不是沙箱。

全屏终端中，工具调用会以独立卡片和分组摘要呈现。工具活动的目标显示、聚合、阶段边界、变更摘要和三级详情见[工具活动显示设计](tool-activity-design.md)。当前实现仍保留普通结果预览 10 行、shell 预览最近 20 行，按 `Ctrl+O` 可统一展开/折叠，shell 输出会边运行边刷新。Pi 的参考行为和兼容差异见 [Pi 工具调用界面兼容规范](pi-tool-ui-compatibility.md)。

批准只对此次调用有效，不记住长期授权。用户拒绝即不执行；没有交互终端时，需授权的动作失败关闭。

这是交互保护，不是安全边界。用户可能被提示注入诱导按下“允许”；确认过的 shell 仍有完整当前用户权限。只对可信任务使用 `full`。处理不可信仓库时应从容器/虚拟机中启动整个 Hoshi，且不要暴露宿主凭据。

## 模型委派

启用工具的 `readonly` 和 `full` 请求默认提供 `subagent`。显式设置 Pi `defaultTools` 时，列表须包含 `subagent` 及至少一个可用的只读文件工具。参数为 `{"task":"调查任务及必要背景"}`。

子代理使用当前模型和工作目录。子请求从委派任务开始，使用独立的内存上下文，父会话只接收摘要或错误。可用工具是父请求已启用的工具与 `ls`、`find`、`grep`、文本 `read` 的交集，沿用父请求的 `readOutside` 设置。调度器直接检查交集，子代理没有写入、Shell、Web 搜索、MCP 或递归委派入口。路径检查仍受上述文件系统 TOCTOU 限制。

每次委派最多运行 60 秒、6 个模型轮次和 12 个子工具调用（第 6 轮自动移除工具定义以促使收敛输出总结），子代理内部只读工具支持并行调用。每轮请求至多 1024 个输出 token，并沿用父请求更小的上限。委派任务和返回摘要各限 8 KiB，子请求累计消息内容限 48 KiB。取消父请求会取消子请求及其工具调用。

## 与 Pi Agent 的兼容范围

Hoshi 会话使用 Pi v3 树状 JSONL，消息队列支持 steering 和 follow-up，外部 Pi 会话可通过 fork 继续。逐项差异和验收状态见 [Pi harness 兼容性](pi-harness-compatibility.md)。Pi 默认没有 OS 沙箱或 `subagent` 工具。Gondolin 是将工具操作路由到 microVM 的扩展示例，`subagent` 是在独立 Pi 进程中委派任务的扩展示例。Hoshi 的子代理在 Go 进程中执行，隔离模型上下文与工具权限。

Hoshi 目前没有经过验证的内置跨平台沙箱。真正沙箱必须保证文件工具、shell 和能执行代码的插件不能绕过同一个隔离边界；只隔离 shell 不够。必须限制凭据、HOME、网络和文件挂载，且在 Linux/macOS/Windows 上分别做实际执行验收。确认、工作区路径检查、diff 展示都不能替代 OS 隔离。

## 验收待办

- 对目录外文件写入：逐次允许/拒绝；拒绝后文件完全不变；符号链接、相对路径和不存在的父目录均覆盖。
- shell：full 模式下直接执行，不弹逐命令授权；这是 Pi 内置 bash 的行为，不代表命令受沙箱隔离。
- 工具 UI：工具开始、完成、失败、时长及输出摘要清楚可读；有界 diff 可展开审阅。
- 如果后续实现真沙箱：隔离内/外文件、进程、网络、凭据测试；隔离不可用时不得回退到宿主执行。
- 差异展示不代表修改前审批；如要“先看补丁再应用”，需要单独的 staged-write/patch-confirm 事务设计。

### Revision-aware file edits

A text `read` includes the path, SHA-256 of the complete file bytes, total
line count, and displayed range. The `N | ` prefixes are display metadata.
A terminating newline does not add a phantom line. An empty file has zero
lines. Images keep their existing read format.

For local code changes, send the latest revision and batch disjoint edits in
one call. Each operation uses the original snapshot's 1-based line numbers.

```json
{
  "path": "notes.txt",
  "revision": "<64-character SHA-256 from read>",
  "edits": [
    {"type": "replace_lines", "start_line": 2, "end_line": 4, "new_text": "new text"},
    {"type": "insert_after", "line": 9, "new_text": "another line"}
  ]
}
```

- `replace_lines` and `delete_lines` take inclusive ranges. Empty replacement
  text deletes the range. Use a newline as replacement text for a blank line.
- `insert_before` and `insert_after` take an existing line. Either operation
  accepts line 1 in an empty file. An empty insertion makes no change. Inserting
  between lines adds a separator when needed. Appending to an unterminated file
  adds the separating newline and keeps the new last line unterminated unless
  the replacement includes one.
- `replace_text` takes `oldText` and `new_text` (or `newText`). An optional
  inclusive line range restricts the search. Matches must be exact and unique
  within the search range, including overlapping matches. Legacy untyped
  `oldText` / `newText` calls still work without a revision. LF and CRLF are
  equivalent for matching. Unicode and whitespace are otherwise exact.
- Unmodified bytes and the UTF-8 BOM are preserved. New line breaks use the
  target line's ending, or the preceding line when the target is unterminated.
  A replacement that ends at a terminated line keeps its boundary.
- Conflicting ranges and duplicate insertion positions fail as a batch.
  Insertion at a replacement boundary is allowed and occurs between the ranges.

A successful response returns the new revision, actual edit count, a unified
diff and updated excerpts subject to size limits. Error results identify the
failure and provide the current revision and nearby lines when available.
`no_op` and `already_applied` apply zero edits. The latter requires an exact
successful request recorded in this process and an exact match of its resulting
file revision. Reread the relevant lines when the response does not locate
them reliably.

Edits use a same-directory temporary file and rename after rechecking the
resolved path, original identity, permissions and bytes. The same Hoshi
process serializes its file mutations and dispatches full-harness Shell calls
serially. Symlink targets use the normal approval boundary. Multiply linked
files are rejected because replacement would unlink an alias from the original
inode. The final check and rename are separate filesystem operations, so an
external writer can win that race. Atomic replacement relies on the operating
system and filesystem's rename semantics. Basic permission bits are retained;
atomic replacement creates a new inode and does not copy extended metadata.
Shell results provide exit status on failure alongside bounded stdout and
stderr (sharing the total output budget), a 300-second default timeout unless
overridden, a 10 MiB spool cap on truncated temporary logs with rolling cleanup,
and process-tree termination on cancel/timeout. `write` uses same-directory
atomic temporary file + rename (rejecting NUL bytes and preserving permissions)
and returns the new file SHA-256 revision for immediate follow-up `edit` calls.
Large text files over 32 MiB skip full-file hashing in `read` and stop early
after the requested range; `grep` caps file size at 64 MiB and bounds fallback
line reads. Main agent tool loops enforce a 64-round cap with a final wrap-up
turn without tools, and `full` mode reuses MCP server connections across turns
until configuration changes or the session exits. The per-turn file summary
covers file tools with known before/after data. Arbitrary shell effects are
outside that summary.
