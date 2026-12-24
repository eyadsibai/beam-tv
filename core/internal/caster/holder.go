package caster

import (
	"net/netip"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// holder is the program that listens on a TCP port, as far as this user may know: ("", 0)
// when it's another user's, or can't be told.
type holder struct {
	name string
	pid  int
}

// portHolder is one program that's in the way of this address on this port, or none.
func portHolder(address string, port int) holder {
	for _, h := range portHolders(address, port) {
		return h
	}
	return holder{}
}

// programName is what a person would call the program with this command line: a script by its
// own name, not its interpreter's ("python3 -B /usr/bin/cast daemon" is cast). Nothing else of
// the command line is said: it may hold a file's name or a link.
func programName(args []string) string {
	if len(args) == 0 || args[0] == "" {
		return ""
	}
	name := filepath.Base(args[0])
	interpreter := strings.TrimRight(name, "0123456789.")
	// The macOS Python framework launcher sets argv[0] to the bundle executable.
	if strings.HasSuffix(args[0], "/Python.app/Contents/MacOS/Python") {
		interpreter = "python"
	}
	if slices.Contains([]string{"python", "bash", "sh", "node", "perl", "ruby"}, interpreter) {
		for i := 1; i < len(args); i++ {
			switch a := args[i]; {
			case a == "-c" || a == "-m" || a == "-e":
				return name
			case !strings.HasPrefix(a, "-"):
				return filepath.Base(a)
			}
		}
	}
	return name
}

// lsofPIDs are the processes in lsof's answer (-Fpn) that are in the way of this address: a line
// p<pid> for each, then one n<address>:<port> for each of its sockets.
func lsofPIDs(out, address string) (pids []int) {
	pid := 0
	for _, line := range strings.Split(out, "\n") {
		if n, is := strings.CutPrefix(line, "p"); is {
			pid, _ = strconv.Atoi(n)
		} else if at, is := strings.CutPrefix(line, "n"); is && pid > 0 {
			if i := strings.LastIndexByte(at, ':'); i >= 0 && inTheWay(at[:i], address) {
				pids = append(pids, pid)
				pid = 0
			}
		}
	}
	return pids
}

// inTheWay says whether a program that listens at one address keeps another from listening at
// wanted, on the same port; "" is any. An address that can't be read counts as in the way.
func inTheWay(listens, wanted string) bool {
	a, err := netip.ParseAddr(strings.Trim(listens, "[]"))
	b, err2 := netip.ParseAddr(wanted)
	if err != nil || err2 != nil {
		return true
	}
	a, b = a.Unmap().WithZone(""), b.Unmap().WithZone("")
	return a == b || a.IsUnspecified() && (a.Is6() || b.Is4())
}

func (h holder) String() string { return h.name + " (process " + strconv.Itoa(h.pid) + ")" }
