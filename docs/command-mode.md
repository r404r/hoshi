# Hoshi 终端命令模式：从 `/` 迁移到 `:`

适用范围：Hoshi 交互式终端的对话页面。Web 聊天、Shell 参数、配置文件和会话存储格式没有随这个快捷键变更。这里的 `:` 是半角冒号，通常用 Shift + 分号输入；它不是 Shell，也不执行 Vim 脚本。

## 第一次使用

如果光标在消息框，先按 `Esc` 回到 NORMAL。按 `:`，底部出现命令栏。键入 `settings`，按 `Enter` 打开设置。退出弹窗后按 `i`，继续编辑原来的消息。冒号只按一次，不要在消息框里发送 `:settings`。

想找对话中提到的 settings？在 NORMAL 输入 `/settings`。想让模型解释这段文本？按 `i` 后输入 `/settings`，按 Enter 发送。三种操作的区别在于输入时谁在接收按键。

| 当前状态 | 操作 | 结果 |
| --- | --- | --- |
| NORMAL 浏览 | `i` 或 Enter | 进入 INSERT，编辑消息 |
| NORMAL 浏览 | `:` | 打开独立命令栏 |
| NORMAL 浏览 | `/` 或 `?` | 在当前对话中向下或向上搜索 |
| NORMAL 浏览 | `n` / `N` | 沿上次搜索方向 / 反方向跳转 |
| NORMAL 浏览 | Space | 打开 Leader 菜单；`Space u` 集中管理界面选项，`Space u s` 打开应用设置 |
| INSERT 输入 | Esc | 保留草稿并返回浏览 |
| INSERT 输入 | Enter | 提交消息；生成期间按原有队列规则处理 |
| COMMAND 命令 | Enter / Esc | 执行输入的命令 / 放弃命令，不发送消息 |
| 弹窗 | 方向键、Enter、Esc | 移动、选择、返回或关闭；弹窗中的 `/` 用于筛选列表 |

## 编辑、补全与历史

`:set relativenumber` 开启 Neovim 风格的相对行号 gutter（当前光标行显示 `0`、其他行显示距离），`:set norelativenumber` 关闭，`:set relativenumber!` 切换。设置写入共享运行时偏好，并可由 `ui.relative_number` 配置。数字前缀支持 `5j`、`3w`、`2Ctrl+D` 和 `12G`；`gg` 到顶端、`G` 到底端，`0` 到行首，计数在 `n` / `N` 搜索重复时也有效。`*` / `#` 搜索光标下的 Unicode 单词。

- `:the` 后按 Tab，匹配主题命令。重复 Tab 在当前候选中循环。输入空格后，有固定参数的命令可继续补全，例如 `:style `。补全不会自动执行，Enter 执行栏中实际文本。
- `←` / `→`（或 Ctrl+B / Ctrl+F）移动光标；Home / End（或 Ctrl+A / Ctrl+E）跳到两端。Backspace 删除左侧字符，Delete 删除光标处字符，Ctrl+U 删除光标前的内容。
- `↑` / `↓` 浏览当前编辑器内已提交的命令。输入半条命令再按 ↑，向下回到最新位置可找回刚才的输入。连续相同命令只记一次。历史不写入聊天，也不保证跨进程保存。
- 空命令直接关闭。要取消请用 Esc。生成期间 Ctrl+C 仍有中断任务的含义，不能当作普通的返回键。

## 常用命令迁移

旧教程写的 `/model`，现在从 NORMAL 输入 `:model`。只替换命令前缀，不替换参数里的斜杠。

| 输入 | 用途 |
| --- | --- |
| `:help` | 查看当前可用命令和按键；可用项随标签、插件和环境变化 |
| `:settings`、`:config` | 打开设置或查看配置 |
| `:set relativenumber` / `:set norelativenumber` | 显示或隐藏相对行号；`:set relativenumber!` 切换。数字前缀可重复移动，如 `5j`、`3w`。 |
| `:model`、`:theme`、`:lang` | 选择模型、主题或语言 |
| `:style brief`、`:thinking auto` | 直接指定回答风格或推理模式 |
| `:session`、`:tokens`、`:queue` | 查看会话、用量或待发消息 |
| `:history`、`:resume` | 查找和恢复历史会话；与 `/` 搜索当前对话不同 |
| `:tabnew`、`:tabs`、`:tabclose` | 在标签模式中新建、列出、关闭标签 |
| `:q`、`:quit` | 退出；不要用来关闭设置弹窗 |

## 生成期间与草稿保护

生成时先确认在 NORMAL，再输入 `:settings` 或 `:session`。命令与 Leader 菜单走同一条控制路径，不作为下一条提示词。设置菜单可以在回答结束前打开；风格、推理、工具权限等偏好不应改变本轮已经开始的请求。切换模型、会话等需要安全边界的操作仍可能在本轮结束后生效。授权确认弹窗出现时，先处理确认，再继续操作。

INSERT 中的 `:q`、`/q`、`/tmp`、`//example` 都按消息文本处理，无需多加一个斜杠转义。这也意味着旧版模拟键盘输入的脚本必须从 `i` + `/help` 改成 NORMAL 下的 `:help`，否则旧命令可能被发给模型。保留 `/skill:名称 参数` 作为已有的技能提示词语法；它不同于查看设置的本地命令。附件仍用 `@`。

## 实现与回归检查

- `internal/terminal/command_line.go` 管理独立文本、光标、补全和历史；`transcript.go` 在阅读时分派命令、搜索和 Leader 按键。内部继续使用斜杠命令标识，避免复制命令目录或改写参数。
- `cmd/hoshi/main.go` 依照输入来源区分控制命令和消息。`live_controls.go` 管理生成时的设置与下一轮偏好，`info_popup.go` 生成只读信息弹窗。`queue.go` 不把普通 INSERT 消息重新解释成标签命令。
- 手测：先写半条消息，Esc 后输入 `:set` 再取消，按 `i` 检查草稿；重复并执行 `:settings`。在生成中打开 `:session`，检查关闭后回答仍在继续、队列未增加。再用 `/`、`?`、`n`、`N` 检查搜索，最后用 `:help` 检查命令前缀。
- 自动化：在仓库根目录执行 `go test ./internal/terminal ./cmd/hoshi -run 'Colon|BusyMenu|LiveSettings|InfoPopup|Search'`。Linux 伪终端用例覆盖真实按键序列；完整回归另运行 `go test ./...` 和 `go vet ./...`。

更多浏览操作见[模式说明](modal-interaction.md)。
