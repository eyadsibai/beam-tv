//go:build linux || darwin

package screen

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/contract/desktop"
)

// Nothing here reaches this computer's own desktop. (contract's own tests check the seal
// itself, for every suite; these check it holds for a home on the pretend desktop.)
// These run first, one at a time, before any other test of the screen (desktop.Gate). The
// first is the decoy session.

// gate is the suite's: newHome lets no test on once a TestSealed_ failed.
var gate desktop.Gate

// sealedHome is a home for a TestSealed_, which runs alone.
func sealedHome(t *testing.T) *desktop.Home {
	t.Helper()
	gate.Prove(t)
	return desktop.NewHome(t)
}

func TestSealed_TheSessionAroundItIsNeverReached(t *testing.T) {
	gate.Prove(t)
	desktop.NeverReached(t)
}

func TestSealed_AHomeIs(t *testing.T) {
	h := sealedHome(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	self, _ = filepath.EvalSymlinks(self)
	for _, name := range desktop.Names { // each is the stand-in, by what it is and not only where
		if got, _ := filepath.EvalSymlinks(h.Path("bin", name)); got != self {
			t.Errorf("%s on the PATH is %s, not the stand-in", name, got)
		}
	}
	h.Screen("status").Want(0, "screen:  off\n", "")
}

func TestSealed_AnythingThatLeadsOutIsRefused(t *testing.T) {
	h := sealedHome(t)
	for _, c := range []struct {
		name  string
		spoil func(h *desktop.Home) *desktop.Home
		says  string
	}{
		{"the PATH and the real one", func(h *desktop.Home) *desktop.Home {
			return h.With("PATH=" + h.Path("bin") + ":" + os.Getenv("PATH"))
		}, "PATH is"},
		{"the PATH and the current folder", func(h *desktop.Home) *desktop.Home { return h.With("PATH=" + h.Path("bin") + ":") }, "PATH is"},
		{"no runtime folder", func(h *desktop.Home) *desktop.Home { return h.Without("XDG_RUNTIME_DIR") }, "XDG_RUNTIME_DIR"},
		{"the session's own", func(h *desktop.Home) *desktop.Home { return h.With("XDG_RUNTIME_DIR=/run/user/1000") }, "XDG_RUNTIME_DIR"},
		{"no HOME", func(h *desktop.Home) *desktop.Home { return h.Without("HOME") }, "HOME"},
		{"another HOME", func(h *desktop.Home) *desktop.Home { return h.With("HOME=/run/user/1000") }, "HOME"},
		{"another config", func(h *desktop.Home) *desktop.Home { return h.With("XDG_CONFIG_HOME=/run/user/1000") }, "XDG_CONFIG_HOME"},
		{"no config", func(h *desktop.Home) *desktop.Home { return h.Without("XDG_CONFIG_HOME") }, "XDG_CONFIG_HOME"},
		{"PipeWire's", func(h *desktop.Home) *desktop.Home { return h.With("PIPEWIRE_RUNTIME_DIR=/run/user/1000") }, "PIPEWIRE_RUNTIME_DIR"},
		{"PulseAudio's", func(h *desktop.Home) *desktop.Home { return h.With("PULSE_RUNTIME_PATH=/run/user/1000") }, "PULSE_RUNTIME_PATH"},
		{"another pretend desktop", func(h *desktop.Home) *desktop.Home { return h.With("SCREEN_DESKTOP=/run/user/1000") }, "SCREEN_DESKTOP"},
		{"a real Hyprland", func(h *desktop.Home) *desktop.Home {
			return h.With("HYPRLAND_INSTANCE_SIGNATURE=59f9f2688ac508a0584d1462151195a6c4992f99_17")
		}, "HYPRLAND_INSTANCE_SIGNATURE"},
	} {
		t.Run(c.name, func(t *testing.T) {
			refused(t, h, c.spoil(h), c.says)
		})
	}
	for _, name := range []string{"DBUS_SESSION_BUS_ADDRESS", "DBUS_SYSTEM_BUS_ADDRESS"} {
		here := "unix:path=" + h.Path("run", "bus")
		for _, value := range []string{"", "unix:path=/run/user/1000/bus", here + ";unix:path=/run/user/1000/bus",
			here + "/%2e%2e/%2e%2e/bus"} {
			t.Run(name+"="+value, func(t *testing.T) { refused(t, h, h.With(name+"="+value), name) })
		}
		t.Run("no "+name, func(t *testing.T) { refused(t, h, h.Without(name), name) })
	}
	for _, name := range []string{"WAYLAND_DISPLAY", "DISPLAY", "PULSE_SERVER", "PIPEWIRE_REMOTE", "BASH_ENV", "ENV"} {
		t.Run(name, func(t *testing.T) { refused(t, h, h.With(name+"=wayland-1"), name) })
	}
}

// refused fails the test unless each way of running a screen command is refused, saying says,
// and none ran.
func refused(t *testing.T, h, bad *desktop.Home, says string) {
	t.Helper()
	for way, run := range map[string]func(h *desktop.Home){
		"tv-screen":      func(h *desktop.Home) { h.Screen("on") },
		"tv-screen, run": func(h *desktop.Home) { h.Program("tv-screen", "on").Wait() },
		"beam screen":    func(h *desktop.Home) { h.Beam("screen", "on") },
	} {
		if said := bad.Failures(run); !strings.Contains(said, "wasn't run") || !strings.Contains(said, says) {
			t.Errorf("%s said %q, want %q", way, said, says)
		}
	}
	if runs := h.Lines("runs"); len(runs) > 0 {
		t.Errorf("the desktop was reached: %q", runs)
	}
}

// A run is checked before it starts, whichever way it's started: none reaches the desktop.
func TestSealed_ARunIsCheckedFirst(t *testing.T) {
	h := sealedHome(t)
	bad := h.With("XDG_RUNTIME_DIR=/run/user/1000")
	for way, run := range map[string]func(h *desktop.Home){
		"run":     func(h *desktop.Home) { h.Screen("on") },
		"started": func(h *desktop.Home) { h.Program("tv-screen", "on") },
	} {
		if said := bad.Failures(run); !strings.Contains(said, "wasn't run") {
			t.Errorf("%s: said %q", way, said)
		}
	}
	if runs := h.Lines("runs"); len(runs) > 0 {
		t.Errorf("the desktop was reached: %q", runs)
	}
}

// A real program put in place of a stand-in is refused.
func TestSealed_ARealProgramOnItsPathIsRefused(t *testing.T) {
	h := sealedHome(t)
	outside := t.TempDir()
	for _, name := range []string{"hyprctl", "systemctl", "wpctl"} {
		real := filepath.Join(outside, name)
		if err := os.WriteFile(real, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		os.Remove(h.Path("bin", name))
		if err := os.Symlink(real, h.Path("bin", name)); err != nil {
			t.Fatal(err)
		}
		if said := h.Failures(func(h *desktop.Home) { h.Screen("on") }); !strings.Contains(said, name+" on the PATH is "+real) {
			t.Errorf("%s: said %q", name, said)
		}
		os.Remove(h.Path("bin", name))
		if name != "wpctl" {
			h.Install(name)
		}
	}
}

// unsealed has TestSealed_NotPlantedBroken fail: in the run TestGate_AFocusedRunIsSealedFirst
// starts, and so in the one that starts, alone.
const unsealed = "RIMOKON_CONTRACT_PLANT_UNSEALED"

func TestSealed_NotPlantedBroken(t *testing.T) {
	gate.Prove(t)
	if os.Getenv(unsealed) != "" {
		t.Fatal("planted: a seal that doesn't hold")
	}
}

// A run that leaves out the TestSealed_ tests (go test -run, focused on one test) still runs
// no screen command before they have passed: here one of them fails.
func TestGate_AFocusedRunIsSealedFirst(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the wireless screen is Linux only")
	}
	said, err := contract.Alone("^TestGate_Focused$", unsealed+"=1")
	if err == nil || !strings.Contains(said, "the TestSealed_ tests failed") || !strings.Contains(said, "planted") {
		t.Errorf("a focused run, with a seal that doesn't hold: %v\n%s", err, said)
	}
}

// TestGate_Focused is the focused run of TestGate_AFocusedRunIsSealedFirst.
func TestGate_Focused(t *testing.T) {
	if os.Getenv(unsealed) == "" {
		t.Skip("TestGate_AFocusedRunIsSealedFirst runs it")
	}
	newHome(t).Screen("status").Want(0, "screen:  off\n", "")
}

// Sunshine's stand-in won't write a log outside the home.
func TestSealed_SunshinesStandInWritesNoLogOutside(t *testing.T) {
	h := sealedHome(t)
	log := filepath.Join(t.TempDir(), "log")
	if err := os.WriteFile(log, []byte("someone's\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(h.Sun, "x.conf")
	h.File("config/sunshine/x.conf", "log_path = "+log+"\n", 0o600)
	r := h.Run("systemd-run", "--user", "sunshine", conf)
	if b, _ := os.ReadFile(log); r.Code != 1 || string(b) != "someone's\n" {
		t.Errorf("exit %d, the log outside has %q", r.Code, b)
	}
	if h.SunshineRuns() {
		t.Error("Sunshine runs")
	}
}
