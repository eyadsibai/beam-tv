//go:build linux

package mcp

import (
	"encoding/binary"
	"os"
	"syscall"
	"testing"
)

// The bare MCP server delegates settings to its beam children. Protocol-only
// requests must not read settings, even in a long-lived server.
func TestProtocolRequestsDoNotRereadSettings(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.ConfigTOML("default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '127.0.0.9'\n")
	c := f.client()
	path := f.Path("config/beam/config.toml")
	fd, err := syscall.InotifyInit1(syscall.IN_NONBLOCK | syscall.IN_CLOEXEC)
	must(t, err)
	t.Cleanup(func() { must(t, syscall.Close(fd)) })
	_, err = syscall.InotifyAddWatch(fd, path, syscall.IN_OPEN|syscall.IN_ACCESS|syscall.IN_CLOSE_NOWRITE|syscall.IN_MOVE_SELF|syscall.IN_DELETE_SELF)
	must(t, err)

	// Reading the exact watched file proves the kernel reports opens and accesses.
	_, err = os.ReadFile(path)
	must(t, err)
	if opens, accesses := settingsActivity(t, fd); opens != 1 || accesses == 0 {
		t.Fatalf("watcher probe saw %d opens and %d accesses, want one open and at least one access", opens, accesses)
	}

	for range 8 {
		c.ping()
		c.result("tools/list", nil)
	}
	c.p.CloseInput()
	if r := c.p.Wait(); r.Code != 0 {
		t.Fatalf("mcp did not exit on EOF: %d, stderr %q", r.Code, r.Err)
	}
	if opens, accesses := settingsActivity(t, fd); opens != 0 || accesses != 0 {
		t.Errorf("protocol-only MCP session read settings: %d opens and %d accesses, want zero", opens, accesses)
	}
	same(t, f.calls(), nil)
}

// Open and close events alternate, so successive opens aren't coalesced.
// Access events also detect reads through an already-open descriptor. A
// nonblocking drain after the replies and process exit needs no sleeps.
// Overflow or an invalidated watch must never pass as zero.
func settingsActivity(t *testing.T, fd int) (opens, accesses int) {
	t.Helper()
	var buf [4096]byte
	for {
		n, err := syscall.Read(fd, buf[:])
		if err == syscall.EINTR {
			continue
		}
		if err == syscall.EAGAIN {
			return opens, accesses
		}
		must(t, err)
		if n == 0 || n%syscall.SizeofInotifyEvent != 0 {
			t.Fatal("inotify closed or returned a truncated event")
		}
		for data := buf[:n]; len(data) > 0; data = data[syscall.SizeofInotifyEvent:] {
			mask := binary.NativeEndian.Uint32(data[4:8])
			if binary.NativeEndian.Uint32(data[12:16]) != 0 {
				t.Fatal("unexpected directory event on the settings-file watch")
			}
			if mask&(syscall.IN_Q_OVERFLOW|syscall.IN_IGNORED|syscall.IN_MOVE_SELF|syscall.IN_DELETE_SELF) != 0 {
				t.Fatalf("settings watch invalidated or overflowed: %#x", mask)
			}
			if mask&syscall.IN_OPEN != 0 {
				opens++
			}
			if mask&syscall.IN_ACCESS != 0 {
				accesses++
			}
		}
	}
}
