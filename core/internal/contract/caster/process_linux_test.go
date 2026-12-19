//go:build linux

package caster

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

func (f *fixture) processCommands() map[int][]byte {
	out := map[int][]byte{}
	procs, _ := filepath.Glob("/proc/[0-9]*")
	for _, p := range procs {
		pid, err := strconv.Atoi(filepath.Base(p))
		if err != nil {
			continue
		}
		env, err := os.ReadFile(filepath.Join(p, "environ"))
		if err != nil || !bytes.Contains(append([]byte{0}, env...), []byte("\x00HOME="+f.Dir+"\x00")) {
			continue
		}
		cmd, err := os.ReadFile(filepath.Join(p, "cmdline"))
		if err == nil {
			out[pid] = cmd
		}
	}
	return out
}

func (f *fixture) ownedDaemons() map[int]bool {
	out := map[int]bool{}
	for pid, cmd := range f.processCommands() {
		if bytes.Equal(cmd, []byte("cast\x00daemon\x00")) {
			out[pid] = true
		}
	}
	return out
}

func alive(pid int) bool {
	if pid <= 0 || syscall.Kill(pid, 0) != nil {
		return false
	}
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	i := bytes.LastIndexByte(b, ')')
	if i < 0 {
		return false
	}
	fields := strings.Fields(string(b[i+1:]))
	return len(fields) > 0 && fields[0] != "Z" && fields[0] != "X"
}

func TestPrivateStdinLinkNotInProcessArguments(t *testing.T) {
	f := newFixture(t)
	link := "https://example.invalid/v?token=s3cret"
	f.setPlan(object{"hold": []string{"yt-dlp"}, "link": object{"fails": "ERROR: no"}})
	f.Input(link+"\n").Run("cast", "play", "--stdin").Want(0, "", "")
	f.Until("yt-dlp to run", func() bool { return exists(f.Path("tools/held-yt-dlp")) })
	seen := false
	for _, cmd := range f.processCommands() {
		seen = seen || bytes.Contains(cmd, []byte("yt-dlp"))
		if bytes.Contains(cmd, []byte("s3cret")) {
			t.Error("fixture token on a process command line")
		}
	}
	if !seen {
		t.Error("no yt-dlp process")
	}
	f.File("tools/go-yt-dlp", "", 0o600)
	f.until(object{"state": "error", "message": "no"})
}
