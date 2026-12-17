package desktop

import (
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// What every suite on the pretend desktop runs first: its TestSealed_ tests, one at a time,
// before its other tests, which are parallel and wait for them. If one fails, no other test
// of the suite runs a screen command, as nothing else matters then. The first is the decoy
// session (NeverReached). A run that may have left some out (go test -run or -skip) runs
// them all again first, as a run of their own.

// Gate shuts once one of a suite's TestSealed_ tests fails.
type Gate struct {
	shut     atomic.Bool
	alone    sync.Once
	unproved string // what the TestSealed_ tests said, run alone, when they failed
}

// Prove is a TestSealed_ test's start: Linux only, and the gate shuts if it fails.
func (g *Gate) Prove(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the wireless screen is Linux only")
	}
	t.Cleanup(func() {
		if t.Failed() {
			g.shut.Store(true)
		}
	})
}

// Pass fails the test, before it runs anything, if the gate is shut. In a run that may have
// left out some of the TestSealed_ tests, the first test to pass runs them all first, alone,
// and the others wait for them.
func (g *Gate) Pass(t testing.TB) {
	t.Helper()
	g.alone.Do(func() {
		if runtime.GOOS != "linux" || !focused() {
			return
		}
		if said, err := contract.Alone("^TestSealed_"); err != nil {
			g.unproved = fmt.Sprintf(", run alone (%v):\n%s", err, said)
			g.shut.Store(true)
		}
	})
	if g.shut.Load() {
		t.Fatal("the TestSealed_ tests failed, so no screen command is run" + g.unproved)
	}
}

// focused is whether go test was told to run only some of the tests.
func focused() bool {
	for _, name := range []string{"test.run", "test.skip"} {
		if f := flag.Lookup(name); f != nil && f.Value.String() != "" {
			return true
		}
	}
	return false
}

// NeverReached is a pretend session around this process: sockets that count who connects, and
// programs first on PATH that note each run. A whole round of commands in a home made inside
// it reaches none of it. (It sets the process's variables: not for a parallel test.)
func NeverReached(t *testing.T) {
	t.Helper()
	root, err := os.MkdirTemp("", "beam-decoy-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	for _, d := range []string{"bin", "pulse", "hypr/decoy"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range Dangerous {
		script := "#!/bin/sh\necho \"" + name + " $*\" >> '" + root + "/reached'\n"
		if err := os.WriteFile(filepath.Join(root, "bin", name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var socks []*net.UnixListener
	for _, path := range []string{"hypr/decoy/.socket.sock", "hypr/decoy/.socket2.sock", "wayland-1", "bus", "pipewire-0", "pulse/native"} {
		l, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(root, path), Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		socks = append(socks, l)
	}
	for k, v := range map[string]string{"PATH": filepath.Join(root, "bin") + ":" + os.Getenv("PATH"), "XDG_RUNTIME_DIR": root,
		"HYPRLAND_INSTANCE_SIGNATURE": "decoy", "WAYLAND_DISPLAY": "wayland-1",
		"DBUS_SESSION_BUS_ADDRESS": "unix:path=" + root + "/bus", "PULSE_SERVER": "unix:" + root + "/pulse/native"} {
		t.Setenv(k, v)
	}
	// (the plain tools are looked up on this PATH too: none of the decoys is one)
	h := NewHome(t)
	for _, args := range [][]string{{"on"}, {"status"}, {"mirror"}, {"audio", "local"}, {"off"}, {"headless", "on"}, {"toggle"},
		{"pair", "--web"}} {
		if r := h.Screen(args...); r.Code != 0 {
			t.Errorf("%s: exit %d, %q", args, r.Code, r.Err)
		}
	}
	h.Beam("screen", "status").Want(0, "screen:  off\n", "")
	if len(h.Lines("acts")) == 0 { // they did run, against the stand-ins
		t.Error("nothing was done to the pretend desktop")
	}
	if b, err := os.ReadFile(filepath.Join(root, "reached")); err == nil {
		t.Errorf("a program outside the home was run: %s", b)
	}
	for _, l := range socks {
		l.SetDeadline(time.Now().Add(10 * time.Millisecond))
		if c, err := l.Accept(); err == nil {
			c.Close()
			t.Errorf("something connected to %s", l.Addr())
		}
	}
}

// Dangerous are what must never be found on a home's PATH, unless it's a stand-in.
var Dangerous = append(append([]string{}, Names...), "hyprland", "Hyprland", "hyprmoncfg", "hyprlock", "wlr-randr",
	"swaymsg", "notify-send", "dbus-send", "busctl", "gdbus", "loginctl", "journalctl", "pw-cli", "pw-link", "pw-metadata",
	"pipewire", "wpctl", "pacmd", "pulseaudio", "moonlight", "omarchy-shell", "sudo", "pkexec", "ufw", "ip", "curl", "adb")
