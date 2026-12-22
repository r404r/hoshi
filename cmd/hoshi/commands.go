package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/iamcheyan/hoshi/internal/chat"
	pisession "github.com/iamcheyan/hoshi/internal/session"
	"github.com/iamcheyan/hoshi/internal/store"
	"github.com/iamcheyan/hoshi/internal/subprocess"
	"github.com/iamcheyan/hoshi/internal/terminal"
	"github.com/iamcheyan/hoshi/internal/theme"
	"golang.org/x/term"
)

type slashCommand struct {
	name string
	desc string
	subs []string
}

func (a *app) slashCommands() []slashCommand {
	return a.commandCatalog(tabEnabled(), true)
}

func (a *app) commandCatalog(tabs, skills bool) []slashCommand {
	thinkState := string(a.cfg.Thinking)
	if thinkState == "" {
		thinkState = "auto"
	}
	styleState := a.styleLabel(a.cfg.Style)
	commands := []slashCommand{
		{"/harness", a.tr("工具权限", "Tool permissions", "ツール権限") + " [" + a.harnessMode() + "]", []string{store.HarnessChat, store.HarnessReadOnly, store.HarnessFull}},
		{"/settings", a.tr("打开设置菜单", "Open settings menu", "設定メニューを開く"), nil},
		{"/set", a.tr("切换相对行号显示", "Toggle relative line numbers", "相対行番号の表示を切り替え") + " [relativenumber]", []string{"relativenumber", "norelativenumber", "relativenumber!"}},
		{"/tabbar", a.tr("标签栏显示方式", "Tab bar visibility", "タブバーの表示"), []string{"auto", "show", "hide"}},
		{"/scrollbar", a.tr("对话滚动条显示方式", "Transcript scrollbar visibility", "会話のスクロールバー表示"), []string{"show", "hide"}},
		{"/login", a.tr("登录订阅服务", "Sign in to a subscription", "サブスクリプションにログイン"), nil},
		{"/model", a.tr("选择或下载模型", "Select or download a model", "モデルを選択・ダウンロード"), nil},
		{"/thinking", a.tr("切换推理模式", "Change thinking mode", "思考モードを変更") + " [" + thinkState + "]", []string{"off", "on", "auto"}},
		{"/export", a.tr("导出会话", "Export a session", "会話を書き出す"), nil},
		{"/name", a.tr("设置当前会话名称", "Set session display name", "現在の会話名を設定"), nil},
		{"/session", a.tr("显示会话信息与统计", "Show session info and stats", "会話情報と統計を表示"), nil},
		{"/new", a.tr("新建会话", "Start a new session", "新しい会話を開始"), nil},
		{"/compact", a.tr("压缩上下文摘要", "Compact history into a summary", "文脈を要約圧縮"), []string{"force"}},
		{"/tree", a.tr("切换会话分支", "Navigate session branches", "会話の分岐を移動"), nil},
		{"/fork", a.tr("从一条用户消息创建会话分支", "Fork at a user message", "ユーザーメッセージから分岐"), nil},
		{"/clone", a.tr("克隆当前会话分支", "Clone the active branch", "現在の分岐を複製"), nil},
		{"/resume", a.tr("恢复历史会话", "Resume a different session", "過去の会話を再開"), nil},
		{"/queue", a.tr("查看或管理任务队列", "View or manage queued prompts", "キューの確認・管理"), []string{"restore", "drop", "steer", "later", "clear"}},
		{"/style", a.tr("回答风格", "Response style", "回答スタイル") + " [" + styleState + "]", []string{"brief", "normal", "detailed"}},
		{"/clean", a.tr("干净模式（收缩工具调用）", "Clean mode (collapse tool calls)", "クリーンモード（ツール呼び出しを折りたたむ）") + " [" + a.onOff(a.chatWindow != nil && a.chatWindow.FocusedTools()) + "]", nil},
		{"/mcp", a.tr("查看 MCP 服务器", "List MCP servers", "MCP サーバーを表示"), nil},
		{"/web", a.tr("本地网页聊天服务", "Local web chat service", "ローカルWebチャット"), []string{"start", "stop", "restart", "status"}},
		{"/update", a.tr("检查并安装最新版本", "Check for and install the latest release", "最新版を確認・インストール"), nil},
		{"/clear", a.tr("清屏，保留会话", "Clear screen, keep session", "画面を消去して会話を保持"), nil},
		{"/history", a.tr("搜索会话", "Search sessions", "会話を検索"), nil},
		{"/changes", a.tr("本轮变更", "Changes", "変更"), nil},
		{"/show", a.tr("查看对话内容", "Show conversation", "会話の内容を表示"), nil},
		{"/tokens", a.tr("查看 Token 用量", "Show token usage", "トークン使用量を表示"), nil},
		{"/config", a.tr("查看当前配置", "Show configuration", "現在の設定を表示"), nil},
		{"/config-source", a.tr("选择模型配置来源", "Choose model configuration source", "モデル設定のソースを選択"), []string{"pi", "hoshi"}},
		{"/image", a.tr("管理图片", "Manage images", "画像を管理"), []string{"paste", "list", "drop", "reuse"}},
		{"/editor", a.tr("外部编辑器编写长消息", "Edit a long message externally", "外部エディターで編集"), nil},
		{"/rename", a.tr("重命名会话", "Rename a session", "会話の名前を変更"), nil},
		{"/delete", a.tr("删除会话", "Delete a session", "会話を削除"), nil},
		{"/lang", a.tr("切换语言", "Change language", "言語を変更") + " [" + a.lang + "]", []string{"zh", "en", "ja"}},
		{"/theme", a.tr("切换配色主题", "Change color theme", "カラーテーマを変更") + " [" + a.cfg.Theme + "]", theme.Available()},
		{"/reload", a.tr("重新扫描 Skills 并显示诊断", "Rescan skills and show diagnostics", "スキルを再読み込みして診断を表示"), nil},
		{"/help", a.tr("查看命令与快捷键", "Show commands and shortcuts", "コマンドと操作を表示"), nil},
		{"/quit", a.tr("退出 Hoshi", "Quit Hoshi", "Hoshi を終了"), nil},
	}
	if tabs {
		commands = append(commands,
			slashCommand{"/tabfork", a.tr("分叉到新标签页", "Fork into a new tab", "新しいタブへ分岐"), nil},
			slashCommand{"/tabnew", a.tr("新建标签页", "Open a new tab", "新しいタブを開く"), nil},
			slashCommand{"/tabtitle", a.tr("生成标签标题和图标", "Generate tab title and icon", "タブのタイトルとアイコンを生成"), nil},
			slashCommand{"/tabicon", a.tr("选择标签图标", "Choose tab icon", "タブアイコンを選択"), nil},
			slashCommand{"/tabs", a.tr("查看标签页", "List tabs", "タブを一覧表示"), nil},
			slashCommand{"/tabclose", a.tr("关闭当前标签页", "Close the current tab", "現在のタブを閉じる"), nil},
			slashCommand{"/tabfirst", a.tr("第一个标签页", "First tab", "最初のタブ"), nil},
			slashCommand{"/tablast", a.tr("最后一个标签页", "Last tab", "最後のタブ"), nil},
			slashCommand{"/tabprev", a.tr("上一个标签页", "Previous tab", "前のタブ"), nil},
			slashCommand{"/tabnext", a.tr("下一个标签页", "Next tab", "次のタブ"), nil},
			slashCommand{"/tabdiff", a.tr("查看标签页变更", "Show tab diff", "タブの差分を表示"), nil},
		)
	}
	if skills && skillCommandsEnabled(a.cwd(), !a.cfg.ReadOutside) {
		for _, skill := range a.availableSkills() {
			commands = append(commands, slashCommand{"/skill:" + skill.Name, skill.Description, nil})
		}
	}
	return commands
}

func tabCommandAction(command string) string {
	switch strings.ToLower(command) {
	case "/tabfork":
		return "fork"
	case "/tabnew":
		return "new"
	case "/tabs":
		return "list"
	case "/tabtitle":
		return "title"
	case "/tabicon":
		return "icon"
	case "/tabclose":
		return "close"
	case "/tabdiff":
		return "diff"
	case "/tabfirst":
		return "first"
	case "/tablast":
		return "last"
	case "/tabprev":
		return "prev"
	case "/tabnext":
		return "next"
	}
	return ""
}

// runTabCommand accepts nil while a request owns the mutable session.
func (a *app) runTabCommand(words []string, source *store.Session) bool {
	if len(words) == 0 {
		return false
	}
	action := tabCommandAction(words[0])
	if action == "" {
		return false
	}
	if action == "title" || action == "icon" {
		if len(words) != 1 || source == nil {
			return false
		}
		if action == "title" {
			return a.generateAndApplyTabTitle()
		}
		return a.chooseTabIcon()
	}
	if action == "fork" && len(words) > 1 {
		a.problem(a.tabActionTask(action, source, strings.Join(words[1:], " ")))
	} else if len(words) != 1 {
		a.line("Usage: " + words[0])
	} else {
		a.problem(a.tabAction(action, source, false))
	}
	return true
}

func (a *app) displayCommand(s string) string {
	if a.editor != nil && a.editor.ModalEditing && strings.HasPrefix(s, "/") && !strings.HasPrefix(s, "/skill:") {
		return ":" + s[1:]
	}
	return s
}

func (a *app) showHelp() {
	commands := a.slashCommands()
	rows := make([]infoRow, 0, len(commands))
	for _, c := range commands {
		rows = append(rows, infoRow{a.displayCommand(c.name), c.desc})
	}
	a.info(a.tr("命令", "Commands", "コマンド"), rows...)
	a.showHotkeys()
}

func (a *app) showHotkeys() {
	tr := a.tr
	a.info(tr("发送与中断", "Send and interrupt", "送信と中断"),
		infoRow{"Enter", tr("发送", "Send", "送信")},
		infoRow{"Ctrl+J", tr("在提示词中插入换行", "Insert a newline in the prompt", "プロンプトに改行を挿入")},
		infoRow{"HOSHI_LF_ENTER=1", tr("若 Enter 只换行，启动时设此变量恢复发送（Ctrl+J 若也发 LF 将同样发送）", "If Enter inserts a newline, start with this variable to send on LF (including Ctrl+J if it sends LF).", "Enter が改行になる場合は起動時に設定し、LF で送信します（Ctrl+J も LF なら送信）。")},
		infoRow{"Shift+Enter", tr("换行（Windows Terminal 自动协商；若与 Enter 同码则发送，请用 Ctrl+J）", "Newline (automatic negotiation in Windows Terminal; if indistinguishable from Enter, it sends — use Ctrl+J)", "改行（Windows Terminal では自動交渉。Enter と同じコードなら送信されるため Ctrl+J を使用）")},
		infoRow{"Ctrl+C", tr("中断生成或取消草稿；空输入时连按两次退出", "Stop generation or cancel the draft. Press twice at an empty prompt to quit.", "生成を中断、または入力を取り消す。空欄で 2 回押すと終了。")},
		infoRow{"Ctrl+D", tr("向前删除，空输入时退出", "Delete forward, or quit at an empty prompt", "前方の文字を削除。空欄で終了")},
	)
	a.info(tr("光标与编辑", "Cursor and editing", "カーソルと編集"),
		infoRow{"← / → · Ctrl+B / F", tr("移动一个字符", "Move one character", "1 文字移動")},
		infoRow{"Alt+B / F · Alt/Ctrl+← / →", tr("按词移动", "Move by word", "単語単位で移動")},
		infoRow{"Alt+A · Alt+C", tr("全选输入 · 复制选区", "Select entire draft · copy selection", "入力を全選択 · 選択範囲をコピー")},
		infoRow{"Shift+←/→/↑/↓ · Shift+Home/End", tr("扩展输入选区；输入或删除替换选区", "Extend selection; typing or deleting replaces it", "選択範囲を拡張。入力・削除で置換")},
		infoRow{"Home / End · Ctrl+A / E", tr("移到行首或行尾", "Move to the start or end of the line", "行頭・行末へ移動")},
		infoRow{"Backspace / Delete", tr("删除字符或附件", "Delete a character or attachment", "文字・添付を削除")},
		infoRow{"Ctrl+W / Alt+D", tr("向后或向前剪切一个词", "Cut the previous or next word", "前後の単語を切り取る")},
		infoRow{"Ctrl+U / K", tr("剪切到行首或行尾", "Cut to the start or end of the line", "行頭・行末まで切り取る")},
		infoRow{"Ctrl+Y", tr("粘回上次剪切的内容", "Paste the last cut", "直前の切り取りを貼り付ける")},
	)
	a.info(tr("历史与会话", "History and sessions", "履歴と会話"),
		infoRow{"↑ / ↓", tr("翻阅历史提问或选择命令建议", "Recall prompts or move through command suggestions", "過去の質問・コマンド候補を移動")},
		infoRow{"Ctrl+R", tr("搜索提问和命令，再按一次查找上一条", "Search prompts and commands. Press again for an older match.", "質問・コマンドを検索。再度押すと前の一致へ。")},
		infoRow{"↑ / ↓ · PgUp / PgDn", tr("在会话列表中移动", "Navigate the session picker", "会話一覧を移動")},
		infoRow{"Ctrl+S", tr("切换会话列表排序", "Change session sort order", "会話一覧の並び順を変更")},
		infoRow{"Enter / Esc", tr("确认或关闭选择器", "Confirm or close the picker", "選択を確定・閉じる")},
	)
	a.info(tr("命令与附件", "Commands and attachments", "コマンドと添付"),
		infoRow{"Space · Space u t", tr("NORMAL：打开命令菜单 · 选择配色主题", "NORMAL: open the leader menu · choose a color theme", "NORMAL：コマンドメニューを開く · テーマを選択")},
		infoRow{"Space Tab n / Tab / d", tr("新建标签页 · 标签列表 · 关闭当前标签页", "New tab · list tabs · close the active tab", "新しいタブ · タブ一覧 · 現在のタブを閉じる")},
		infoRow{"Space h k · Space q q", tr("快捷键帮助 · 退出 Hoshi", "Show shortcuts · quit Hoshi", "ショートカットを表示 · Hoshi を終了")},
		infoRow{"×", tr("该命令在当前页面不可用", "Command unavailable on the current page", "現在のページでは使用できないコマンド")},
		infoRow{": · Tab · ↑/↓", tr("NORMAL：命令栏 · 补全 · 命令历史", "NORMAL: command line · complete · command history", "NORMAL：コマンド入力・補完・履歴")},
		infoRow{"/ · ? · n/N", tr("向下/向上搜索 · 同向/反向跳转", "Search forward/backward · repeat/reverse", "前方・後方検索、同方向・逆方向に移動")},
		infoRow{"Ctrl+T", tr("切换推理模式", "Cycle thinking mode", "思考モードを切り替える")},
		infoRow{"Esc", tr("切换输入与阅读；菜单中关闭菜单", "Toggle input and reading; dismiss an open menu", "入力と閲覧を切り替え、メニューを閉じる")},
		infoRow{"Vim", tr("h/l 左右移动，方向键逐步移动，j/k 翻页，g/G 到首尾，Esc 或 A 返回输入", "Move with h/l or arrows, page with j/k, jump with g/G, return with Esc or A", "h/l または矢印で移動、j/k でページ移動、g/G で先頭・末尾、Esc または A で入力に戻る")},
		infoRow{"Neovim", tr("相对行号 :set relativenumber；数字+j/k/w/b/e 跳转；* / # 搜索光标词", "Enable :set relativenumber; use counts with j/k/w/b/e; search the word under the cursor with * / #", ":set relativenumber で相対行番号。数字+j/k/w/b/e で移動、* / # でカーソル下の単語を検索")},
		infoRow{"Ctrl+G", tr("粘贴剪贴板图片", "Paste a clipboard image", "クリップボードの画像を貼り付ける")},
		infoRow{"@", tr("选择文件", "Choose a file", "ファイルを選ぶ")},
		infoRow{"Ctrl+X → Ctrl+E", tr("展开光标旁的粘贴块", "Expand the adjacent pasted block", "隣の貼り付けブロックを展開")},
		infoRow{"Ctrl+X → Ctrl+D", tr("删除最近加入的附件或粘贴块", "Remove the last added attachment or pasted block", "直近の添付・貼り付けブロックを削除")},
	)
}

func (a *app) suggestCommands(unknown string) []string {
	lower := strings.ToLower(strings.TrimSpace(unknown))
	if !strings.HasPrefix(lower, "/") {
		return nil
	}
	needle := strings.TrimPrefix(lower, "/")
	if needle == "" {
		return nil
	}
	var out []string
	for _, c := range a.slashCommands() {
		name := strings.TrimPrefix(c.name, "/")
		if strings.HasPrefix(name, needle) || strings.Contains(name, needle) {
			out = append(out, c.name)
			if len(out) == 3 {
				break
			}
		}
	}
	return out
}

func (a *app) promptText(label string) (string, bool) {
	a.line(label + " · " + a.tr("Ctrl+C 取消", "Ctrl+C cancels", "Ctrl+C で取消"))
	parts, err := a.editor.ReadText()
	if err != nil {
		if !errors.Is(err, terminal.ErrInterrupted) && !errors.Is(err, io.EOF) {
			a.problem(err)
		}
		return "", false
	}
	var text strings.Builder
	for _, part := range parts {
		if part.Paste != nil {
			text.WriteString(*part.Paste)
		} else {
			text.WriteString(part.Text)
		}
	}
	value := strings.TrimSpace(text.String())
	if strings.ContainsAny(value, "\r\n") {
		a.line(a.tr("请输入单行文字。", "Enter a single line.", "1 行で入力してください。"))
		return "", false
	}
	return value, true
}

func (a *app) restoreSession(s store.Session) {
	a.activateSessionHistory(s)
	a.setActiveSession(s)
	a.draft = nil
	if a.editor != nil {
		var messages []string
		for _, turn := range s.Turns {
			messages = append(messages, turn.User)
		}
		a.editor.ResetHistory(messages, recallPrompt)
	}
}

func (a *app) syncBackendForSession(s store.Session) error {
	if s.ExternalPi || s.Pi == nil {
		return nil
	}
	state := s.Pi.ContextState()
	if state.Model == nil || state.Model.Provider == "" {
		return nil
	}
	provider, modelID := state.Model.Provider, state.Model.ModelID
	switch provider {
	case chat.XAIProvider:
		if a.cfg.Provider != chat.XAIProvider {
			a.cfg.Provider, a.cfg.PiProvider, a.cfg.Endpoint = chat.XAIProvider, chat.XAIProvider, chat.XAIEndpoint
			a.backend = chat.NewStoredXAI(a.cfg.StateDir, a.cfg.ResponseTimeout)
		}
		return nil
	case chat.CodexProvider:
		if a.cfg.Provider != chat.CodexProvider {
			a.cfg.Provider, a.cfg.PiProvider, a.cfg.Endpoint = chat.CodexProvider, chat.CodexProvider, chat.CodexEndpoint
			a.backend = chat.NewStoredCodex(a.cfg.StateDir, a.cfg.ResponseTimeout)
		}
		return nil
	case "bedrock", "amazon-bedrock":
		if a.cfg.Provider != "bedrock" {
			a.cfg.Provider, a.cfg.PiProvider = "bedrock", "bedrock"
			a.backend = chat.NewBedrock(a.cfg.Region, a.cfg.Profile)
		}
		return nil
	case chat.NPUProvider:
		if a.cfg.Provider != chat.NPUProvider {
			a.cfg.Provider, a.cfg.PiProvider = chat.NPUProvider, chat.NPUProvider
			a.backend = chat.NewNPU(a.cfg.NPUModelDir, a.cfg.NPUPython, a.cfg.Stream)
		}
		return nil
	}
	models, err := chat.LoadPiModels()
	if err != nil {
		return err
	}
	if m, ok := findPiModelForSession(models, provider, modelID, s); ok {
		if a.cfg.Provider != "openai" || a.cfg.PiProvider != m.Provider || a.cfg.Endpoint != m.Endpoint {
			backend, err := chat.NewPiModelBackend(m, a.cfg.Stream, a.cfg.ResponseTimeout)
			if err != nil {
				return err
			}
			cfg, err := a.cfg.WithOpenAIEndpoint(m.Endpoint)
			if err != nil {
				return err
			}
			cfg.PiProvider = m.Provider
			a.cfg = cfg
			a.backend = backend
		}
		return nil
	}
	if endpoint, ok := chat.PiProviderEndpoint(provider); ok {
		if a.cfg.Provider != "openai" || a.cfg.PiProvider != provider || a.cfg.Endpoint != endpoint {
			cfg, err := a.cfg.WithOpenAIEndpoint(endpoint)
			if err != nil {
				return err
			}
			cfg.PiProvider = provider
			a.cfg = cfg
			a.backend = chat.NewOpenAIWithReadTimeout(cfg.Endpoint, cfg.Stream, cfg.ResponseTimeout)
		}
		return nil
	}
	if provider != piProviderForSettings(a.cfg) && (a.cfg.Provider == chat.CodexProvider || a.cfg.Provider == chat.XAIProvider) {
		return errors.New("select the session's provider with /model before resuming this session")
	}
	return nil
}

func findPiModelForSession(models []chat.PiModel, provider, modelID string, s store.Session) (chat.PiModel, bool) {
	for _, m := range models {
		if m.Provider == provider && m.ID == modelID {
			return m, true
		}
	}
	if provider != "openai" || modelID == "" {
		return chat.PiModel{}, false
	}
	if s.Pi != nil {
		entries := s.Pi.DecodedEntries()
		for i := len(entries) - 1; i >= 0; i-- {
			e := entries[i]
			if e.Type != pisession.TypeModelChange || e.ModelID != modelID || e.Provider == "" || e.Provider == "openai" {
				continue
			}
			for _, m := range models {
				if m.Provider == e.Provider && m.ID == modelID {
					return m, true
				}
			}
		}
	}
	var unique chat.PiModel
	matches := 0
	for _, m := range models {
		if m.ID == modelID {
			unique = m
			matches++
		}
	}
	if matches == 1 {
		return unique, true
	}
	return chat.PiModel{}, false
}

func (a *app) openSession(s store.Session) bool {
	if err := a.syncBackendForSession(s); err != nil {
		a.problem(err)
		return false
	}
	a.restoreSession(s)
	if !s.ExternalPi {
		a.tabReport("idle")
	}
	if a.chatWindow != nil {
		a.chatWindow.Batch(func() {
			a.chatWindow.Reset()
			a.showTurns(0)
			a.repaintFrame()
		})
		return true
	}
	if f, ok := a.out.(*os.File); ok && term.IsTerminal(int(f.Fd())) && os.Getenv("TERM") != "dumb" {
		fmt.Fprint(a.out, "\x1b[2J\x1b[H")
	}
	a.showRestoredSession()
	a.repaintFrame()
	return true
}

func (a *app) resumeSession(s store.Session) {
	if a.tabDraft {
		a.problem(errors.New(a.tr("草稿标签页尚无独立工作区。", "The draft tab has no workspace yet.", "下書きタブの作業領域はまだ作成されていません。")))
		return
	}
	if tabEnabled() && (s.Cwd == "" || canonicalProjectPath(s.Cwd) != a.cwd()) {
		a.problem(errors.New(a.tr("只能恢复当前目录的会话。", "Only sessions from the current directory can be restored.", "現在のディレクトリの会話のみ再開できます。")))
		return
	}
	history := a.defaultHistory()
	if s.ExternalPi && (history.PiDir == "" || !history.Enabled || s.Pi == nil) {
		a.browsePiSession(s)
		return
	}
	if !a.openSession(s) {
		return
	}
	a.line(a.tr("已切换会话：", "Resumed session: ", "会話を再開しました：") + oneLine(s.Name))
}

func (a *app) showRestoredSession() {
	if a.chatWindow != nil {
		a.chatWindow.Batch(func() { a.showTurns(0) })
		return
	}
	a.showTurns(0)
}

func (a *app) confirm(label, action string) bool {
	idx, err := a.editor.SelectSetting(label, []string{a.tr("取消", "Cancel", "キャンセル"), action})
	return err == nil && idx == 1
}

// commandOptions fills in arguments from menus and prompts before the existing command runs.
func (a *app) commandOptions(command string, args []string) ([]string, bool) {
	if len(args) != 0 {
		if command == "/rename" && len(args) == 1 {
			name, ok := a.promptText(a.tr("输入新会话名称", "Enter a new session name", "新しい会話名を入力"))
			return append(args, name), ok && name != ""
		}
		return args, true
	}
	if title, labels, values, initial := a.settingOptions(command); len(values) > 0 {
		idx, err := a.editor.SelectSetting(title, labels, initial)
		if err != nil || idx < 0 || idx >= len(values) {
			return nil, false
		}
		return []string{values[idx]}, true
	}
	switch command {
	case "/login":
		label := a.codexLoginLabel()
		idx, err := a.editor.SelectSetting(a.tr("选择登录服务", "Choose sign-in service", "ログイン先を選択"), []string{label, "xAI · Grok"})
		if err != nil || idx < 0 || idx > 1 {
			return nil, false
		}
		if idx == 0 {
			logged, _, statusErr := chat.CodexAccountLabel(a.cfg.StateDir)
			if statusErr != nil {
				a.problem(statusErr)
				return nil, false
			}
			if logged {
				a.codexAccountMenu()
				return nil, false
			}
		}
		return []string{[]string{"codex", "xai"}[idx]}, true
	case "/history", "/search":
		query, ok := a.promptText(a.tr("搜索会话（留空显示全部）", "Search sessions (blank shows all)", "会話を検索（空欄で全件）"))
		if ok {
			if s, found := a.chooseSession(a.tr("选择会话以继续", "Choose a session to resume", "再開する会話を選択"), query); found {
				a.resumeSession(s)
			}
		}
		return nil, false
	case "/rename":
		s, ok := a.chooseSession(a.tr("选择要重命名的会话", "Choose a session to rename", "名前を変更する会話を選択"), "")
		if !ok {
			return nil, false
		}
		name, ok := a.promptText(a.tr("输入新会话名称", "Enter a new session name", "新しい会話名を入力"))
		return []string{s.ID, name}, ok && name != ""
	case "/show":
		turns := len(a.session.Turns)
		if turns == 0 {
			a.line(a.tr("当前会话没有对话记录。", "This session has no turns.", "この会話に履歴はありません。"))
			return nil, false
		}
		if turns <= 5 {
			return nil, true
		}
		idx, err := a.editor.SelectSetting(a.tr("选择显示范围", "Choose which turns to show", "表示する範囲を選択"), []string{
			a.tr("最近 5 轮", "Last 5 turns", "直近 5 ターン"),
			a.tr("全部", "All turns", "すべて"),
		})
		if err != nil {
			return nil, false
		}
		return []string{strconv.Itoa([]int{5, turns}[idx])}, true
	case "/exit", "/quit", "/q":
		return nil, true
	case "/image":
		return a.imageOptions()
	case "/editor":
		return args, true
	}
	return args, true
}

func (a *app) imageOptions() ([]string, bool) {
	idx, err := a.editor.SelectSetting(a.tr("管理图片", "Manage images", "画像を管理"), []string{
		a.tr("添加图片文件", "Attach an image file", "画像ファイルを添付"),
		a.tr("粘贴剪贴板图片", "Paste an image from the clipboard", "クリップボードの画像を貼り付け"),
		a.tr("查看待发送图片", "List pending images", "添付画像を一覧表示"),
		a.tr("移除待发送图片", "Remove a pending image", "添付画像を外す"),
		a.tr("复用历史图片", "Reuse a saved image", "履歴の画像を再利用"),
	})
	if err != nil {
		return nil, false
	}
	switch idx {
	case 0:
		path, ok := a.promptText(a.tr("输入图片文件路径", "Enter the image file path", "画像ファイルのパスを入力"))
		return []string{"file", path}, ok && path != ""
	case 1:
		return []string{"paste"}, true
	case 2:
		return []string{"list"}, true
	case 3:
		return a.chooseImageToDrop()
	default:
		return a.chooseImageToReuse()
	}
}

func (a *app) chooseImageToDrop() ([]string, bool) {
	var options []string
	var numbers []string
	for i, part := range a.draft {
		if part.Image != nil {
			options = append(options, fmt.Sprintf("#%d · %s", i+1, part.Image.Name))
			numbers = append(numbers, strconv.Itoa(i+1))
		}
	}
	if len(options) == 0 {
		return []string{"list"}, true
	}
	options = append(options, a.tr("移除所有图片", "Remove all images", "すべての添付画像を外す"))
	numbers = append(numbers, "all")
	idx, err := a.editor.SelectSetting(a.tr("选择要移除的图片", "Choose an image to remove", "外す画像を選択"), options)
	if err != nil {
		return nil, false
	}
	return []string{"drop", numbers[idx]}, true
}

func (a *app) chooseImageToReuse() ([]string, bool) {
	var options []string
	var ids [][2]string
	for i, turn := range a.session.Turns {
		for j, image := range turn.Attachments {
			if image.File != "" {
				options = append(options, fmt.Sprintf("#%d/%d · %s", i+1, j+1, image.Name))
				ids = append(ids, [2]string{strconv.Itoa(i + 1), strconv.Itoa(j + 1)})
			}
		}
	}
	if len(options) == 0 {
		a.line(a.tr("当前会话没有已保存的图片。", "This session has no saved images.", "この会話に保存された画像はありません。"))
		return nil, false
	}
	idx, err := a.editor.SelectSetting(a.tr("选择要复用的图片", "Choose a saved image to reuse", "再利用する画像を選択"), options)
	if err != nil {
		return nil, false
	}
	return []string{"reuse", ids[idx][0], ids[idx][1]}, true
}

func (a *app) editMessage(initial string) {
	command := os.Getenv("VISUAL")
	if strings.TrimSpace(command) == "" {
		command = os.Getenv("EDITOR")
	}
	if strings.TrimSpace(command) == "" {
		a.problem(errors.New("set VISUAL or EDITOR to use /editor"))
		return
	}
	args, err := splitWords(command)
	if err != nil || len(args) == 0 {
		a.problem(errors.New("invalid VISUAL or EDITOR command"))
		return
	}
	file, err := os.CreateTemp("", "hoshi-message-*.txt")
	if err != nil {
		a.problem(err)
		return
	}
	path := file.Name()
	defer os.Remove(path)
	if err = file.Chmod(0600); err == nil {
		_, err = file.WriteString(initial)
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		a.problem(err)
		return
	}
	cmd := exec.Command(args[0], append(args[1:], path)...)
	subprocess.Isolate(cmd)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err = cmd.Run(); err != nil {
		a.problem(err)
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		a.problem(err)
		return
	}
	if len(data) > 16<<20 {
		a.problem(errors.New("edited message exceeds 16 MiB"))
		return
	}
	text := string(data)
	if strings.TrimSpace(text) == "" {
		a.line(a.tr("编辑内容为空。", "Edited message is empty.", "編集内容が空です。"))
		return
	}
	a.draft = []terminal.Part{{Paste: &text}}
	a.line(a.tr("长消息已放入输入框，按 Enter 发送。", "Message loaded into the draft. Press Enter to send.", "入力欄に読み込みました。Enter で送信します。"))
}

func (a *app) compactContext(force bool) {
	unlock, lockErr := a.history.TrySessionTurn(a.session)
	if lockErr != nil {
		a.problem(lockErr)
		a.requestFailed = true
		return
	}
	defer unlock()
	if a.session.Pi != nil {
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
		defer cancel()
		changed, err := a.compactPiContext(ctx, force)
		if err != nil {
			a.problem(err)
		} else if changed {
			a.line(a.tr("已压缩上下文。", "Context compacted.", "文脈を圧縮しました。"))
		} else if force {
			a.line(a.tr("没有可单独压缩的早期消息。", "No earlier messages can be compacted separately.", "個別に要約できる過去のメッセージがありません。"))
		} else {
			a.line(fmt.Sprintf(a.tr("未生成摘要。可用 %s 尝试缩小保留范围。", "No summary created. Try %s to retain less history.", "要約を作成できませんでした。%s で保持範囲を縮小できます。"), a.displayCommand("/compact force")))
		}
		return
	}
	var history []chat.Pair
	start := min(max(a.session.ContextStart, 0), len(a.session.Turns))
	for _, t := range a.session.Turns[start:] {
		if (t.Status == "complete" || t.Status == "interrupted") && strings.TrimSpace(t.User) != "" && strings.TrimSpace(t.Assistant) != "" {
			history = append(history, chat.Pair{User: t.User, Assistant: t.Assistant})
		}
	}
	if len(history) == 0 || (len(history) < 2 && !force) {
		a.line(a.tr("当前上下文较短，无需压缩。", "Current context is already short; nothing to compact.", "現在の文脈は短いため圧縮は不要です。"))
		return
	}
	if a.session.Model == "" {
		a.problem(errors.New(a.tr("请先用 /model <ID> 设置模型。", "Choose a model with /model <ID>.", "/model <ID> でモデルを選んでください。")))
		return
	}
	compactPrompt := "Summarize our conversation so far into concise bullet points. Preserve key facts, file paths, decisions, and open questions. Output only the summary."
	req := chat.Request{Model: a.session.Model, Text: compactPrompt, History: history, Thinking: a.cfg.Thinking}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	preview := replyPreview{out: a.out, size: a.replySize, color: a.color, immediate: a.replySize != nil}
	stopSpinner := func() {}
	if a.markdown != nil {
		stopSpinner = preview.showSpinner(a.tr("正在压缩上下文…", "Compacting context…", "文脈を圧縮中…"))
	}
	result := a.backend.Send(ctx, req, nil)
	stopSpinner()
	if result.Err != nil {
		a.problem(result.Err)
		return
	}
	if result.StopReason == "max_tokens" {
		a.line(a.tr("模型服务截断了摘要，已保留原上下文。", "The model service truncated the summary. The original context is preserved.", "モデルサービスが要約を打ち切りました。元の文脈を保持しました。"))
		return
	}
	summary := strings.TrimSpace(result.Text)
	if summary == "" {
		a.problem(errors.New("empty summary"))
		return
	}
	t := store.Turn{
		Model:     a.effectiveModel(),
		User:      "[context summary]",
		Assistant: summary,
		Usage:     result.Usage,
		Status:    "complete",
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
	}
	if price, ok := a.modelPrice(t.Model); ok {
		if cost, ok := chat.EstimateCost(price, t.Usage); ok {
			t.EstimatedCost, t.CostSource = &cost, price.Source
		}
	}
	before := len(a.session.Turns)
	if e := a.history.SaveTurn(&a.session, t, nil); e != nil {
		a.problem(e)
		if len(a.session.Turns) == before {
			a.session.Turns = append(a.session.Turns, t)
		}
	}
	next := a.session
	next.ContextStart = len(next.Turns) - 1
	if e := a.history.State(&next); e != nil {
		a.problem(e)
		return
	}
	a.session = next
	a.line(fmt.Sprintf(a.tr("已将 %d 轮历史压缩为 1 条摘要。", "Compacted %d turns into 1 summary.", "%d ターンの履歴を 1 件の要約に圧縮しました。"), len(history)))
}

func (a *app) commandSuggestions(current string) []terminal.Completion {
	lead := strings.TrimLeft(current, " ")
	if !strings.HasPrefix(lead, "/") {
		return nil
	}
	indent := current[:len(current)-len(lead)]
	name, rest, hasArgs := strings.Cut(strings.ToLower(lead), " ")
	commands := a.slashCommands()
	var results []terminal.Completion
	if hasArgs {
		prefix := strings.TrimSpace(rest)
		if strings.Contains(prefix, " ") {
			return nil
		}
		for _, command := range commands {
			if strings.ToLower(command.name) != name {
				continue
			}
			for _, option := range command.subs {
				if strings.HasPrefix(strings.ToLower(option), prefix) {
					results = append(results, terminal.Completion{Value: indent + command.name + " " + option, Label: a.displayCommand(command.name) + " " + option})
				}
			}
			break
		}
		return results
	}
	for _, command := range commands {
		if strings.HasPrefix(command.name, name) {
			results = append(results, commandCompletion(command, indent))
		}
	}
	return results
}

func commandCompletion(command slashCommand, indent string) terminal.Completion {
	return terminal.Completion{Value: indent + command.name + " ", Label: fmt.Sprintf("%-12s %s", command.name, command.desc)}
}

func (a *app) leaderSuggestions() []terminal.Completion {
	tabs := tabEnabled()
	catalog := a.commandCatalog(true, false)
	out := make([]terminal.Completion, 0, len(catalog))
	for _, command := range catalog {
		item := commandCompletion(command, "")
		item.Disabled = !tabs && tabCommandAction(command.name) != ""
		if a.tabDraft {
			switch command.name {
			case "/resume", "/history", "/tree", "/fork", "/clone", "/compact", "/show", "/changes", "/export", "/tabdiff":
				item.Disabled = true
			}
		}
		out = append(out, item)
	}
	return out
}

func (a *app) showTurns(start int) {
	if start == len(a.session.Turns) {
		return
	}
	a.writeTurns(a.out, start, a.replySize != nil, a.line, nil)
}

func (a *app) writeTurns(out io.Writer, start int, showPrompt bool, status func(string), formatReply func(string) string, renderTools ...func(store.Turn)) {
	for i, turn := range a.session.Turns[start:] {
		if i > 0 {
			fmt.Fprintln(out)
		}
		fmt.Fprintln(out, a.statusText(turnSummaryLine(historyTurnSummary(start+i+1, turn))))
		prefix := ""
		if showPrompt {
			if a.color {
				prefix = "\x1b[" + theme.Current().Accent + "m" + terminal.PromptPrefix + "\x1b[0m"
			} else {
				prefix = terminal.PromptPrefix
			}
		}
		body := strings.ReplaceAll(clean(historyPrompt(turn.User)), "\n", "\n"+terminal.ChatIndent)
		if a.color && showPrompt && theme.Current().UserMessage != "" {
			seq := "\x1b[" + theme.Current().UserMessage + "m"
			body = seq + strings.ReplaceAll(body, "\n", "\x1b[0m\n"+seq) + "\x1b[0m"
		}
		if a.chatWindow != nil && out == a.chatWindow && a.color && showPrompt {
			_, _ = a.chatWindow.WriteUserMessage([]byte(prefix + body + "\n"))
		} else {
			fmt.Fprintln(out, prefix+body)
		}
		for j, img := range turn.Attachments {
			status(fmt.Sprintf("  #%d %s · %d×%d · %d B", j+1, img.Name, img.Width, img.Height, img.Size))
		}
		if a.chatWindow != nil && out == a.chatWindow {
			a.replayActivities(turn)
		} else if len(renderTools) > 0 && renderTools[0] != nil {
			renderTools[0](turn)
		}
		if formatReply == nil {
			a.writeReply(out, turn.Assistant)
		} else {
			fmt.Fprint(out, formatReply(turn.Assistant))
		}
	}
}

func (a *app) toolGroupLabel(names []string, failed, stopped int) string {
	counts := make(map[string]int)
	for _, name := range names {
		counts[name]++
	}
	var parts []string
	appendCount := func(count int, one, many string) {
		if count == 1 {
			parts = append(parts, one)
		} else if count > 1 {
			parts = append(parts, fmt.Sprintf(many, count))
		}
	}
	appendCount(counts["shell"]+counts["bash"], a.tr("执行 1 条命令", "ran 1 command", "コマンド 1 件を実行"), a.tr("执行 %d 条命令", "ran %d commands", "コマンド %d 件を実行"))
	appendCount(counts["read"]+counts["read_file"], a.tr("读取 1 个文件", "read 1 file", "ファイル 1 件を読取"), a.tr("读取 %d 个文件", "read %d files", "ファイル %d 件を読取"))
	appendCount(counts["write"], a.tr("写入 1 个文件", "wrote 1 file", "ファイル 1 件を書込"), a.tr("写入 %d 个文件", "wrote %d files", "ファイル %d 件を書込"))
	appendCount(counts["edit"], a.tr("编辑 1 个文件", "edited 1 file", "ファイル 1 件を編集"), a.tr("编辑 %d 个文件", "edited %d files", "ファイル %d 件を編集"))
	appendCount(counts["grep"]+counts["find"], a.tr("搜索 1 次", "searched once", "検索 1 回"), a.tr("搜索 %d 次", "searched %d times", "検索 %d 回"))
	appendCount(counts["ls"], a.tr("列出 1 个目录", "listed 1 directory", "ディレクトリ 1 件を一覧"), a.tr("列出 %d 个目录", "listed %d directories", "ディレクトリ %d 件を一覧"))
	known := map[string]bool{"shell": true, "bash": true, "read": true, "read_file": true, "write": true, "edit": true, "grep": true, "find": true, "ls": true}
	for name, count := range counts {
		if !known[name] {
			parts = append(parts, fmt.Sprintf("%s ×%d", name, count))
		}
	}
	if failed > 0 {
		parts = append(parts, fmt.Sprintf(a.tr("失败 %d 项", "%d failed", "%d 件失敗"), failed))
	}
	if stopped > 0 {
		parts = append(parts, fmt.Sprintf(a.tr("中断 %d 项", "%d stopped", "%d 件中断"), stopped))
	}
	return strings.Join(parts, " · ")
}

func (a *app) browseTranscript(width int) string {
	if len(a.session.Turns) == 0 {
		return a.tr("当前会话还没有消息。", "No messages in this conversation yet.", "この会話にはまだメッセージがありません。")
	}
	var transcript strings.Builder
	a.writeTurns(&transcript, 0, true, func(status string) {
		fmt.Fprintln(&transcript, a.statusText(status))
	}, func(reply string) string {
		if a.markdown == nil {
			return formatAssistantPlainText(clean(reply), a.assistantMarker())
		}
		return safeMarkdownOutput(a.markdown.renderWithMarker(clean(reply), width, a.color, true, a.assistantMarker()))
	}, func(turn store.Turn) {
		if !a.session.ExternalPi || len(turn.ToolRounds) == 0 {
			return
		}
		window := terminal.NewChatWindow(io.Discard, func() (int, int, int) { return width, 1, 0 })
		if a.chatWindow != nil && a.chatWindow.FocusedTools() {
			window.ToggleFocusedTools()
		}
		if a.editor != nil && a.editor.ReadOnlyToolsExpanded {
			window.SetToolsExpanded(true)
		}
		viewer := &app{lang: a.lang, chatWindow: window}
		viewer.replayActivities(turn)
		if tools := window.Transcript(width); tools != "" {
			fmt.Fprintln(&transcript, tools)
		}
	})
	return transcript.String()
}

func (a *app) sessionInfo() {
	tr := a.tr
	rows := []infoRow{{tr("名称", "Name", "名前"), a.session.Name}, {"ID", a.session.ID},
		{tr("模型", "Model", "モデル"), a.effectiveModel()}, {tr("供应商", "Provider", "プロバイダー"), a.cfg.Provider}}
	if a.history.Enabled && len(a.session.Turns) > 0 {
		rows = append(rows, infoRow{tr("记录文件", "Transcript", "記録ファイル"), filepath.Join(a.history.Root, a.session.ID, "turns.jsonl")})
	}
	active := len(a.session.Turns) - min(a.session.ContextStart, len(a.session.Turns))
	messages := []infoRow{
		{tr("总轮次", "Turns", "ターン数"), fmt.Sprint(len(a.session.Turns))},
		{tr("上下文轮次", "In context", "文脈内"), fmt.Sprint(active)},
	}
	if a.editor != nil && a.editor.MenuCommand != "" {
		usage, total, unknown, unpriced := a.sessionUsage()
		rows = append(rows, messages...)
		rows = append(rows,
			infoRow{tr("输入 / 输出 / 总计", "Input / Output / Total", "入力 / 出力 / 合計"), fmt.Sprintf("%d / %d / %d", usage.InputTokens, usage.OutputTokens, usage.TotalTokens)},
			infoRow{tr("缓存读 / 写 / 1h 写入", "Cache read / write / 1h", "キャッシュ読込 / 書込 / 1h"), fmt.Sprintf("%d / %d / %d", usage.CacheReadTokens, usage.CacheWriteTokens, usage.CacheWrite1hTokens)},
			infoRow{tr("未知用量", "Unknown usage", "使用量不明"), fmt.Sprint(unknown)},
			infoRow{tr("预估费用", "Estimated cost", "推定費用"), fmt.Sprintf(tr("≈US$%.8f · %d 次费用未知", "≈US$%.8f · %d unpriced", "≈US$%.8f · 料金不明 %d 件"), total, unpriced)},
		)
		items := make([]terminal.Choice, 0, len(rows))
		for _, row := range rows {
			items = append(items, terminal.Choice{Label: row.label, Right: row.value, Detail: row.value})
		}
		options := a.menuOptions(false)
		options.Controls = tr("↑↓ 移动 · Enter 复制 · Esc 返回", "↑↓ Move · Enter Copy · Esc Back", "↑↓ 移動 · Enter コピー · Esc 戻る")
		selected, err := a.editor.SelectMenu(tr("会话信息", "Session Info", "会話情報"), items, options)
		if err == nil && selected >= 0 && selected < len(rows) {
			a.editor.CopyText(rows[selected].value)
		}
		return
	}
	a.info(tr("会话信息", "Session Info", "会話情報"), rows...)
	a.info(tr("消息", "Messages", "メッセージ"), messages...)
	a.showUsage()
}

func (a *app) settingsMenu() {
	selected := 0
	for {
		items := a.settingsChoices()
		i, err := a.editor.SelectMenu(a.tr("设置", "Settings", "設定"), items, a.menuOptions(false), selected)
		if err != nil {
			return
		}
		selected = i
		a.command(items[i].Search)
		a.editor.PaintBottom()
	}
}
