//go:build linux

package status

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
	"github.com/eyadsibai/rimokon/core/internal/sim/samsung"
)

// forgotten is a home paired with a TV that has forgotten it since: it asks whether to pair when it's
// shown the key, and nobody allows it.
type forgotten struct {
	*contract.Home
	t    *testing.T
	kind string
	sim  *contract.Sim
	host string
}

func forgets(t *testing.T, kind string, said to) forgotten {
	t.Helper()
	f := forgotten{Home: contract.New(t), t: t, kind: kind}
	f.sim = contract.NewSim(t, func() (contract.Simulator, error) {
		if kind == "lg" {
			return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
		}
		return samsung.Start(samsung.Options{Host: contract.Loopback(t, samsung.Ports...)})
	})
	f.host = f.sim.Host()
	f.at(f.host)
	f.sim.Set(said)
	f.run(0, "pair")
	f.sim.Set(to{"forget": true, "pairing": "deny"})
	return f
}

func (f forgotten) at(host string) {
	f.ConfigTOML("default='living'\n[tv.living]\nkind='" + f.kind + "'\nhost='" + host + "'\n")
}

// run runs rimokon, which must exit with code (-1: any), and says how often the TV asked meanwhile.
func (f forgotten) run(code int, words ...string) (asked int, out string) {
	f.t.Helper()
	before := f.asked()
	r := f.Beam(words...)
	if code >= 0 && r.Code != code {
		f.t.Fatalf("%v: exit %d %q", words, r.Code, r.Err)
	}
	time.Sleep(100 * time.Millisecond)
	return f.asked() - before, r.Out
}

func (f forgotten) asked() int {
	var s struct{ Prompts int }
	f.sim.State(&s)
	return s.Prompts
}

// looks is what a bar and an app do by themselves, once.
func (f forgotten) looks() (asked int) {
	for _, words := range []string{"status --json", "apps --json --refresh"} {
		n, _ := f.run(0, strings.Fields(words)...)
		asked += n
	}
	return asked
}

// paired is what status --json says of it: nil when it doesn't.
func (f forgotten) paired() any {
	f.t.Helper()
	_, out := f.run(0, "status", "--json")
	var s struct{ TV map[string]any }
	must(f.t, json.Unmarshal([]byte(out), &s))
	return s.TV["paired"]
}

// Once a TV has refused a key, nothing that nobody typed shows it that key again (#884): a person's
// command does, and pairing ends it.
func TestARefusedKeyIsntShownAgain(t *testing.T) {
	for _, c := range []struct {
		name, kind string
		said       to
	}{
		{"lg", "lg", to{}},
		{"samsung", "samsung", to{}},
		{"samsung without a token", "samsung", to{"issue_token": false}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := forgets(t, c.kind, c.said)
			if n := f.looks(); n > 1 {
				t.Errorf("the first look: the TV asked %d times", n)
			}
			if n := f.looks() + f.looks(); n != 0 {
				t.Errorf("two looks more: the TV asked %d times", n)
			}
			if is := f.paired(); is != false {
				t.Errorf("status says paired: %v", is)
			}
			if n, _ := f.run(-1, "tv", "key", "UP"); n != 1 {
				t.Errorf("a person's command: the TV asked %d times", n)
			}
			if n := f.looks(); n != 0 {
				t.Errorf("a look after it: the TV asked %d times", n)
			}
			f.sim.Set(to{"pairing": "accept"})
			f.run(0, "tv", "key", "UP") // the person says yes at the TV this time
			if n, is := f.looks(), f.paired(); n != 0 || is != nil {
				t.Errorf("once it's paired: the TV asked %d times; status says paired: %v", n, is)
			}
			if r := f.With("BEAM_NO_PAIRING=1").Beam("tv", "key", "UP"); r.Code != 0 {
				t.Errorf("a key from the phone's page, once it's paired: exit %d %q", r.Code, r.Err)
			}
		})
	}
}

// A refusal is about that key: another is shown. (That goes for the address too: pair's own test.)
func TestARefusalIsForOneKey(t *testing.T) {
	for _, kind := range []string{"lg", "samsung"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			f := forgets(t, kind, to{})
			f.run(-1, "tv", "key", "UP")
			if n := f.looks(); n != 0 {
				t.Fatalf("the TV asked %d times", n)
			}
			file := map[string]string{"lg": "lg-client-key", "samsung": "samsung-token"}[kind]
			f.File("config/beam/keys/living."+file, "11112222", 0o600)
			if n := f.looks(); n != 1 {
				t.Errorf("with another key: the TV asked %d times", n)
			}
		})
	}
}

// Some older Samsung TVs let a computer in without giving it a key. That's paired too, once
// a person's command got in.
func TestASamsungWithoutATokenIsPaired(t *testing.T) {
	t.Parallel()
	f := forgets(t, "samsung", to{"issue_token": false})
	f.sim.Set(to{"pairing": "accept"})
	f.run(0, "tv", "key", "UP")
	if r := f.With("BEAM_NO_PAIRING=1").Beam("tv", "key", "UP"); r.Code != 0 {
		t.Errorf("a key from the phone's page: exit %d %q", r.Code, r.Err)
	}
	if n, is := f.looks(), f.paired(); n != 0 || is != nil {
		t.Errorf("the TV asked %d times; status says paired: %v", n, is)
	}
}
