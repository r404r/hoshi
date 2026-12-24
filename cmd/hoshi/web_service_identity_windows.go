package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/iamcheyan/hoshi/internal/subprocess"
)

func isOwnedWebService(state webServiceState) bool {
	process, ok := webServiceProcessInfo(state)
	if !ok {
		return false
	}
	actual, err := os.Stat(process.ExecutablePath)
	if err != nil {
		return false
	}
	expected, err := os.Stat(webServiceExecutable())
	return err == nil && os.SameFile(actual, expected)
}

func isWebServiceProcess(state webServiceState) bool {
	_, ok := webServiceProcessInfo(state)
	return ok
}

func webServiceProcessInfo(state webServiceState) (struct{ ExecutablePath, CommandLine string }, bool) {
	if state.PID <= 0 {
		return struct{ ExecutablePath, CommandLine string }{}, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	script := fmt.Sprintf("Get-CimInstance Win32_Process -Filter 'ProcessId = %d' | Select-Object ExecutablePath,CommandLine | ConvertTo-Json -Compress", state.PID)
	query := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
	subprocess.Isolate(query)
	data, err := query.Output()
	if err != nil {
		return struct{ ExecutablePath, CommandLine string }{}, false
	}
	var process struct{ ExecutablePath, CommandLine string }
	if json.Unmarshal(data, &process) != nil {
		return struct{ ExecutablePath, CommandLine string }{}, false
	}
	suffix := " " + webServiceCommand + " " + state.Address
	return process, strings.HasSuffix(process.CommandLine, suffix)
}
