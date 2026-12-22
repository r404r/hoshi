package terminal

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestComposerSelectionReplaceAndCopy(t *testing.T) {
	ed, out := withKeys(t, "A👩‍💻中\x1b[1;2D\x1bc!\r")
	parts, err := ed.Read(nil, nil, nil)
	requireParts(t, parts, err, Part{Text: "A👩‍💻!"})
	if !strings.Contains(out.String(), base64.StdEncoding.EncodeToString([]byte("中"))) {
		t.Fatal("selection was not copied")
	}
}

func TestComposerSelectionActions(t *testing.T) {
	for _, tc := range []struct{ keys, want string }{
		{"abc\x1baX\r", "X"},
		{"abc\x1ba\x7fX\r", "X"},
		{"abc\x1b[1;2D\x1b[D!\r", "ab!c"},
		{"a\x1b\rb\x1b[1;2H!\r", "a\n!"},
	} {
		ed, _ := withKeys(t, tc.keys)
		parts, err := ed.Read(nil, nil, nil)
		requireParts(t, parts, err, Part{Text: tc.want})
	}
}

func TestComposerSelectionCopiesExpandedAttachments(t *testing.T) {
	text := "folded\ntext"
	ed, _ := withKeys(t, "\x1ba\x1bc!\r")
	var copied string
	ed.TranscriptCopy = func(s string) error { copied = s; return nil }
	parts, err := ed.Read([]Part{{Text: "a"}, {Paste: &text}, {File: &FilePart{Name: "x", Text: "file"}}}, nil, nil)
	requireParts(t, parts, err, Part{Text: "!"})
	if copied != "a"+text+"file" {
		t.Fatalf("copied %q", copied)
	}
}

func TestCopyTextUsesCompleteValueAndOSC52(t *testing.T) {
	ed, out := withKeys(t, "")
	value := "/a/very/long/path/会话/turns.jsonl"
	var copied string
	ed.TranscriptCopy = func(s string) error { copied = s; return nil }
	ed.CopyText(value)
	if copied != value {
		t.Fatalf("copied %q, want %q", copied, value)
	}
	if !strings.Contains(out.String(), "\x1b]52;c;"+base64.StdEncoding.EncodeToString([]byte(value))) {
		t.Fatal("OSC 52 did not contain the full value")
	}
}
