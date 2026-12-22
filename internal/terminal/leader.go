package terminal

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

type leaderBinding struct{ key, name, icon string }

type leaderGroup struct {
	key, icon, en, zh, ja string
	bindings              []leaderBinding
}

var leaderShortcuts = []leaderBinding{
	{" ", "model", "󰚩"},
	{"n", "tabnew", "󰐕"}, {"r", "resume", "󰁯"},
	{"t", "thinking", "󰧑"}, {"k", "queue", "󰃭"}, {"i", "session", "󰋼"},
	{"a", "login", "󰌆"}, {"w", "web", "󰖟"},
}

var leaderGroups = []leaderGroup{
	{"\t", "󰓩", "Tabs", "标签页", "タブ", []leaderBinding{
		{key: "n", name: "tabnew"}, {key: "\t", name: "tabs"}, {key: "d", name: "tabclose"},
		{key: "f", name: "tabfirst"}, {key: "l", name: "tablast"},
		{key: "[", name: "tabprev"}, {key: "]", name: "tabnext"},
		{key: "F", name: "tabfork"}, {key: "D", name: "tabdiff"},
		{key: "a", name: "tabtitle"}, {key: "i", name: "tabicon"},
	}},
	{"d", "󰍜", "History & sessions", "历史与会话", "履歴と会話", []leaderBinding{
		{key: "h", name: "history"}, {key: "n", name: "name"}, {key: "r", name: "rename"},
		{key: "d", name: "delete"}, {key: "e", name: "export"},
	}},
	{"b", "󰘬", "Branches & context", "分支与上下文", "分岐とコンテキスト", []leaderBinding{
		{key: "t", name: "tree"}, {key: "f", name: "fork"}, {key: "c", name: "clone"}, {key: "o", name: "compact"},
	}},
	{"f", "󰒓", "Tools & services", "工具与服务", "ツールとサービス", []leaderBinding{
		{key: "i", name: "index"}, {key: "w", name: "web"}, {key: "m", name: "mcp"}, {key: "r", name: "reload"},
	}},
	{"u", "󰸉", "Display", "显示与外观", "表示", []leaderBinding{
		{key: "s", name: "settings"},
		{key: "l", name: "lang"}, {key: "t", name: "theme"}, {key: "n", name: "set"},
		{key: "b", name: "scrollbar"}, {key: "T", name: "tabbar"}, {key: "f", name: "clean"},
		{key: "c", name: "clear"},
	}},
	{"c", "󰭹", "Conversation", "对话内容", "会話内容", []leaderBinding{
		{key: "i", name: "image"}, {key: "e", name: "editor"}, {key: "s", name: "show"},
		{key: "c", name: "changes"}, {key: "t", name: "tokens"},
	}},
	{"h", "󰋖", "Help & updates", "帮助与更新", "ヘルプと更新", []leaderBinding{
		{key: "k", name: "help"}, {key: "c", name: "config"}, {key: "u", name: "update"},
	}},
	{"q", "󰈆", "Exit", "退出", "終了", []leaderBinding{
		{key: "q", name: "quit"},
	}},
}

// The previous tab shortcuts remain usable without taking a second slot in the menu.
var legacyTabBindings = []leaderBinding{
	{key: "f", name: "tabfork"}, {key: "n", name: "tabnew"}, {key: "l", name: "tabs"},
	{key: "c", name: "tabclose"}, {key: "d", name: "tabdiff"},
}

func leaderText(lang, en, zh, ja string) string {
	switch lang {
	case "zh":
		return zh
	case "ja":
		return ja
	default:
		return en
	}
}

func leaderKeyLabel(key string) string {
	switch key {
	case " ":
		return "SPC"
	case "\t":
		return "Tab"
	default:
		return key
	}
}

var leaderIcons = map[string]string{
	"history": "󰋚", "name": "󰓹", "rename": "󰑕", "delete": "󰆴", "export": "󰈙",
	"tree": "󰙅", "fork": "󰐕", "clone": "󰆧", "compact": "󰁨",
	"index": "󰍉", "web": "󰖟", "mcp": "󰒍", "reload": "󰑓",
	"settings": "󰒓", "lang": "󰗊", "theme": "󰏘", "set": "󰔡", "scrollbar": "󰇘", "tabbar": "󰓩", "clean": "󰃢", "clear": "󰃢",
	"image": "󰋩", "editor": "󰏫", "show": "󰈈", "changes": "󰐕", "tokens": "󰓹",
	"help": "󰋖", "config": "󰒓", "update": "󰚰", "quit": "󰈆", "resume": "󰁯",
	"tabnew": "󰐕", "tabs": "󰓎", "tabclose": "󰅖", "tabfirst": "󰒮", "tablast": "󰒭", "tabprev": "󰒮", "tabnext": "󰒭", "tabfork": "󰐕", "tabdiff": "󰦓", "tabtitle": "󰓹", "tabicon": "󰏘",
	"model": "󰚩", "thinking": "󰧑", "queue": "󰃭", "session": "󰋼", "login": "󰌆",
}

func leaderCommandIcon(name string) string { return leaderIcons[name] }

func formatLeaderLabel(key, icon, description string) string {
	return fmt.Sprintf("%3s  %s%s  %s", leaderKeyLabel(key), icon, strings.Repeat(" ", max(0, 2-ansi.StringWidth(icon))), description)
}

func leaderMenu(all []Completion, group, lang string) []Completion {
	byName := make(map[string]Completion, len(all))
	for _, c := range all {
		name, _, _ := strings.Cut(strings.TrimSpace(c.Value), " ")
		byName[strings.TrimPrefix(name, "/")] = c
	}
	items := func(bindings []leaderBinding) []Completion {
		var out []Completion
		for _, b := range bindings {
			if c, ok := byName[b.name]; ok {
				_, desc, _ := strings.Cut(strings.TrimSpace(c.Label), " ")
				if desc = strings.TrimSpace(desc); desc == "" {
					desc = b.name
				}
				icon := b.icon
				if icon == "" {
					icon = leaderCommandIcon(b.name)
				}
				c.Label = formatLeaderLabel(b.key, icon, desc)
				out = append(out, c)
			}
		}
		return out
	}
	if group == "p" {
		return items(legacyTabBindings)
	}
	if group == "v" {
		group = "u"
	}
	var out []Completion
	if group == "" {
		out = items(leaderShortcuts)
	}
	for _, g := range leaderGroups {
		if g.key == group {
			return items(g.bindings)
		}
		if group == "" && len(items(g.bindings)) > 0 {
			out = append(out, Completion{Value: g.key, Label: formatLeaderLabel(g.key, g.icon, "+ "+leaderText(lang, g.en, g.zh, g.ja))})
		}
	}
	return out
}

func leaderKey(items []Completion, text string) int {
	prefix := fmt.Sprintf("%3s  ", leaderKeyLabel(text))
	for i, c := range items {
		if strings.HasPrefix(c.Label, prefix) {
			return i
		}
	}
	return -1
}

type leaderState struct {
	open     bool
	group    string
	selected int
}

func (e *Editor) hasLeaderMenu() bool {
	return e.LeaderSuggestions != nil || e.Suggest != nil
}

func (m *leaderState) prepare(e *Editor, popup *screen, busy bool) {
	lang := "en"
	if e.MenuLanguage != nil {
		lang = e.MenuLanguage()
	}
	var commands []Completion
	if e.LeaderSuggestions != nil {
		commands = e.LeaderSuggestions()
	} else {
		commands = e.Suggest("/")
	}
	popup.suggestions = leaderMenu(commands, m.group, lang)
	m.selected = min(m.selected, max(0, len(popup.suggestions)-1))
	popup.selected = m.selected
	prefix := " SPC"
	if m.group != "" {
		prefix += " " + leaderKeyLabel(m.group)
	}
	popup.popupTitle = prefix + " · " + leaderText(lang, "Commands", "命令", "コマンド") + " "
	if busy {
		popup.popupTitle = " " + leaderText(lang, "Commands during generation", "生成期间命令", "生成中のコマンド") + " "
	}
}

// handle returns a slash command only when the selected row is enabled.
func (m *leaderState) handle(k key, text string, items []Completion) string {
	choice := -1
	switch k {
	case 0x1b, 8, 127, 3:
		if m.group != "" && k != 3 {
			m.group, m.selected = "", 0
		} else {
			*m = leaderState{}
		}
	case keyUp:
		m.selected = max(0, m.selected-1)
	case keyDown:
		m.selected = min(max(0, len(items)-1), m.selected+1)
	case keyPageUp:
		m.selected = max(0, m.selected-8)
	case keyPageDown:
		m.selected = min(max(0, len(items)-1), m.selected+8)
	case '\r', '\n':
		choice = m.selected
	case '\t':
		choice = leaderKey(items, "\t")
	case keyText:
		if m.group == "" {
			switch text {
			case "m":
				text = " "
			case "p":
				if leaderKey(items, "\t") >= 0 {
					m.group, m.selected = "p", 0
				}
				return ""
			case "v":
				if leaderKey(items, "u") >= 0 {
					m.group, m.selected = "v", 0
				}
				return ""
			}
		}
		choice = leaderKey(items, text)
	}
	if choice < 0 || choice >= len(items) || items[choice].Disabled {
		return ""
	}
	value := items[choice].Value
	if m.group == "" && !strings.HasPrefix(value, "/") {
		m.group, m.selected = value, 0
		return ""
	}
	*m = leaderState{}
	return strings.TrimSpace(value)
}
