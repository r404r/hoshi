package main

import (
	"bytes"
	"testing"

	"github.com/iamcheyan/hoshi/internal/store"
	"github.com/iamcheyan/hoshi/internal/terminal"
)

func TestUIVisibilitySettingsAndCommand(t *testing.T) {
	var out bytes.Buffer
	editor := &terminal.Editor{}
	a := app{lang: "en", cfg: store.Settings{RelativeNumber: true, ShowScrollbar: true}, prefs: store.Store{Root: t.TempDir(), Enabled: true}, editor: editor, out: &out}
	for _, item := range a.settingsChoices() {
		if item.Search == "/set" || item.Search == "/scrollbar" {
			t.Fatalf("UI option %q should be under Space u", item.Search)
		}
	}
	_, _, values, initial := a.settingOptions("/scrollbar")
	if initial != 0 || len(values) != 2 || values[0] != "show" || values[1] != "hide" {
		t.Fatalf("options %v initial %d", values, initial)
	}
	a.command("/scrollbar hide")
	if a.cfg.ShowScrollbar || !editor.HideScrollbar {
		t.Fatal("scrollbar was not hidden")
	}
	p, err := a.prefs.RuntimePreferences()
	if err != nil || p.ShowScrollbar == nil || *p.ShowScrollbar {
		t.Fatalf("preference: %+v, %v", p, err)
	}
	_, _, _, initial = a.settingOptions("/scrollbar")
	if initial != 1 {
		t.Fatalf("hidden initial = %d", initial)
	}
	a.command("/scrollbar show")
	if !a.cfg.ShowScrollbar || editor.HideScrollbar {
		t.Fatal("scrollbar was not shown")
	}
}
