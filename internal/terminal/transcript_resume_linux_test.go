//go:build linux

package terminal

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/iamcheyan/hoshi/internal/chat"
	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

func openScrollPTY(t *testing.T) (int, *os.File) {
	t.Helper()
	master, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no PTY: %v", err)
	}
	if err := unix.IoctlSetPointerInt(master, unix.TIOCSPTLCK, 0); err != nil {
		unix.Close(master)
		t.Fatal(err)
	}
	number, err := unix.IoctlGetInt(master, unix.TIOCGPTN)
	if err != nil {
		unix.Close(master)
		t.Fatal(err)
	}
	slave, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", number), os.O_RDWR, 0)
	if err != nil {
		unix.Close(master)
		t.Fatal(err)
	}
	t.Cleanup(func() { unix.Close(master); slave.Close() })
	return master, slave
}

func waitForRawPTY(t *testing.T, slave *os.File) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		state, err := unix.IoctlGetTermios(int(slave.Fd()), unix.TCGETS)
		if err == nil && state.Lflag&unix.ICANON == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("terminal reader did not enter raw mode")
}

func waitForPTYSequence(t *testing.T, master int, sequence string) string {
	t.Helper()
	if err := unix.SetNonblock(master, true); err != nil {
		t.Fatal(err)
	}
	var output strings.Builder
	deadline := time.Now().Add(2 * time.Second)
	buffer := make([]byte, 4096)
	for time.Now().Before(deadline) {
		n, err := unix.Read(master, buffer)
		if err == nil && n > 0 {
			output.Write(buffer[:n])
			if strings.Contains(output.String(), sequence) || strings.Contains(ansi.Strip(output.String()), sequence) {
				return output.String()
			}
		} else if err != nil && err != unix.EAGAIN && err != unix.EWOULDBLOCK {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("terminal did not emit %q, output=%q", sequence, output.String())
	return output.String()
}

func TestPTYDecodesStandaloneEscapeAfterMouseWheel(t *testing.T) {
	master, slave := openScrollPTY(t)
	ed := New(slave, slave)
	state, err := term.MakeRaw(int(slave.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	defer term.Restore(int(slave.Fd()), state)
	ed.input.fd = int(slave.Fd())
	if _, err := unix.Write(master, []byte("\x1b[<64;12;8M")); err != nil {
		t.Fatal(err)
	}
	k, _, err := ed.input.nextRaw()
	if err != nil || k != keyWheelUp {
		t.Fatalf("wheel decode = %v, %v", k, err)
	}
	if _, err := unix.Write(master, []byte("\x1b")); err != nil {
		t.Fatal(err)
	}
	k, _, err = ed.input.nextRaw()
	if err != nil || k != 0x1b {
		t.Fatalf("standalone Esc decode after wheel = %v, %v", k, err)
	}
}

func TestFullscreenReaderKeepsImageDraft(t *testing.T) {
	master, slave := openScrollPTY(t)
	ed := New(slave, slave)
	ed.InAltScreen, ed.ComposerRows = true, 1
	ed.SetBottom(func(int) []string { return []string{"footer"} })
	policy := DefaultBrowserPolicy()
	ed.BrowserPolicy = &policy
	ed.Transcript = func(int) string { return "conversation" }
	ed.ImageLabel = func(img chat.Image) string { return "[" + img.Name + "]" }
	img := &chat.Image{Name: "draft.png", Data: []byte{1, 2, 3}}
	initial := []Part{{Text: "draft text\n    code\n"}, {Image: img}}
	result := make(chan struct {
		parts []Part
		err   error
	}, 1)
	go func() {
		parts, err := ed.Read(initial, nil, nil)
		result <- struct {
			parts []Part
			err   error
		}{parts, err}
	}()
	waitForPTYSequence(t, master, "[draft.png]")
	if _, err := unix.Write(master, []byte("\x1b")); err != nil {
		t.Fatal(err)
	}
	frame := waitForPTYSequence(t, master, "conversation")
	if strings.Contains(frame, "\x1b[2J") || strings.Contains(frame, "\x1b[23;1H\x1b[2K") {
		t.Fatalf("reader repainted the image row or cleared the screen: %q", frame)
	}
	if _, err := unix.Write(master, []byte("q\r")); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-result:
		if got.err != nil || len(got.parts) != 2 || got.parts[0].Text != initial[0].Text || got.parts[1].Image != img {
			t.Fatalf("draft changed after reading: %#v, %v", got.parts, got.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("editor did not submit draft")
	}
}

func TestReadOnlyFullscreenOriginalComposerClickStaysInReader(t *testing.T) {
	master, slave := openScrollPTY(t)
	if err := unix.IoctlSetWinsize(master, unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: 100}); err != nil {
		t.Fatal(err)
	}
	editor := New(slave, slave)
	editor.InAltScreen, editor.ModalEditing, editor.ComposerRows = true, true, 3
	policy := DefaultBrowserPolicy()
	editor.BrowserPolicy = &policy
	editor.LiveTranscript = true
	editor.ReadOnlyComposer = "Read-only; fork to continue"
	editor.Suggest = func(string) []Completion { return []Completion{{Value: "/quit", Label: "/quit Quit"}} }
	done := make(chan error, 1)
	go func() { done <- editor.BrowseTranscript(func(int) string { return "external Pi transcript" }) }()
	waitForPTYSequence(t, master, "Read-only; fork to continue")
	// Click the original full-screen composer below the reader's body.
	if _, err := unix.Write(master, []byte("\x1b[<0;5;23M\x1b[<0;5;23m")); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		t.Fatalf("composer click left read-only reader: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	if _, err := unix.Write(master, []byte("\x1b qq")); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, io.EOF) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("read-only reader did not quit")
	}
}

func TestReadOnlyComposerEnterIsInertAndForkMenuStillWorks(t *testing.T) {
	master, slave := openScrollPTY(t)
	editor := New(slave, slave)
	policy := DefaultBrowserPolicy()
	editor.BrowserPolicy = &policy
	editor.LiveTranscript = true
	editor.ReadOnlyComposer = "Read-only: cannot modify Pi session · Space menu to fork"
	editor.Suggest = func(string) []Completion {
		return []Completion{
			{Value: "/tree", Label: "/tree Tree"},
			{Value: "/fork", Label: "/fork Fork"},
			{Value: "/quit", Label: "/quit Quit"},
		}
	}
	done := make(chan error, 1)
	go func() { done <- editor.BrowseTranscript(func(int) string { return "external Pi transcript" }) }()
	waitForPTYSequence(t, master, "Read-only: cannot modify Pi session")
	if _, err := unix.Write(master, []byte("\rdo not send\r")); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		t.Fatalf("Enter/text unexpectedly left read-only composer: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	if _, err := unix.Write(master, []byte("\x1b bf")); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("fork menu did not leave reader")
	}
	if editor.ReaderCommand != "/fork" {
		t.Fatalf("reader command = %q, want /fork", editor.ReaderCommand)
	}
}

func TestReadOnlyComposerAfterSearch(t *testing.T) {
	master, slave := openScrollPTY(t)
	editor := New(slave, slave)
	policy := DefaultBrowserPolicy()
	editor.BrowserPolicy = &policy
	editor.LiveTranscript = true
	editor.ReadOnlyComposer = "Read-only; fork to continue"
	editor.Suggest = func(string) []Completion { return []Completion{{Value: "/quit", Label: "/quit Quit"}} }
	done := make(chan error, 1)
	go func() { done <- editor.BrowseTranscript(func(int) string { return "searchable transcript" }) }()
	waitForPTYSequence(t, master, "searchable transcript")
	if _, err := unix.Write(master, []byte("/searchable\r")); err != nil {
		t.Fatal(err)
	}
	waitForPTYSequence(t, master, "searchable")
	if _, err := unix.Write(master, []byte("\r")); err != nil {
		t.Fatal(err)
	}
	if _, err := unix.Write(master, []byte("not sent")); err != nil {
		t.Fatal(err)
	}
	waitForPTYSequence(t, master, "not sent")
	if _, err := unix.Write(master, []byte("\r\x1b qq")); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, io.EOF) {
			t.Fatalf("menu quit = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("menu quit did not exit after search")
	}
}

func TestReadOnlyComposerLiveRefreshAndQuit(t *testing.T) {
	master, slave := openScrollPTY(t)
	editor := New(slave, slave)
	policy := DefaultBrowserPolicy()
	editor.BrowserPolicy = &policy
	editor.LiveTranscript = true
	editor.ReadOnlyComposer = "Read-only; fork to continue"
	editor.Suggest = func(string) []Completion { return []Completion{{Value: "/quit", Label: "/quit Quit"}} }
	var updated atomic.Bool
	done := make(chan error, 1)
	go func() {
		done <- editor.BrowseTranscript(func(int) string {
			if updated.Load() {
				return "live update arrived"
			}
			return "initial transcript"
		})
	}()
	waitForPTYSequence(t, master, "initial transcript")
	if _, err := unix.Write(master, []byte("\r")); err != nil {
		t.Fatal(err)
	}
	if _, err := unix.Write(master, []byte("draft")); err != nil {
		t.Fatal(err)
	}
	waitForPTYSequence(t, master, "draft")
	updated.Store(true)
	waitForPTYSequence(t, master, "live update arrived")
	if _, err := unix.Write(master, []byte("\x1b qq")); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, io.EOF) {
			t.Fatalf("menu quit = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("menu quit did not exit")
	}
}

func TestReaderLeaderQuit(t *testing.T) {
	master, slave := openScrollPTY(t)
	var out lockedOutput
	editor := New(slave, &out)
	policy := DefaultBrowserPolicy()
	editor.BrowserPolicy = &policy
	editor.Suggest = func(string) []Completion { return []Completion{{Value: "/quit", Label: "/quit Quit Hoshi"}} }
	done := make(chan error, 1)
	go func() { done <- editor.BrowseTranscript(func(int) string { return "hello" }) }()
	waitForRawPTY(t, slave)
	if _, err := unix.Write(master, []byte(" qq")); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, io.EOF) {
			t.Fatalf("quit = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("reader did not quit")
	}
	if !strings.Contains(out.String(), "Quit Hoshi") {
		t.Fatal("leader menu missing")
	}
}
func TestReaderClickAfterScrollUsesDocumentRow(t *testing.T) {
	master, slave := openScrollPTY(t)
	var out bytes.Buffer
	editor := New(slave, &out)
	policy := DefaultBrowserPolicy()
	editor.BrowserPolicy = &policy
	var transcript strings.Builder
	for i := range 80 {
		fmt.Fprintf(&transcript, "row %02d\n", i)
	}
	editor.Transcript = func(int) string { return transcript.String() }
	clicked := -1
	editor.OnDocumentClick = func(row, width int) bool {
		clicked = row
		return true
	}
	result := make(chan error, 1)
	go func() { result <- editor.BrowseTranscript(editor.Transcript) }()
	waitForRawPTY(t, slave)
	if _, err := unix.Write(master, []byte("\x1b[<64;1;8M\x1b[<0;1;8M\x1b[<0;1;8mq")); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("reader did not exit")
	}
	// 80 document rows, 23 visible, a three-row scroll and row 8 on screen.
	if clicked != 61 {
		t.Fatalf("clicked document row = %d, want 61", clicked)
	}
}

func TestStandaloneReaderEnablesMouseWheelAndRestoresIt(t *testing.T) {
	master, slave := openScrollPTY(t)
	var out bytes.Buffer
	editor := New(slave, &out)
	policy := DefaultBrowserPolicy()
	editor.BrowserPolicy = &policy
	var transcript strings.Builder
	for i := 0; i < 80; i++ {
		fmt.Fprintf(&transcript, "row %02d\n", i)
	}
	editor.Transcript = func(int) string { return transcript.String() }
	var finalTop int
	editor.TranscriptPosition = func(top int) { finalTop = top }
	result := make(chan error, 1)
	go func() { result <- editor.BrowseTranscript(editor.Transcript) }()
	waitForRawPTY(t, slave)
	if _, err := unix.Write(master, []byte("\x1b[<64;12;8Mq")); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("reader did not consume wheel and quit events")
	}
	if finalTop >= 57 {
		t.Fatalf("wheel did not move reader viewport upward: top=%d", finalTop)
	}
	if !strings.Contains(out.String(), "\x1b[?1000h\x1b[?1002h\x1b[?1006h") || !strings.Contains(out.String(), "\x1b[?1006l\x1b[?1002l\x1b[?1000l") {
		t.Fatalf("standalone reader did not scope mouse reporting to its screen: %q", out.String())
	}
}

func TestBusyPromptTicksWithoutTyping(t *testing.T) {
	master, slave := openScrollPTY(t)
	e := New(slave, slave)
	e.ComposerRows = 1
	e.BusyStarted = time.Now().Add(-21 * time.Second)
	e.BusyLabel = "正在生成回答…"
	e.Transcript = func(int) string { return "" }
	e.BusyQueue = func([]Part, bool) {}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	var draft []Part
	go func() {
		done <- e.WatchBusyBrowser(ctx, nil, nil, nil, nil, cancel, &draft, func() func() { return func() {} })
	}()
	waitForPTYSequence(t, master, "正在生成回答… · 21.")
	waitForPTYSequence(t, master, "正在生成回答… · 21.")
	unix.Write(master, []byte("test"))
	waitForPTYSequence(t, master, "test · 21.")
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(draft) != 1 || draft[0].Text != "test" {
		t.Fatal(draft)
	}
}

func TestBusyGenerationWatcherScrollsOnMouseWheel(t *testing.T) {
	master, slave := openScrollPTY(t)
	editor := New(slave, slave)
	editor.Transcript = func(int) string { return "ongoing response" }
	scrolled := make(chan int, 1)
	editor.OnScrollLines = func(lines int) { scrolled <- lines }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop := make(chan struct{})
	done := make(chan error, 1)
	var saved []Part
	go func() {
		done <- editor.WatchBusyBrowser(ctx, stop, nil, nil, nil, cancel, &saved, func() func() { return func() {} })
	}()
	waitForRawPTY(t, slave)
	if _, err := unix.Write(master, []byte("\x1b[<64;12;8M")); err != nil {
		t.Fatal(err)
	}
	select {
	case lines := <-scrolled:
		if lines != 3 {
			t.Fatalf("wheel scroll step=%d, want 3", lines)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("busy generation watcher did not deliver wheel scroll")
	}
	close(stop)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("busy generation watcher did not stop")
	}
}

func TestBusyWheelUpOpensReaderAndBottomReturnsToGeneration(t *testing.T) {
	master, slave := openScrollPTY(t)
	var output bytes.Buffer
	editor := New(slave, &output)
	policy := DefaultBrowserPolicy()
	editor.BrowserPolicy = &policy
	editor.CanScrollUp = func() bool { return true }
	var transcript strings.Builder
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&transcript, "busy row %03d\n", i)
	}
	painted := make(chan struct{}, 8)
	editor.Transcript = func(int) string {
		select {
		case painted <- struct{}{}:
		default:
		}
		return transcript.String()
	}
	position := make(chan int, 2)
	editor.TranscriptPosition = func(top int) { position <- top }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop := make(chan struct{})
	done := make(chan error, 1)
	interrupted := make(chan struct{}, 1)
	var saved []Part
	go func() {
		done <- editor.WatchBusyBrowser(ctx, stop, nil, nil, nil, func() { interrupted <- struct{}{} }, &saved, func() func() { return func() {} })
	}()
	waitForRawPTY(t, slave)
	if _, err := unix.Write(master, []byte("\x1b[<64;12;8M")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-painted:
	case <-time.After(2 * time.Second):
		t.Fatal("upward wheel did not enter the reader during generation")
	}
	if _, err := unix.Write(master, []byte(strings.Repeat("\x1b[<65;12;8M", 40))); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(2 * time.Second)
	returned := false
	for !returned {
		select {
		case top := <-position:
			returned = top == -1
		case <-deadline:
			t.Fatal("reader did not return to the live generation at the latest row")
		}
	}
	if _, err := unix.Write(master, []byte{3}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-interrupted:
	case <-time.After(2 * time.Second):
		t.Fatal("Ctrl+C after automatic reader exit did not interrupt generation")
	}
	close(stop)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("busy watcher did not stop")
	}
}

func TestBusyWheelReturnRestoresDraftAndSlashCompletion(t *testing.T) {
	master, slave := openScrollPTY(t)
	editor := New(slave, slave)
	policy := DefaultBrowserPolicy()
	editor.BrowserPolicy = &policy
	editor.ComposerRows = 1
	editor.BusyPlaceholder = "Generating · Enter queues a message"
	editor.CanScrollUp = func() bool { return true }
	editor.Suggest = func(input string) []Completion {
		if input == "/" {
			return []Completion{{Value: "/help ", Label: "/help Help"}, {Value: "/session ", Label: "/session Session"}}
		}
		return nil
	}
	editor.Transcript = func(int) string { return strings.Repeat("history line\n", 80) }
	queued := make(chan []Part, 1)
	editor.BusyQueue = func(parts []Part, _ bool) { queued <- parts }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop := make(chan struct{})
	done := make(chan error, 1)
	var saved []Part
	go func() {
		done <- editor.WatchBusyBrowser(ctx, stop, nil, nil, nil, cancel, &saved, func() func() { return func() {} })
	}()
	waitForRawPTY(t, slave)
	if _, err := unix.Write(master, []byte("\x1b[<64;12;8M")); err != nil {
		t.Fatal(err)
	}
	waitForPTYSequence(t, master, "history line")
	if _, err := unix.Write(master, []byte(strings.Repeat("\x1b[<65;12;8M", 40))); err != nil {
		t.Fatal(err)
	}
	waitForPTYSequence(t, master, "Generating · Enter queues a message")
	if _, err := unix.Write(master, []byte("/")); err != nil {
		t.Fatal(err)
	}
	waitForPTYSequence(t, master, "/session Session")
	if _, err := unix.Write(master, []byte("\x1b[B\t")); err != nil {
		t.Fatal(err)
	}
	waitForPTYSequence(t, master, "/session ")
	if _, err := unix.Write(master, []byte(strings.Repeat("\x7f", len("/session "))+"hello\r")); err != nil {
		t.Fatal(err)
	}
	select {
	case parts := <-queued:
		if len(parts) != 1 || parts[0].Text != "hello" {
			t.Fatalf("queued=%#v", parts)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("input after reader return was not accepted")
	}
	close(stop)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("busy watcher did not stop")
	}
}

func TestBusySlashCommandRemainsForIdleEditor(t *testing.T) {
	master, slave := openScrollPTY(t)
	editor := New(slave, slave)
	editor.ComposerRows = 1
	editor.Transcript = func(int) string { return "history" }
	editor.BusyQueue = func([]Part, bool) { t.Error("slash command must not be queued as a model prompt") }
	editor.Suggest = func(input string) []Completion {
		if input == "/" {
			return []Completion{{Value: "/help ", Label: "/help Help"}}
		}
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop := make(chan struct{})
	done := make(chan error, 1)
	var saved []Part
	go func() {
		done <- editor.WatchBusyBrowser(ctx, stop, nil, nil, nil, cancel, &saved, func() func() { return func() {} })
	}()
	waitForRawPTY(t, slave)
	if _, err := unix.Write(master, []byte("/")); err != nil {
		t.Fatal(err)
	}
	waitForPTYSequence(t, master, "/help Help")
	if _, err := unix.Write(master, []byte("\r")); err != nil {
		t.Fatal(err)
	}
	waitForPTYSequence(t, master, "/help ")
	close(stop)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("busy watcher did not stop")
	}
	if len(saved) != 1 || saved[0].Text != "/help " {
		t.Fatalf("command draft lost: %#v", saved)
	}
}

func TestBusyGenerationEndingWhileReadingReleasesWatcher(t *testing.T) {
	master, slave := openScrollPTY(t)
	var output bytes.Buffer
	editor := New(slave, &output)
	policy := DefaultBrowserPolicy()
	editor.BrowserPolicy = &policy
	readerPaints := make(chan struct{}, 8)
	editor.Transcript = func(int) string {
		select {
		case readerPaints <- struct{}{}:
		default:
		}
		return "live answer"
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop := make(chan struct{})
	done := make(chan error, 1)
	var saved []Part
	go func() {
		done <- editor.WatchBusyBrowser(ctx, stop, nil, nil, nil, cancel, &saved, func() func() { return func() {} })
	}()
	waitForRawPTY(t, slave)
	if _, err := unix.Write(master, []byte("\x1b[<64;1;2M")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-readerPaints:
	case <-time.After(2 * time.Second):
		t.Fatal("reader did not render while generation was active")
	}
	close(stop)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("busy watcher remained blocked after generation ended in reading mode")
	}
	if !strings.Contains(output.String(), "live answer") {
		t.Fatalf("reader screen did not render: %q", output.String())
	}
	position := make(chan int, 2)
	editor.TranscriptPosition = func(top int) { position <- top }
	readDone := make(chan error, 1)
	go func() {
		_, err := editor.Read(nil, nil, nil)
		readDone <- err
	}()
	waitForRawPTY(t, slave)
	select {
	case <-readerPaints:
	case <-time.After(2 * time.Second):
		t.Fatal("reader view was not restored after generation ended")
	}
	if _, err := unix.Write(master, []byte("\x1bhello\r")); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-readDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("reader did not return to the input prompt")
	}
	if top := <-position; top != -1 {
		t.Fatalf("returned to row %d, want latest", top)
	}
	if strings.Count(output.String(), "\x1b[?1049h") != 2 || strings.Count(output.String(), "\x1b[?1049l") != 2 {
		t.Fatalf("resuming the reader nested the terminal alternate screen: %q", output.String())
	}
}

func TestBusyGenerationCanAcceptInputAfterLeavingReader(t *testing.T) {
	master, slave := openScrollPTY(t)
	editor := New(slave, slave)
	policy := DefaultBrowserPolicy()
	editor.BrowserPolicy = &policy
	editor.Transcript = func(int) string { return "live answer" }
	editor.ComposerRows = 1
	queued := make(chan []Part, 1)
	editor.BusyQueue = func(parts []Part, _ bool) {
		queued <- parts
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop := make(chan struct{})
	done := make(chan error, 1)
	var saved []Part
	go func() {
		done <- editor.WatchBusyBrowser(ctx, stop, nil, nil, nil, cancel, &saved, func() func() { return func() {} })
	}()
	waitForRawPTY(t, slave)
	if _, err := unix.Write(master, []byte("\x1b[<64;1;2M\x1bhello\r")); err != nil {
		t.Fatal(err)
	}
	waitForPTYSequence(t, master, "live answer")
	select {
	case parts := <-queued:
		if len(parts) != 1 || parts[0].Text != "hello" {
			t.Fatalf("queued input after reading = %#v", parts)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("input was not accepted after returning from reading mode")
	}
	close(stop)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("busy watcher did not stop after returning from reading mode")
	}
}

func TestIdleEditorEscTogglesReader(t *testing.T) {
	master, slave := openScrollPTY(t)
	var out bytes.Buffer
	editor := New(slave, &out)
	policy := DefaultBrowserPolicy()
	editor.BrowserPolicy = &policy
	entered := make(chan struct{}, 1)
	editor.Transcript = func(int) string {
		select {
		case entered <- struct{}{}:
		default:
		}
		return "conversation"
	}
	result := make(chan []Part, 1)
	errResult := make(chan error, 1)
	go func() {
		parts, err := editor.Read(nil, nil, nil)
		result <- parts
		errResult <- err
	}()
	waitForRawPTY(t, slave)
	if _, err := unix.Write(master, []byte("\x1bv")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
		t.Fatal("Alt+V opened reader")
	case <-time.After(100 * time.Millisecond):
	}
	if _, err := unix.Write(master, []byte{27}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("idle Esc did not open the reader")
	}
	if _, err := unix.Write(master, []byte("\x1b")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	if _, err := unix.Write(master, []byte("hello\r")); err != nil {
		t.Fatal(err)
	}
	select {
	case parts := <-result:
		if len(parts) != 1 || parts[0].Text != "hello" {
			t.Fatalf("prompt input after reader = %#v", parts)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("editor did not return to prompt after reader closed")
	}
	if err := <-errResult; err != nil {
		t.Fatal(err)
	}
}

func TestIdleWheelUpEntersReaderAndWheelDownReturnsToLatest(t *testing.T) {
	master, slave := openScrollPTY(t)
	editor := New(slave, slave)
	policy := DefaultBrowserPolicy()
	editor.BrowserPolicy = &policy
	editor.CanScrollUp = func() bool { return true }
	var transcript strings.Builder
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&transcript, "history row %03d\n", i)
	}
	enteredReader := make(chan struct{}, 1)
	editor.Transcript = func(int) string {
		select {
		case enteredReader <- struct{}{}:
		default:
		}
		return transcript.String()
	}
	editor.TranscriptEntryRow = func(int, int) int { return -1 }
	position := make(chan int, 4)
	editor.TranscriptPosition = func(top int) { position <- top }
	result := make(chan []Part, 1)
	errResult := make(chan error, 1)
	go func() {
		parts, err := editor.Read(nil, nil, nil)
		result <- parts
		errResult <- err
	}()
	waitForRawPTY(t, slave)
	if _, err := unix.Write(master, []byte("\x1b[<64;12;8M")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-enteredReader:
	case <-time.After(2 * time.Second):
		t.Fatal("upward wheel did not open the reader")
	}
	// One hundred rows require fewer than thirty-three downward wheel steps
	// from the initial three-row scroll. Extra steps must stop at the bottom.
	if _, err := unix.Write(master, []byte(strings.Repeat("\x1b[<65;12;8M", 40))); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(2 * time.Second)
	returnedToLatest := false
	for !returnedToLatest {
		select {
		case top := <-position:
			returnedToLatest = top == -1
		case <-deadline:
			t.Fatal("scrolling to the bottom did not return to the ordinary view at the latest row")
		}
	}
	if _, err := unix.Write(master, []byte("hello\r")); err != nil {
		t.Fatal(err)
	}
	select {
	case parts := <-result:
		if len(parts) != 1 || parts[0].Text != "hello" {
			t.Fatalf("input after automatic reader exit = %#v", parts)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("editor did not accept input after automatic reader exit")
	}
	if err := <-errResult; err != nil {
		t.Fatal(err)
	}
}

func TestBusyGenerationMouseWheelMovesChatViewport(t *testing.T) {
	master, slave := openScrollPTY(t)
	var screen bytes.Buffer
	window := NewChatWindow(&screen, func() (int, int, int) { return 80, 1, 6 })
	_, _ = window.Write([]byte("one\ntwo\nthree\nfour\nfive\nsix\nseven\neight\nnine\nten\n"))
	editor := New(slave, slave)
	editor.Transcript = window.Transcript
	editor.OnScrollLines = window.QueueScrollLines
	editor.OnCancelScroll = window.CancelPendingScroll
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop := make(chan struct{})
	done := make(chan error, 1)
	var saved []Part
	go func() {
		done <- editor.WatchBusyBrowser(ctx, stop, nil, nil, nil, cancel, &saved, func() func() { return func() {} })
	}()
	waitForRawPTY(t, slave)
	if _, err := unix.Write(master, []byte("\x1b[<64;12;8M")); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		window.mu.Lock()
		offset := window.offset
		window.mu.Unlock()
		if offset > 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	window.mu.Lock()
	offset := window.offset
	window.mu.Unlock()
	if offset != 3 {
		t.Fatalf("busy-generation wheel changed ChatWindow offset to %d, want 3", offset)
	}
	close(stop)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("watcher did not stop")
	}
}

func TestBusyGenerationEscapeStopsRapidWheelBurst(t *testing.T) {
	master, slave := openScrollPTY(t)
	var screen bytes.Buffer
	window := NewChatWindow(&screen, func() (int, int, int) { return 80, 1, 6 })
	_, _ = window.Write([]byte("one\ntwo\nthree\nfour\nfive\nsix\nseven\neight\nnine\nten\n"))
	editor := New(slave, slave)
	editor.Transcript = window.Transcript
	wheelSeen := make(chan struct{}, 16)
	editor.OnScrollLines = func(lines int) {
		window.QueueScrollLines(lines)
		wheelSeen <- struct{}{}
	}
	cancelledScroll := make(chan int, 1)
	editor.OnCancelScroll = func() {
		window.CancelPendingScroll()
		window.mu.Lock()
		cancelledScroll <- window.offset
		window.mu.Unlock()
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop := make(chan struct{})
	done := make(chan error, 1)
	interrupted := make(chan struct{}, 1)
	var saved []Part
	go func() {
		done <- editor.WatchBusyBrowser(ctx, stop, nil, nil, nil, func() { interrupted <- struct{}{} }, &saved, func() func() { return func() {} })
	}()
	waitForRawPTY(t, slave)
	burst := strings.Repeat("\x1b[<64;12;8M", 8)
	if _, err := unix.Write(master, []byte(burst)); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 8; i++ {
		select {
		case <-wheelSeen:
		case <-time.After(2 * time.Second):
			t.Fatalf("received only %d wheel events", i)
		}
	}
	if _, err := unix.Write(master, []byte("\x1b")); err != nil {
		t.Fatal(err)
	}
	var offset int
	select {
	case offset = <-cancelledScroll:
	case <-time.After(2 * time.Second):
		t.Fatal("Esc did not stop the rapid wheel burst")
	}
	time.Sleep(350 * time.Millisecond)
	window.mu.Lock()
	after := window.offset
	window.mu.Unlock()
	if after != offset {
		t.Fatalf("scroll continued after Esc: offset changed from %d to %d", offset, after)
	}
	select {
	case <-interrupted:
		t.Fatal("Esc must not interrupt generation")
	case <-time.After(150 * time.Millisecond):
	}
	close(stop)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("watcher did not stop")
	}
}

func TestBusyGenerationMouseDragCopiesVisibleLiveText(t *testing.T) {
	master, slave := openScrollPTY(t)
	editor := New(slave, slave)
	editor.InAltScreen = true
	editor.anchor = bottomAnchor{active: true, height: 24, lines: 1}
	editor.Transcript = func(int) string { return "old saved text" }
	editor.MouseRows = func() []string { return []string{"live answer", "second line"} }
	editor.BusyQueue = func([]Part, bool) {}
	copied := make(chan string, 1)
	editor.TranscriptCopy = func(text string) error { copied <- text; return nil }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop := make(chan struct{})
	done := make(chan error, 1)
	var saved []Part
	go func() {
		done <- editor.WatchBusyBrowser(ctx, stop, nil, nil, nil, cancel, &saved, func() func() { return func() {} })
	}()
	waitForRawPTY(t, slave)
	if _, err := unix.Write(master, []byte("\x1b[<0;1;1M\x1b[<32;4;1M\x1b[<0;4;1m")); err != nil {
		t.Fatal(err)
	}
	select {
	case text := <-copied:
		if text != "live" {
			t.Fatalf("copied %q, want live", text)
		}
	case <-time.After(2 * time.Second):
		t.Error("generation watcher ignored drag-copy")
	}
	close(stop)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("watcher did not stop")
	}
}

func TestStandaloneTranscriptBrowserUsesRawNavigationAndRestoresMode(t *testing.T) {
	master, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no PTY: %v", err)
	}
	defer unix.Close(master)
	if err := unix.IoctlSetPointerInt(master, unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	number, err := unix.IoctlGetInt(master, unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	slave, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", number), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer slave.Close()
	editor := New(slave, slave)
	policy := DefaultBrowserPolicy()
	editor.BrowserPolicy = &policy
	editor.Transcript = func(int) string { return "one\ntwo\nthree" }
	result := make(chan error, 1)
	go func() { result <- editor.BrowseTranscript(editor.Transcript) }()
	time.Sleep(80 * time.Millisecond)
	if _, err := unix.Write(master, []byte("kq")); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("browser did not consume navigation keys without Enter")
	}
	state, err := unix.IoctlGetTermios(int(slave.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatal(err)
	}
	if state.Lflag&unix.ICANON == 0 || state.Lflag&unix.ECHO == 0 {
		t.Fatalf("terminal mode not restored: %#x", state.Lflag)
	}
	if err := unix.SetNonblock(master, true); err != nil {
		t.Fatal(err)
	}
	var outputBuilder strings.Builder
	buf := make([]byte, 65536)
	deadline := time.Now().Add(250 * time.Millisecond)
	for time.Now().Before(deadline) {
		n, readErr := unix.Read(master, buf)
		if readErr == nil {
			outputBuilder.Write(buf[:n])
		} else if readErr != unix.EAGAIN && readErr != unix.EWOULDBLOCK {
			t.Fatal(readErr)
		}
		time.Sleep(5 * time.Millisecond)
	}
	output := outputBuilder.String()
	if !strings.Contains(output, "\x1b[2;1H") || !strings.Contains(output, "\x1b[?1049h") || strings.Contains(output, PromptPrefix) || !strings.HasSuffix(output, "\x1b[?1049l\x1b[?1006l\x1b[?1002l\x1b[?1000l\x1b[5 q\x1b[?25h") {
		t.Fatalf("browser did not render/restore full screen: %q", output)
	}
}
