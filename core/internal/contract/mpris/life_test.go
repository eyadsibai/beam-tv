//go:build linux

package mpris

import (
	"context"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/shared/dbus"
)

func TestLife_Help(t *testing.T) {
	d := newDesk(t)
	for _, arg := range []string{"--help", "-h", "help"} {
		d.Beam("mpris", arg).Want(0, contract.Golden(t, "help.txt"), "")
	}
}

// Without a session bus it says so, and fails (systemd starts it again later).
func TestLife_NoBus(t *testing.T) {
	d := newDesk(t)
	d.bus.Stop()
	for _, name := range []string{"beam", "rimokon"} { // the one that was run
		d.Run(name, "mpris").WantMatch(1, "", name+` mpris: .+\n`)
	}
}

// The TV named before the command, either way beam takes one, is the one shown.
func TestLife_ATVByName(t *testing.T) {
	for name, words := range map[string][]string{"rimokon living mpris": {tvName, "mpris"}, "rimokon -t living mpris": {"-t", tvName, "mpris"}} {
		t.Run(name, func(t *testing.T) {
			d := newDesk(t, showing(netflix), anotherTV)
			d.startAs(words...)
			d.waitShown("Playing")
		})
	}
}

// An invalid TOML config containing a shell expression reports its line,
// however mpris is started, and never joins the bus.
func TestLife_SettingsThatArentPlain(t *testing.T) {
	for name, words := range map[string][]string{"rimokon mpris": {"mpris"}, "rimokon living mpris": {tvName, "mpris"},
		"rimokon -t living mpris": {"-t", tvName, "mpris"}} {
		t.Run(name, func(t *testing.T) {
			d := newDesk(t, showing(netflix), expanding)
			p := d.Start(words...)
			p.CloseInput()
			d.Within(20*time.Second, "rimokon mpris to end", p.Ended)
			// (beam living mpris reads the settings before it's beam mpris)
			p.Wait().WantMatch(2, "", `beam(?: mpris)?: `+regexp.QuoteMeta(d.Path("config/beam/config.toml"))+
				`:1: invalid TOML settings\n`)
			if d.shown() {
				t.Error("the player is on the bus")
			}
		})
	}
}

func TestLife_SettingsThatArentPlainSaysWhichProgram(t *testing.T) {
	d := newDesk(t, showing(netflix), expanding)
	for _, name := range []string{"beam", "rimokon"} {
		d.Run(name, "mpris").Want(2, "", name+" mpris: "+d.Path("config/beam/config.toml")+":1: invalid TOML settings\n")
	}
}

// A second copy, in the same session, ends at once and says nothing: the first has the keys.
func TestLife_ASecondCopyEndsQuietly(t *testing.T) {
	d := newDesk(t, showing(netflix))
	first := d.start()
	d.waitShown("Playing")
	second := d.Start("mpris")
	d.Within(20*time.Second, "the second copy to end", second.Ended)
	second.Wait().Want(0, "", "")
	if first.Ended() || !d.shown() {
		t.Errorf("the first copy ended, or left the bus: %q", first.Err())
	}
}

// SIGTERM (systemctl stop), Ctrl-C and SIGHUP end it, at once and cleanly: off the bus,
// with exit 0.
func TestLife_Signals(t *testing.T) {
	for name, s := range map[string]syscall.Signal{"TERM": syscall.SIGTERM, "INT": syscall.SIGINT, "HUP": syscall.SIGHUP} {
		t.Run(name, func(t *testing.T) {
			d := newDesk(t, showing(netflix))
			p := d.start()
			d.waitShown("Playing")
			p.Signal(s)
			d.Within(10*time.Second, "rimokon mpris to end", p.Ended)
			p.Wait().Want(0, "", "")
			if d.owner(playerName) != "" || d.owner(bridgeName) != "" {
				t.Error("it ended, and its names are still on the bus")
			}
		})
	}
}

// A look at the TV that's still going when a test ends is ended with beam mpris, as when the
// session stops it: nothing it ran is left running (the harness checks).
func TestLife_ALookAtTheTVAsItEnds(t *testing.T) {
	d := newDesk(t, showing(netflix))
	p := d.start()
	d.waitShown("Playing")
	// A silent Android TV accepts TLS but never finishes the remote protocol handshake.
	// Admitted includes those sockets, while Open counts only set-up remotes.
	d.Until("the first TV status connection to close", func() bool { return d.television().Admitted == 0 })
	before := d.television().Connections
	d.tv.Set(map[string]any{"silent": []string{"api"}})
	var look tvState
	t.Cleanup(func() {
		if t.Failed() {
			now := d.television()
			t.Logf("next look: admitted=%d, open=%d, completed=%d; now admitted=%d, rimokon mpris ended=%t, stderr=%q",
				look.Admitted, look.Open, look.Connections, now.Admitted, p.Ended(), p.Err())
		}
	})
	d.Within(15*time.Second, "another look at the TV", func() bool {
		look = d.television()
		return look.Admitted > 0
	})
	if look.Open != 0 || look.Connections != before {
		t.Fatalf("the next status connection finished its handshake: %+v", look)
	}
	p.Signal(syscall.SIGTERM)
	// A status command normally times out after 4 s. Require its connection to close
	// and the bridge to exit promptly so a child left to time out cannot satisfy this.
	d.Within(2*time.Second, "rimokon mpris and its outstanding TV connection to end", func() bool {
		return p.Ended() && d.television().Admitted == 0
	})
	p.Wait().Want(0, "", "")
}

// When the session's bus goes (the session ends), so does it, cleanly.
func TestLife_TheBusGoes(t *testing.T) {
	d := newDesk(t, showing(netflix))
	p := d.start()
	d.waitShown("Playing")
	d.bus.Stop()
	d.Within(10*time.Second, "rimokon mpris to end", p.Ended)
	p.Wait().Want(0, "", "")
}

// Another program with the player's name: it says so once, in its output and in beam's log,
// and runs on (asking again now and then).
func TestLife_TheNameIsTaken(t *testing.T) {
	d := newDesk(t, showing(netflix))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if n, err := d.conn.RequestName(ctx, playerName, dbus.NameDoNotQueue); n != dbus.NamePrimaryOwner || err != nil {
		t.Fatalf("RequestName: %d, %v", n, err)
	}
	p := d.start()
	const taken = "beam mpris: " + playerName + " is taken by something else; trying again now and then\n"
	d.Until("it to say the name is taken", func() bool { return p.Err() != "" })
	quiet(12 * time.Second) // past the next look at the TV
	if p.Err() != taken {
		t.Errorf("stderr %q, want %q", p.Err(), taken)
	}
	if !strings.Contains(d.logged(), "mpris WARN") || !strings.Contains(d.logged(), "is taken by something else") {
		t.Errorf("rimokon's log:\n%s", d.logged())
	}
	p.Signal(syscall.SIGTERM)
	p.Wait().Want(0, "", taken)
}
