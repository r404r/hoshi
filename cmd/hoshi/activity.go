package main

import (
	"encoding/json"
	"fmt"
	"github.com/iamcheyan/hoshi/internal/chat"
	"github.com/iamcheyan/hoshi/internal/store"
	"github.com/iamcheyan/hoshi/internal/terminal"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

func lastActivityLine(s string) string {
	s = strings.TrimSpace(s)
	return s[strings.LastIndex(s, "\n")+1:]
}
func (a *app) showChanges() {
	x := a.lastChanges
	if a.changeSession == a.session.ID && x.Title != "" && a.chatWindow != nil {
		x.Open = true
		x.Children = append([]terminal.Activity(nil), x.Children...)
		a.chatWindow.PutActivity(nil, x)
		return
	}
	if n := len(a.session.Turns); n > 0 {
		found := false
		for _, r := range a.session.Turns[n-1].ToolRounds {
			for _, c := range r.Calls {
				if c.Name == "edit" || c.Name == "write" {
					found = true
					a.line(displaySafe(formatToolCallSummary(chat.ToolCall{Name: c.Name, Arguments: c.Arguments})) + " · " + displaySafe(c.Result))
				}
			}
		}
		if found {
			return
		}
	}
	a.line(a.tr("无可用的 write/edit 记录", "No write/edit records", "write/edit 記録なし"))
}

type activityBook struct {
	last    *phaseGroup
	pending map[string]*phaseGroup
	files   map[string]*chat.FileDelta
}
type phaseGroup struct {
	key, label string
	items      []terminal.Activity
	targets    []string
	row        *terminal.Activity
	delta      *chat.FileDelta
	ids        map[string]int
	started    map[string]time.Time
	failed     string
	applied    int
}

var sensitiveActivity = regexp.MustCompile(`(?i)(password|token|secret|authorization|api[_-]?key|bearer|://[^/ ]+@)`)
var importantActivity = regexp.MustCompile(`(?i)\b(rm|rmdir|unlink|del|remove-item|delete|push|commit|reset|sudo|restart|install)\b|>`)

func displaySafe(s string) string {
	if sensitiveActivity.MatchString(s) {
		return "[redacted]"
	}
	return clean(s)
}
func (b *activityBook) start(a *app, c chat.ToolCall, boundary bool) {
	var arg struct{ Path, Query, Pattern, Command string }
	json.Unmarshal([]byte(c.Arguments), &arg)
	title := displaySafe(formatToolCallSummary(c))
	key, label, target := "", title, clean(arg.Path)
	switch c.Name {
	case "read", "read_file", "ls":
		key = "browse"
		label = a.tr("读取 / 浏览", "Read / browse", "読取 / 一覧")
		if target == "" {
			target = "."
		}
		target = filepath.Clean(target)
	case "grep", "find":
		key = "search"
		label = a.tr("搜索", "Search", "検索")
		target = fmt.Sprintf("%q", displaySafe(arg.Pattern))
	case "web_search":
		key = c.Name
		label = a.tr("联网搜索", "Web search", "ウェブ検索")
		target = fmt.Sprintf("%q", displaySafe(arg.Query))
	case "edit", "write":
		key = "file:" + target
	case "bash", "shell":
		if importantActivity.MatchString(arg.Command) {
			label = "! " + title
		} else if arg.Command == "pwd" || arg.Command == "go version" {
			key = "env"
			label = a.tr("环境检查", "Environment", "環境")
			target = arg.Command
		}
	}
	if arg.Path != "" {
		root, _ := workspaceRoot()
		p, _ := filepath.Abs(expandPath(arg.Path))
		resolved, err := resolveAuthorizationPath(p)
		rel, _ := filepath.Rel(root, resolved)
		if err != nil || !filepath.IsLocal(rel) {
			key = ""
			label = "! " + a.tr("工作区外或路径未知", "Outside or unresolved", "外部・未解決") + " · " + title
		} else if filepath.IsAbs(arg.Path) && (key == "browse" || strings.HasPrefix(key, "file:")) {
			if short, err := filepath.Rel(root, p); err == nil && filepath.IsLocal(short) {
				target = short
				if key != "browse" {
					key = "file:" + target
				}
			}
		}
	}
	if b.pending == nil {
		b.pending = map[string]*phaseGroup{}
		b.files = map[string]*chat.FileDelta{}
	}
	g := b.last
	if boundary || key == "" || g == nil || g.key != key || g.failed != "" {
		g = &phaseGroup{key: key, label: label, ids: map[string]int{}, started: map[string]time.Time{}}
		b.last = g
	}
	b.pending[c.ID] = g
	g.ids[c.ID] = len(g.items)
	g.started[c.ID] = time.Now()
	g.items = append(g.items, terminal.Activity{Title: title, Command: c.Name == "shell" || c.Name == "bash", Body: displaySafe(formatToolCardArguments(c)), Calls: []terminal.ActivityCall{{Name: c.Name, Running: true}}})
	g.targets = append(g.targets, target)
	g.paint(a)
}
func (g *phaseGroup) paint(a *app) {
	x := terminal.Activity{Marker: "󰆍 ", Title: g.label, Children: append([]terminal.Activity(nil), g.items...)}
	for _, item := range g.items {
		x.Calls = append(x.Calls, item.Calls...)
	}
	switch g.key {
	case "browse":
		x.Marker = "󰈔 "
	case "search", "web_search":
		x.Marker = " "
	case "env":
		x.Marker = "󰒓 "
	}
	if len(g.items) == 1 && g.items[0].Command && len(g.started) == 0 {
		x.Marker = "✓ "
	}
	if g.key != "" && g.delta == nil && !strings.HasPrefix(g.key, "file:") {
		seen := map[string]bool{}
		var names []string
		for _, s := range g.targets {
			if !seen[s] {
				seen[s] = true
				names = append(names, s)
			}
		}
		x.Title += " " + strings.Join(names[:min(len(names), 2)], ", ")
		if len(names) > 2 {
			x.Title += fmt.Sprintf(" … ×%d", len(names))
		}
	}
	if g.delta != nil {
		calls := x.Calls
		x = deltaRow(a, g.targets[0], g.delta)
		x.Calls = calls
		if strings.HasPrefix(g.label, "!") {
			x.Marker = "󰑓 "
			x.Title = strings.TrimPrefix(g.label, "! ") + " · " + x.Title
		}
		x.Children = append([]terminal.Activity(nil), g.items...)
		if g.applied > 0 {
			x.Title += fmt.Sprintf(a.tr(" · %d 段编辑", " · %d edits", " · %d 件の編集"), g.applied)
		}
	}
	for id, t := range g.started {
		if x.Start.Before(t) {
			x.Start = t
			x.Note = g.items[g.ids[id]].Note
			x.Title = "… " + g.items[g.ids[id]].Title
			if strings.HasPrefix(g.label, "!") {
				x.Title = "… " + g.label
			}
		}
	}
	if g.failed != "" {
		x.Note = ""
		if len(g.items) == 1 {
			x.Title = "✗ " + strings.TrimPrefix(g.items[0].Title, "✗ ") + " · " + g.failed
		} else {
			x.Title = "✗ " + x.Title + " · " + g.failed
		}
	}
	if len(g.items) == 1 && g.items[0].Command && g.key == "" {
		x.Command = g.failed == ""
		x.Body = g.items[0].Body
		x.Children = nil
	}
	g.row = a.chatWindow.PutActivity(g.row, x)
}
func mergeDelta(prev, d *chat.FileDelta) *chat.FileDelta {
	n := *d
	if prev != nil {
		n.Omitted = n.Omitted || prev.Omitted || prev.After != d.Before || d.Created
		n.Before = prev.Before
		n.Created = prev.Created
		n.LinesAdded, n.LinesRemoved = nil, nil
	}
	if len(n.Before)+len(n.After) > 2<<20 {
		n.Omitted = true
	}
	if n.Omitted {
		n.Before = ""
		n.After = ""
	}
	return &n
}
func deltaRow(a *app, path string, d *chat.FileDelta) terminal.Activity {
	action := a.tr("修改", "Modified", "変更")
	if d.Created {
		action = a.tr("新建", "Created", "新規")
	}
	x := terminal.Activity{Title: action + " " + path, Marker: " "}
	if d.Created {
		x.Marker = "󰝒 "
	}
	if d.Omitted {
		x.Body = a.tr("差异未记录", "Diff unavailable", "差分なし")
		return x
	}
	x.Body = fileChangeDiff(d.Before, d.After, !d.Created)
	added, removed := d.LinesAdded, d.LinesRemoved
	if added == nil || removed == nil {
		diff := editDiff(path, d.Before, d.After)
		added, removed = diff.Added, diff.Removed
	}
	if added == nil || removed == nil {
		return x
	}
	p, m := *added, *removed
	if p+m > 0 {
		x.Title += fmt.Sprintf("  +%d -%d", p, m)
	}
	x.Open = p+m > 0 && p+m <= 4 && len(x.Body) < 500
	return x
}
func (b *activityBook) finish(a *app, c chat.ToolCall, o chat.ToolOutput, err error, d time.Duration) {
	g := b.pending[c.ID]
	if g == nil {
		return
	}
	delete(b.pending, c.ID)
	delete(g.started, c.ID)
	i := g.ids[c.ID]
	item := &g.items[i]
	if len(item.Calls) > 0 {
		item.Calls[0].Running = false
		item.Calls[0].Failed = err != nil
	}
	var edit editResult
	if c.Name == "edit" && json.Unmarshal(o.Details, &edit) == nil && edit.Status != "" {
		item.Title += " · " + edit.Status
		item.Body += "\n" + displaySafe(edit.Message)
		if edit.Applied > 0 {
			g.applied += edit.Applied
		}
		if edit.Status == "no_op" || edit.Status == "already_applied" {
			g.label = item.Title
			b.last = nil
		}
	} else {
		item.Body += "\n" + displaySafe(o.Text)
	}
	if o.Preview != "" {
		item.Body += "\n" + clean(o.Preview)
	}
	if err != nil {
		if g.failed != "" {
			g.failed += "; "
		}
		if len(g.items) > 1 {
			g.failed += item.Title + " · "
		}
		g.failed += displaySafe(strings.Split(err.Error(), "\n")[0])
		item.Title = "✗ " + item.Title
		item.Body += "\n" + displaySafe(err.Error())
		b.last = nil
	} else if o.Delta != nil && (o.Delta.Created || o.Delta.Omitted || o.Delta.Before != o.Delta.After) {
		path := g.targets[i]
		g.delta = mergeDelta(g.delta, o.Delta)
		b.files[path] = mergeDelta(b.files[path], o.Delta)
		if c.Name == "write" && !o.Delta.Created {
			if !strings.HasPrefix(g.label, "!") {
				g.label = "! " + a.tr("覆盖", "Overwrite", "上書き")
			}
		}
	} else if c.Name == "shell" || c.Name == "bash" {
		if d > 0 {
			g.label += " · " + formatToolDuration(d)
		}
	}
	g.paint(a)
}
func (b *activityBook) end(a *app) {
	for id := range b.pending {
		g := b.pending[id]
		if g != nil && len(g.items[g.ids[id]].Calls) > 0 {
			g.items[g.ids[id]].Calls[0].Stopped = true
		}
		b.finish(a, chat.ToolCall{ID: id}, chat.ToolOutput{}, fmt.Errorf("%s", a.tr("已停止", "Stopped", "停止")), 0)
	}
	var paths []string
	for p, d := range b.files {
		if d.Created || d.Omitted || d.Before != d.After {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	x := terminal.Activity{}
	for _, p := range paths {
		child := deltaRow(a, p, b.files[p])
		child.Open = false
		x.Children = append(x.Children, child)
	}
	if len(paths) > 0 {
		x.Title = fmt.Sprintf(a.tr("文件工具变更 · %d 个文件", "File-tool changes · %d files", "ファイルツールの変更 · %d ファイル"), len(paths))
		x.ListLimit = 5
		if len(paths) > x.ListLimit {
			x.More = fmt.Sprintf(a.tr("  … 还有 %d 个文件，按 Ctrl+O 全部展开", "  … %d more files · Ctrl+O to expand all", "  … 残り %d ファイル · Ctrl+O ですべて展開"), len(paths)-x.ListLimit)
		}
		view := x
		view.Children = append([]terminal.Activity(nil), x.Children...)
		a.chatWindow.PutActivity(nil, view)
	}
	a.lastChanges = x
	a.changeSession = a.session.ID
	*b = activityBook{}
}
func (a *app) replayActivities(t store.Turn) {
	var b activityBook
	for _, r := range t.ToolRounds {
		for i, v := range r.Calls {
			c := chat.ToolCall{ID: v.ID, Name: v.Name, Arguments: v.Arguments}
			b.start(a, c, i == 0 && r.Text != "")
			if v.Pending {
				continue
			}
			var e error
			if v.Failed || strings.HasPrefix(v.Result, "Tool error:") {
				e = fmt.Errorf("%s", v.Result)
			}
			b.finish(a, c, chat.ToolOutput{Text: v.Result, Preview: v.Preview}, e, 0)
		}
	}
}
