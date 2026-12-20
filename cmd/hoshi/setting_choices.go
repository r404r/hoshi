package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/iamcheyan/hoshi/internal/chat"
	"github.com/iamcheyan/hoshi/internal/store"
	"github.com/iamcheyan/hoshi/internal/terminal"
	"github.com/iamcheyan/hoshi/internal/theme"
)

func (a *app) tabBarMode() string {
	prefs, err := a.prefs.RuntimePreferences()
	if err != nil || prefs.TabBarMode == "" {
		return "auto"
	}
	return prefs.TabBarMode
}

func (a *app) tabBarModeLabel() string {
	switch a.tabBarMode() {
	case "show":
		return a.tr("显示", "Show", "表示")
	case "hide":
		return a.tr("隐藏", "Hide", "非表示")
	default:
		return a.tr("自动", "Auto", "自動")
	}
}

// settingsChoices stores the command to run in each choice's Search field.
func (a *app) settingsChoices() []terminal.Choice {
	model := a.effectiveModel()
	if model == "" {
		model = a.tr("未设置", "Not set", "未設定")
	}
	thinking := a.cfg.Thinking
	if thinking == "" {
		thinking = chat.ThinkingAuto
	}
	items := []terminal.Choice{
		{Search: "/model", Label: a.tr("模型", "Model", "モデル"), Right: model},
		{Search: "/resume", Label: a.tr("切换会话", "Switch session", "会話を切り替え")},
		{Search: "/thinking", Label: a.tr("推理模式", "Thinking", "推論モード"), Right: string(thinking)},
		{Search: "/harness", Label: a.tr("工具权限", "Tool permissions", "ツール権限"), Right: a.harnessMode()},
		{Search: "/style", Label: a.tr("回答风格", "Response style", "回答スタイル"), Right: a.styleLabel(a.cfg.Style)},
		{Search: "/plugins", Label: a.tr("插件", "Plugins", "プラグイン")},
		{Search: "/web", Label: a.tr("本地网页聊天", "Local web chat", "ローカル Web チャット"), Right: a.onOff(webServiceRunning(a.cfg))},
		{Search: "/lang", Label: a.tr("界面语言", "Language", "表示言語"), Right: a.lang},
		{Search: "/theme", Label: a.tr("配色主题", "Color theme", "カラーテーマ"), Right: a.cfg.Theme},
		{Search: "/set", Label: a.tr("相对行号", "Relative line numbers", "相対行番号"), Right: a.onOff(a.cfg.RelativeNumber)},
		{Search: "/tabbar", Label: a.tr("标签栏", "Tab bar", "タブバー"), Right: a.tabBarModeLabel()},
		{Search: "/config", Label: a.tr("查看配置", "View configuration", "設定内容を表示")},
	}
	if pluginIsInstalled("xerj") {
		items = append(items, terminal.Choice{Search: "/xerj", Label: "XERJ", Right: a.xerjModeLabel()})
	}
	descriptions := make(map[string]string)
	for _, entry := range a.slashCommands() {
		descriptions[entry.name], _, _ = strings.Cut(entry.desc, " [")
	}
	for i := range items {
		items[i].Detail = descriptions[items[i].Search]
	}
	return items
}

func (a *app) settingOptions(command string) (title string, labels, values []string, initial int) {
	switch command {
	case "/tabbar":
		title = a.tr("标签栏", "Tab bar", "タブバー")
		values = []string{"auto", "show", "hide"}
		labels = []string{
			a.tr("自动 · 多个标签时显示", "Auto · show with multiple tabs", "自動 · 複数タブで表示"),
			a.tr("显示 · 始终显示", "Show · always visible", "表示 · 常に表示"),
			a.tr("隐藏 · 始终隐藏", "Hide · always hidden", "非表示 · 常に隠す"),
		}
		initial = slices.Index(values, a.tabBarMode())
	case "/set":
		title = a.tr("相对行号", "Relative line numbers", "相対行番号")
		values = []string{"relativenumber", "norelativenumber"}
		labels = []string{a.tr("开启", "On", "オン"), a.tr("关闭", "Off", "オフ")}
		if a.cfg.RelativeNumber {
			initial = 0
		} else {
			initial = 1
		}
	case "/lang":
		title = a.tr("选择界面语言", "Choose interface language", "表示言語を選択") + " · " + a.lang
		labels = []string{"zh · 简体中文", "en · English", "ja · 日本語"}
		values = []string{"zh", "en", "ja"}
		initial = slices.Index(values, a.lang)
	case "/think", "/thinking":
		title = a.tr("选择推理模式", "Choose thinking mode", "思考モードを選択") + " · " + string(a.cfg.Thinking)
		values = []string{"off", "on", "auto"}
		labels = []string{
			"off · " + a.tr("关闭", "Off", "無効"),
			"on · " + a.tr("开启", "On", "有効"),
			"auto · " + a.tr("模型默认", "Model default", "モデル既定"),
		}
		initial = slices.Index(values, string(a.cfg.Thinking))
	case "/harness":
		current := a.harnessMode()
		title = "Harness · " + current
		values = []string{store.HarnessChat, store.HarnessReadOnly, store.HarnessFull}
		labels = []string{
			"chat · " + a.tr("纯聊天", "Chat only", "チャット専用"),
			"readonly · " + a.tr("只读工具（默认）", "Read-only tools (default)", "読み取り専用（既定）"),
			"full · " + a.tr("完整工具权限", "Full tool access", "すべてのツール権限"),
		}
		initial = slices.Index(values, current)
	case "/web":
		title = a.webServiceStatus()
		values = []string{"start", "stop", "restart", "status"}
		labels = []string{
			"start · " + a.tr("开启", "Start", "開始"),
			"stop · " + a.tr("关闭", "Stop", "停止"),
			"restart · " + a.tr("重新启动", "Restart", "再起動"),
			"status · " + a.tr("查看状态", "Status", "状態を確認"),
		}
		initial = 3
	case "/style":
		current := a.cfg.Style
		if current == "" {
			current = "normal"
		}
		title = a.tr("回答风格", "Response style", "回答スタイル") + " · " + a.styleLabel(current)
		values = []string{"brief", "normal", "detailed"}
		labels = []string{
			"brief · " + a.tr("简洁（直给结论、零废话）", "Brief (direct answer, no filler)", "簡潔（結論優先、無駄なし）"),
			"normal · " + a.tr("标准（模型默认，0 额外 Token）", "Normal (model default, 0 extra tokens)", "標準（モデル既定、追加トークンなし）"),
			"detailed · " + a.tr("详细（展开原理、边界与示例）", "Detailed (reasoning, edge cases & examples)", "詳細（理由・境界条件・具体例を展開）"),
		}
		initial = slices.Index(values, current)
	case "/index":
		title = a.tr("工作区检索 · 帮模型查找项目文件中的相关片段", "Workspace search · finds relevant passages in project files", "ワークスペース検索 · プロジェクト内の関連箇所を探す")
		values = []string{"status", "enable"}
		labels = []string{a.tr("查看状态", "View status", "状態を見る"), a.tr("开启工作区检索", "Enable workspace search", "ワークスペース検索を有効にする")}
		if a.cfg.Index.Enabled {
			values = []string{"status", "build", "clear", "disable"}
			labels = []string{
				labels[0],
				a.tr("建立或刷新索引", "Build or refresh the index", "索引を作成・更新"),
				a.tr("清除当前项目索引", "Clear this project’s index", "このプロジェクトの索引を削除"),
				a.tr("关闭工作区检索", "Disable workspace search", "ワークスペース検索を無効にする"),
			}
		} else if a.cfg.Index.Endpoint == "" {
			labels[1] = a.tr("开启本机检索（首次下载约 38 MB）", "Enable local search (first download about 38 MB)", "ローカル検索を有効にする（初回約 38 MB）")
		}
	case "/theme":
		current := theme.Current().Name
		title = a.tr("配色主题", "Color theme", "カラーテーマ") + " · " + current
		values = theme.Available()
		labels = make([]string, len(values))
		for i, name := range values {
			labels[i] = fmt.Sprintf("%s · %s", name, a.themeLabel(name))
		}
		initial = slices.Index(values, current)
	}
	return title, labels, values, initial
}
