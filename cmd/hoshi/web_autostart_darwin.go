//go:build darwin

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
	path := filepath.Join(home, "Library", "LaunchAgents", "com.iamcheyan.hoshi.webchat.plist")
	if !enabled {
		bootout := exec.Command("launchctl", "bootout", fmt.Sprintf("gui/%d", os.Getuid()), path)
		subprocess.Isolate(bootout)
		_, _ = bootout.CombinedOutput()
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>com.iamcheyan.hoshi.webchat</string>
<key>ProgramArguments</key><array><string>%s</string><string>%s</string></array>
<key>RunAtLoad</key><true/><key>KeepAlive</key><true/>
</dict></plist>
`, webServiceExecutable(), webServiceAutostartCommand)
	if err := os.WriteFile(path, []byte(plist), 0600); err != nil {
		return err
	}
	stop := exec.Command("launchctl", "bootout", fmt.Sprintf("gui/%d", os.Getuid()), path)
	subprocess.Isolate(stop)
	_, _ = stop.CombinedOutput()
	bootstrap := exec.Command("launchctl", "bootstrap", fmt.Sprintf("gui/%d", os.Getuid()), path)
	subprocess.Isolate(bootstrap)
	if output, err := bootstrap.CombinedOutput(); err != nil {
		return fmt.Errorf("could not enable WebChat autostart: %s", output)
	}
	return nil
}
