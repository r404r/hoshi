//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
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
		if _, err := subprocess.Command("systemctl", "--user", "disable", "--now", "hoshi-webchat.service").CombinedOutput(); err != nil {
			var pathErr *os.PathError
			if !errors.As(err, &pathErr) {
				// Removing the unit still makes the disabled state effective when
				// the user manager is not currently running.
			}
		}
		if err := os.Remove(unitPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		_, _ = subprocess.Command("systemctl", "--user", "daemon-reload").CombinedOutput()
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
	if output, err := subprocess.Command("systemctl", "--user", "daemon-reload").CombinedOutput(); err != nil {
		return fmt.Errorf("systemd user manager unavailable: %s", output)
	}
	if output, err := subprocess.Command("systemctl", "--user", "enable", "--now", "hoshi-webchat.service").CombinedOutput(); err != nil {
		return fmt.Errorf("could not enable WebChat autostart: %s", output)
	}
	return nil
}
