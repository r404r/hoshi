package main

import (
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/iamcheyan/hoshi/internal/terminal"
)

// infoPopup renders only explicit read-only forms. Leave interactive commands
// (including bare /web) to the normal command dispatcher.
func (a *app) infoPopup(msg string) (title string, items []terminal.Choice) {
	words, err := splitCommandWords(msg)
	if err != nil || len(words) == 0 || len(words) > 2 {
		return "", nil
	}
	title = strings.ToLower(words[0])
	if len(words) == 2 {
		switch title {
		case "/web":
			if words[1] != "status" {
				return "", nil
			}
		case "/mcp":
			if words[1] != "list" {
				return "", nil
			}
		default:
			return "", nil
		}
		title += " " + words[1]
	}

	// Keep locks, terminal and output entirely separate from the live app.
	var out strings.Builder
	view := &app{cfg: a.cfg, history: a.history, session: a.session, lang: a.lang, backend: a.backend, out: &out, printErrors: &out}
	switch title {
	case "/session":
		view.sessionInfo()
	case "/config":
		view.showConfig()
		view.showHarness()
	case "/tokens":
		view.showUsage()
	case "/help", "/":
		view.editor = &terminal.Editor{ModalEditing: a.editor != nil && a.editor.ModalEditing}
		view.showHelp()
	case "/queue":
		view.queued = a.queuedMessages()
		view.queueCommand(nil)
	case "/web status":
		view.line(view.webServiceStatus())
	case "/changes":
		view.showChanges()
	case "/mcp", "/mcp list":
		view.showConfiguredMCP()
	case "/name":
		view.busyReadOnlyCommand(words)
	default:
		return "", nil
	}
	for line := range strings.SplitSeq(clean(out.String()), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			items = append(items, terminal.Choice{Label: line, Detail: line})
		}
	}
	return a.displayCommand(title), items
}

// Unlike runMCP list, don't start subprocesses or contact servers during a turn.
func (a *app) showConfiguredMCP() {
	path, err := mcpConfigPath()
	if err != nil {
		a.problem(err)
		return
	}
	cwd, _ := os.Getwd()
	cfg := readMCPConfig(path, cwd, func(err error) { a.problem(err) })
	if len(cfg.Servers) == 0 {
		a.line("No MCP servers configured.")
		return
	}
	for _, name := range slices.Sorted(maps.Keys(cfg.Servers)) {
		var server *mcpServerConfig
		state := "enabled"
		if json.Unmarshal(cfg.Servers[name], &server) != nil || server == nil || !mcpName.MatchString(name) {
			state = "invalid"
		} else if server.Enabled != nil && !*server.Enabled {
			state = "disabled"
		}
		a.line(name + " · " + state)
	}
}
