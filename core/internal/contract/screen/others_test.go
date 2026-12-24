//go:build linux || darwin

package screen

import (
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract/desktop"
)

// ---------- an update while the screen is on: what the bash tv-screen of 0.7 started, this
// stops, and the other way round ----------

// version is a way to run the screen: the bash tv-screen of 0.7 (old), or today's.
type version struct {
	name string
	run  func(h *desktop.Home, out string, args ...string)
}

var (
	oldOne = version{"old", func(h *desktop.Home, out string, args ...string) {
		r := h.Run("tv-screen-old", args...)
		r.Err = strings.Replace(r.Err, desktop.Running+"\n", "", 1)
		r.Want(0, strings.ReplaceAll(out, "rimokon ", "beam "), "") // its own words
	}}
	newOne = version{"new", func(h *desktop.Home, out string, args ...string) { h.Screen(args...).Want(0, out, "") }}
)

// sameLog is text with the names of Sunshine's log made one: each writes its own now.
func sameLog(text string) string {
	return strings.NewReplacer("sunshine.log", "a log", "tv-screen.log", "a log").Replace(text)
}

func TestOldAndNew_EachStopsTheOthers(t *testing.T) {
	h := newHome(t)
	h.InstallLegacyScreen()
	waiting := "screen:  %s, waiting for Moonlight, audio: %s\n"
	for _, pair := range [][2]version{{oldOne, newOne}, {newOne, oldOne}} {
		first, other := pair[0], pair[1]
		for _, c := range []struct {
			args      []string
			out, line string
		}{
			{[]string{"on"}, extended, strings.NewReplacer("%s, ", "extra screen TV, ", "%s\n", "tv\n").Replace(waiting)},
			{[]string{"mirror", "--no-audio"}, local(mirrored), strings.NewReplacer("%s, ", "mirroring eDP-1, ", "%s\n", "local\n").Replace(waiting)},
			{[]string{"headless"}, headless, "screen:  virtual monitor TV only (not streaming)\n"},
		} {
			t.Run(first.name+" "+strings.Join(c.args, " "), func(t *testing.T) {
				h.Reset(desktop.OtherTV...)
				h.Set(usersOn)
				first.run(h, c.out, c.args...)
				notes, conf := h.Files(), runText(h)
				other.run(h, c.line, "status")
				h.Connect(true)
				if c.args[0] != "headless" {
					connected := strings.Replace(c.line, "waiting for Moonlight", "streaming", 1)
					first.run(h, connected, "status")
					if other.name == "old" { // the 0.7 reader only sees its own Sunshine log
						other.run(h, c.line, "status")
					} else {
						other.run(h, connected, "status")
					}
				}
				other.run(h, off, "off")
				h.Untouched(usersOn)
				noFiles(t, h)
				// Both write the same down, and give Sunshine the same settings
				h.Reset(desktop.OtherTV...)
				h.Set(usersOn)
				other.run(h, c.out, c.args...)
				again := runText(h)
				got, want := map[string]string{}, map[string]string{}
				for k, v := range h.Files() {
					got[k] = sameLog(v)
				}
				for k, v := range notes {
					want[k] = sameLog(v)
				}
				if asJSON(got) != asJSON(want) || sameLog(again) != sameLog(conf) {
					t.Errorf("the notes %q and settings %q, want %q and %q", got, sameLog(again), want, sameLog(conf))
				}
			})
		}
	}
}

// runText is the conf Sunshine was last started with, if it was.
func runText(h *desktop.Home) string {
	if st := h.State(); st.Run != nil {
		return st.Run.Text
	}
	return ""
}

func TestOldAndNew_EachGoesOnWithTheOthers(t *testing.T) {
	// (the old one doesn't see in the new one's log who's connected)
	h := newHome(t)
	h.InstallLegacyScreen()
	first, second := oldOne, newOne
	first.run(h, extended, "on")
	h.Connect(true)
	h.Acts()
	second.run(h, extended, "on")
	acts(t, h, rule) // the stream goes on
	second.run(h, "audio routed to local speakers\n", "audio", "local")
	first.run(h, "audio routed to TV ("+tvSink+")\n", "audio")
	second.run(h, off, "toggle")
	h.Untouched(nil)
}

// ---------- where it keeps what off acts on: this user's alone, or it doesn't run ----------

// runtimeRefused fails the test unless on, status and off each refuse the runtime folder,
// saying why, and the desktop was never reached.
func runtimeRefused(t *testing.T, h *desktop.Home, why string) {
	t.Helper()
	for _, arg := range []string{"on", "status", "off"} {
		h.Screen(arg).Want(1, "", "tv-screen: won't use "+h.Runtime+": "+why+". Remove it, or set XDG_RUNTIME_DIR.\n")
	}
	if runs := h.Lines("runs"); len(runs) > 0 {
		t.Errorf("the desktop was reached: %q", runs)
	}
}

func TestRuntimeFolder_ALink(t *testing.T) {
	h := newHome(t)
	if err := os.Mkdir(h.Path("elsewhere"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(h.Path("elsewhere"), h.Runtime); err != nil {
		t.Fatal(err)
	}
	runtimeRefused(t, h, "it isn't a folder of yours")
}

func TestRuntimeFolder_AFile(t *testing.T) {
	h := newHome(t)
	h.File("run/tv-screen", "", 0o600)
	runtimeRefused(t, h, "it isn't a folder of yours")
}

func TestRuntimeFolder_OneOthersCanWriteTo(t *testing.T) {
	h := newHome(t)
	if err := os.Mkdir(h.Runtime, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []os.FileMode{0o770, 0o702} {
		if err := os.Chmod(h.Runtime, mode); err != nil {
			t.Fatal(err)
		}
		runtimeRefused(t, h, "other users can write to it")
	}
	os.Chmod(h.Runtime, 0o700)
}

func TestRuntimeFolder_OneOthersCanRead(t *testing.T) {
	h := newHome(t)
	if err := os.Mkdir(h.Runtime, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(h.Runtime, 0o755); err != nil {
		t.Fatal(err)
	}
	h.Screen("status").Want(0, "screen:  off\n", "")
	if fi, err := os.Stat(h.Runtime); err != nil || fi.Mode().Perm() != 0o700 { // put right
		t.Errorf("the runtime folder: %v %v", fi, err)
	}
}

func TestRuntimeFolder_HelpNeedsItToo(t *testing.T) {
	h := newHome(t)
	h.File("run/tv-screen", "", 0o600)
	h.Screen("help").Want(1, "", "tv-screen: won't use "+h.Runtime+": it isn't a folder of yours. Remove it, or set XDG_RUNTIME_DIR.\n")
}

// ---------- beam screen pair --web: Sunshine's own page ----------

const opened = "opened https://localhost:47990 (accept the self-signed certificate to pair Moonlight)\n"

func TestPages_ThePage(t *testing.T) {
	h := newHome(t)
	h.Screen("pair", "--web").Want(0, opened, "")
	h.Until("the browser", func() bool { return len(h.Lines("acts")) > 0 }) // it doesn't wait for it
	acts(t, h, "xdg-open https://localhost:47990")
}

func TestPages_ThePageOverSSH(t *testing.T) {
	// The browser needs the session's display: its socket in the runtime folder says which
	h := newHome(t)
	h.File("run/wayland-0.lock", "", 0o600)
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: h.Path("run", "wayland-7"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	h.Screen("pair", "--web").Want(0, opened, "")
	h.Until("the browser", func() bool { return len(h.Lines("acts")) > 0 })
	if got := h.State().Wayland; got == nil || *got != "wayland-7" {
		t.Errorf("the browser was opened on %v", got)
	}
}

// A log a stand-in is writing has only its whole lines: it makes the file, then writes the line.
func TestPages_ALogBeingWrittenHasOnlyItsWholeLines(t *testing.T) {
	h := newHome(t)
	for _, c := range []struct {
		text string
		want []string
	}{{"", nil}, {`["xdg-open", "https://localhost:47990"]` + "\n" + `["xdg-o`, []string{"xdg-open https://localhost:47990"}}} {
		if err := os.WriteFile(filepath.Join(h.Desk, "acts"), []byte(c.text), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := h.Lines("acts"); !slices.Equal(got, c.want) {
			t.Errorf("%q has the lines %q, want %q", c.text, got, c.want)
		}
	}
}

// ---------- what beam screen says off Linux ----------

func TestOffLinux_ItNeedsLinux(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Skip("what rimokon screen says off Linux")
	}
	t.Parallel()
	gate.Pass(t)
	desktop.NewHome(t).Beam("screen", "on").Want(1, "", "beam: rimokon screen needs Linux (Hyprland, Sunshine and Moonlight)\n")
}
