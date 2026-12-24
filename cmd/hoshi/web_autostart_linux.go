//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/iamcheyan/hoshi/internal/store"
	"github.com/iamcheyan/hoshi/internal/subprocess"
)

func setWebServiceAutostart(_ store.Settings, enabled bool) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	unitDir := filepath.Join(home, ".config", "systemd", "user")
	unitPath := filepath.Join(unitDir, "hoshi-webchat.service")
	if !enabled {
		disable := exec.Command("systemctl", "--user", "disable", "--now", "hoshi-webchat.service")
		subprocess.Isolate(disable)
		if _, err := disable.CombinedOutput(); err != nil {
			var pathErr *os.PathError
			if !errors.As(err, &pathErr) {
				// Removing the unit still makes the disabled state effective when
				// the user manager is not currently running.
			}
		}
		if err := os.Remove(unitPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		reload := exec.Command("systemctl", "--user", "daemon-reload")
		subprocess.Isolate(reload)
		_, _ = reload.CombinedOutput()
		return nil
	}
	executable := webServiceExecutable()
	if executable == "" {
		return errors.New("cannot determine Hoshi executable for autostart")
	}
	if err := os.MkdirAll(unitDir, 0700); err != nil {
		return err
	}
	unit := fmt.Sprintf(`[Unit]
Description=Hoshi WebChat
After=default.target

[Service]
ExecStart=%s %s
Restart=on-failure
RestartSec=2

[Install]
WantedBy=default.target
`, executable, webServiceAutostartCommand)
	if err := os.WriteFile(unitPath, []byte(unit), 0600); err != nil {
		return err
	}
	refresh := exec.Command("systemctl", "--user", "daemon-reload")
	subprocess.Isolate(refresh)
	if output, err := refresh.CombinedOutput(); err != nil {
		return fmt.Errorf("systemd user manager unavailable: %s", output)
	}
	enable := exec.Command("systemctl", "--user", "enable", "--now", "hoshi-webchat.service")
	subprocess.Isolate(enable)
	if output, err := enable.CombinedOutput(); err != nil {
		return fmt.Errorf("could not enable WebChat autostart: %s", output)
	}
	return nil
}
