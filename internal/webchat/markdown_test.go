package webchat

import (
	"strings"
	"testing"
)

func TestRenderMarkdownSupportsCommonFormattingAndEscapesRawHTML(t *testing.T) {
	rendered := renderMarkdown("## Heading\n\n- first\n- **second**\n\n`code`\n\n<script>unsafe()</script>")
	for _, want := range []string{"<h2>Heading</h2>", "<li>first</li>", "<strong>second</strong>", "<code>code</code>"} {
		if !strings.Contains(rendered, want) {
			t.Errorf("markdown output missing %q: %s", want, rendered)
		}
	}
	if strings.Contains(rendered, "<script>") {
		t.Fatalf("raw HTML was rendered unsafely: %s", rendered)
	}
}

func TestRenderMarkdownHighlightsFencedCode(t *testing.T) {
	fence := strings.Repeat(string(rune(96)), 3)
	source := fence + "go\nfunc main() {\n\tfmt.Println(\"hello\")\n}\n" + fence
	rendered := renderMarkdown(source)
	for _, want := range []string{"class=\"language-go\"", "style=\"", "fmt", "Println"} {
		if !strings.Contains(rendered, want) {
			t.Errorf("highlighted code missing %q: %s", want, rendered)
		}
	}
	if strings.Contains(rendered, "<script>") {
		t.Fatalf("highlighted code rendered unsafe HTML: %s", rendered)
	}
}
