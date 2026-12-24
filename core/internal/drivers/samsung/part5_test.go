package samsung

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
)

// The driver beam opened is for another TV: living, at an address nothing answers on.
const elsewhere = "default = \"living\"\ntv.living.kind = \"samsung\"\ntv.living.host = \"127.0.0.9\"\ntv.living.mac = \"02:00:00:00:00:09\"\n"

// beam pair <address> pairs the TV there, not the one the driver is for: added under a name
// of its own, made the current one, with its token and MAC; living is as it was.
func TestPairAt(t *testing.T) {
	fresh(t, elsewhere)
	t.Setenv("BEAM_TV", "living")
	tv := newFakeTV(t)
	config.WritePrivate(filepath.Join(config.KeysDir(), "living.samsung-token"), []byte("87654321"))
	d := tv.driver()
	d.host = "127.0.0.9"
	var out bytes.Buffer
	line, err := d.PairAt(context.Background(), "127.0.0.1", &out)
	if err != nil || line != "paired." || out.String() != "Accept the prompt on the TV...\n" {
		t.Fatalf("%q %q %v", line, out.String(), err)
	}
	c, _ := os.ReadFile(config.ConfigFile())
	want := "default = 'samsung'\ntv.living.kind = \"samsung\"\ntv.living.host = \"127.0.0.9\"\ntv.living.mac = \"02:00:00:00:00:09\"\n" +
		"[tv.samsung]\nkind = 'samsung'\nhost = '127.0.0.1'\nmac = '02:00:00:00:00:30'\n"
	if string(c) != want {
		t.Errorf("config %q", c)
	}
	for name, token := range map[string]string{"samsung": "12345678", "living": "87654321"} {
		if b, _ := os.ReadFile(filepath.Join(config.KeysDir(), name+".samsung-token")); string(b) != token {
			t.Errorf("%s's token %q", name, b)
		}
	}
	if d.host != "127.0.0.9" || d.name != "living" {
		t.Errorf("the driver moved: %s %s", d.name, d.host)
	}
}

// Two lines at one address (a box that casts too, or the TV twice): the TV the command was
// for is paired, or one of its kind, never another kind's line.
func TestPairAtOfTwoAtOneAddress(t *testing.T) {
	for _, c := range []struct{ named, want string }{{"living", "living"}, {"elsewhere", "hall"}} {
		fresh(t, "tv.cast.kind = \"chromecast\"\ntv.cast.host = \"127.0.0.1\"\ntv.hall.kind = \"samsung\"\ntv.hall.host = \"127.0.0.1\"\ntv.living.kind = \"samsung\"\ntv.living.host = \"127.0.0.1\"\n")
		t.Setenv("BEAM_TV", "")
		d := newFakeTV(t).driver()
		d.name = c.named
		if _, err := d.PairAt(context.Background(), "127.0.0.1", &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
		if names := keysDir(t); len(names) != 1 || names[0] != c.want+".samsung-token" {
			t.Errorf("for %s: keys %v", c.named, names)
		}
		if s, _ := config.ReadSettings(config.ConfigFile()); s.Value("BEAM_TV") != c.want || s.Value("BEAM_TV_cast") != "chromecast 127.0.0.1" {
			t.Errorf("for %s: %s current", c.named, s.Value("BEAM_TV"))
		}
	}
}

// A pairing that fails, or that can't start (standby, not a TV's answer, SAMSUNGTV_HOST
// naming another TV), changes neither the config nor the keys.
func TestPairAtFailing(t *testing.T) {
	const notOn = "127.0.0.1 doesn't look like a Samsung TV that's on"
	for _, c := range []struct {
		name, override, err string
		set                 func(tv *fakeTV)
		prompted            bool
	}{
		{"standby", "", notOn, func(tv *fakeTV) { tv.power = "standby" }, false},
		{"no description", "", notOn, func(tv *fakeTV) { tv.info = "no_device" }, false},
		{"not JSON", "", notOn, func(tv *fakeTV) { tv.info = "text" }, false},
		{"denied", "", "pairing failed: {'event': 'ms.channel.unauthorized', 'from': 'host'}\n" + pairingHelp,
			func(tv *fakeTV) { tv.deny = "ms.channel.unauthorized" }, true},
		{"an override", "127.0.0.1", "SAMSUNGTV_HOST and an address to pair both name a TV; " +
			"unset SAMSUNGTV_HOST, or run rimokon pair without an address", func(*fakeTV) {}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			fresh(t, elsewhere)
			t.Setenv("BEAM_TV", "living")
			t.Setenv("SAMSUNGTV_HOST", c.override)
			tv := newFakeTV(t)
			tv.set(func() { c.set(tv) })
			d := tv.driver()
			d.host = "127.0.0.9"
			var out bytes.Buffer
			if line, err := d.PairAt(context.Background(), "127.0.0.1", &out); err == nil || err.Error() != c.err || line != "" {
				t.Errorf("%q %v", line, err)
			}
			if b, _ := os.ReadFile(config.ConfigFile()); string(b) != elsewhere {
				t.Errorf("config %q", b)
			}
			if names := keysDir(t); len(names) != 0 {
				t.Errorf("keys %v", names)
			}
			if got := strings.Contains(out.String(), "Accept"); got != c.prompted {
				t.Errorf("out %q", out.String())
			}
		})
	}
}

// Settings that can't be written (the config and what Beam learned both read-only) are said
// so: the TV paired, but Beam didn't keep it.
func TestPairAtThatCantBeSaved(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes to a read-only folder")
	}
	fresh(t, elsewhere)
	tv := newFakeTV(t)
	os.MkdirAll(config.KeysDir(), 0o700)
	dir, state := filepath.Dir(config.ConfigFile()), filepath.Dir(config.LearnedFile())
	os.MkdirAll(state, 0o700)
	os.Chmod(config.ConfigFile(), 0o400)
	for _, d := range []string{dir, state} {
		os.Chmod(d, 0o500)
		defer os.Chmod(d, 0o700)
	}
	tok := filepath.Join(config.KeysDir(), "samsung.samsung-token")
	for _, old := range []string{"", "87654321"} { // none is left behind, and one that was there stays
		if old != "" {
			config.WritePrivate(tok, []byte(old))
		}
		line, err := tv.driver().PairAt(context.Background(), "127.0.0.1", &bytes.Buffer{})
		if err == nil || line != "" || !strings.HasPrefix(err.Error(), "can't save the TV in Rimokon's settings: ") ||
			strings.Contains(err.Error(), "12345678") {
			t.Errorf("%q %v", line, err)
		}
		if b, _ := os.ReadFile(tok); string(b) != old {
			t.Errorf("the token was %q, and is %q", old, b)
		}
		if names := keysDir(t); len(names) != min(len(old), 1) {
			t.Errorf("keys %v", names)
		}
	}
}

// A read-only config that sets BEAM_TV itself still picks that TV: the pairing says so.
func TestPairAtWithAReadOnlyConfig(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes to a read-only file")
	}
	for conf, more := range map[string]string{
		elsewhere: "\nyour config (CONFIG) is read-only and still picks living: set default = \"samsung\" in that file, or name the TV " +
			"(rimokon -t samsung ...)",
		strings.TrimPrefix(elsewhere, "default = \"living\"\n"): "", // it picks none: what Beam learned does
	} {
		fresh(t, conf)
		t.Setenv("BEAM_TV", "living")
		os.Chmod(config.ConfigFile(), 0o400)
		line, err := newFakeTV(t).driver().PairAt(context.Background(), "127.0.0.1", &bytes.Buffer{})
		if want := "paired." + strings.ReplaceAll(more, "CONFIG", config.ConfigFile()); err != nil || line != want {
			t.Errorf("%q %v, want %q", line, err, want)
		}
	}
}

// PairAt fixes the modes older versions left, as every command does, and notes the tokens
// saved for both TVs: neither is ever said.
func TestPairAtTightensAndNotesTheTokens(t *testing.T) {
	fresh(t, elsewhere+"tv.hall.kind = \"samsung\"\ntv.hall.host = \"127.0.0.1\"\n")
	tv := newFakeTV(t)
	tv.set(func() { tv.deny = "ms.channel.unauthorized" })
	living := filepath.Join(config.KeysDir(), "living.samsung-token")
	config.WritePrivate(living, []byte("16180339"))
	config.WritePrivate(filepath.Join(config.KeysDir(), "hall.samsung-token"), []byte("14142135"))
	os.Chmod(living, 0o644)
	os.Chmod(config.KeysDir(), 0o755)
	if _, err := tv.driver().PairAt(context.Background(), "127.0.0.1", &bytes.Buffer{}); err == nil {
		t.Fatal("paired")
	}
	for f, want := range map[string]os.FileMode{living: 0o600, config.KeysDir(): 0o700} {
		if st, err := os.Stat(f); err != nil || st.Mode().Perm() != want {
			t.Errorf("%s: %v %v", f, st.Mode(), err)
		}
	}
	if s := rimokonlog.HideSecrets("16180339 14142135"); s != "a key a key" {
		t.Errorf("said %q", s)
	}
}

// A refusal repeats an event's name only in the channel's own shape, and "host": not a
// token a TV puts in either, nor in its HTTP reason. What it calls a token is noted too.
func TestARefusalNeverSaysAToken(t *testing.T) {
	for _, c := range []struct{ event, from, want string }{
		{"ms.channel.unauthorized", "host", "{'event': 'ms.channel.unauthorized', 'from': 'host'}"},
		{"ms.error", "", "{'event': 'ms.error', 'from': 'host'}"},
		{"27182818", "", "{'from': 'host'}"},
		{"ms.27182818", "", "{'from': 'host'}"},
		{"ms.channel.unauthorized.27182818", "", "{'from': 'host'}"},
		{"ms.channel.x27182818", "", "{'from': 'host'}"},
		{"ed.channel.unauthorized", "", "{'from': 'host'}"},
		{"ms", "", "{'from': 'host'}"},
		{"ms.channel.unauthorized\n", "", "{'from': 'host'}"},
		{"ms.channel.unauthorized", "27182818", "{'event': 'ms.channel.unauthorized'}"},
		{"ms.channel.unauthorized", "hosts", "{'event': 'ms.channel.unauthorized'}"},
		{"27182818", "27182818", "{}"},
	} {
		for _, mode := range []device.PairMode{device.PairIfNeeded, device.PairAgain} {
			fresh(t, living)
			tv := newFakeTV(t)
			tv.set(func() { tv.deny, tv.from = c.event, c.from })
			s, _ := tv.driver().Connect(context.Background(), mode)
			err := s.Key(context.Background(), "up")
			s.Close()
			want := "TV at 127.0.0.1 didn't take the key press (" + c.want + "). Is it on and paired?"
			if err == nil || err.Error() != want {
				t.Errorf("%q from %q: %v", c.event, c.from, err)
			}
		}
	}
	if s := rimokonlog.HideSecrets("31415926"); s != "a key" { // the fake's refusals carry it as "token"
		t.Errorf("said %q", s)
	}
}

// A token is noted however it comes: sent, or just issued, before it's saved.
func TestTokensAreNoted(t *testing.T) {
	fresh(t, living)
	tv := newFakeTV(t)
	tv.set(func() { tv.next = "17320508" })
	config.WritePrivate(filepath.Join(config.KeysDir(), "living.samsung-token"), []byte("22360679"))
	s := &session{d: tv.driver()} // not by Connect, which notes what's saved
	if _, err := s.open(context.Background()); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if got := rimokonlog.HideSecrets("22360679 17320508"); got != "a key a key" {
		t.Errorf("said %q", got)
	}
}

// With no address, the app list is an error, not the IDs Beam knows; so is an app to open.
func TestAppsWithNoAddress(t *testing.T) {
	fresh(t, living)
	d := newFakeTV(t).driver()
	d.host = ""
	list, err := connect(t, d).Apps(context.Background())
	if len(list) != 0 || err == nil || errors.Is(err, device.ErrUnsupported) || err.Error() != "no TV set up yet. Run: rimokon setup" {
		t.Errorf("%v %v", list, err)
	}
}

// beam tv host is the address a command would use.
func TestHost(t *testing.T) {
	fresh(t, living)
	d := newFakeTV(t).driver()
	if h, err := d.Host(context.Background()); err != nil || h != "127.0.0.1" {
		t.Errorf("%q %v", h, err)
	}
	t.Setenv("SAMSUNGTV_HOST", "127.0.0.7")
	if h, _ := d.Host(context.Background()); h != "127.0.0.7" {
		t.Errorf("with an override: %q", h)
	}
	t.Setenv("SAMSUNGTV_HOST", "")
	d.host = ""
	if _, err := d.Host(context.Background()); err == nil || err.Error() != "no TV set up yet. Run: rimokon setup" {
		t.Errorf("none set up: %v", err)
	}
}
