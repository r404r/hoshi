//go:build !linux && !windows

package main

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func isOwnedWebService(state webServiceState) bool {
	if !isWebServiceProcess(state) {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	data, err := exec.CommandContext(ctx, "ps", "-p", strconv.Itoa(state.PID), "-o", "command=").Output()
	expected := webServiceExecutable() + " " + webServiceCommand + " " + state.Address
	return err == nil && strings.TrimSpace(string(data)) == expected
}

func isWebServiceProcess(state webServiceState) bool {
	if state.PID <= 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	data, err := exec.CommandContext(ctx, "ps", "-p", strconv.Itoa(state.PID), "-o", "command=").Output()
	suffix := " " + webServiceCommand + " " + state.Address
	return err == nil && strings.HasSuffix(strings.TrimSpace(string(data)), suffix)
}
