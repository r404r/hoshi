// Package subprocess keeps Hoshi's tab control channel private to the host
// and its explicitly launched tab processes.
package subprocess

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

func internalKey(key string, windows bool) bool {
	if windows {
		key = strings.ToUpper(key)
	}
	switch key {
	case "HOSHI_TAB_CHILD", "HOSHI_TAB_ENDPOINT", "HOSHI_TAB_TOKEN", "HOSHI_TAB_ID",
		"HOSHI_TAB_LEAF", "HOSHI_TAB_TASK", "HOSHI_TAB_DRAFT", "HOSHI_STARTUP_LOG_RUN":
		return true
	}
	return false
}

// Environment returns an independent, non-nil environment. A nil Cmd.Env
// would silently inherit the parent environment again.
func Environment(base []string) []string {
	env := make([]string, 0, len(base))
	for _, entry := range base {
		key, _, _ := strings.Cut(entry, "=")
		if !internalKey(key, runtime.GOOS == "windows") {
			env = append(env, entry)
		}
	}
	return env
}

// Isolate filters the final environment after setting the working directory
// and any tool-specific overrides. It never changes the process environment.
func Isolate(cmd *exec.Cmd) {
	cmd.Env = Environment(cmd.Environ())
}

// ExpandEnv prevents a tool configuration from copying internal values
// into a differently named variable or an HTTP header.
func ExpandEnv(value string) string {
	return os.Expand(value, func(key string) string {
		if internalKey(key, runtime.GOOS == "windows") {
			return ""
		}
		return os.Getenv(key)
	})
}

// Command is like exec.Command with Hoshi's private environment removed.
// For custom directories or environments, set them before calling Isolate instead.
func Command(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	Isolate(cmd)
	return cmd
}

// CommandContext is the context-aware counterpart of Command.
func CommandContext(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	Isolate(cmd)
	return cmd
}
