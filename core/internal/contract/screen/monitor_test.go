//go:build linux || darwin

package screen

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract/desktop"
)

// ---------- the virtual monitor: making it, its mode, and finding Hyprland ----------

func TestMonitor_Headless(t *testing.T) {
	h := newHome(t)
	for _, args := range [][]string{{"headless"}, {"headless", "on"}, {"headless", "toggle"}} {
		h.Reset(desktop.OtherTV...)
		h.Screen(args...).Want(0, headless, "")
		acts(t, h, create, rule)
		files(t, h, map[string]string{"output": "TV\n"})
		status(t, h, "screen:  virtual monitor TV only (not streaming)", headOnly)
	}
	h.Screen("headless", "on").Want(0, headless, "") // there already: only its rule again
	acts(t, h, rule)
	h.Screen("headless").Want(0, off, "")
	h.Screen("headless", "off").Want(0, off, "")
	h.Untouched(nil)
	h.Screen("headless", "--mode", "1280x720@60", "--scale", "1", "--pos", "auto-up").
		Want(0, strings.Replace(headless, "3840x2160@60, scale 2", "1280x720@60, scale 1", 1), "")
	if got := h.Acts(); got[len(got)-1] != "hyprctl keyword monitor TV,1280x720@60,auto-up,1" {
		t.Errorf("done: %q", got)
	}
}

func TestMonitor_OneThatsTurnedOff(t *testing.T) {
	// Hyprland lists a monitor that's disabled only when asked for all of them
	h := newHome(t)
	h.Screen("headless").Want(0, headless, "")
	h.Acts()
	h.Set(func(st *desktop.State) {
		st.Monitors = append(desktop.NewState().Monitors, &desktop.Monitor{Name: "TV", Width: 3840, Height: 2160, Disabled: true})
	})
	status(t, h, "screen:  virtual monitor TV only (not streaming)", headOnly)
	h.Screen("off").Want(0, off, "")
	acts(t, h, remove)
	h.Untouched(nil)
}

func TestMonitor_OneThatTakesAMomentToAppear(t *testing.T) {
	h := newHome(t)
	h.Set(func(st *desktop.State) { st.Create, st.CreateLate = "HEADLESS-2", 8 })
	h.Screen("on").Want(0, strings.Replace(extended, "screen: TV", "screen: HEADLESS-2", 1), "")
	h.Screen("off").Want(0, off, "")
	h.Untouched(nil)
}

func TestMonitor_HeadlessThenOn(t *testing.T) {
	h := newHome(t)
	h.Screen("headless").Want(0, headless, "")
	h.Acts()
	h.Screen("on").Want(0, extended, "") // it's used as it is
	acts(t, h, rule, start(h))
}

func TestMonitor_AMonitorByAnotherName(t *testing.T) {
	// Hyprland used to pick the name itself
	h := newHome(t)
	h.Set(func(st *desktop.State) { st.Create = "HEADLESS-2" })
	h.Screen("on").Want(0, strings.Replace(extended, "screen: TV", "screen: HEADLESS-2", 1), "")
	if got := h.Acts(); got[1] != strings.Replace(rule, "TV,", "HEADLESS-2,", 1) {
		t.Errorf("done: %q", got)
	}
	if got := h.Files()["output"]; got != "HEADLESS-2\n" {
		t.Errorf("output: %q", got)
	}
	if got := h.Conf()["output_name"]; got != "HEADLESS-2" {
		t.Errorf("output_name: %q", got)
	}
	on := streamOn
	on.Output = "HEADLESS-2"
	status(t, h, "screen:  extra screen HEADLESS-2, waiting for Moonlight, audio: tv", on)
	h.Screen("off").Want(0, off, "")
	h.Untouched(nil)
}

func TestMonitor_ALuaConfig(t *testing.T) {
	h := newHome(t)
	h.Set(func(st *desktop.State) { st.Lua = true })
	lua := `hyprctl eval hl.monitor({ output = "TV", mode = "3840x2160@60", position = "auto-right", scale = 2 })`
	h.Screen("on").Want(0, extended, "")
	if got := h.Acts(); got[1] != lua {
		t.Errorf("done: %q", got)
	}
	h.Screen("off").Want(0, off, "")
	h.Acts()
	h.Screen("on", "--scale", "0.75").Want(0, strings.Replace(extended, "scale 2", "scale 0.75", 1), "")
	want := strings.Replace(lua, "scale = 2", "scale = 0.75", 1)
	if got := h.Acts(); len(got) < 2 || got[1] != want {
		t.Errorf("done: %q, want action %q", got, want)
	}
	h.Screen("off").Want(0, off, "")
	h.Acts()
	h.Screen("on", "--scale", "auto").Want(1, "", "tv-screen: --scale must be a number (like 2 or 1.5) with a Lua Hyprland config, "+
		"not 'auto'\n"+undoing(monitors))
	h.Untouched(nil)
	h.Set(func(st *desktop.State) { st.Lua = false })
	h.Screen("on", "--scale", "auto").Want(0, strings.Replace(extended, "scale 2", "scale auto", 1), "") // hyprlang takes it
}

func TestMonitor_WhatIsntAModeOrAPosition(t *testing.T) {
	h := newHome(t)
	for _, value := range []string{"4K; exec x", `3840x2160@60,mirror"`} {
		h.Screen("on", "--mode", value).Want(1, "", "tv-screen: not a valid monitor name, mode or position: '"+value+"'\n"+undoing(monitors))
		h.Untouched(nil) // the monitor was there by then: it's gone again
	}
	h.Screen("headless", "--pos", "left side").Want(1, "", "tv-screen: not a valid monitor name, mode or position: 'left side'\n"+
		undoingAs("couldn't add the virtual screen", monitors))
	h.Untouched(nil)
	noFiles(t, h)
}

func TestMonitor_ARuleHyprlandRefuses(t *testing.T) {
	h := newHome(t)
	h.Set(func(st *desktop.State) { st.RefuseRules = true })
	h.Screen("on").Want(0, strings.Replace(extended, "3840x2160", "1920x1080", 1), "tv-screen: Hyprland refused the mode 3840x2160@60 for TV\n")
	acts(t, h, create, start(h))
}

func TestMonitor_SomethingElseSetsTheMode(t *testing.T) {
	h := newHome(t)
	h.Set(func(st *desktop.State) { st.Profile = desktop.Profile{Times: 1, Size: "1920x1080"} }) // once: it's set again
	h.Screen("on").Want(0, extended, "")
	acts(t, h, create, rule, rule, start(h))
	h.Reset(desktop.OtherTV...)
	h.Set(func(st *desktop.State) { st.Profile = desktop.Profile{Times: 9, Size: "1920x1080"} }) // and again: left so, and said
	h.Screen("on").Want(0, strings.Replace(extended, "3840x2160", "1920x1080", 1),
		"tv-screen: TV runs at 1920x1080, not 3840x2160; something else (a monitor profile?) sets it\n")
	acts(t, h, create, rule, rule, start(h))
}

func TestMonitor_AHyprmoncfgProfileForIt(t *testing.T) {
	h := newHome(t)
	if err := os.MkdirAll(h.Path("config", "hyprmoncfg", "profiles"), 0o700); err != nil {
		t.Fatal(err)
	}
	h.File("config/hyprmoncfg/profiles/desk.json", `{"outputs": [{"name": "DP-1"}, {"name": "TV-2"}, {"name": "LG TV"}]}`, 0o600)
	h.Screen("on").Want(0, extended, "") // not the TV's
	h.Screen("off").Want(0, off, "")
	h.Acts()
	h.File("config/hyprmoncfg/profiles/tv.json", `{"outputs": [{"name": "TV"}]}`, 0o600)
	h.Screen("on").Want(0, strings.Replace(extended, "3840x2160", "1920x1080", 1), "") // the user's: no rule of beam's
	acts(t, h, create, start(h))
}

func TestMonitor_NoHyprland(t *testing.T) {
	h := newHome(t)
	h.Set(func(st *desktop.State) { st.Instances = nil })
	for _, args := range [][]string{{"on"}, {"mirror"}} {
		h.Screen(args...).Want(1, "", "tv-screen: can't reach Hyprland\n"+undoing())
	}
	h.Screen("headless").Want(1, "", "tv-screen: can't reach Hyprland\n"+undoingAs("couldn't add the virtual screen"))
	status(t, h, "screen:  off", offStatus)
	os.Remove(h.Path("bin", "hyprctl"))
	h.Screen("on").Want(1, "", "tv-screen: hyprctl not found (needs Hyprland)\n"+undoing())
	h.Screen("headless").Want(1, "", "tv-screen: hyprctl not found (needs Hyprland)\n"+undoingAs("couldn't add the virtual screen"))
	status(t, h, "screen:  off", offStatus)
	h.Screen("off").Want(0, off, "")
	acts(t, h)
}

func TestMonitor_NoMonitorAppears(t *testing.T) {
	h := newHome(t)
	h.Set(func(st *desktop.State) { st.Create = "" })
	h.Screen("on").Want(1, "", "tv-screen: Hyprland didn't create a headless output\n"+undoing())
	h.Screen("headless").Want(1, "", "tv-screen: Hyprland didn't create a headless output\n"+
		undoingAs("couldn't add the virtual screen"))
	h.Untouched(nil)
}

// instance is Hyprland's folder for an instance in the runtime folder, so old, and its socket.
func instance(t *testing.T, h *desktop.Home, sig string, age int64, live bool) {
	t.Helper()
	d := h.Path("run", "hypr", sig)
	if err := os.MkdirAll(d, 0o700); err != nil {
		t.Fatal(err)
	}
	if live {
		l, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(d, ".socket.sock"), Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
	}
	at := time.Unix(1_700_000_000-age, 0)
	if err := os.Chtimes(d, at, at); err != nil {
		t.Fatal(err)
	}
}

func TestMonitor_OverSSHItFindsHyprland(t *testing.T) {
	// No HYPRLAND_INSTANCE_SIGNATURE: the newest instance that answers
	h := newHome(t)
	instance(t, h, "sim-crashed", 10, true) // left its socket behind
	instance(t, h, "sim-no-socket", 5, false)
	instance(t, h, "sim-1", 100, true)
	ssh := h.Without("HYPRLAND_INSTANCE_SIGNATURE")
	ssh.Screen("mirror").Want(0, mirrored, "")
	ssh.Screen("off").Want(0, off, "")
	ssh.Screen("headless").Want(0, headless, "")
	if got := h.Acts(); len(got) < 2 || got[len(got)-2] != create || got[len(got)-1] != rule {
		t.Errorf("done: %q", got)
	}
	ssh.Screen("status").Want(0, "screen:  virtual monitor TV only (not streaming)\n", "")
	ssh.Screen("off").Want(0, off, "")
	h.Untouched(nil)
	h.Set(func(st *desktop.State) { st.Instances = []string{"sim-other"} }) // none answers
	ssh.Screen("on").Want(1, "", "tv-screen: can't reach Hyprland\n"+undoing())
}

func TestMonitor_OverSSHTheNewestHyprland(t *testing.T) {
	h := newHome(t)
	h.Set(func(st *desktop.State) { st.Instances = []string{"sim-old", "sim-new", "sim-older"} })
	instance(t, h, "sim-old", 50, true)
	instance(t, h, "sim-new", 10, true)
	instance(t, h, "sim-older", 100, true)
	ssh := h.Without("HYPRLAND_INSTANCE_SIGNATURE")
	ssh.Screen("mirror").Want(0, mirrored, "")
	if got := h.State().Instance; got == nil || *got != "sim-new" {
		t.Errorf("it spoke to %v", got)
	}
	h.Set(func(st *desktop.State) { st.Instances = []string{"sim-older"} }) // the newer two crashed
	ssh.Screen("off").Want(0, off, "")
	if got := h.State().Instance; got == nil || *got != "sim-older" {
		t.Errorf("it spoke to %v", got)
	}
}

func TestMonitor_OverSSHNotOneWithoutASocket(t *testing.T) {
	// (not in test_screen.py: a planted bug that took an instance's folder without a socket for
	// a Hyprland got through, as no such one answered there)
	h := newHome(t)
	h.Set(func(st *desktop.State) { st.Instances = []string{"sim-1", "sim-no-socket"} })
	instance(t, h, "sim-1", 100, true)
	instance(t, h, "sim-no-socket", 5, false)
	h.Without("HYPRLAND_INSTANCE_SIGNATURE").Screen("mirror").Want(0, mirrored, "")
	if got := h.State().Instance; got == nil || *got != "sim-1" {
		t.Errorf("it spoke to %v", got)
	}
}

func TestMonitor_OverSSHExtend(t *testing.T) {
	h := newHome(t)
	instance(t, h, "sim-1", 100, true)
	h.Without("HYPRLAND_INSTANCE_SIGNATURE").Screen("on").Want(0, extended, "")
	acts(t, h, create, rule, start(h))
}

// ---------- the user's own Sunshine services, which hold the ports: stopped for the stream,
// and started again after it ----------

func TestUsersSunshine_StoppedAndStartedAgain(t *testing.T) {
	h := newHome(t)
	mine := map[string]bool{users: true, flatpaks: true, "other.service": true}
	h.Set(withUnits(mine))
	h.Screen("on").Want(0, extended, "")
	acts(t, h, create, rule, "systemctl --user stop "+users, "systemctl --user stop "+flatpaks, start(h))
	if got := h.Files()["user-sunshine"]; got != users+"\n"+flatpaks+"\n" {
		t.Errorf("user-sunshine: %q", got)
	}
	h.Screen("on").Want(0, extended, "") // again: the list stays
	if got := h.Files()["user-sunshine"]; got != users+"\n"+flatpaks+"\n" {
		t.Errorf("user-sunshine: %q", got)
	}
	h.Acts()
	h.Screen("off").Want(0, off, "")
	acts(t, h, stop, remove, "systemctl --user start "+users, "systemctl --user start "+flatpaks)
	h.Untouched(withUnits(map[string]bool{users: true, flatpaks: true, "other.service": true}))
	noFiles(t, h)
}

func TestUsersSunshine_OneThatWasntRunningIsntStarted(t *testing.T) {
	h := newHome(t)
	h.Set(withUnits(map[string]bool{users: false}))
	h.Screen("on").Want(0, extended, "")
	h.Screen("off").Want(0, off, "")
	h.Untouched(withUnits(map[string]bool{users: false}))
}

func TestUsersSunshine_OffLeavesOneItDidntStop(t *testing.T) {
	h := newHome(t)
	h.Set(usersOn)
	h.Screen("off").Want(0, off, "")
	h.Screen("headless").Want(0, headless, "")
	h.Screen("headless").Want(0, off, "")
	acts(t, h, create, rule, remove)
}

func TestUsersSunshine_OneThatWontStartAgain(t *testing.T) {
	h := newHome(t)
	h.Set(func(st *desktop.State) {
		st.Units = map[string]bool{users: true, flatpaks: true}
		st.StartFails = []string{users}
	})
	h.Screen("on").Want(0, extended, "")
	h.Screen("off").Want(0, off, "tv-screen: couldn't start "+users+" again\n")
	files(t, h, map[string]string{"user-sunshine": users + "\n"})
	h.Set(func(st *desktop.State) { st.StartFails = nil })
	h.Screen("off").Want(0, off, "") // the next off tries it again
	h.Untouched(withUnits(map[string]bool{users: true, flatpaks: true}))
	noFiles(t, h)
}
