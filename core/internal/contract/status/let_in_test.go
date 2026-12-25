//go:build linux

package status

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/samsung"
)

// letsIn is a home that a Samsung TV has let in without giving it a token.
func letsIn(t *testing.T, more to) forgotten {
	t.Helper()
	said := to{"issue_token": false, "token_auth": false}
	for k, v := range more {
		said[k] = v
	}
	f := forgets(t, "samsung", said)
	f.sim.Set(to{"pairing": "accept"})
	f.run(0, "pair")
	return f
}

// page is a key pressed on the phone's page: whether it reached the TV, and how often the TV asked.
func (f forgotten) page() (ok bool, asked int) {
	f.t.Helper()
	before := f.asked()
	r := f.With("BEAM_NO_PAIRING=1").Beam("tv", "key", "UP")
	return r.Code == 0, f.asked() - before
}

func (f forgotten) wantPage(when string, want bool) {
	f.t.Helper()
	if ok, asked := f.page(); ok != want || asked != 0 {
		f.t.Errorf("%s: a key from the phone's page got through: %t; the TV asked %d times", when, ok, asked)
	}
}

// asOlderVersion removes what a version before this one didn't write.
func (f forgotten) asOlderVersion() {
	f.t.Helper()
	notes, _ := filepath.Glob(filepath.Join(f.Path("config/beam/keys"), "*.said"))
	if len(notes) != 1 {
		f.t.Fatalf("notes: %q", notes)
	}
	must(f.t, os.Remove(notes[0]))
}

// A Samsung that gives no token, paired by an older version, needs no new pairing (#884): its list of
// apps, or its not giving one, shows that it let this computer in. Failing that, the first command does.
func TestASamsungWithoutATokenPairedEarlier(t *testing.T) {
	for _, c := range []struct {
		name  string
		more  to
		looks bool // the bar has asked for the TV's apps
		works bool // at once
	}{
		{"its apps are saved", to{}, true, true},
		{"it wouldn't list its apps", to{"list_apps": false}, true, true},
		{"nothing is saved", to{}, false, false},
		{"it says it gives tokens", to{"token_auth": true}, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := letsIn(t, c.more)
			if c.looks {
				f.looks()
			}
			f.asOlderVersion()
			f.wantPage("at first", c.works)
			if n, _ := f.run(0, "tv", "key", "UP"); n != 0 {
				t.Errorf("a person's command: the TV asked %d times", n)
			}
			f.wantPage("after a person's command", true)
			if is := f.paired(); is != nil {
				t.Errorf("status says paired: %v", is)
			}
		})
	}
}

// That a TV let this computer in holds until it refuses it, for that TV alone, and pairing again
// settles it anew (#884).
func TestALetInEnds(t *testing.T) {
	for _, older := range []bool{false, true} {
		name := map[bool]string{false: "noted", true: "paired by an older version"}[older]
		start := func(t *testing.T) forgotten {
			t.Parallel()
			f := letsIn(t, to{})
			f.looks()
			if older {
				f.asOlderVersion()
			}
			return f
		}
		t.Run(name+", the TV refuses a command", func(t *testing.T) {
			f := start(t)
			f.sim.Set(to{"forget": true, "pairing": "deny"})
			f.run(-1, "tv", "key", "UP")
			f.wantPage("refused", false)
			if is := f.paired(); is != false {
				t.Errorf("status says paired: %v", is)
			}
		})
		t.Run(name+", the TV refuses a pairing", func(t *testing.T) {
			f := start(t)
			f.sim.Set(to{"forget": true, "pairing": "deny"})
			f.run(-1, "pair")
			f.wantPage("refused", false)
			f.sim.Set(to{"pairing": "accept"})
			f.run(0, "pair")
			f.wantPage("paired again", true)
		})
		t.Run(name+", paired again, with a token", func(t *testing.T) {
			f := start(t)
			f.sim.Set(to{"forget": true, "issue_token": true})
			f.run(0, "pair")
			f.wantPage("paired again", true)
			f.sim.Set(to{"forget": true, "pairing": "deny"})
			if n := f.looks() + f.looks(); n != 1 {
				t.Errorf("once it has forgotten the token: the TV asked %d times", n)
			}
		})
	}
	t.Run("another TV has the address", func(t *testing.T) {
		t.Parallel()
		f := letsIn(t, to{})
		f.sim.Close()
		f.sim = contract.NewSim(t, func() (contract.Simulator, error) {
			return samsung.Start(samsung.Options{Host: f.host, MAC: "02:00:00:00:00:31", NoToken: true, Pairing: "deny"})
		})
		f.wantPage("another TV", false)
		if n := f.looks(); n != 0 {
			t.Errorf("a look: the TV asked %d times", n)
		}
		if is := f.paired(); is != false {
			t.Errorf("status says paired: %v", is)
		}
		f.sim.Set(to{"pairing": "accept"})
		f.run(0, "tv", "key", "UP") // the person says yes at the new TV
		f.wantPage("once the new TV let it in", true)
	})
}
