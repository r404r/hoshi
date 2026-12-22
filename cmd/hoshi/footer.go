package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/iamcheyan/hoshi/internal/chat"
	"github.com/iamcheyan/hoshi/internal/pimsg"
	pisession "github.com/iamcheyan/hoshi/internal/session"
	"github.com/iamcheyan/hoshi/internal/store"
	"github.com/iamcheyan/hoshi/internal/terminal"
)

func (a *app) footerLines(width int) []string {
	view := a.footerView()
	// Like Pi, show cumulative spend in the bar, not just the last call.
	if a.cfg.Provider == "bedrock" {
		_, total, _, unpriced := a.sessionUsage()
		if unpriced < len(a.session.Turns) {
			view.Cost = &total
		}
	}
	line := terminal.RenderStatusBar(view, width)
	if line == "" {
		return nil
	}
	return append(a.queueRows(width), line)
}

func (a *app) contextDetails(width int) (int, []string) {
	view := a.footerView()
	unknown := a.tr("未知", "Unknown", "不明")
	used, remaining, percent := unknown, unknown, unknown
	if view.ContextPercent != nil && view.ContextWindow > 0 {
		tokens := a.piProjectedContextTokens()
		if tokens >= 0 {
			used = terminal.FormatTokens(tokens)
			remaining = terminal.FormatTokens(max(0, view.ContextWindow-tokens))
		}
		percent = fmt.Sprintf("%.1f%%", *view.ContextPercent)
	}
	window := unknown
	if view.ContextWindow > 0 {
		window = terminal.FormatTokens(view.ContextWindow)
	}
	bar := contextProgressBar(view.ContextPercent, 20)
	auto := a.tr("不可用", "Unavailable", "利用不可")
	if a.history.PiDir != "" {
		enabled := a.cfg.PiRun.Compaction.Enabled == nil || *a.cfg.PiRun.Compaction.Enabled
		if !enabled {
			auto = a.tr("关闭", "Off", "オフ")
		} else if view.ContextWindow <= 0 {
			auto = a.tr("开启（窗口未知）", "On (window unknown)", "オン（ウィンドウ不明）")
		} else {
			auto = a.tr("开启", "On", "オン")
		}
	}
	compactions := 0
	if a.session.Pi != nil {
		for _, entry := range a.session.Pi.ActiveBranch() {
			if entry.Type == pisession.TypeCompaction {
				compactions++
			}
		}
	}
	lastInput, lastOutput, lastCost, elapsed, rate := unknown, unknown, unknown, unknown, unknown
	if n := len(a.session.Turns); n > 0 {
		last := a.session.Turns[n-1]
		if last.Usage != nil {
			lastInput = terminal.FormatTokens(last.Usage.UncachedInput() + max(0, last.Usage.CacheReadTokens) + max(0, last.Usage.CacheWriteTokens))
			lastOutput = terminal.FormatTokens(last.Usage.OutputTokens)
			if last.Elapsed > 0 && last.Usage.OutputTokens > 0 {
				rate = fmt.Sprintf("%.1f tok/s", float64(last.Usage.OutputTokens)/last.Elapsed.Seconds())
			}
		}
		if last.Elapsed > 0 {
			elapsed = fmt.Sprintf("%.1fs", last.Elapsed.Seconds())
		}
		if view.Cost != nil {
			lastCost = fmt.Sprintf("$%.4f", *view.Cost)
		}
	}
	input, output, total, cache, priced, missing, sum := 0, 0, 0, 0, 0, 0, 0.0
	for _, turn := range a.session.Turns {
		if u := turn.Usage; u != nil {
			input += u.UncachedInput() + max(0, u.CacheReadTokens) + max(0, u.CacheWriteTokens)
			output += max(0, u.OutputTokens)
			count := u.TotalTokens
			if count <= 0 {
				count = u.ContextTokens()
			}
			total += max(0, count)
			cache += max(0, u.CacheReadTokens)
		} else {
			missing++
		}
		if turn.EstimatedCost != nil {
			sum += *turn.EstimatedCost
			priced++
		} else if c, ok := a.cost(turn.Model, turn.Usage); ok {
			sum += c
			priced++
		}
	}
	sessionCost := unknown
	if priced > 0 {
		sessionCost = fmt.Sprintf("$%.4f", sum)
		if priced < len(a.session.Turns) {
			sessionCost += a.tr("（部分）", " (partial)", "（一部）")
		}
	}
	sessionTotal := terminal.FormatTokens(total)
	sessionIO := terminal.FormatTokens(input) + " / " + terminal.FormatTokens(output)
	if missing > 0 {
		partial := a.tr("（部分）", " (partial)", "（一部）")
		sessionTotal += partial
		sessionIO += partial
	}
	return terminal.FooterStatsWidth(view, width), []string{
		a.tr("使用情况", "Usage overview", "使用状況"),
		"---",
		a.tr("上下文", "CONTEXT", "コンテキスト"),
		bar + "  " + percent,
		a.tr("已用 / 总量  ", "Used / window  ", "使用 / 容量  ") + used + " / " + window,
		a.tr("剩余  ", "Remaining  ", "残り  ") + remaining,
		"---",
		a.tr("上一轮", "LAST TURN", "前回"),
		a.tr("输入 / 输出  ", "Input / output  ", "入力 / 出力  ") + lastInput + " / " + lastOutput,
		a.tr("耗时 / 速度  ", "Time / speed  ", "時間 / 速度  ") + elapsed + " / " + rate,
		a.tr("费用  ", "Cost  ", "料金  ") + lastCost,
		"---",
		a.tr("本会话累计", "SESSION TOTAL", "セッション累計"),
		a.tr("输入 / 输出  ", "Input / output  ", "入力 / 出力  ") + sessionIO,
		a.tr("总 token / 缓存读取  ", "Total / cache read  ", "合計 / キャッシュ読取  ") + sessionTotal + " / " + terminal.FormatTokens(cache),
		a.tr("费用  ", "Cost  ", "料金  ") + sessionCost,
		"---",
		a.tr("压缩", "COMPACTION", "圧縮"),
		fmt.Sprintf(a.tr("自动 %s · 已压缩 %d 次", "Auto %s · %d compactions", "自動 %s · 圧縮 %d 回"), auto, compactions),
		a.tr("手动压缩  /compact", "Manual compact  /compact", "手動圧縮  /compact"),
	}
}

func (a *app) modelDetails(width int) (int, []string) {
	view := a.footerView()
	unknown := a.tr("未知", "Unknown", "不明")
	model := oneLine(a.effectiveModel())
	if model == "" {
		model = unknown
	}
	provider := oneLine(a.cfg.Provider)
	if provider == "" {
		provider = unknown
	}
	window := unknown
	if view.ContextWindow > 0 {
		window = terminal.FormatTokens(view.ContextWindow)
	}
	output := a.tr("默认", "Default", "デフォルト")
	if a.cfg.MaxOutput > 0 {
		output = terminal.FormatTokens(a.cfg.MaxOutput)
	}
	tools := a.tr("配置关闭", "Disabled by settings", "設定で無効")
	if a.toolsEnabled() {
		if backend, ok := a.backend.(interface{ SupportsTools() bool }); ok {
			if backend.SupportsTools() {
				tools = a.tr("可用", "Available", "利用可能")
			} else {
				tools = a.tr("后端不支持", "Unsupported by backend", "バックエンド非対応")
			}
		} else {
			tools = a.tr("后端不支持", "Unsupported by backend", "バックエンド非対応")
		}
	}
	return terminal.FooterRightStart(view, width), []string{
		a.tr("模型与工具", "Model & tools", "モデルとツール"),
		"---",
		a.tr("模型", "MODEL", "モデル"),
		model,
		a.tr("供应商  ", "Provider  ", "プロバイダー  ") + provider,
		a.tr("Thinking  ", "Thinking  ", "Thinking  ") + view.Thinking,
		a.tr("上下文窗口  ", "Context window  ", "コンテキスト容量  ") + window,
		a.tr("最大输出  ", "Max output  ", "最大出力  ") + output,
		"---",
		a.tr("工具权限", "HARNESS", "ツール権限"),
		a.tr("模式  ", "Mode  ", "モード  ") + a.harnessMode(),
		a.tr("工具  ", "Tools  ", "ツール  ") + tools,
		a.tr("输出风格  ", "Style  ", "出力スタイル  ") + oneLine(a.cfg.Style),
		"---",
		a.tr("设置  /model · /harness", "Settings  /model · /harness", "設定  /model · /harness"),
	}
}

func contextProgressBar(percent *float64, width int) string {
	width = max(0, width)
	if percent == nil || math.IsNaN(*percent) {
		return strings.Repeat("░", width)
	}
	filled := int(math.Round(max(0, min(100, *percent)) * float64(width) / 100))
	return strings.Repeat("█", filled) + strings.Repeat("░", width-filled)
}

func (a *app) headerLine(width int) string {
	return terminal.RenderHeader("✦ hoshi", a.workspaceLabel(), width, a.color)
}

func (a *app) workspaceLabel() string {
	cwd, err := os.Getwd()
	if err != nil {
		cwd = ""
	}
	home, _ := os.UserHomeDir()
	path := formatCwd(cwd, home)
	if branch := a.currentBranch(); branch != "" {
		path += " (" + branch + ")"
	}
	if name := strings.TrimSpace(a.session.Name); name != "" {
		path += " • " + name
	}
	return oneLine(path)
}

func (a *app) modelContextWindow() int {
	return configuredContextWindow(a.cfg, a.effectiveModel())
}

func configuredContextWindow(cfg store.Settings, id string) int {
	window := cfg.ModelContextWindow(id)
	if window == 0 && cfg.Provider == "bedrock" {
		if model, ok := chat.BedrockPrice(id); ok {
			return model.Context
		}
	}
	return window
}

func readingProgressLabel(percent int) string {
	if percent >= 100 {
		return ""
	}
	return fmt.Sprintf("%d%%", percent)
}
func (a *app) footerView() terminal.Footer {
	window := a.modelContextWindow()
	thinking := oneLine(string(a.cfg.Thinking))
	statusRight := ""
	if a.chatWindow != nil {
		statusRight = a.chatWindow.BrowseStatus()
	}
	view := terminal.Footer{
		Path:          a.workspaceLabel(),
		Provider:      oneLine(a.cfg.Provider),
		Model:         oneLine(a.effectiveModel()),
		Thinking:      thinking,
		Harness:       a.harnessMode(),
		ContextWindow: window,
		Color:         a.color,
		ToolsOff:      !a.toolsEnabled(),
		Style:         a.cfg.Style,
		StatusRight:   statusRight,
		ShowTheme:     true,
	}
	if a.editor != nil {
		if percent, ok := a.editor.ReadingProgress(); ok {
			view.ReadingProgress = readingProgressLabel(percent)
		}
	}
	if view.Thinking == "" {
		view.Thinking = string(chat.ThinkingAuto)
	}
	if n := len(a.session.Turns); n > 0 {
		last := a.session.Turns[n-1]
		view.Elapsed = last.Elapsed
		if last.Usage != nil {
			view.LastOutput = max(0, last.Usage.OutputTokens)
			if last.EstimatedCost != nil {
				view.Cost = last.EstimatedCost
			} else if cost, ok := a.cost(last.Model, last.Usage); ok {
				view.Cost = &cost
			}
		}
	}
	// Context usage follows Pi's getContextUsage semantics: projected tokens from
	// the current context window, not cumulative session usage. After compaction,
	// if no assistant response with usage exists yet, the percentage is unknown.
	if window > 0 && a.session.Pi != nil {
		tokens := a.piProjectedContextTokens()
		if tokens >= 0 {
			percent := float64(tokens) / float64(window) * 100
			view.ContextPercent = &percent
		}
	}
	return view
}

// piProjectedContextTokens returns the projected token count for the active
// session, or -1 if unknown (e.g. after compaction with no new usage).
func (a *app) piProjectedContextTokens() int {
	if a.session.Pi == nil {
		return -1
	}
	// Check if there's a compaction entry after the last assistant usage.
	// If so, the usage is stale and we don't have a reliable count yet.
	branch := a.session.Pi.ActiveBranch()
	projected := a.session.Pi.Project()
	if !hasPostCompactionUsage(branch, projected) {
		return -1
	}
	return store.PiProjectedTokens(projected, branch)
}

// hasPostCompactionUsage checks whether any assistant message in the projection
// has usage data after the latest compaction entry.
func hasPostCompactionUsage(branch []pisession.Entry, projected pisession.Projection) bool {
	// Find the latest compaction entry index.
	compactionIdx := -1
	for i := len(branch) - 1; i >= 0; i-- {
		if branch[i].Type == pisession.TypeCompaction {
			compactionIdx = i
			break
		}
	}
	if compactionIdx < 0 {
		// No compaction yet; any assistant usage is valid.
		return true
	}
	// Check if any projected entry after the compaction has assistant usage.
	compactionID := branch[compactionIdx].ID
	found := false
	for i := len(projected.Entries) - 1; i >= 0; i-- {
		entry := projected.Entries[i]
		if entry.Entry.ID == compactionID {
			break
		}
		for _, msg := range entry.Messages {
			if msg.Role == pimsg.RoleAssistant && msg.Usage != nil &&
				msg.StopReason != pimsg.StopError && msg.StopReason != pimsg.StopAborted {
				found = true
				break
			}
		}
		if found {
			break
		}
	}
	return found
}

func (a *app) currentBranch() string {
	if !a.branchAt.IsZero() && time.Since(a.branchAt) < 3*time.Second {
		return a.branch
	}
	a.branch = gitBranch()
	a.branchAt = time.Now()
	return a.branch
}

func gitBranch() string {
	dir, err := os.Getwd()
	if err != nil || dir == "" {
		return ""
	}
	return gitBranchFromDir(dir)
}

func gitBranchFromDir(start string) string {
	dir := start
	for {
		gitPath := filepath.Join(dir, ".git")
		info, err := os.Stat(gitPath)
		if err == nil {
			var headPath string
			if info.IsDir() {
				headPath = filepath.Join(gitPath, "HEAD")
			} else if raw, err := os.ReadFile(gitPath); err == nil {
				line := strings.TrimSpace(string(raw))
				if target, ok := strings.CutPrefix(line, "gitdir:"); ok {
					target = strings.TrimSpace(target)
					if !filepath.IsAbs(target) {
						target = filepath.Join(dir, target)
					}
					headPath = filepath.Join(target, "HEAD")
				}
			}
			if headPath != "" {
				if raw, err := os.ReadFile(headPath); err == nil {
					head := strings.TrimSpace(string(raw))
					if ref, ok := strings.CutPrefix(head, "ref: refs/heads/"); ok {
						return oneLine(strings.TrimSpace(ref))
					}
				}
			}
			return ""
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

func formatCwd(cwd, home string) string {
	if cwd == "" {
		return ""
	}
	if home == "" {
		return cwd
	}
	absCwd, err1 := filepath.Abs(cwd)
	absHome, err2 := filepath.Abs(home)
	if err1 != nil || err2 != nil {
		return cwd
	}
	rel, err := filepath.Rel(absHome, absCwd)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return cwd
	}
	if rel == "." {
		return "~"
	}
	return "~" + string(os.PathSeparator) + rel
}

func oneLine(s string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '\n', '\r', '\t':
			return ' '
		default:
			return r
		}
	}, s)
}
