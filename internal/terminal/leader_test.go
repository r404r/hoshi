package terminal

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestTabLeaderContainsTitleAndIcon(t *testing.T) {
	items := leaderMenu([]Completion{
		{Value: "/tabtitle", Label: "/tabtitle Generate title"},
		{Value: "/tabicon", Label: "/tabicon Choose icon"},
	}, "\t", "en")
	for key, want := range map[string]string{"a": "/tabtitle", "i": "/tabicon"} {
		index := leaderKey(items, key)
		if index < 0 || items[index].Value != want {
			t.Fatalf("key %q: got %v, want %s", key, items, want)
		}
	}
}

func TestLeaderPopupNarrowWidth(t *testing.T) {
	for _, width := range []int{18, 24, 40, 80} {
		var out bytes.Buffer
		s := screen{out: &out, fd: -1, popupRight: true, popupTitle: " SPC · Commands ", suggestions: leaderMenu([]Completion{{Value: "/model", Label: "/model 模型", Disabled: true}, {Value: "/quit", Label: "/quit 退出"}}, "", "zh")}
		if err := s.drawPopup(nil, width, 20); err != nil {
			t.Fatal(err)
		}
		for _, row := range s.popupRows {
			if w := visibleWidth(ansi.Strip(row)); w > s.popupWidth {
				t.Fatalf("width %d popup %d row width %d: %q", width, s.popupWidth, w, row)
			}
		}
	}
}

func TestLeaderPopupNoColor(t *testing.T) {
	var out bytes.Buffer
	s := screen{out: &out, fd: -1, popupRight: true, suggestions: []Completion{
		{Value: "/resume", Label: "r  Resume", Disabled: true},
		{Value: "/new", Label: "n  New"},
	}}
	if err := s.drawPopup(nil, 80, 20); err != nil {
		t.Fatal(err)
	}
	for _, row := range s.popupRows {
		if row != ansi.Strip(row) {
			t.Fatalf("popup contains styling in no-color mode: %q", row)
		}
	}
	if !strings.Contains(out.String(), "×r") {
		t.Fatal("disabled command is not visibly marked")
	}
}

func TestLeaderShowsLocalizedDescription(t *testing.T) {
	items := []Completion{{Value: "/model ", Label: "/model       モデルを選択"}, {Value: "/history ", Label: "/history     会話を検索"}}
	for _, group := range []string{"", "d"} {
		for _, item := range leaderMenu(items, group, "ja") {
			if strings.Contains(item.Label, "model") || strings.Contains(item.Label, "history") || strings.Contains(item.Label, "History") {
				t.Fatalf("unexpected English label: %q", item.Label)
			}
		}
	}
}
func TestLeaderKeysUniqueAndAllCommandsAccessible(t *testing.T) {
	var all []Completion
	for _, g := range leaderGroups {
		for _, b := range g.bindings {
			all = append(all, Completion{Value: "/" + b.name, Label: "/" + b.name + " description"})
		}
	}
	for _, s := range leaderShortcuts {
		all = append(all, Completion{Value: "/" + s.name, Label: "/" + s.name + " description"})
	}
	seen := map[string]bool{}
	for _, c := range leaderMenu(all, "", "en") {
		if strings.HasPrefix(c.Value, "/") {
			seen[c.Value] = true
		}
	}
	for _, g := range leaderGroups {
		items := leaderMenu(all, g.key, "en")
		for _, b := range g.bindings {
			idx := leaderKey(items, b.key)
			if idx < 0 || items[idx].Value != "/"+b.name {
				t.Fatalf("wrong command for %q in %q: %v", b.key, g.key, items)
			}
			seen[items[idx].Value] = true
		}
	}
	for _, c := range all {
		if !seen[c.Value] {
			t.Error(fmt.Sprintf("missing %s", c.Value))
		}
	}
}
