package main

import (
	"strings"
)

// transientUICommand returns true for slash commands that open a UI or report
// state without creating a conversational turn. They are one-shot controls,
// not prompt-history entries.
func transientUICommand(input string) bool {
	fields := strings.Fields(input)
	if len(fields) == 0 || !strings.HasPrefix(fields[0], "/") {
		return false
	}
	root := strings.ToLower(fields[0])
	root = strings.TrimSuffix(root, "@")
	switch root {
	case "/eco", "/think", "/harness", "/settings", "/model", "/thinking", "/config-source", "/export", "/copy", "/session", "/hotkeys", "/new", "/resume", "/delete", "/web", "/update", "/clear", "/history", "/search", "/show", "/tokens", "/config", "/help", "/?", "/quit", "/q", "/theme":
		return true
	case "/name":
		return len(fields) == 1
	case "/style":
		return len(fields) == 1 || len(fields) == 2 && (fields[1] == "brief" || fields[1] == "normal" || fields[1] == "detailed" || fields[1] == "chat-only")
	case "/lang":
		return len(fields) == 1 || len(fields) == 2 && (fields[1] == "zh" || fields[1] == "en" || fields[1] == "ja")
	case "/rename":
		return len(fields) == 1 || len(fields) == 2
	default:
		return false
	}
}
