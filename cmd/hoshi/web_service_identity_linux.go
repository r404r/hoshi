package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
)

func isOwnedWebService(state webServiceState) bool {
	if !isWebServiceProcess(state) {
		return false
	}
	root := fmt.Sprintf("/proc/%d", state.PID)
	exe, err := os.Stat(filepath.Join(root, "exe"))
	if err != nil {
		return false
	}
	self, err := os.Stat(webServiceExecutable())
	return err == nil && os.SameFile(exe, self)
}

func isWebServiceProcess(state webServiceState) bool {
	if state.PID <= 0 {
		return false
	}
	root := fmt.Sprintf("/proc/%d", state.PID)
	data, err := os.ReadFile(filepath.Join(root, "cmdline"))
	if err != nil {
		return false
	}
	args := bytes.Split(bytes.TrimSuffix(data, []byte{0}), []byte{0})
	return len(args) == 3 && string(args[1]) == webServiceCommand && string(args[2]) == state.Address
}
