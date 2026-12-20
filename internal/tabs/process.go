package tabs

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	cvt "charm.land/cvt"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/xpty"
	"github.com/muesli/cancelreader"

	"github.com/iamcheyan/hoshi/internal/subprocess"
)

var ErrExited = errors.New("tab process exited")

type Session struct {
	mu        sync.Mutex
	inputMu   sync.Mutex
	Cmd       *exec.Cmd
	PTY       xpty.Pty
	Screen    *cvt.SafeEmulator
	Done      chan error
	waitDone  chan struct{}
	readDone  chan struct{}
	inputDone chan struct{}
	cancel    context.CancelFunc
	exitErr   error
	closeOnce sync.Once
	closed    chan struct{}
	reader    cancelreader.CancelReader

	renderMu    sync.Mutex
	renderCache string
	renderValid bool
	renderDirty bool
	renderWake  chan<- struct{}
	clipboardMu sync.Mutex
	clipboard   []byte

	// EncodeEscape opts in for children known to understand CSI 27 u.
	EncodeEscape bool
}

func Start(parent context.Context, executable string, args []string, cwd string, env []string, width, height int) (*Session, error) {
	if width < 1 || height < 1 {
		return nil, errors.New("invalid terminal size")
	}
	p, err := xpty.NewPty(width, height)
	if err != nil {
		return nil, fmt.Errorf("create terminal: %w", err)
	}
	var reader cancelreader.CancelReader
	if unixPTY, ok := p.(interface{ Master() *os.File }); ok {
		reader, err = cancelreader.NewReader(unixPTY.Master())
		if err != nil {
			_ = p.Close()
			return nil, fmt.Errorf("create terminal reader: %w", err)
		}
	}
	ctx, cancel := context.WithCancel(parent)
	cmd := exec.CommandContext(ctx, executable, args...)
	process := configureTabProcess(cmd)
	cmd.Dir = cwd
	// Only the host-supplied values below belong to this tab.
	cmd.Env = append(subprocess.Environment(cmd.Environ()), "TERM=xterm-256color")
	cmd.Env = append(cmd.Env, env...)
	if err = p.Start(cmd); err != nil {
		cancel()
		if reader != nil {
			_ = reader.Close()
		}
		_ = p.Close()
		return nil, fmt.Errorf("start tab process: %w", err)
	}
	process.start()
	// The parent's duplicate slave keeps reads alive after the child exits.
	// UnixPty exposes it, while other PTY implementations need no action.
	if unixPTY, ok := p.(interface{ Slave() *os.File }); ok {
		_ = unixPTY.Slave().Close()
	}
	s := &Session{
		Cmd:       cmd,
		PTY:       p,
		Screen:    cvt.NewSafeEmulator(width, height),
		Done:      make(chan error, 1),
		waitDone:  make(chan struct{}),
		readDone:  make(chan struct{}),
		inputDone: make(chan struct{}),
		cancel:    cancel,
		closed:    make(chan struct{}),
		reader:    reader,
	}
	s.Screen.RegisterOscHandler(52, func(data []byte) bool {
		if !safeOSC52(data) {
			return false
		}
		s.clipboardMu.Lock()
		s.clipboard = append(s.clipboard[:0], []byte("\x1b]")...)
		s.clipboard = append(s.clipboard, data...)
		s.clipboard = append(s.clipboard, '\x07')
		s.clipboardMu.Unlock()
		return true
	})
	go s.readLoop()
	go s.inputLoop()
	go func() {
		defer close(s.waitDone)
		e := xpty.WaitProcess(ctx, cmd)
		process.finish()
		s.mu.Lock()
		s.exitErr = e
		s.mu.Unlock()
		// Drain final child output before closing the emulator. Descendants can
		// retain the slave, so bound the wait and leave Close responsive.
		timer := time.NewTimer(250 * time.Millisecond)
		select {
		case <-s.readDone:
		case <-s.closed:
		case <-timer.C:
		}
		timer.Stop()
		s.closeIO()
		<-s.readDone
		s.Done <- e
		close(s.Done)
	}()
	return s, nil
}

func (s *Session) closeIO() {
	s.closeOnce.Do(func() {
		s.cancel()
		close(s.closed)
		_ = s.Screen.Close()
		if s.reader != nil {
			s.reader.Cancel()
			<-s.readDone
			_ = s.reader.Close()
		}
		_ = s.PTY.Close()
	})
}

func (s *Session) inputLoop() {
	defer close(s.inputDone)
	buf := make([]byte, 4096)
	for {
		n, err := s.Screen.Read(buf)
		if n > 0 {
			if writeErr := s.WriteInput(buf[:n]); writeErr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func (s *Session) readLoop() {
	defer close(s.readDone)
	buf := make([]byte, 32*1024)
	for {
		n, err := 0, error(nil)
		if s.reader != nil {
			n, err = s.reader.Read(buf)
		} else {
			n, err = s.PTY.Read(buf)
		}
		if n > 0 {
			if _, writeErr := s.Screen.Write(buf[:n]); writeErr != nil {
				return
			}
			s.invalidateRender()
		}
		if err != nil {
			return
		}
	}
}

func (s *Session) Resize(width, height int) error {
	if width < 1 || height < 1 {
		return errors.New("invalid terminal size")
	}
	select {
	case <-s.closed:
		return ErrExited
	default:
	}
	if err := s.PTY.Resize(width, height); err != nil {
		select {
		case <-s.closed:
			return ErrExited
		default:
		}
		return err
	}
	s.Screen.Resize(width, height)
	s.invalidateRender()
	return nil
}

func (s *Session) invalidateRender() {
	s.renderMu.Lock()
	defer s.renderMu.Unlock()
	s.renderDirty = true
	select {
	case s.renderWake <- struct{}{}:
	default:
	}
}

func (s *Session) watchRender(wake chan<- struct{}) {
	s.renderMu.Lock()
	s.renderWake = wake
	s.renderMu.Unlock()
}

func (s *Session) WriteInput(data []byte) error {
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	select {
	case <-s.closed:
		return ErrExited
	default:
	}
	_, err := s.PTY.Write(data)
	if err != nil {
		select {
		case <-s.closed:
			return ErrExited
		default:
		}
	}
	return err
}

func (s *Session) SendKey(key uv.KeyEvent) { s.Screen.SendKey(key) }
func (s *Session) SendText(text string)    { s.Screen.SendText(text) }
func (s *Session) Draw(scr uv.Screen, area uv.Rectangle) {
	s.Screen.Draw(scr, area)
}
func (s *Session) Render() string { return s.Screen.Render() }

// render caches the host's screen snapshot until PTY output or a resize arrives.
func (s *Session) render() string {
	// Screens supplied directly by callers can be mutated outside readLoop.
	if s.closed == nil {
		return s.Screen.Render()
	}
	s.renderMu.Lock()
	defer s.renderMu.Unlock()
	if !s.renderValid || s.renderDirty {
		s.renderCache = s.Screen.Render()
		s.renderValid = true
		s.renderDirty = false
	}
	return s.renderCache
}
func (s *Session) takeClipboard() []byte {
	s.clipboardMu.Lock()
	defer s.clipboardMu.Unlock()
	clipboard := append([]byte(nil), s.clipboard...)
	s.clipboard = nil
	return clipboard
}
func safeOSC52(data []byte) bool {
	parts := strings.SplitN(string(data), ";", 3)
	if len(parts) != 3 || parts[0] != "52" || len(parts[2]) > 1024*1024 {
		return false
	}
	for _, r := range parts[1] {
		if !strings.ContainsRune("cps01234567", r) {
			return false
		}
	}
	_, err := base64.StdEncoding.DecodeString(parts[2])
	return err == nil && !strings.ContainsAny(parts[2], "\r\n")
}
func (s *Session) AltScreen() bool { return s.Screen.IsAltScreen() }
func (s *Session) ExitError() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exitErr
}

func (s *Session) Close() error {
	// Cancellation must precede PTY hangup so the child can clean up tools.
	s.cancel()
	<-s.readDone
	<-s.inputDone
	<-s.waitDone
	return nil
}
