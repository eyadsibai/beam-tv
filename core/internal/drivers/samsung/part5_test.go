package samsung

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

// The driver beam opened is for another TV: living, at an address nothing answers on.
const elsewhere = "BEAM_TV=living\nBEAM_TV_living=\"samsung 127.0.0.9 mac=02:00:00:00:00:09\"\n"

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
	want := "BEAM_TV=samsung\nBEAM_TV_living=\"samsung 127.0.0.9 mac=02:00:00:00:00:09\"\n" +
		"BEAM_TV_samsung='samsung 127.0.0.1 mac=02:00:00:00:00:30'\n"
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
		{"denied", "", "pairing failed: {'event': 'ms.channel.unauthorized', 'from': 'host'}",
			func(tv *fakeTV) { tv.deny = "ms.channel.unauthorized" }, true},
		{"an override", "127.0.0.1", "SAMSUNGTV_HOST and an address to pair both name a TV; " +
			"unset SAMSUNGTV_HOST, or run beam pair without an address", func(*fakeTV) {}, false},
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
	line, err := tv.driver().PairAt(context.Background(), "127.0.0.1", &bytes.Buffer{})
	if err == nil || line != "" || !strings.HasPrefix(err.Error(), "can't save the TV in Beam's settings: ") ||
		strings.Contains(err.Error(), "12345678") {
		t.Errorf("%q %v", line, err)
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
	if _, err := d.Host(context.Background()); err == nil || err.Error() != "no TV set up yet. Run: beam setup" {
		t.Errorf("none set up: %v", err)
	}
}
