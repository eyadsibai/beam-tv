//go:build linux || darwin

package contract

import (
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
)

// sealCase is a run to try under the lab's rules: in a new home, spoilt so, with these arguments
// (discover, if none).
type sealCase struct {
	spoil func(h *Home) *Home
	args  []string
}

func (c sealCase) try(t *testing.T, n *Network) error {
	h := New(t)
	if c.spoil != nil {
		h = c.spoil(h)
	}
	args := c.args
	if args == nil {
		args = []string{"discover"}
	}
	return sealed(h.Dir, args, h.input, h.env, n)
}

// The lab's exception to the seal (lab_linux.go): a run in a lab whose check passed may search
// the network, and may be given TEST-NET-1's addresses and IPv6 link-local ones. Nothing else
// changes, and outside a lab nothing changes at all.
func TestTheLabsRules(t *testing.T) {
	t.Parallel()
	lab, failed := &Network{checked: true}, &Network{}
	config := func(text string) func(h *Home) *Home {
		return func(h *Home) *Home { h.File("config/beam/config", text, 0o600); return h }
	}
	env := func(kv string) func(h *Home) *Home { return func(h *Home) *Home { return h.With(kv) } }
	stdin := func(text string) func(h *Home) *Home { return func(h *Home) *Home { return h.Input(text) } }
	for name, c := range map[string]sealCase{
		"the search on": {env("BEAM_NO_DISCOVERY="), nil},
		"the switch unset": {func(h *Home) *Home {
			without := *h
			without.env = maps.Clone(h.env)
			delete(without.env, "BEAM_NO_DISCOVERY")
			return &without
		}, nil},
		"a TEST-NET argument":   {nil, []string{"setup", "192.0.2.50"}},
		"a TV as an argument":   {nil, []string{"-t", "lg:192.0.2.10", "status"}},
		"a number":              {nil, []string{"setup", "0xc0000209"}}, // 192.0.2.9
		"a link-local argument": {nil, []string{"setup", "fe80::1"}},
		// One address, read whole: 1::2, the groups after its first colon, isn't another
		"link-local, groups after fe80": {nil, []string{"setup", "fe80:1::2"}},
		"link-local, a kind before it":  {nil, []string{"-t", "lg:fe80:1::2", "status"}},
		"link-local, written in full":   {nil, []string{"setup", "fe80:0:0:0:0:0:0:2"}},
		"a TEST-NET TV":                 {config(`BEAM_TV_living="lg 192.0.2.10"` + "\n"), nil},
		"a speaker":                     {config("BEAM_SONOS_arc=192.0.2.16\n"), nil},
		"a TV in the environment":       {env("LGTV_HOST=192.0.2.10"), nil},
		"stdin":                         {stdin("192.0.2.9\n"), nil},
		"JSON":                          {config(`{"host": "192.0.2.9"}`), nil},
	} {
		t.Run("taken in a lab: "+name, func(t *testing.T) {
			t.Parallel()
			if err := c.try(t, lab); err != nil {
				t.Errorf("refused in a lab: %v", err)
			}
			for what, n := range map[string]*Network{"without a lab": nil, "in a lab whose check failed": failed} {
				if c.try(t, n) == nil {
					t.Errorf("taken %s", what)
				}
			}
		})
	}
	outside := t.TempDir()
	for name, c := range map[string]sealCase{
		"10.x":                           {nil, []string{"setup", "10.0.0.5"}},
		"192.168.x":                      {nil, []string{"setup", "192.168.1.20"}},
		"100.64.x":                       {nil, []string{"setup", "100.64.0.1"}},
		"TEST-NET-2":                     {nil, []string{"setup", "198.51.100.1"}},
		"TEST-NET-3":                     {nil, []string{"setup", "203.0.113.9"}},
		"next to TEST-NET-1":             {nil, []string{"setup", "192.0.3.1"}},
		"a number":                       {nil, []string{"setup", "0x0a000001"}},
		"global IPv6":                    {nil, []string{"setup", "2001:db8::1"}},
		"unique local IPv6":              {nil, []string{"setup", "fd00::9"}},
		"global IPv6, groups after 2001": {nil, []string{"setup", "2001:db8:1::2"}},
		"unique local, a kind before it": {nil, []string{"-t", "lg:fd00:1::2", "status"}},
		"global IPv6 after a loopback":   {nil, []string{"setup", "::1:2001:db8::1"}},
		"IPv4 link-local":                {nil, []string{"setup", "169.254.1.1"}},
		"the search on, as 0":            {env("BEAM_NO_DISCOVERY=0"), nil},
		"a .local name":                  {nil, []string{"setup", "tv.local"}},
		"a .lan name":                    {nil, []string{"-t", "lg:tv.lan", "status"}},
		"a name":                         {config(`BEAM_TV_living="lg tv"` + "\n"), nil},
		"a TV in the config":             {config(`BEAM_TV_living="lg 10.0.0.5"` + "\n"), nil},
		"a proxy":                        {env("https_proxy=http://192.168.1.2:8080"), nil},
		"stdin":                          {stdin("10.0.0.5\n"), nil},
		"HOME":                           {env("HOME=" + outside), nil},
		"a desktop":                      {env("WAYLAND_DISPLAY=wayland-1"), nil},
		"the session bus":                {env("DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1/bus"), nil},
		"a config that turns the switch": {config("BEAM_NO_DISCOVERY=\n"), nil},
	} {
		t.Run("refused in a lab too: "+name, func(t *testing.T) {
			t.Parallel()
			if c.try(t, lab) == nil {
				t.Error("taken in a lab")
			}
		})
	}
}

// What a lab lets its runs have isn't any other home's, though it's this binary's: Lab(t)
// holds the exception in the value it gives the test that asked, and nowhere else.
func TestTheLabsRules_OnlyItsOwnRuns(t *testing.T) {
	t.Parallel()
	Lab(t)
	h := New(t)
	for what, try := range map[string]func(h *Home){
		"the search":   func(h *Home) { h.With("BEAM_NO_DISCOVERY=").Beam("discover") },
		"an address":   func(h *Home) { h.Beam("setup", "192.0.2.50") },
		"a link-local": func(h *Home) { h.Beam("setup", "fe80::1") },
		"a config": func(h *Home) {
			h.Config(`BEAM_TV_living="lg 192.0.2.10"`)
			defer os.Remove(h.Path("config/beam/config"))
			h.Beam("status")
		},
	} {
		if said := failures(t, h, try); !strings.Contains(said, "wasn't run") {
			t.Errorf("%s, in an ordinary home after a lab: %q", what, said)
		}
	}
	if _, err := os.Stat(h.Path("core-runs")); err == nil {
		t.Error("beam ran")
	}
}

// A run in a lab reaches the lab's devices, and they say what they heard.
func TestLab_ADeviceOnItsNetwork(t *testing.T) {
	t.Parallel()
	n := Lab(t)
	h := New(t)
	r := n.Run(h, []Device{{IP: "192.0.2.9", TCP: []int{3001}}, {IP: "192.0.2.10", Pages: map[string]Page{"/dd.xml": {Body: "<root/>"}}}},
		"bash", "-c", "exec 3<>/dev/tcp/192.0.2.9/3001 && exec 4<>/dev/tcp/192.0.2.10/49152 && printf 'GET /dd.xml HTTP/1.0\\r\\n\\r\\n' >&4 && cat <&4")
	r.Want(0, "HTTP/1.0 200 OK\r\nContent-Type: text/xml\r\nContent-Length: 7\r\n\r\n<root/>", "")
	if got := r.Heard["192.0.2.9"].TCP[3001]; got != 1 {
		t.Errorf("3001 was connected to %d times, want 1", got)
	}
	if got := r.Heard["192.0.2.10"].HTTP; !slices.Equal(got, []string{"/dd.xml"}) {
		t.Errorf("192.0.2.10 was asked for %q", got)
	}
}

// A lab is its test's: it ends with that test, and its rules are for that test's runs. A
// home of another test can't run in it; one of a subtest of the lab's test can.
func TestLab_OnlyItsOwnTestsHomes(t *testing.T) {
	t.Parallel()
	n := Lab(t)
	h := New(t)
	for _, c := range []struct {
		name    string
		refused bool
	}{{"TestSomeoneElse", true}, {t.Name() + "Too", true}, {t.Name() + "/sub", false}} {
		r := &recorder{TB: asTest{t, c.name}}
		as := *h
		as.t = r
		done := make(chan struct{})
		go func() {
			defer close(done)
			n.Run(&as, nil, "bash", "-c", "true").Want(0, "", "")
		}()
		<-done
		said := strings.Join(r.said, "\n")
		if refused := strings.Contains(said, "the lab is "+t.Name()+"'s"); refused != c.refused || !refused && said != "" {
			t.Errorf("a home of %s: it said %q", c.name, said)
		}
	}
}

// asTest is t, named as another test.
type asTest struct {
	testing.TB
	name string
}

func (a asTest) Name() string { return a.name }
