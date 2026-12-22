package terminal

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/iamcheyan/hoshi/internal/theme"
)

func loadBrowserPolicy(t *testing.T) *BrowserPolicy {
	t.Helper()
	data := []byte(`{"bindings":{"q":"quit","i":"quit","I":"quit","a":"quit","A":"quit","o":"quit","O":"quit","k":"up","j":"down","K":"page-up","J":"page-down","g":"top","G":"bottom","h":"left","l":"right","0":"home","$":"end","e":"export"}}`)
	policy, err := ParseBrowserPolicy(data)
	if err != nil {
		t.Fatal(err)
	}
	return &policy
}

func TestReadOnlyComposerLineMutedAndTruncated(t *testing.T) {
	for _, prefix := range []string{"  ", "> "} {
		plain := readOnlyComposerLine(prefix, "只读历史（非实时）", 12, false)
		colored := readOnlyComposerLine(prefix, "只读历史（非实时）", 12, true)
		if ansi.StringWidth(plain) > 11 || ansi.Strip(colored) != plain {
			t.Fatalf("unexpected composer lines: plain=%q colored=%q", plain, colored)
		}
		if !strings.HasPrefix(colored, "\x1b["+theme.Current().Muted+"m") || !strings.HasSuffix(colored, "\x1b[39m") {
			t.Fatalf("composer should use muted theme color: %q", colored)
		}
	}
}

func TestLeaderGroupsAndKeys(t *testing.T) {
	items := []Completion{{Value: "/model ", Label: "/model       Select model"}, {Value: "/quit ", Label: "/quit Quit"}}
	groups := leaderMenu(items, "", "en")
	idx := leaderKey(groups, " ")
	if idx < 0 || groups[idx].Value != "/model " || leaderKey(groups, "q") < 0 {
		t.Fatalf("menu: %#v", groups)
	}
	quit := leaderMenu(items, "q", "en")
	if leaderKey(quit, "q") != 0 {
		t.Fatalf("quit: %#v", quit)
	}
}
func TestTranscriptNavigation(t *testing.T) {
	v := transcriptView{rows: strings.Split("中文abc\nx\n123456\nfinal", "\n"), policy: *loadBrowserPolicy(t)}
	for _, tt := range []struct {
		key      key
		text     string
		row, col int
	}{
		{keyText, "l", 0, 2}, {keyRight, "", 0, 4}, {keyDown, "", 1, 0},
		{keyDown, "", 2, 4}, {2, "", 2, 4}, {6, "", 2, 4}, {keyText, "k", 1, 0}, {keyText, "j", 2, 4}, {keyText, "G", 3, 4},
		{keyText, "K", 1, 0}, {keyPageUp, "", 0, 4}, {keyText, "g", 0, 4}, {keyLeft, "", 0, 2},
	} {
		if !v.move(tt.key, tt.text, 2) || v.row != tt.row || v.column != tt.col {
			t.Fatalf("%v %q moved to (%d,%d), want (%d,%d)", tt.key, tt.text, v.row, v.column, tt.row, tt.col)
		}
	}
	if v.top != -4 {
		t.Fatalf("page keys should scroll the viewport, got top %d", v.top)
	}
	if !v.move(keyText, "J", 2) || v.row != 2 {
		t.Fatal("J should page down while j moves one row")
	}
	if v.move(keyText, "e", 2) {
		t.Fatal("e should return from transcript browsing")
	}
	if v.move(keyText, "A", 2) {
		t.Fatal("A should return to input")
	}
}

func TestBusyBrowserCtrlCInterruptsButEscDoesNot(t *testing.T) {
	policy := &BrowserPolicy{Bindings: map[string]string{"v": "browse"}}
	if got := busyBrowserAction(policy, 3, ""); got != "interrupt" {
		t.Fatalf("Ctrl+C action=%q", got)
	}
	if got := busyBrowserAction(policy, 0x1b, ""); got != "" {
		t.Fatalf("Esc action=%q", got)
	}
	if got := busyBrowserAction(&BrowserPolicy{Bindings: map[string]string{}}, keyText, "v"); got != "" {
		t.Fatalf("bare v without binding action=%q", got)
	}
	if got := busyBrowserAction(policy, keyText, "v"); got != "" {
		t.Fatalf("browse key action=%q", got)
	}
	if got := busyBrowserAction(policy, keyText, "x"); got != "" {
		t.Fatalf("unbound key action=%q", got)
	}
}

func TestEscapeStartsReadingUnlessMenuOpen(t *testing.T) {
	e := &Editor{}
	if !e.startsReading(0x1b, false) || e.startsReading(0x1b, true) {
		t.Fatal("Esc must enter reading unless a menu or search is open")
	}
}
func TestParseBrowserPolicy(t *testing.T) {
	for _, data := range []string{
		`{`, `null`, `{}`, `{"bindings":{}}`,
		`{"bindings":{"jj":"down"}}`,
		`{"bindings":{"":"down"}}`,
		`{"bindings":{"j":"execute"}}`,
	} {
		if _, err := ParseBrowserPolicy([]byte(data)); err == nil {
			t.Errorf("accepted invalid policy %s", data)
		}
	}
	policy, err := ParseBrowserPolicy([]byte(`{"bindings":{"下":"down","x":"export","v":"browse"}}`))
	if err != nil || policy.Bindings["下"] != "down" || policy.Bindings["x"] != "export" || policy.Bindings["v"] != "browse" {
		t.Fatalf("custom policy = %#v, %v", policy, err)
	}
}

func TestDefaultBrowserPolicyUsesJKEscAndA(t *testing.T) {
	p := DefaultBrowserPolicy()
	v := transcriptView{rows: []string{"first", "middle", "last"}, row: 1, policy: p}
	if !v.move(keyText, "j", 1) || v.row != 2 {
		t.Fatalf("j should move down, row=%d", v.row)
	}
	if !v.move(keyText, "k", 1) || v.row != 1 {
		t.Fatalf("k should move up, row=%d", v.row)
	}
	if v.move(0x1b, "", 1) {
		t.Fatal("Esc should leave browser mode")
	}
	if v.move(keyText, "a", 1) {
		t.Fatal("a should leave browser mode")
	}
}

func TestReaderReturnsToInputWithInsertKeys(t *testing.T) {
	for name, policy := range map[string]*BrowserPolicy{"built-in": func() *BrowserPolicy { p := DefaultBrowserPolicy(); return &p }(), "plugin": loadBrowserPolicy(t)} {
		for _, input := range []struct {
			name string
			key  key
			text string
		}{
			{"Esc", 0x1b, ""}, {"Enter", '\r', ""}, {"LF", '\n', ""}, {"modified Enter", keyNewline, ""},
			{"i", keyText, "i"}, {"I", keyText, "I"}, {"a", keyText, "a"}, {"A", keyText, "A"}, {"o", keyText, "o"}, {"O", keyText, "O"},
		} {
			t.Run(name+"/"+input.name, func(t *testing.T) {
				v := transcriptView{rows: []string{"first", "second"}, row: 1, top: 1, policy: *policy}
				if v.move(input.key, input.text, 1) || v.top != 1 {
					t.Fatalf("key did not return while retaining viewport: %+v", v)
				}
			})
		}
	}
}

func TestTranscriptMouseWheelScrollsViewportWithoutMovingSelection(t *testing.T) {
	v := transcriptView{rows: []string{"0", "1", "2", "3", "4", "5", "6", "7"}, row: 6, top: 4, visual: true, visualStart: 5}
	v.scrollViewport(-3, 4)
	if v.top != 1 || v.row != 6 || v.visualStart != 5 || !v.viewportDetached {
		t.Fatalf("wheel up changed cursor or selection: %+v", v)
	}
	v.scrollViewport(3, 4)
	if v.top != 4 || v.row != 6 || v.visualStart != 5 {
		t.Fatalf("wheel down changed cursor or selection: %+v", v)
	}
	v.scrollViewport(-100, 4)
	if v.top != 0 {
		t.Fatalf("top not clamped: %d", v.top)
	}
}

func TestTranscriptDefaultKeysWithoutVimBindings(t *testing.T) {
	v := transcriptView{rows: []string{"中文abc", "short", "last"}}
	for _, text := range []string{"j", "k", "q", "e", "G", "$"} {
		if !v.move(keyText, text, 1) || v.row != 0 || v.column != 0 {
			t.Fatalf("unconfigured binding %q changed the view", text)
		}
	}
	for _, tt := range []struct {
		key      key
		row, col int
	}{
		{keyRight, 0, 2}, {keyEnd, 0, 6}, {keyHome, 0, 0},
		{keyDown, 1, 0}, {keyPageDown, 2, 0}, {keyPageUp, 1, 0},
		{keyUp, 0, 0},
	} {
		if !v.move(tt.key, "", 1) || v.row != tt.row || v.column != tt.col {
			t.Fatalf("key %v moved to (%d,%d), want (%d,%d)", tt.key, v.row, v.column, tt.row, tt.col)
		}
	}
	v.preferred = 3
	v.move(keyIgnore, "", 1)
	if v.column != 2 {
		t.Fatalf("resize normalization split a wide character: %d", v.column)
	}
	for _, k := range []key{0x1b, 3} {
		if v.move(k, "", 1) {
			t.Fatalf("key %v should leave the browser", k)
		}
	}
}

func TestTranscriptRequiresPolicy(t *testing.T) {
	ed, out := withKeys(t, "q")
	ed.VimMode = true
	ed.Transcript = func(int) string { return "conversation" }
	if err := ed.BrowseTranscript(ed.Transcript); err == nil {
		t.Fatal("public browser entry accepted a nil policy")
	}
	if err := ed.browseTranscript(-1); err == nil {
		t.Fatal("internal browser entry accepted a nil policy")
	}
	if out.Len() != 0 {
		t.Fatalf("disabled browser wrote terminal escapes: %q", out.String())
	}
}

func TestTranscriptExportUsesPolicy(t *testing.T) {
	for _, fail := range []bool{false, true} {
		ed, out := withKeys(t, "exq")
		ed.BrowserPolicy = &BrowserPolicy{Bindings: map[string]string{"x": "export", "q": "quit"}}
		ed.Transcript = func(int) string { return "conversation" }
		calls := 0
		failure := errors.New("export failed")
		ed.TranscriptExport = func() (string, error) {
			calls++
			if fail {
				return "", failure
			}
			return "session.md", nil
		}
		err := ed.browseTranscript(-1)
		if calls != 1 || (fail && !errors.Is(err, failure)) || (!fail && err != nil) {
			t.Fatalf("export calls = %d, error = %v", calls, err)
		}
		if !fail && !strings.Contains(out.String(), "Exported session to session.md") {
			t.Fatalf("missing export confirmation: %q", out.String())
		}
		if !strings.HasSuffix(out.String(), "\x1b[?1049l\x1b[?1006l\x1b[?1002l\x1b[?1000l\x1b[5 q\x1b[?25h") {
			t.Fatal("export did not restore terminal screen and cursor")
		}
	}
}

func TestTranscriptFocusUsesFullWidthBackgroundInsteadOfReverseVideo(t *testing.T) {
	row := highlightTranscriptRow("\x1b[31mhello\x1b[0m", 12)
	if strings.Contains(row, "\x1b[7m") || !strings.Contains(row, transcriptHighlightSeq()) || ansi.StringWidth(row) != 12 || !strings.Contains(row, "\x1b[0m"+transcriptHighlightSeq()) {
		t.Fatalf("expected full-width background highlight: %q width=%d", row, ansi.StringWidth(row))
	}
}

func TestReaderUsesCurrentChatAnchor(t *testing.T) {
	ed, out := withKeys(t, "kq")
	ed.BrowserPolicy = loadBrowserPolicy(t)
	ed.Transcript = func(int) string { return "one\ntwo\nthree\nfour" }
	ed.TranscriptEntryRow = func(width, visible int) int { return 1 }
	modes := []bool{}
	ed.OnBrowseMode = func(on bool) { modes = append(modes, on) }
	if err := ed.browseTranscript(-1); err != nil {
		t.Fatal(err)
	}
	frame := out.String()
	if !strings.Contains(frame, "two") || !strings.Contains(frame, "four") {
		t.Fatalf("reader did not anchor to chat position: %q", frame)
	}
	if len(modes) != 2 || !modes[0] || modes[1] {
		t.Fatalf("browse mode transitions=%v", modes)
	}
}

func TestTranscriptVisualSelectionYanksAndRetainsSelection(t *testing.T) {
	ed, out := withKeys(t, "vjyjq")
	ed.BrowserPolicy = loadBrowserPolicy(t)
	ed.Transcript = func(int) string { return "alpha\nbeta\ngamma\ndelta" }
	ed.TranscriptEntryRow = func(int, int) int { return 1 }
	var copied string
	ed.TranscriptCopy = func(text string) error { copied = text; return nil }
	if err := ed.browseTranscript(-1); err != nil {
		t.Fatal(err)
	}
	if copied != "beta\ng" {
		t.Fatalf("copied=%q", copied)
	}
	if !strings.Contains(out.String(), "\x1b]52;c;") {
		t.Fatal("OSC 52 clipboard write missing")
	}
	if !strings.Contains(out.String(), "\x1b["+theme.Current().VisualFG+";"+theme.Current().VisualBG+"m") {
		t.Fatal("visual selection was not retained after yank")
	}
}

func TestReaderMouseClickMovesCursorAndDragCopiesText(t *testing.T) {
	// Click the first row at column 2, then use Vim visual selection.
	ed, _ := withKeys(t, "\x1b[<0;2;1M\x1b[<0;2;1mvlyq")
	ed.BrowserPolicy = loadBrowserPolicy(t)
	ed.Transcript = func(int) string { return "abcd\nefgh" }
	ed.TranscriptEntryRow = func(int, int) int { return 0 }
	var copied string
	ed.TranscriptCopy = func(text string) error { copied = text; return nil }
	if err := ed.browseTranscript(-1); err != nil {
		t.Fatal(err)
	}
	if copied != "bc" {
		t.Fatalf("click/visual copied %q, want bc", copied)
	}

	ed, _ = withKeys(t, "\x1b[<0;2;1M\x1b[<32;3;2M\x1b[<0;3;2mq")
	ed.BrowserPolicy = loadBrowserPolicy(t)
	ed.Transcript = func(int) string { return "abcd\nefgh" }
	ed.TranscriptEntryRow = func(int, int) int { return 0 }
	copied = ""
	ed.TranscriptCopy = func(text string) error { copied = text; return nil }
	if err := ed.browseTranscript(-1); err != nil {
		t.Fatal(err)
	}
	if copied != "bcd\nefg" {
		t.Fatalf("drag copied %q", copied)
	}
}

func TestMouseDragSelectionCanExtendWithVimMotionAfterCopy(t *testing.T) {
	ed, out := withKeys(t, "\x1b[<0;2;1M\x1b[<32;3;2M\x1b[<0;3;2mlyq")
	ed.BrowserPolicy = loadBrowserPolicy(t)
	ed.Transcript = func(int) string { return "abcd\nefgh" }
	ed.TranscriptEntryRow = func(int, int) int { return 0 }
	var copied string
	ed.TranscriptCopy = func(text string) error { copied = text; return nil }
	if err := ed.browseTranscript(-1); err != nil {
		t.Fatal(err)
	}
	if copied != "bcd\nefgh" {
		t.Fatalf("extended yank copied %q", copied)
	}
	if !strings.Contains(out.String(), "\x1b["+theme.Current().VisualFG+";"+theme.Current().VisualBG+"m") {
		t.Fatal("mouse selection did not remain visibly selected")
	}
}

func TestVimVisualAndVisualLineCopy(t *testing.T) {
	for _, tc := range []struct{ key, want string }{{"v", "beta\ng"}, {"V", "beta\ngamma\n"}} {
		t.Run(tc.key, func(t *testing.T) {
			ed, out := withKeys(t, tc.key+"jyq")
			ed.BrowserPolicy = loadBrowserPolicy(t)
			ed.Transcript = func(int) string { return "alpha\nbeta\ngamma\ndelta" }
			ed.TranscriptEntryRow = func(int, int) int { return 1 }
			var copied string
			ed.TranscriptCopy = func(s string) error { copied = s; return nil }
			if err := ed.browseTranscript(-1); err != nil {
				t.Fatal(err)
			}
			if copied != tc.want {
				t.Fatalf("copied %q, want %q", copied, tc.want)
			}
			if !strings.Contains(out.String(), "\x1b[2 q") || !strings.Contains(out.String(), "\x1b[5 q") {
				t.Fatalf("%s did not use block cursor in visual mode and restore bar: %q", tc.key, out.String())
			}
		})
	}
}

func TestVimYankKeepsVisualSelectionActive(t *testing.T) {
	ed, out := withKeys(t, "vjyjq")
	ed.BrowserPolicy = loadBrowserPolicy(t)
	ed.Transcript = func(int) string { return "alpha\nbeta\ngamma\ndelta" }
	ed.TranscriptEntryRow = func(int, int) int { return 1 }
	var copied string
	ed.TranscriptCopy = func(s string) error { copied = s; return nil }
	if err := ed.browseTranscript(-1); err != nil {
		t.Fatal(err)
	}
	if copied != "beta\ng" {
		t.Fatalf("copied %q", copied)
	}
	frame := out.String()
	if !strings.Contains(frame, "\x1b["+theme.Current().VisualFG+";"+theme.Current().VisualBG+"m") {
		t.Fatalf("visual selection was not painted after yank: %q", frame)
	}
}

func TestReaderStartsAtCurrentChatEntryRow(t *testing.T) {
	ed, out := withKeys(t, "q")
	ed.BrowserPolicy = loadBrowserPolicy(t)
	var transcript strings.Builder
	for i := 0; i < 60; i++ {
		fmt.Fprintf(&transcript, "entry-%02d\n", i)
	}
	ed.Transcript = func(int) string { return transcript.String() }
	ed.TranscriptEntryRow = func(width, visible int) int { return 10 }
	if err := ed.browseTranscript(-1); err != nil {
		t.Fatal(err)
	}
	frame := out.String()
	if !strings.Contains(frame, "entry-10") || strings.Contains(frame, "entry-59") {
		t.Fatalf("reader did not open around current viewport row: %q", frame)
	}
}

func TestKeyboardAtLatestStaysInReader(t *testing.T) {
	for _, keys := range []string{"kGkq", "kJkq", "kjkq", "k\x1b[Bkq", "k\x1b[6~kq"} {
		t.Run(fmt.Sprintf("%q", keys), func(t *testing.T) {
			ed, out := withKeys(t, keys)
			ed.BrowserPolicy = loadBrowserPolicy(t)
			ed.Transcript = func(int) string { return "first\nlast" }
			if err := ed.browseTranscript(-1); err != nil {
				t.Fatal(err)
			}
			if ed.input.r.Buffered() != 0 {
				t.Fatalf("reader exited before consuming all keys: %q", out.String())
			}
		})
	}
}

func TestReaderOnlyPaintsReservedBody(t *testing.T) {
	ed, out := withKeys(t, "kq")
	ed.InAltScreen = true
	ed.BrowserPolicy = loadBrowserPolicy(t)
	ed.Transcript = func(int) string { return "one\ntwo\nthree" }
	ed.anchor = bottomAnchor{active: true, width: 80, height: 24, topLines: 1, lines: 1, composer: 3}
	ed.SetBottom(func(int) []string { return []string{"FOOTER"} })
	ed.RestoreFrame = func() { t.Error("reader restored the entire frame") }
	if err := ed.browseTranscript(-1); err != nil {
		t.Fatal(err)
	}
	frame := out.String()
	for _, seq := range []string{"\x1b[2J", "\x1b[?1049", "READER HELP", "FOOTER", "\x1b[1;1H", "\x1b[21;1H", "\x1b[22;1H", "\x1b[23;1H"} {
		if strings.Contains(frame, seq) {
			t.Errorf("reader painted outside body or showed help: %q in %q", seq, frame)
		}
	}
	if !strings.Contains(frame, "\x1b[24;1H -- READ -- ") {
		t.Fatal("reading mode badge missing from bottom left")
	}
	if !strings.Contains(frame, "\x1b[2;1H\x1b[0m"+themeBackgroundSeq()+"one") {
		t.Fatalf("reader did not paint in reserved body: %q", frame)
	}
}

func TestMessageSpansAndWholeMessageCopy(t *testing.T) {
	rows := []string{"meta", "› first question", "  question continues", "", "✦ first answer", "  answer continues", "", "› next question", "✦ next answer"}
	spans := transcriptMessageSpans(rows)
	if len(spans) != 4 || spans[0].start != 1 || spans[0].end != 3 || spans[1].start != 4 || spans[1].end != 6 {
		t.Fatalf("spans: %+v", spans)
	}
	v := transcriptView{rows: rows, row: 1, messageSpans: spans}
	if !v.selectMessage(1, 4) || v.selectedMessageText() != "✦ first answer\n  answer continues\n" {
		t.Fatalf("selected answer: %q", v.selectedMessageText())
	}
	v.selectMessage(1, 4)
	if v.selectedMessageText() != "› next question\n" {
		t.Fatalf("selected question: %q", v.selectedMessageText())
	}
	v.selectMessage(-1, 4)
	if !strings.HasPrefix(v.selectedMessageText(), "✦ first answer") {
		t.Fatalf("reverse navigation: %q", v.selectedMessageText())
	}
}

func TestMessageNavigationStopsAtBoundariesAndUsesCursor(t *testing.T) {
	rows := []string{"header", "› first", "  first continued", "✦ second", "  second continued", "› third"}
	v := transcriptView{rows: rows, row: 2}
	if !v.selectMessage(1, 4) || v.row != 3 {
		t.Fatalf("next from cursor: %+v", v)
	}
	v.row = 1 // A click after a prior message selection must become the new origin.
	if !v.selectMessage(1, 4) || v.row != 3 {
		t.Fatalf("stale selection: %+v", v)
	}
	if !v.selectMessage(1, 4) || v.row != 5 {
		t.Fatalf("last: %+v", v)
	}
	if v.selectMessage(1, 4) || v.row != 5 {
		t.Fatalf("wrapped at end: %+v", v)
	}
	v.row = 1
	if v.selectMessage(-1, 4) || v.row != 1 {
		t.Fatalf("wrapped at start: %+v", v)
	}
	v.row = 0
	if !v.selectMessage(1, 4) || v.row != 1 {
		t.Fatalf("before first: %+v", v)
	}
}

func TestReaderScrollKeepsScreenCursorAndColumn(t *testing.T) {
	v := transcriptView{rows: []string{"abcdef", "abcdef", "abcdef", "abcdef", "abcdef", "abcdef", "abcdef"}, top: 1, row: 2, column: 3, preferred: 3, messageActive: true}
	v.scrollViewport(2, 3)
	if v.top != 3 || v.row != 4 || v.column != 3 || v.messageActive || v.viewportDetached {
		t.Fatalf("scroll: %+v", v)
	}
	v.scrollViewport(100, 3)
	if v.top != 4 || v.row != 5 || v.column != 3 {
		t.Fatalf("clamped: %+v", v)
	}
}

func TestReaderNAndYCopyWholeMessage(t *testing.T) {
	ed, out := withKeys(t, "ggnyq")
	ed.BrowserPolicy = loadBrowserPolicy(t)
	ed.Transcript = func(int) string { return "› question\n\n✦ answer line 1\nanswer line 2" }
	var copied string
	ed.TranscriptCopy = func(s string) error { copied = s; return nil }
	if err := ed.browseTranscript(-1); err != nil {
		t.Fatal(err)
	}
	if copied != "✦ answer line 1\nanswer line 2\n" {
		t.Fatalf("copied %q", copied)
	}
	if !strings.Contains(out.String(), "answer line 2") {
		t.Fatalf("missing selected answer in redraw: %q", out.String())
	}
}

func TestSearchHighlightsEveryMatchAcrossANSIResets(t *testing.T) {
	row := "aa\x1b[31mbbcc\x1b[0m aa\x1b[1mbb\x1b[0mcc"
	matches := transcriptMatches([]string{row}, "aabb")
	highlighted := highlightSearch(row, matches, 2, 7, 80, true)
	if got := ansi.Strip(highlighted); got != "aabb [3/7]cc aabb [4/7]cc" {
		t.Fatalf("annotated row = %q", got)
	}
	style := "\x1b[0;" + theme.Current().SearchHighlight + "m"
	for _, fragment := range []string{"aa", "bb", "[3/7]", "[4/7]"} {
		if !strings.Contains(highlighted, style+fragment) {
			t.Fatalf("missing search style for %q: %q", fragment, highlighted)
		}
	}
	if !strings.Contains(highlighted, "[3/7]\x1b[0m\x1b[31mcc") {
		t.Fatalf("original color was not restored: %q", highlighted)
	}
}

func TestSearchSelectionAlwaysMatchesDisplayedCount(t *testing.T) {
	v := transcriptView{rows: []string{"cat one", "cat two", "none"}, row: 2, searchQuery: "cat"}
	v.searchSelect(0, 2)
	if v.searchIndex != 0 || v.row != 0 || v.top != 0 {
		t.Fatalf("wrap selection: %+v", v)
	}
	v.row = 1
	v.searchQuery = "cat t"
	v.searchSelect(0, 2)
	if v.searchIndex != 0 || v.row != 1 {
		t.Fatalf("query refinement: %+v", v)
	}
	v.searchSelect(1, 2)
	if v.searchIndex != 0 || v.row != 1 {
		t.Fatalf("single-result navigation: %+v", v)
	}
}

func TestTranscriptSearchMatchesAndNavigation(t *testing.T) {
	rows := []string{"alpha 猫 alpha", "\x1b[31m猫\x1b[0m end", "none"}
	matches := transcriptMatches(rows, "猫")
	if len(matches) != 2 || matches[0].col != 6 || matches[1].row != 1 {
		t.Fatalf("matches: %+v", matches)
	}
	v := transcriptView{rows: rows, row: 0, searchQuery: "猫"}
	v.searchSelect(0, 1)
	v.searchSelect(1, 1)
	if v.row != 1 || v.top != 1 {
		t.Fatalf("next: %+v", v)
	}
	v.searchSelect(1, 1)
	if v.row != 0 {
		t.Fatalf("wrap: %+v", v)
	}
	v.searchSelect(-1, 1)
	if v.row != 1 {
		t.Fatalf("previous: %+v", v)
	}
	if !strings.Contains(highlightSearch(rows[0], matches[:1], 0, len(matches), 80, true), theme.Current().SearchHighlight+"m猫") {
		t.Fatal("missing highlight")
	}
}

func TestReaderSearchInput(t *testing.T) {
	ed, out := withKeys(t, "/cat\rnN\x1bq")
	ed.BrowserPolicy = loadBrowserPolicy(t)
	ed.Transcript = func(int) string { return "cat one\ncat two" }
	ed.Color = true
	if err := ed.browseTranscript(-1); err != nil {
		t.Fatal(err)
	}
	frame := out.String()
	if !strings.Contains(frame, "/cat") || !strings.Contains(frame, "1/2") || !strings.Contains(frame, "2/2") || !strings.Contains(frame, theme.Current().SearchHighlight+"mcat") || !strings.Contains(frame, theme.Current().SearchHighlight+"m[2/2]") {
		t.Fatalf("search output: %q", frame)
	}
}

func TestProjectionInvalidatesAllSelectionEndpoints(t *testing.T) {
	v := transcriptView{rows: []string{"› first", "✦ reply"}, row: 1, top: 1,
		visual: true, visualLine: true, selectionActive: true, messageActive: true,
		visualStart: 1, visualColumn: 3, mouseRow: 1, mouseColumn: 4}
	next := []string{"› first", "tool", "detail", "✦ reply"}
	v.remapRows(next)
	if v.visual || v.visualLine || v.selectionActive || v.messageActive ||
		v.visualStart != 0 || v.visualColumn != 0 || v.mouseRow != 0 || v.mouseColumn != 0 {
		t.Fatalf("stale selection survived: %+v", v)
	}
	if v.row != 3 || v.top != 3 || len(v.messageSpans) != 2 || v.messageSpans[1].start != 3 {
		t.Fatalf("cursor or message spans not remapped: %+v", v)
	}
	v.visual = true
	v.remapRows(next)
	if !v.visual {
		t.Fatal("unchanged projection discarded selection")
	}
}

func TestSearchHighlightUsesActiveTheme(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.SetTheme(previous) })
	palette := theme.Default()
	palette.SearchHighlight = "38;5;121;48;5;17"
	theme.SetTheme(palette)
	row := "cat"
	rendered := highlightSearch(row, transcriptMatches([]string{row}, row), 0, 1, 30, true)
	for _, part := range []string{"cat", "[1/1]"} {
		if !strings.Contains(rendered, "\x1b[0;"+palette.SearchHighlight+"m"+part) {
			t.Fatalf("search ignored theme: %q", rendered)
		}
	}
}

func TestReaderProjectionClearsStaleSelections(t *testing.T) {
	for _, selection := range []string{"vjy", "Vjy", "ny", "\x1b[<0;1;1M\x1b[<32;4;2M\x1b[<0;4;2m", "\x1b[<0;1;1M\x1b[<32;4;2M"} {
		t.Run(fmt.Sprintf("%q", selection), func(t *testing.T) {
			ed, _ := withKeys(t, "gg"+selection+"\x0fyq")
			ed.BrowserPolicy = loadBrowserPolicy(t)
			ed.LiveTranscript = true
			ed.Transcript = func(int) string {
				if ed.ReadOnlyToolsExpanded {
					return "› first\nexpanded tool\nextra detail\n✦ reply\ntail"
				}
				return "› first\n✦ reply\ntail"
			}
			var copies []string
			ed.TranscriptCopy = func(s string) error { copies = append(copies, s); return nil }
			if err := ed.browseTranscript(-1); err != nil {
				t.Fatal(err)
			}
			for _, copied := range copies {
				if strings.Contains(copied, "expanded tool") || strings.Contains(copied, "extra detail") {
					t.Fatalf("stale selection copied new projection: %q", copied)
				}
			}
		})
	}
}

func TestReaderLinewiseHighlightsAndCopiesWholeRows(t *testing.T) {
	for _, motion := range []string{"ggllVjyyq", "GllVkyyq"} {
		ed, out := withKeys(t, motion)
		ed.BrowserPolicy = loadBrowserPolicy(t)
		ed.Transcript = func(int) string { return "first 猫\nsecond é" }
		var copies []string
		ed.TranscriptCopy = func(s string) error { copies = append(copies, s); return nil }
		if err := ed.browseTranscript(-1); err != nil {
			t.Fatal(err)
		}
		if len(copies) != 2 || copies[0] != "first 猫\nsecond é\n" || copies[1] != copies[0] {
			t.Fatalf("linewise copy must retain selection: %q", copies)
		}
		style := "\x1b[" + theme.Current().VisualFG + ";" + theme.Current().VisualBG + "m"
		for _, row := range []string{"first 猫", "second é"} {
			if !strings.Contains(out.String(), style+row+"\x1b[0m") {
				t.Fatalf("whole row not highlighted: %q", row)
			}
		}
	}
}

func TestReaderFDoesNotSwitchProjection(t *testing.T) {
	ed, out := withKeys(t, "fffq")
	ed.InAltScreen = true
	ed.BrowserPolicy = loadBrowserPolicy(t)
	ed.Transcript = func(int) string { return "NORMAL-TRANSCRIPT" }
	ed.FocusedTranscript = func(int) string { return "FOCUSED-TRANSCRIPT" }
	if err := ed.browseTranscript(-1); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "NORMAL-TRANSCRIPT") || strings.Contains(out.String(), "FOCUSED-TRANSCRIPT") {
		t.Fatalf("f changed projection: %q", out.String())
	}
}

func TestRelativeNumberGutterRendersNeovimStyleDistanceAndCurrentLine(t *testing.T) {
	ed, out := withKeys(t, "q")
	ed.InAltScreen = true
	ed.ModalEditing = true
	ed.RelativeLineNumbers = true
	ed.Color = false
	ed.BrowserPolicy = loadBrowserPolicy(t)
	ed.Transcript = func(int) string { return "one\ntwo\nthree" }
	if err := ed.browseTranscript(-1); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"2 one", "1 two", "3 three"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing relative gutter row %q in %q", want, out.String())
		}
	}
}

func TestReaderGutterStableAcross99And100(t *testing.T) {
	ed, out := withKeys(t, "kq")
	ed.InAltScreen = true
	ed.ModalEditing = true
	ed.RelativeLineNumbers = true
	ed.BrowserPolicy = loadBrowserPolicy(t)
	var lines []string
	for i := 1; i <= 100; i++ {
		lines = append(lines, fmt.Sprintf("line %03d", i))
	}
	ed.Transcript = func(int) string { return strings.Join(lines, "\n") }
	if err := ed.browseTranscript(-1); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"100 line 100", " 99 line 099", "  1 line 100"} {
		if !strings.Contains(ansi.Strip(out.String()), want) {
			t.Errorf("missing %q in output", want)
		}
	}
}

func TestRelativeLineNumbersStartAtOneAndFillWithTildes(t *testing.T) {
	ed, out := withKeys(t, "q")
	ed.InAltScreen = true
	ed.ModalEditing = true
	ed.RelativeLineNumbers = true
	ed.BrowserPolicy = loadBrowserPolicy(t)
	ed.Transcript = func(int) string { return "new session" }
	if err := ed.browseTranscript(-1); err != nil {
		t.Fatal(err)
	}
	plain := ansi.Strip(out.String())
	if !strings.Contains(plain, " ~ ") {
		t.Fatalf("blank row marker should be in the line-number gutter: %q", plain)
	}
}

func TestRelativeLineNumbersRenderInReadOnlyReader(t *testing.T) {
	ed, out := withKeys(t, "q")
	ed.InAltScreen = true
	ed.RelativeLineNumbers = true
	ed.BrowserPolicy = loadBrowserPolicy(t)
	ed.Transcript = func(int) string { return "one\ntwo\nthree" }
	if err := ed.browseTranscript(-1); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), " 1 two") {
		t.Fatalf("read-only reader missing relative gutter row; output=%q", out.String())
	}
}

func TestReaderKeepsExistingAlternateScreen(t *testing.T) {
	ed, out := withKeys(t, "kq")
	ed.InAltScreen = true
	ed.BrowserPolicy = loadBrowserPolicy(t)
	ed.Transcript = func(int) string { return "one\ntwo\nthree" }
	restored := false
	ed.RestoreFrame = func() { restored = true }
	if err := ed.browseTranscript(-1); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "\x1b[?1049l") || !restored {
		t.Fatalf("reader left alternate screen: %q", out.String())
	}
}

func TestPlainTranscriptScrollPaintsBeforeClear(t *testing.T) {
	ed, out := withKeys(t, "Kq")
	ed.Color = false
	ed.HideScrollbar = true
	ed.BrowserPolicy = loadBrowserPolicy(t)
	ed.Transcript = func(int) string { return "wide 界\n" + strings.Repeat("short\n", 30) }
	if err := ed.browseTranscript(-1); err != nil {
		t.Fatal(err)
	}
	frame := out.String()
	if !strings.Contains(frame, "\x1b7wide 界\x1b8\x1b[7C\x1b[K") || strings.Contains(frame, "\x1b[1;1H\x1b[2K") || !strings.Contains(frame, "\x1b[?2026h") {
		t.Fatalf("plain scrolling frame did not paint before clearing: %q", frame)
	}
}

func TestTranscriptPreservesStylesAndFooter(t *testing.T) {
	const styled = "\x1b[38;5;221m中文标题\x1b[0m"
	rows := transcriptRows(styled, 4)
	if len(rows) != 2 || rows[1] != "\x1b[38;5;221m标题\x1b[0m" {
		t.Fatalf("wrapped title lost styling: %q", rows)
	}
	ed, out := withKeys(t, "Kq")
	ed.Color = true
	ed.BrowserPolicy = loadBrowserPolicy(t)
	ed.Transcript = func(int) string { return styled + "\n" + strings.Repeat("history\n", 30) }
	ed.SetBottom(func(int) []string { return []string{"Model and usage"} })
	if err := ed.browseTranscript(-1); err != nil {
		t.Fatal(err)
	}
	frame := out.String()
	if !strings.Contains(frame, styled) || strings.Count(frame, "\x1b[24;1H\x1b7Model and usage\x1b8\x1b[15C\x1b[K") != 1 || strings.Contains(frame, "\x1b[7m") ||
		strings.Contains(frame, "‹ ") || strings.Contains(frame, "\x1b[?1049lq") ||
		!strings.HasPrefix(frame, "\x1b[?25l\x1b[?1049h\x1b[?25l") ||
		strings.Contains(frame, "\x1b[2J") ||
		strings.Count(frame, "Model and usage") != 1 ||
		strings.Count(frame, "\x1b[?25h") < 2 ||
		!strings.HasSuffix(frame, "\x1b[?1049l\x1b[?1006l\x1b[?1002l\x1b[?1000l\x1b[5 q\x1b[?25h") {
		t.Fatalf("unexpected browser frames: %q", frame)
	}
}
