//go:build !linux && !windows

package main

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/iamcheyan/hoshi/internal/subprocess"
)

func isOwnedWebService(state webServiceState) bool {
	if !isWebServiceProcess(state) {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ps", "-p", strconv.Itoa(state.PID), "-o", "command=")
	subprocess.Isolate(cmd)
	data, err := cmd.Output()
	expected := webServiceExecutable() + " " + webServiceCommand + " " + state.Address
	return err == nil && strings.TrimSpace(string(data)) == expected
}

func isWebServiceProcess(state webServiceState) bool {
	if state.PID <= 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	query := exec.CommandContext(ctx, "ps", "-p", strconv.Itoa(state.PID), "-o", "command=")
	subprocess.Isolate(query)
	data, err := query.Output()
	suffix := " " + webServiceCommand + " " + state.Address
	return err == nil && strings.HasSuffix(strings.TrimSpace(string(data)), suffix)
}
