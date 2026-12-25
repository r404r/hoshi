//go:build unix

package webchat

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWebToolEnvironment(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOSHI_TAB_TOKEN", "fixture")
	t.Setenv("HOSHI_STARTUP_LOG_RUN", "fixture")
	t.Setenv("PATH", dir)
	stub := filepath.Join(dir, "git")
	script := `#!/bin/sh
[ -z "${HOSHI_TAB_TOKEN+x}${HOSHI_STARTUP_LOG_RUN+x}" ] || exit 1
case "$1" in
 voice) [ "$HOMEBREW_NO_AUTO_UPDATE" = 1 ] ;;
 -C) echo '## isolated' ;;
 *) exit 2 ;;
esac
`
	if err := os.WriteFile(stub, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if !inspectWorkspace(t.Context(), dir).IsGit {
		t.Error("workspace git did not receive an isolated environment")
	}
	if err := runCommandStream(t.Context(), stub, []string{"voice"}, nil); err != nil {
		t.Errorf("voice setup environment: %v", err)
	}
	if os.Getenv("HOSHI_TAB_TOKEN") != "fixture" {
		t.Error("changed parent environment")
	}
}
