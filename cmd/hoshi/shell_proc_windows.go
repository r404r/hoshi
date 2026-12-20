//go:build windows

package main

import (
	"os/exec"
	"strconv"

	"github.com/iamcheyan/hoshi/internal/subprocess"
)

func configureShellCommand(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		// Terminate the process tree so child commands spawned by cmd /C do not leak.
		kill := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid))
		subprocess.Isolate(kill)
		if err := kill.Run(); err == nil {
			return nil
		}
		return cmd.Process.Kill()
	}
}
