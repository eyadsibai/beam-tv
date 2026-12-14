package caster

import (
	"os"
	"strconv"
	"strings"
)

// portHolder looks the listening socket up in /proc/net, then for the process that has it.
func portHolder(port int) holder {
	sockets := map[string]bool{}
	for _, table := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		data, _ := os.ReadFile(table)
		for _, line := range strings.Split(string(data), "\n") {
			f := strings.Fields(line) // sl local_address rem_address st ... inode
			if len(f) < 10 || f[3] != "0A" {
				continue
			}
			_, p, _ := strings.Cut(f[1], ":")
			if n, err := strconv.ParseInt(p, 16, 32); err == nil && int(n) == port {
				sockets["socket:["+f[9]+"]"] = true
			}
		}
	}
	if len(sockets) == 0 {
		return holder{}
	}
	procs, _ := os.ReadDir("/proc")
	for _, p := range procs {
		pid, err := strconv.Atoi(p.Name())
		if err != nil {
			continue
		}
		dir := "/proc/" + p.Name()
		fds, _ := os.ReadDir(dir + "/fd") // another user's can't be read
		for _, fd := range fds {
			if to, err := os.Readlink(dir + "/fd/" + fd.Name()); err == nil && sockets[to] {
				line, _ := os.ReadFile(dir + "/cmdline")
				if name := programName(strings.Split(strings.TrimRight(string(line), "\x00"), "\x00")); name != "" {
					return holder{name, pid}
				}
			}
		}
	}
	return holder{}
}
