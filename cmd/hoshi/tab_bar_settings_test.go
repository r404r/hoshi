package main

import (
	"strings"
	"testing"
)

func TestSetCommandNamesTheRelativeNumberAction(t *testing.T) {
	for _, tc := range []struct{ lang, want string }{
		{"zh", "切换相对行号显示"},
		{"en", "Toggle relative line numbers"},
		{"ja", "相対行番号の表示を切り替え"},
	} {
		a := &app{lang: tc.lang}
		found := false
		for _, command := range a.commandCatalog(false, false) {
			if command.name == "/set" {
				found = true
				if !strings.Contains(command.desc, tc.want) {
					t.Fatalf("%s /set description = %q", tc.lang, command.desc)
				}
			}
		}
		if !found {
			t.Fatalf("%s /set command missing", tc.lang)
		}
	}
}

func TestTabBarSettingOffersModes(t *testing.T) {
	a := &app{lang: "en"}
	title, labels, values, initial := a.settingOptions("/tabbar")
	if title != "Tab bar" || initial != 0 || len(values) != 3 || values[0] != "auto" || values[1] != "show" || values[2] != "hide" || len(labels) != 3 {
		t.Fatalf("tab bar setting = %q, %v, %v, initial %d", title, labels, values, initial)
	}
	if a.tabBarModeLabel() != "Auto" {
		t.Fatalf("default mode label=%q", a.tabBarModeLabel())
	}
}

func TestSettingsMenuExcludesUIOptions(t *testing.T) {
	a := &app{lang: "en"}
	uiCommands := map[string]bool{"/lang": true, "/theme": true, "/set": true, "/scrollbar": true, "/tabbar": true, "/clean": true}
	for _, item := range a.settingsChoices() {
		if uiCommands[item.Search] {
			t.Fatalf("UI option %q should be under Space u", item.Search)
		}
	}
}
