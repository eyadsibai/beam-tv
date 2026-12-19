//go:build darwin

package caster

import (
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

func (f *fixture) ownedDaemons() map[int]bool {
	out := map[int]bool{}
	b, err := exec.Command("/bin/ps", "-axwwE", "-o", "pid=", "-o", "args=").Output()
	if err != nil {
		f.t.Errorf("list fixture processes: %v", err)
		return out
	}
	for line := range strings.Lines(string(b)) {
		fields := strings.Fields(line)
		if len(fields) < 4 || fields[1] != "cast" || fields[2] != "daemon" {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil {
			continue
		}
		for _, field := range fields[3:] {
			if field == "HOME="+f.Dir {
				out[pid] = true
				break
			}
		}
	}
	return out
}

func alive(pid int) bool { return pid > 0 && syscall.Kill(pid, 0) == nil }
