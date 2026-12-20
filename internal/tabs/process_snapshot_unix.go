//go:build unix && !linux

package tabs

import (
	"os/exec"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/iamcheyan/hoshi/internal/subprocess"
)

func killTabProcess(proc tabProcessInfo) {
	for _, current := range tabProcessSnapshot() {
		if current.pid == proc.pid && current.birth == proc.birth {
			_ = unix.Kill(proc.pid, unix.SIGKILL)
			return
		}
	}
}

func tabProcessSnapshot() []tabProcessInfo {
	cmd := exec.Command("ps", "-axo", "pid=,ppid=,lstart=")
	subprocess.Isolate(cmd)
	output, err := cmd.Output()
	if err != nil {
		return nil
	}
	var processes []tabProcessInfo
	for _, line := range strings.Split(string(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 7 {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil {
			continue
		}
		parent, err := strconv.Atoi(fields[1])
		if err != nil {
			continue
		}
		session, err := unix.Getsid(pid)
		if err != nil {
			continue
		}
		processes = append(processes, tabProcessInfo{pid: pid, parent: parent, session: session, birth: strings.Join(fields[2:], " ")})
	}
	return processes
}
