package caster

import (
	"encoding/binary"
	"encoding/hex"
	"net/netip"
	"os"
	"strconv"
	"strings"
)

// portHolders looks the listening sockets up in /proc/net, then for the processes that have
// them: those in the way of this address, or with none given all that have the port.
func portHolders(address string, port int) (found []holder) {
	sockets := map[string]bool{}
	for _, table := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		data, _ := os.ReadFile(table)
		for _, line := range strings.Split(string(data), "\n") {
			f := strings.Fields(line) // sl local_address rem_address st ... inode
			if len(f) < 10 || f[3] != "0A" {
				continue
			}
			at, p, _ := strings.Cut(f[1], ":")
			if n, err := strconv.ParseInt(p, 16, 32); err == nil && int(n) == port && inTheWay(procAddress(at), address) {
				sockets["socket:["+f[9]+"]"] = true
			}
		}
	}
	if len(sockets) == 0 {
		return nil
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
					found = append(found, holder{name, pid})
				}
				break
			}
		}
	}
	return found
}

// procAddress is an address as /proc/net has it: each four bytes of it are a number in the
// computer's own order.
func procAddress(text string) string {
	b, err := hex.DecodeString(text)
	if err != nil || len(b)%4 != 0 {
		return ""
	}
	for i := 0; i < len(b); i += 4 {
		binary.BigEndian.PutUint32(b[i:], binary.NativeEndian.Uint32(b[i:]))
	}
	a, _ := netip.AddrFromSlice(b)
	return a.String()
}
