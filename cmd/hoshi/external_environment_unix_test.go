//go:build unix

package main

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestEditorEnvironment(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOSHI_TAB_TOKEN", "fixture")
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
}
