//go:build !linux && !darwin

package main

import (
	"errors"

	"github.com/iamcheyan/hoshi/internal/store"
)

func setWebServiceAutostart(_ store.Settings, _ bool) error {
	return errors.New("WebChat autostart is supported on Linux systemd and macOS launchd")
}
