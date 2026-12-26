package main

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/iamcheyan/hoshi/internal/chat"
	"github.com/iamcheyan/hoshi/internal/store"
	"github.com/iamcheyan/hoshi/internal/terminal"
	"github.com/rivo/uniseg"
)

type replyBackend func(context.Context, chat.Request, func(string)) chat.Result

func (b replyBackend) Send(ctx context.Context, req chat.Request, emit func(string)) chat.Result {
	return b(ctx, req, emit)
}

func TestTurnKeepsModelSelectedWhenRequestStarted(t *testing.T) {
	var out bytes.Buffer
	h := store.Store{}
	a := app{cfg: store.Settings{Provider: "openai", MaxInput: 1024, MaxOutput: 64}, history: h,
		session: h.New("fixture", "first-model"), out: &out, lang: "en"}
	a.backend = replyBackend(func(_ context.Context, req chat.Request, _ func(string)) chat.Result {
		if req.Model != "first-model" {
			t.Fatalf("request model = %q", req.Model)
		}
		// Simulate a later selection without introducing a data race in the test.
		a.session.Model = "next-model"
		return chat.Result{Text: "answer", StopReason: "end_turn"}
	})
	a.dispatch([]terminal.Part{{Text: "hello"}})
	if len(a.session.Turns) != 1 || a.session.Turns[0].Model != "first-model" {
		t.Fatalf("turns = %+v", a.session.Turns)
	}
}

func TestAssistantReplyFormattingAddsDisplayMarkerOnly(t *testing.T) {
	a := app{lang: "en"}
	const answer = "# Answer"
	if got := a.formatReply(answer); got != "✦ # Answer\n" {
		t.Fatalf("formatted answer = %q", got)
	}
	if got := a.formatReplyPreview(answer); got != "✦ # Answer\n" {
		t.Fatalf("formatted preview = %q", got)
	}
	if answer != "# Answer" {
		t.Fatal("display marker modified model text")
	}
}

func TestFullscreenPreviewKeepsMultipleRowsBeforeCompletion(t *testing.T) {
	var frames [][]string
	p := replyPreview{immediate: true, render: func(s string) string { return s },
		paint: func(rows []string) { frames = append(frames, append([]string(nil), rows...)) }}
	p.feed("first\nsecond\nthird")
	if len(frames) != 1 || strings.Join(frames[0], "\n") != "first\nsecond\nthird" {
		t.Fatalf("stream lost earlier rows: %q", frames)
	}
	p.last = time.Now().Add(-previewInterval)
	p.feed("\nfourth")
	if len(frames[1]) != 4 {
		t.Fatalf("stream did not grow: %q", frames[1])
	}
	p.clear()
	if len(frames[2]) != 0 || p.rows != 0 {
		t.Fatal("preview did not clear")
	}
}

func TestStreamRendersMarkdownWithoutRepeatingFullScreenClear(t *testing.T) {
	renderer := newReplyRenderer(80)
	var out bytes.Buffer
	h := store.Store{}
	const text = "## A short introduction.\n\n| Key | Value |\n| --- | --- |\n| One | `item` |\n\n- *emphasis*\n\n```go\nfmt.Println(42)\n```"
	a := app{cfg: store.Settings{Provider: "openai", MaxInput: 1024, MaxOutput: 64}, history: h,
		session: h.New("fixture", "test.model"), out: &out, lang: "en", color: true, markdown: renderer, replySize: func() (int, int) { return 80, 24 }}
	a.backend = replyBackend(func(_ context.Context, _ chat.Request, emit func(string)) chat.Result {
		emit(text)
		return chat.Result{Text: text, StopReason: "end_turn", Usage: &chat.Usage{OutputTokens: 10}}
	})
	a.dispatch([]terminal.Part{{Text: "hello"}})
	output := out.String()
	if strings.Contains(output, "✦ hoshi") || !strings.Contains(output, "<0.1s · ↑0 ↓10") {
		t.Fatalf("unexpected assistant heading or missing turn summary: %q", output)
	}
	if !strings.Contains(output, clearPreview) || !strings.Contains(output, "```go") || strings.Contains(output, "| --- | --- |") || !strings.Contains(output, "│") {
		t.Fatal("expected a rendered table and code block in the final reply")
	}
	if a.session.Turns[0].Assistant != text {
		t.Fatal("expected one rendered copy and unmodified Markdown in history")
	}
}

func TestPreviewRowsWrapAndKeepLatestScreenful(t *testing.T) {
	rows := previewRows("discard this line\n中文👩‍💻\nlast", 8, 3)
	if got := strings.Join(rows, "\n"); got != "中文👩‍💻\nlast" {
		t.Fatalf("wrong visible rows: %q", got)
	}
	rows = previewRows("中文👩‍💻next", 7, 4)
	if len(rows) != 2 || rows[0] != "中文👩‍💻" || rows[1] != "next" || uniseg.StringWidth(rows[0]) != 6 {
		t.Fatalf("did not wrap on a grapheme boundary: %q", rows)
	}
}

func TestInteractivePreviewRepaintsOnlyTrailingRow(t *testing.T) {
	var out bytes.Buffer
	p := replyPreview{out: &out, immediate: true, size: func() (int, int) { return 40, 12 }, render: func(s string) string { return s }}
	p.feed("first paragraph\nsecond paragraph")
	if p.rows != 1 || !strings.Contains(out.String(), "second paragraph") || strings.Contains(out.String(), "first paragraph") || strings.Contains(out.String(), "\x1b[1A") {
		t.Fatalf("interactive preview should paint only the trailing row: rows=%d frame=%q", p.rows, out.String())
	}
	out.Reset()
	p.last = time.Now().Add(-previewInterval)
	p.feed("\nthird paragraph")
	if p.rows != 1 || !strings.Contains(out.String(), "third paragraph") || strings.Contains(out.String(), "first paragraph") || strings.Contains(out.String(), "second paragraph") || strings.Contains(out.String(), "\x1b[1A") {
		t.Fatalf("interactive preview repainted old rows: rows=%d frame=%q", p.rows, out.String())
	}
	p.clear()
	if p.rows != 0 {
		t.Fatal("preview did not clear")
	}
}

func TestInteractivePreviewResetsAfterToolWithoutRepaintingPreviousRows(t *testing.T) {
	var out bytes.Buffer
	p := replyPreview{out: &out, immediate: true, size: func() (int, int) { return 80, 24 }, render: func(s string) string { return s }}
	p.feed("first answer paragraph\nsecond answer paragraph")
	if p.rows != 1 || strings.Contains(out.String(), "first answer paragraph") {
		t.Fatalf("preview used multiple rows: rows=%d output=%q", p.rows, out.String())
	}
	p.reset() // Tool-call boundary clears the transient preview.
	out.Reset()
	p.feed("continued answer after tool result")
	if p.rows != 1 || strings.Contains(out.String(), "first answer paragraph") || strings.Contains(out.String(), "\x1b[1A") {
		t.Fatalf("preview did not reset at tool boundary: rows=%d output=%q", p.rows, out.String())
	}
	p.clear()
}

func TestPreviewMovesCursorBackWhenRenderedRowsShrink(t *testing.T) {
	var out bytes.Buffer
	p := replyPreview{out: &out, render: func(s string) string { return s }}
	p.last = time.Now().Add(-previewInterval)
	p.feed("one\ntwo\nthree")
	out.Reset()
	p.text.Reset()
	p.text.WriteString("one")
	p.last = time.Now().Add(-previewInterval)
	p.feed("!")
	if !strings.Contains(out.String(), "\x1b[2A") {
		t.Fatalf("did not restore cursor after rows shrank: %q", out.String())
	}
}

func TestMarkdownOutputAllowsOnlyStyleControls(t *testing.T) {
	got := safeMarkdownOutput("\x1b[1mbold\x1b[0m\x1b[2J\a\u009bH")
	if got != "\x1b[1mbold\x1b[0m[2JH" {
		t.Fatalf("unexpected terminal controls: %q", got)
	}
}

func TestWaitingSpinner(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var out bytes.Buffer
		p := replyPreview{out: &out}
		stop := p.showSpinner("Waiting")
		time.Sleep(2*spinnerInterval + time.Millisecond)
		stop()
		stop()
		if strings.Count(out.String(), "Waiting") != 2 || !strings.HasSuffix(out.String(), clearPreview) {
			t.Fatalf("spinner did not render and clear: %q", out.String())
		}
	})
}

func TestConversationTextSharesLeftMargin(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var out bytes.Buffer
		p := replyPreview{out: &out, color: true, immediate: true}
		stop := p.showSpinner("回答を生成中…")
		time.Sleep(610 * time.Millisecond)
		stop()
		if !strings.HasPrefix(out.String(), clearPreview+"\x1b[35m⠋") || !strings.Contains(out.String(), "回答を生成中… · 0.6s") {
			t.Fatalf("unexpected spinner: %q", out.String())
		}
		spinner := ansi.Strip(strings.Split(out.String(), clearPreview)[1])
		column := ansi.StringWidth(strings.TrimSuffix(spinner, "回答を生成中…"))
		renderer := newReplyRenderer(40)
		for _, reply := range []string{renderer.render("回答", 40, true), renderer.renderPreview("回答", 40, false)} {
			indent, _, _ := strings.Cut(ansi.Strip(reply), "回答")
			if ansi.StringWidth(indent) != column || column != ansi.StringWidth(terminal.PromptPrefix) {
				t.Fatalf("prompt, spinner and reply have different text columns: %q, %q", spinner, reply)
			}
		}
	})
}

func TestPreviewRepaintKeepsPhysicalRowsAndClearsToOrigin(t *testing.T) {
	var out bytes.Buffer
	p := replyPreview{out: &out, render: func(s string) string { return s }}
	p.feed("一行\ntwo\nthree")
	if !strings.HasPrefix(out.String(), "\x1b[?7l") || !strings.HasSuffix(out.String(), "\x1b[?7h") {
		t.Fatalf("preview must bracket repaint with wrapping disabled: %q", out.String())
	}
	out.Reset()
	p.text.Reset()
	p.last = time.Time{}
	p.feed(" ")
	if p.rows != 0 || strings.Count(out.String(), "\x1b[2A") != 2 || strings.Contains(out.String(), "\x1b[3A") {
		t.Fatalf("clearing the preview must return to its first row: %q", out.String())
	}
}

func TestInterruptClearsDraftAfterPersistingInterruptedTurn(t *testing.T) {
	for _, markdown := range []bool{false, true} {
		for _, chunk := range []string{"", " \n", "Partial reply"} {
			var out bytes.Buffer
			h := store.Store{}
			a := app{cfg: store.Settings{Provider: "openai", MaxInput: 1024}, history: h, session: h.New("fixture", "test.model"), out: &out, lang: "en"}
			if markdown {
				a.markdown = newReplyRenderer(80)
				a.replySize = func() (int, int) { return 80, 24 }
			}
			a.backend = replyBackend(func(_ context.Context, _ chat.Request, emit func(string)) chat.Result {
				emit(chunk)
				return chat.Result{StopReason: "interrupted", Err: context.Canceled}
			})
			a.dispatch([]terminal.Part{{Text: "test prompt"}})
			shown := strings.TrimSpace(chunk) != ""
			if len(a.draft) != 0 || a.session.Turns[0].Status != "interrupted" {
				t.Fatalf("markdown=%t chunk=%q draft=%+v turns=%+v", markdown, chunk, a.draft, a.session.Turns)
			}
			if shown && (a.session.Turns[0].Assistant != chunk || !strings.Contains(ansi.Strip(out.String()), "✦") || !strings.Contains(out.String(), chunk)) {
				t.Fatalf("markdown=%t did not retain partial reply: %q", markdown, out.String())
			}
		}
	}
}

func TestMarkdownWrapAvoidsClosingPunctuation(t *testing.T) {
	for _, input := range []string{"你好世界。再见", "\x1b[31m你好世界。\x1b[0m再见"} {
		rows := wrapMarkdown(input, 8)
		for _, row := range rows[1:] {
			if strings.HasPrefix(ansi.Strip(row), "。") {
				t.Fatalf("unexpected line start: %#v", rows)
			}
		}
	}
}

func TestAssistantReplyReflowsOnChatWindowResizeAndTranscriptWidth(t *testing.T) {
	width := 80
	window := terminal.NewChatWindow(io.Discard, func() (int, int, int) { return width, 1, 24 })
	a := app{
		out:        window,
		chatWindow: window,
		markdown:   newReplyRenderer(width),
		replySize:  func() (int, int) { return width, 24 },
		color:      true,
	}
	reply := "从截图看，主要不像是正文行距真的变了，更像是终端把行视觉上拆开了：左侧行号的数字连续递减，正文却在长行中间折行；有些新折出来的行从屏幕最左边开始，看上去就像正文和行号错位、间距突然变了。\n\n" +
		"我检查了当前代码：只读浏览器会按终端宽度预先折行（`internal/terminal/transcript.go` 的 `transcriptRows`），绘制时又把每一行写到终端。当窗口缩放或者进入带滚动条的视图时，应该按当前宽度自适应重排。"

	a.renderReply(reply)

	for _, targetWidth := range []int{79, 60, 100, 42} {
		// Transcript reader passes contentWidth (e.g. w-1 for scrollbar) to ChatWindow.Transcript
		// and then runs terminal.TranscriptRows(..., contentWidth).
		got := terminal.TranscriptRows(window.Transcript(targetWidth), targetWidth)
		want := strings.Split(strings.TrimSuffix(a.formatReplyAt(reply, targetWidth), "\n"), "\n")
		if len(got) != len(want) {
			t.Fatalf("width=%d row count=%d, want %d\ngot:  %#v\nwant: %#v", targetWidth, len(got), len(want), got, want)
		}
		for i, row := range got {
			plain := ansi.Strip(row)
			if ansi.StringWidth(plain) >= targetWidth {
				t.Fatalf("width=%d row %d exceeds budget (%d): %q", targetWidth, i, ansi.StringWidth(plain), plain)
			}
			if i == 0 && !strings.HasPrefix(plain, "✦ ") {
				t.Fatalf("width=%d row 0 missing marker: %q", targetWidth, plain)
			}
			if i > 0 && plain != "" && !strings.HasPrefix(plain, terminal.ChatIndent) {
				t.Fatalf("width=%d row %d missing indent: %q", targetWidth, i, plain)
			}
		}
	}
}

func TestStreamingPreviewReflowsAtContentWidthWithoutOrphanLines(t *testing.T) {
	width := 80
	window := terminal.NewChatWindow(io.Discard, func() (int, int, int) { return width, 1, 24 })
	window.ShowScrollbar = true
	a := app{
		out:        window,
		chatWindow: window,
		markdown:   newReplyRenderer(width),
		replySize:  func() (int, int) { return width, 24 },
		color:      true,
	}
	preview := replyPreview{
		out:        a.out,
		size:       a.replySize,
		render:     a.formatReplyPreview,
		renderAt:   a.formatReplyPreviewAt,
		paintBlock: window.SetLiveBlock,
		color:      true,
		immediate:  true,
	}
	chunk := "标题生成入口已加入命令目录。下一步我会用当前标签的近期对话内容发起一次无工具、限制输出的请求；返回标题和预设图标后，再由弹窗里的文本输入与图标选择让用户编辑，按回车后立即生效。"
	preview.feed(chunk)

	// Simulate transcript reader width (w-1 for scrollbar, or w-4 with relative line numbers).
	for _, contentWidth := range []int{79, 76, 52} {
		got := terminal.TranscriptRows(window.Transcript(contentWidth), contentWidth)
		want := previewRows(a.formatReplyPreviewAt(chunk, contentWidth), contentWidth, 24)
		if len(got) != len(want) {
			t.Fatalf("contentWidth=%d streaming rows=%d, want %d\ngot:  %#v\nwant: %#v", contentWidth, len(got), len(want), got, want)
		}
		for i, row := range got {
			plain := ansi.Strip(row)
			if ansi.StringWidth(plain) >= contentWidth {
				t.Fatalf("contentWidth=%d row %d too wide (%d): %q", contentWidth, i, ansi.StringWidth(plain), plain)
			}
			if i == 0 && !strings.HasPrefix(plain, "✦ ") {
				t.Fatalf("contentWidth=%d row 0 missing marker: %q", contentWidth, plain)
			}
			if i > 0 && !strings.HasPrefix(plain, terminal.ChatIndent) {
				t.Fatalf("contentWidth=%d row %d missing indent: %q", contentWidth, i, plain)
			}
		}
	}
}
