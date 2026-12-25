//go:build linux || darwin

package rimokon

import (
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
	"github.com/eyadsibai/rimokon/core/internal/sim/samsung"
)

// noKey is what explain says of a TV whose pairing key isn't there.
func noKey(tv string) string {
	return "no pairing key for " + tv + " is saved on this computer; if it isn't paired yet, run: rimokon -t " + tv + " pair"
}

// Every kind of TV that keeps a pairing key is said to have none (#862), and only that: the TV isn't
// asked, and nothing is written.
func TestExplain_SaysThatATVHasNoPairingKey(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		kind     string
		ports    []int
		start    func(host string) (contract.Simulator, error)
		keys     []string
		complete bool // once its key is there
	}{
		{"lg", lg.Ports, func(host string) (contract.Simulator, error) { return lg.Start(lg.Options{Host: host}) },
			[]string{"den.lg-client-key"}, true},
		{"samsung", samsung.Ports, func(host string) (contract.Simulator, error) { return samsung.Start(samsung.Options{Host: host}) },
			[]string{"den.samsung-token"}, true},
		{"androidtv", nil, nil, []string{"androidtv-cert.pem", "androidtv-key.pem"}, false},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			host, state := "127.0.0.9", func() any { return nil }
			if tc.start != nil {
				host = contract.Loopback(t, tc.ports...)
				sim := contract.NewSim(t, func() (contract.Simulator, error) { return tc.start(host) })
				state = func() (s any) { sim.State(&s); return s }
			}
			h := contract.New(t)
			h.ConfigTOML(fmt.Sprintf("default = 'den'\n[tv.den]\nkind = %q\nhost = %q\n[tv.attic]\nkind = %[1]q\nhost = '127.0.0.10'\n", tc.kind, host))
			must(t, os.MkdirAll(h.Path("config/beam/keys"), 0o700))
			before, files := state(), explainFiles(t, h)
			explain := func(h *contract.Home, args ...string) explainPlan {
				return readExplain(t, h.Beam(append([]string{"explain", "--json"}, args...)...), 0)
			}
			for _, args := range [][]string{{"vol", "20"}, {"tv", "mute"}, {"off"}, {"status", "--json"}, {"tv", "status"},
				{"app", "netflix"}, {"key", "up"}, {"play"}} {
				if p := explain(h, args...); p.Complete || !slices.Contains(p.Notes, noKey("den")) {
					t.Errorf("%q: complete %v, %q; want %q", args, p.Complete, p.Notes, noKey("den"))
				}
			}
			for _, args := range [][]string{{"pair"}, {"tv", "pair"}, {"tv", "help"}, {"tv", "host"}, {"test-screen"}} {
				if r := h.Beam(append([]string{"explain"}, args...)...); r.Out == "" || strings.Contains(r.Out, "no pairing key") {
					t.Errorf("%q needs no key: exit %d, %q", args, r.Code, r.Out)
				}
			}
			if p := explain(h, "-t", "attic", "vol", "20"); !slices.Contains(p.Notes, noKey("attic")) || slices.Contains(p.Notes, noKey("den")) {
				t.Errorf("attic: %q", p.Notes)
			}
			if r := h.Beam("explain", "vol", "20"); r.Code != 0 || !strings.Contains(r.Out, noKey("den")) {
				t.Errorf("without --json: exit %d, %q", r.Code, r.Out)
			}
			if !reflect.DeepEqual(files, explainFiles(t, h)) {
				t.Error("explain wrote something")
			}
			for _, key := range tc.keys {
				h.File("config/beam/keys/"+key, "synthetic key", 0o600)
			}
			p := explain(h, "vol", "20")
			if slices.Contains(p.Notes, noKey("den")) || p.Complete != tc.complete {
				t.Errorf("with a key: complete %v, %q", p.Complete, p.Notes)
			}
			if !reflect.DeepEqual(before, state()) {
				t.Error("explain asked a TV")
			}
		})
	}
}

// The key goes by the TV that was picked, also when a variable gives another one's address.
func TestExplain_TheKeyIsThePickedTVs(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.ConfigTOML("default = 'den'\n[tv.den]\nkind = 'lg'\nhost = '127.0.0.9'\n[tv.attic]\nkind = 'lg'\nhost = '127.0.0.10'\n")
	saveLGKeys(t, h, "attic")
	h = h.With("LGTV_HOST=127.0.0.10")
	p := readExplain(t, h.Beam("explain", "--json", "vol", "20"), 0)
	if len(p.Targets) != 1 || p.Targets[0].Name != "attic" || !slices.Contains(p.Notes, noKey("den")) {
		t.Errorf("%+v", p)
	}
}

// A kind that keeps no key, a speaker, and an LG TV that's yet to be found have nothing to be said of them.
func TestExplain_SaysNothingOfAKeyWhereThereIsNone(t *testing.T) {
	t.Parallel()
	for conf, args := range map[string][]string{
		"default = 'den'\n[tv.den]\nkind = 'dlna'\nhost = '127.0.0.9'\n":                                                                   {"vol", "20"},
		"default = 'den'\n[tv.den]\nkind = 'chromecast'\nhost = '127.0.0.9'\n":                                                             {"vol", "20"},
		"default = 'den'\n[tv.den]\nkind = 'lg'\nhost = '127.0.0.9'\nspeaker = 'arc'\n[speaker.arc]\nkind = 'sonos'\nhost = '127.0.0.8'\n": {"vol", "20"},
		"": {"tv", "vol", "20"},
	} {
		h := contract.New(t)
		h.ConfigTOML(conf)
		if r := h.Beam(append([]string{"explain", "--json"}, args...)...); r.Code != 0 || strings.Contains(r.Out, "pair") {
			t.Errorf("%q: exit %d, %s", conf, r.Code, r.Out)
		}
	}
}

// alert has its own way to pick a TV, and says it too.
func TestExplain_AnAlertSaysThatATVHasNoPairingKey(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.ConfigTOML("[tv.den]\nkind = 'lg'\nhost = '127.0.0.9'\n")
	if p := readExplain(t, h.Beam("-t", "den", "explain", "--json", "alert", "tea"), 0); !slices.Contains(p.Notes, noKey("den")) {
		t.Errorf("without a key: %q", p.Notes)
	}
	saveLGKeys(t, h, "den")
	if p := readExplain(t, h.Beam("-t", "den", "explain", "--json", "alert", "tea"), 0); slices.Contains(p.Notes, noKey("den")) {
		t.Errorf("with a key: %q", p.Notes)
	}
}

// saveLGKeys has the LG TVs of these names paired, as far as this computer's files say.
func saveLGKeys(t *testing.T, h *contract.Home, tvs ...string) {
	t.Helper()
	must(t, os.MkdirAll(h.Path("config/beam/keys"), 0o700))
	for _, tv := range tvs {
		h.File("config/beam/keys/"+tv+".lg-client-key", "synthetic key", 0o600)
	}
}
