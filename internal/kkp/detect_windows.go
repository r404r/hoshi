package kkp

import (
	"os"

	"golang.org/x/sys/windows"
)

// Detect runs after MakeRaw. Never negotiate through a virtual child PTY,
// redirected stream, or a console without VT processing already enabled.
func Detect(in, out *os.File) *Session {
	if in != os.Stdin || out != os.Stdout || !probeEnvironment() {
		return nil
	}
	var i, o uint32
	if windows.GetConsoleMode(windows.Handle(in.Fd()), &i) != nil ||
		i&windows.ENABLE_VIRTUAL_TERMINAL_INPUT == 0 ||
		i&(windows.ENABLE_LINE_INPUT|windows.ENABLE_ECHO_INPUT|windows.ENABLE_PROCESSED_INPUT) != 0 ||
		windows.GetConsoleMode(windows.Handle(out.Fd()), &o) != nil ||
		o&windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING == 0 || o&windows.ENABLE_PROCESSED_OUTPUT == 0 {
		return nil
	}
	return New(out)
}

// Terminal markers allow a probe, not a presumption of protocol support.
func probeEnvironment() bool {
	return (os.Getenv("WT_SESSION") != "" || os.Getenv("TERM_PROGRAM") == "tern") &&
		os.Getenv("HOSHI_TAB_CHILD") != "1" && os.Getenv("TERM") != "dumb" &&
		os.Getenv("SSH_CONNECTION") == "" && os.Getenv("TMUX") == ""
}
