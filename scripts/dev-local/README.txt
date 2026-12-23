Hoshi R8 | Windows x64 实机验证（非发布版，未签名）
构建来源：r404r/hoshi dev/local，准确提交见 REVISION.txt。
目标：分别在 Tern 1.0.2 和 Windows Terminal 1.25.3521.0（WT）使用本机 pwsh 测试。关闭广播，不走 SSH、tmux、嵌套终端、IDE 或重定向。
R8 在 Windows 上允许 TERM_PROGRAM=tern 的终端尝试键盘协议协商，不保证协商成功。不要设置 WT_SESSION 或修改键绑定；若 Shift+Enter 提前发送或排队，停止该轮，日常换行暂用 Ctrl+J。

1. 解压到全新短路径。新开一个可关闭的独立标签页，进入解压目录。无需管理员、安装或更改执行策略；若安全策略阻止，请停止，不要关闭保护。
2. 建议断开外网，保留本机回环。只运行 .\Start-R8.exe ，不要单独运行 hoshi.exe。启动器会核对 Hoshi 哈希。确认界面 r8-local / chat，若要求登录、选择服务或看到旧会话则退出。不要使用真实数据、文件引用、命令、更新或工具。
3. 此测试启用 Vim 模式；NORMAL 下先按 i 进入 INSERT。每次提交后可能回到 NORMAL。Esc 回 NORMAL，i 再继续；不要把 i 打进消息。
4. 六键：输入 AB 按 Enter，应收到 AB。分别测试 A、Shift+Enter、B 和 A、Ctrl+J、B，应在输入区换行且不发送、不排队；最后按一次 Enter 后应仅回复一次 A + LF + B。另用非空草稿观察 Alt+Enter 是换行、发送还是被终端截获，记录实际结果。测试 Esc 后按 i 看有无 [27u 等残留。发送 WAIT，在 20 秒内按 Ctrl+C 应中断，之后仍能输入。可在缩放、切换焦点再切回后重复取消。
5. 用记事本打开 paste.txt，全选并复制两行 A 和 B，无尾换行。输入 Draft（不按 Enter），用 Ctrl+Shift+V 一次粘贴。若终端提示多行，核对仅 A 和 B。等 2 秒：输入区应是 DraftA 和 B 两行，不应有新回复、Steering 或排队。按一次 Enter，只应有一次新回复 PASS: DraftA + LF + B。EARLY: Draft、重复回复、丢字或卡住均记为异常。
6. 生成中：先发送 WAIT，在 20s 内重复步骤 4 的 Shift+Enter 换行测试，确认最后按 Enter 前不发送或排队。等待完成。再测粘贴：发送大写 WAIT，出现 20s 后立刻重复步骤 5。按 Enter 前不得提前插话或排队；按一次后应只出现一条完整插话。等 WAIT 完成，再检查新回复。编号是本地 HTTP 请求计数，不是键盘事件；PASS 仅表示收到的文本去首尾空白后匹配，仍需观察提交时机及次数。
7. Alt+Q 退出测试宿主，回到 pwsh 输入 Write-Output OK 检查回显。异常卡死直接关闭本测试标签，不依赖 Ctrl+C。只反馈终端名称及版本、pwsh 版本、按键、两态结果、是否卡住及退出恢复情况，无需发送配置、会话或个人路径。

隔离说明：Start-R8.exe 源码为 start.go，标准库 Go 启动器，仅监听 127.0.0.1 随机端口，用固定假回复，不调用真实模型。Hoshi 使用白名单子进程环境、临时用户目录/配置/工作区/会话和 chat 无工具模式；不修改当前 pwsh 环境。这不是 OS 安全沙箱。正常退出尝试删除本次临时目录，强关后可能残留 %TEMP%\Hoshi-R8-*，确认对应本次且进程退出后可手动清理。删除解压目录即可移除测试包。
构建：Go 1.26.x, GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -buildvcs=false -o hoshi.exe ./cmd/hoshi；启动器同参数，另加 -ldflags "-X main.expectedSHA=<hoshi.exe 的小写 SHA256>" -o Start-R8.exe start.go。压缩包内 SHA256SUMS 可与 Get-FileHash 对照。未在 Windows 实机运行。
