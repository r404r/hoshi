package terminal

import (
	"bufio"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/iamcheyan/hoshi/internal/kkp"
)

type key int

const (
	keyText key = iota + 256
	keyLeft
	keyRight
	keyUp
	keyDown
	keyHome
	keyEnd
	keyDelete
	keyPageUp
	keyPageDown
	keyCtrlUp
	keyCtrlDown
	keyWheelUp
	keyWheelDown
	keyMousePress
	keyMouseDrag
	keyMouseRelease
	keyNewline
	keyPromptNewline
	keyFollowUp
	keyCtrlEnter
	keyDequeue
	keyBrowse
	keyWordLeft
	keyWordRight
	keyDeleteWordRight
	keySelectAll
	keyCopySelection
	keyExpandComposer
	keyShiftLeft
	keyShiftRight
	keyShiftUp
	keyShiftDown
	keyShiftHome
	keyShiftEnd
	keyPasteTooLarge
	keyPaste
	keyFocusIn
	keyFocusOut
	keyIgnore
	keyKeyboardReport
	keyBackspace = key(8)
)

type inputEvent struct {
	key  key
	text string
}

type input struct {
	keyboard *kkp.Session

	r       *bufio.Reader
	fd      int
	alt     bool
	mu      sync.Mutex
	pending []inputEvent
}

func (e *Editor) startKeyboard() {
	if e.input.keyboard == nil {
		e.input.keyboard = kkp.Detect(e.in, e.display)
	}
	e.input.keyboard.Start()
}

func (in *input) enqueue(k key, text string) {
	in.mu.Lock()
	in.pending = append(in.pending, inputEvent{key: k, text: text})
	in.mu.Unlock()
}

func (in *input) hasPending() bool {
	in.mu.Lock()
	defer in.mu.Unlock()
	return len(in.pending) > 0
}

// consumeBufferedWheelRun consumes only complete, identical SGR wheel reports
// already in the reader. It never waits for a split escape sequence or decodes
// (and then has to requeue) a keyboard, paste, or other mouse event.
func (in *input) consumeBufferedWheelRun(k key, position string, limit int) int {
	if limit <= 0 || position == "" {
		return 0
	}
	var prefix string
	switch k {
	case keyWheelUp:
		prefix = "\x1b[<64;"
	case keyWheelDown:
		prefix = "\x1b[<65;"
	default:
		return 0
	}
	packet := prefix + position + "M"
	if in.r.Buffered() < len(packet) || in.hasPending() {
		return 0
	}
	// Peek at most Buffered bytes so neither Peek nor Discard can read the fd.
	buffered, _ := in.r.Peek(in.r.Buffered())
	n := 0
	for n < limit && len(buffered) >= len(packet) && string(buffered[:len(packet)]) == packet {
		n++
		buffered = buffered[len(packet):]
	}
	if n > 0 {
		_, _ = in.r.Discard(n * len(packet))
	}
	return n
}

func (in *input) discardPending() {
	in.mu.Lock()
	in.pending = nil
	in.mu.Unlock()
}

// Preserve the original ignored CSI-u sequence outside the prompt. A bare
// LF also means Enter on some hosts; only the prompt changes that default.
func promptKey(k key, composing bool) key {
	if k == keyPromptNewline {
		if composing {
			return keyNewline
		}
		return keyIgnore
	}
	if composing && k == '\n' && os.Getenv("HOSHI_LF_ENTER") != "1" {
		return keyNewline
	}
	return k
}

func (in *input) next() (key, string, error) { return in.nextForPrompt(false) }

func (in *input) nextForPrompt(composing bool) (key, string, error) {
	in.mu.Lock()
	if len(in.pending) > 0 {
		event := in.pending[0]
		in.pending = in.pending[1:]
		in.mu.Unlock()
		return promptKey(event.key, composing), event.text, nil
	}
	in.mu.Unlock()
	return in.nextRawForPrompt(composing)
}

func (in *input) nextRaw() (key, string, error) { return in.nextRawForPrompt(false) }

func (in *input) nextRawForPrompt(composing bool) (key, string, error) {
	r, _, err := in.readRune()
	if err != nil {
		return 0, "", err
	}
	alt := in.alt
	in.alt = false
	if r == '\x1b' {
		k, text, err := in.escape()
		return promptKey(k, composing), text, err
	}
	if alt && (r == '\r' || r == '\n') {
		return keyNewline, "", nil
	}
	if r < 0x20 || r == 0x7f {
		return promptKey(key(r), composing), "", nil
	}
	return keyText, cleanText(string(r)), nil
}

func altLetter(c byte) key {
	switch c {
	case 'a':
		return keySelectAll
	case 'c':
		return keyCopySelection
	case 'z':
		return keyExpandComposer
	case 'v':
		return keyBrowse
	case 'b':
		return keyWordLeft
	case 'f':
		return keyWordRight
	case 'd':
		return keyDeleteWordRight
	}
	return keyIgnore
}

// Peek only while a keyboard reply is outstanding. Never discard tentative
// bytes on mismatch: a late letter after Esc is not an Alt shortcut.
func (in *input) probeReply() (matched, standalone bool) {
	var packet [9]byte
	packet[0] = 0x1b
	for n := 1; ; n++ {
		size, wait := in.keyboard.Probe(packet[:n])
		if size > 0 {
			in.r.Discard(size - 1)
			in.keyboard.Translate(string(packet[:size]))
			return true, false
		}
		if wait == 0 {
			// Keep a split paste opener in the normal CSI parser.
			if n == 3 && packet[2] == '2' {
				return false, false
			}
			return false, standalone || n >= 3 && packet[2] == '?'
		}
		if in.r.Buffered() < n {
			normal := 60 * time.Millisecond
			if n > 1 {
				normal = 150 * time.Millisecond
			}
			if !readyFD(in.fd, int(normal/time.Millisecond)) {
				standalone = true
				if wait <= normal || !readyFD(in.fd, int((wait-normal)/time.Millisecond)) {
					return false, true
				}
			}
		}
		data, err := in.r.Peek(n)
		if err != nil {
			return false, true
		}
		packet[n] = data[n-1]
	}
}

// startTabChild enables CSI 27 u for Esc. A single host write of the
// paste opener can still arrive in pieces at the child PTY. Only look
// ahead: the normal parser owns all bytes, including other CSI keys.
func (in *input) tabEscapeStandalone() bool {
	if os.Getenv("HOSHI_TAB_CHILD") != "1" ||
		os.Getenv("HOSHI_TAB_ENDPOINT") == "" || os.Getenv("HOSHI_TAB_TOKEN") == "" ||
		os.Getenv("HOSHI_TAB_ID") == "" {
		return false
	}
	const suffix = "[200~"
	for i := 0; i < len(suffix); i++ {
		normal := 150
		if i == 0 {
			normal = 60
		}
		late := in.r.Buffered() <= i && !readyFD(in.fd, normal)
		if late && !readyFD(in.fd, 320-normal) {
			return true
		}
		data, err := in.r.Peek(i + 1)
		if err != nil {
			return true
		}
		if data[i] != suffix[i] {
			// Replay a late mismatch rather than consuming it as Alt or CSI.
			return late
		}
	}
	return false
}

func (in *input) escape() (key, string, error) {
	if in.keyboard != nil {
		if matched, standalone := in.probeReply(); matched {
			return keyKeyboardReport, "", nil
		} else if standalone {
			return 0x1b, "", nil
		}
	} else if in.tabEscapeStandalone() {
		return 0x1b, "", nil
	}
	if !in.ready(60) {
		in.alt = false
		return 0x1b, "", nil
	}
	c, err := in.readByte()
	if errors.Is(err, io.EOF) {
		return 0x1b, "", nil
	}
	if err != nil {
		return 0, "", err
	}
	switch c {
	case '\r', '\n':
		return keyFollowUp, "", nil
	case 'a', 'c', 'z', 'v', 'b', 'f', 'd':
		return altLetter(c), "", nil
	case '[', 'O':
	default:
		_ = in.r.UnreadByte()
		return 0x1b, "", nil
	}
	var params strings.Builder

	for params.Len() < 32 && in.ready(150) {
		b, err := in.readByte()
		if err != nil {
			return 0, "", err
		}

		if b < 0x20 || b > 0x7e {
			_ = in.r.UnreadByte()
			break
		}
		if b < 0x40 {
			params.WriteByte(b)
			continue
		}
		if c == '[' && in.keyboard != nil {
			seq := in.keyboard.Translate("\x1b[" + params.String() + string(b))
			switch len(seq) {
			case 0:
				return keyIgnore, "", nil
			case 1:
				return key(seq[0]), "", nil
			case 2:
				return altLetter(seq[1]), "", nil
			}
			params.Reset()
			params.WriteString(seq[2 : len(seq)-1])
		}
		if params.String() == "1;2" {
			switch b {
			case 'A':
				return keyShiftUp, "", nil
			case 'B':
				return keyShiftDown, "", nil
			case 'C':
				return keyShiftRight, "", nil
			case 'D':
				return keyShiftLeft, "", nil
			case 'H':
				return keyShiftHome, "", nil
			case 'F':
				return keyShiftEnd, "", nil
			}
		}
		var k key
		switch b {
		case 'A':
			k = keyUp
			if params.String() == "1;3" {
				k = keyDequeue
			} else if params.String() == "1;5" {
				k = keyCtrlUp
			}
		case 'B':
			k = keyDown
			if params.String() == "1;5" {
				k = keyCtrlDown
			}
		case 'C':
			k = keyRight
			if params.String() == "1;3" || params.String() == "1;5" {
				k = keyWordRight
			}
		case 'D':
			k = keyLeft
			if params.String() == "1;3" || params.String() == "1;5" {
				k = keyWordLeft
			}
		case 'H':
			k = keyHome
		case 'I':
			if c == '[' && params.Len() == 0 {
				return keyFocusIn, "", nil
			}
		case 'O':
			if c == '[' && params.Len() == 0 {
				return keyFocusOut, "", nil
			}
		case 'F':
			k = keyEnd
		case 'M', 'm':
			fields := strings.Split(strings.TrimPrefix(params.String(), "<"), ";")
			if len(fields) == 3 && strings.HasPrefix(params.String(), "<") {
				button, e1 := strconv.Atoi(fields[0])
				x, e2 := strconv.Atoi(fields[1])
				y, e3 := strconv.Atoi(fields[2])
				if e1 == nil && e2 == nil && e3 == nil && x > 0 && y > 0 {
					switch {
					case b == 'M' && button&64 != 0 && button&1 == 0:
						return keyWheelUp, fields[1] + ";" + fields[2], nil
					case b == 'M' && button&64 != 0 && button&1 != 0:
						return keyWheelDown, fields[1] + ";" + fields[2], nil
					case button&3 == 0 && b == 'm':
						return keyMouseRelease, fields[1] + ";" + fields[2], nil
					case button&3 == 0 && button&32 != 0:
						return keyMouseDrag, fields[1] + ";" + fields[2], nil
					case button&3 == 0 && b == 'M':
						return keyMousePress, fields[1] + ";" + fields[2], nil
					}
				}
			}
		case 'u':
			switch params.String() {
			case "27":
				if c == '[' {
					k = 0x1b
				}
			// CSI-u encodes modifiers as 1 + a bitmask. Caps Lock (64)
			// and Num Lock (128) don't change the shortcut.
			case "13;2": // Original Shift+Enter mapping, including auxiliary editors.
				k = keyNewline
			case "13;66", "13;130", "13;194", // Locked Shift+Enter
				"106;5", "106;69", "106;133", "106;197": // Ctrl+J
				if c == '[' {
					k = keyPromptNewline
				}
			case "13;3":
				k = keyFollowUp
			case "13;5":
				k = keyCtrlEnter
			}
		case '~':
			switch params.String() {
			case "1", "7":
				k = keyHome
			case "4", "8":
				k = keyEnd
			case "3":
				k = keyDelete
			case "5":
				k = keyPageUp
			case "6":
				k = keyPageDown
			case "27;2;13": // xterm modifyOtherKeys Shift+Enter
				k = keyNewline
			case "27;5;13": // xterm modifyOtherKeys Ctrl+Enter
				k = keyCtrlEnter
			case "200":
				return in.bracketedPaste()
			}
		}
		if k != 0 {
			return k, "", nil
		}
		break
	}
	return keyIgnore, "", nil
}

func (in *input) ready(ms int) bool {
	if in.r.Buffered() != 0 {
		return true
	}
	return readyFD(in.fd, ms)
}

func (in *input) bracketedPaste() (key, string, error) {
	const end = "\x1b[201~"
	const limit = 16 * 1024 * 1024
	var text strings.Builder
	matched := 0
	tooLarge := false
	for {
		b, err := in.readByte()
		if err != nil {
			return 0, "", err
		}
		if b == end[matched] {
			matched++
			if matched == len(end) {
				if tooLarge {
					return keyPasteTooLarge, "", nil
				}
				return keyPaste, cleanText(ansi.Strip(text.String())), nil
			}
			continue
		}
		if !tooLarge {
			if text.Len()+matched+1 > limit {
				tooLarge = true
			} else {
				text.WriteString(end[:matched])
				if b != end[0] {
					text.WriteByte(b)
				}
			}
		}
		matched = 0
		if b == end[0] {
			matched = 1
		}
	}
}

// Terminal resize and job-control signals can interrupt a blocking read even
// though the editor should keep running. Retry EINTR at the input boundary.
func (in *input) readRune() (rune, int, error) {
	for {
		r, size, err := in.r.ReadRune()
		if !errors.Is(err, syscall.EINTR) {
			return r, size, err
		}
	}
}

func (in *input) readByte() (byte, error) {
	for {
		b, err := in.r.ReadByte()
		if !errors.Is(err, syscall.EINTR) {
			return b, err
		}
	}
}
