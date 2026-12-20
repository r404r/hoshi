//go:build unix

package main

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestEditorAndIndexEnvironment(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOSHI_TAB_TOKEN", "fixture")
	t.Setenv("HOSHI_CHECK_DIR", dir)
	editor := filepath.Join(dir, "editor")
	script := `#!/bin/sh
test -z "${HOSHI_TAB_TOKEN+x}" && printf edited > "$1"
`
	if err := os.WriteFile(editor, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VISUAL", editor)
	a := app{out: io.Discard, printErrors: io.Discard}
	a.editMessage("initial")
	if len(a.draft) != 1 || a.draft[0].Paste == nil || *a.draft[0].Paste != "edited" {
		t.Error("editor inherited tab settings or did not edit the draft")
	}
	marker := filepath.Join(dir, "isolated")
	t.Setenv("XERJ_TEST", "fixture")
	index := filepath.Join(dir, "index")
	script = `#!/bin/sh
test -z "${HOSHI_TAB_TOKEN+x}" && test -z "${XERJ_TEST+x}" && test "$HOME" -ef . && touch "$HOSHI_CHECK_DIR/isolated"
`
	if err := os.WriteFile(index, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	// The stub only verifies the environment and exits without starting a server.
	if x, err := startIndexXerj(t.Context(), index); err == nil {
		x.close()
		t.Fatal("stub unexpectedly started")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("index did not receive an isolated environment")
	}
}
