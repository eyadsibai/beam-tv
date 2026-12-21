//go:build linux || darwin

package contract

import (
	"cmp"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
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
		return func(h *Home) *Home { h.File("config/beam/config.toml", text, 0o600); return h }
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
		"a TEST-NET TV":                 {config("[tv.living]\nkind = 'lg'\nhost = '192.0.2.10'\n"), nil},
		"a speaker":                     {config("[speaker.arc]\nkind = 'sonos'\nhost = '192.0.2.16'\n"), nil},
		"a TV in the environment":       {env("LGTV_HOST=192.0.2.10"), nil},
		"stdin":                         {stdin("192.0.2.9\n"), nil},
		"JSON": {func(h *Home) *Home {
			h.must(os.MkdirAll(h.Path("state/beam"), 0o700))
			h.File("state/beam/test.json", `{"host": "192.0.2.9"}`, 0o600)
			return h
		}, nil},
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
	// The stand-ins for what setup runs as root, or that changes this computer, are the only
	// ones a run can reach: the real one in their place, or a folder of real ones on the PATH
	// ahead of them, is refused. A computer without one (CI has no omarchy, nor ufw) has a
	// real program out of the home under its name, which is refused the same, whatever it's
	// called
	real := func(name string) func(h *Home) *Home {
		return func(h *Home) *Home {
			path, err := exec.LookPath(name)
			if err != nil {
				path = "/bin/sh"
			}
			h.Stub(name, "exit 0")
			h.must(os.Remove(h.Path("bin", name)))
			h.must(os.Symlink(path, h.Path("bin", name)))
			return h
		}
	}
	// Behind them too: a program without a stand-in would be the real one
	path := func(dirs ...string) func(h *Home) *Home {
		return func(h *Home) *Home {
			h.Stub("sudo", "exit 0")
			return h.With("PATH=" + strings.ReplaceAll(strings.Join(dirs, ":"), "BIN", h.Path("bin")))
		}
	}
	for name, c := range map[string]sealCase{
		"the real sudo":                  {real("sudo"), nil},
		"the real systemctl":             {real("systemctl"), nil},
		"the real ufw":                   {real("ufw"), nil},
		"the real omarchy":               {real("omarchy"), nil},
		"one this computer hasn't":       {real("beam-contract-no-such-program"), nil},
		"real ones ahead on the PATH":    {path("/usr/bin", "/bin", "BIN"), nil},
		"real ones behind on the PATH":   {path("BIN", "/usr/bin", "/bin"), nil},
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
		"a name":                         {config("[tv.living]\nkind = 'lg'\nhost = 'tv'\n"), nil},
		"a TV in the config":             {config("[tv.living]\nkind = 'lg'\nhost = '10.0.0.5'\n"), nil},
		"a proxy":                        {env("https_proxy=http://192.168.1.2:8080"), nil},
		"stdin":                          {stdin("10.0.0.5\n"), nil},
		"HOME":                           {env("HOME=" + outside), nil},
		"a desktop":                      {env("WAYLAND_DISPLAY=wayland-1"), nil},
		"the session bus":                {env("DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1/bus"), nil},
		"a config that turns the switch": {func(h *Home) *Home { h.File("config/beam/learned", "BEAM_NO_DISCOVERY=\n", 0o600); return h }, nil},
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
	h.File("install/bin/beam", "#!/bin/sh\ntouch \"$HOME/beam-was-run\"\n", 0o755)
	for what, try := range map[string]func(h *Home){
		"the search":   func(h *Home) { h.With("BEAM_NO_DISCOVERY=").Beam("discover") },
		"an address":   func(h *Home) { h.Beam("setup", "192.0.2.50") },
		"a link-local": func(h *Home) { h.Beam("setup", "fe80::1") },
		"a config": func(h *Home) {
			h.ConfigTOML("[tv.living]\nkind = 'lg'\nhost = '192.0.2.10'\n")
			defer os.Remove(h.Path("config/beam/config.toml"))
			h.Beam("status")
		},
	} {
		if said := failures(t, h, try); !strings.Contains(said, "wasn't run") {
			t.Errorf("%s, in an ordinary home after a lab: %q", what, said)
		}
	}
	if _, err := os.Stat(h.Path("beam-was-run")); err == nil {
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

// A device can be one of the suite's programs, on its own address in the lab; one that isn't
// the suite's isn't run, and one that ends before it's ready says why.
func TestLab_ADeviceThatsAProgram(t *testing.T) {
	t.Parallel()
	n := Lab(t)
	h := New(t)
	greets := Device{IP: "192.0.2.9", Run: []string{"greeter", "192.0.2.9:7000"}, Ready: "ready on 192.0.2.9:7000"}
	n.Run(h, []Device{greets}, "bash", "-c", "exec 3<>/dev/tcp/192.0.2.9/7000 && cat <&3").Want(0, "hello\n", "")
	if r := n.Run(h, nil, "bash", "-c", "exec 3<>/dev/tcp/192.0.2.9/7000"); r.Code != 1 || !strings.Contains(r.Err, "Connection refused") {
		t.Errorf("after its run, the device is still there: exit %d, stderr %q", r.Code, r.Err)
	}
	for _, c := range []struct {
		device Device
		said   string
	}{
		{Device{IP: "192.0.2.9", Run: []string{"bash", "-c", "true"}}, `its device at 192.0.2.9 runs "bash", which isn't one of the suite's programs`},
		{Device{IP: "192.0.2.9", Run: []string{"greeter", "192.0.2.200:7000"}, Ready: "ready"}, `greeter ended before it said "ready": listen tcp 192.0.2.200:7000: bind: cannot assign requested address`},
	} {
		r := &recorder{TB: t}
		as := *h
		as.t = r
		done := make(chan struct{})
		go func() {
			defer close(done)
			n.Run(&as, []Device{c.device}, "bash", "-c", "true")
		}()
		<-done
		if said := strings.Join(r.said, "\n"); !strings.Contains(said, c.said) {
			t.Errorf("%v: it said %q", c.device.Run, said)
		}
	}
}

// A run in a lab on a terminal of its own: what's asked is answered, and each way it can end.
func TestLab_OnATerminal(t *testing.T) {
	t.Parallel()
	n := Lab(t)
	h := New(t)
	asks := `read -p "name? " a && echo "got $a" && read -p "again? " b && echo "and $b"`
	// One that ignores Ctrl-C, so the terminal shows each one typed (two signals close together
	// can arrive as one), and ends by itself
	counts := `trap '' INT; read -t 3 -p "name? " a; exit 3`
	for _, c := range []struct {
		name    string
		answers []Answer
		code    int
		out     string
		script  string
	}{
		{"both", []Answer{{After: "name? ", Type: "den"}, {After: "again? ", Type: "x"}}, 0, "name? den\ngot den\nagain? x\nand x\n", ""},
		{"Ctrl-C", []Answer{{After: "name? ", Type: "\x03"}}, 130, "name? ^C", ""},
		{"the end of input", []Answer{{After: "name? ", Type: "\x04"}}, 1, "name? ", ""},
		{"SIGTERM", []Answer{{After: "name? ", Signal: syscall.SIGTERM}}, 143, "name? ", ""},
		{"Ctrl-C twice", []Answer{{After: "name? ", Type: "\x03", Twice: true}}, 130, "name? ^C", ""},
		{"Ctrl-C twice, both seen", []Answer{{After: "name? ", Type: "\x03", Twice: true}}, 3, "name? ^C^C", counts},
		{"a closed terminal", []Answer{{After: "name? ", Close: true}}, 129, "name? ", ""},
	} {
		r := n.RunOnATerminal(h, nil, c.answers, "bash", "-c", cmp.Or(c.script, asks))
		// A closed terminal is the end of the input and SIGHUP together: either may end it first
		if c.name == "a closed terminal" && r.Code == 1 {
			r.Code = 129
		}
		if r.Code != c.code || r.Out != c.out {
			t.Errorf("%s: exit %d, %q; want %d, %q (stderr %q)", c.name, r.Code, r.Out, c.code, c.out, r.Err)
		}
	}
}

// Each question has its time, whatever a run's limit: three questions that each take most of
// theirs aren't cut short at the limit, which a run that asks nothing has. (CI asked three
// 50 s apart, and the run was killed at 90 s with nothing of what it had shown.)
func TestLab_OnATerminal_QuestionsPastARunsLimit(t *testing.T) {
	t.Parallel()
	n := Lab(t)
	n.limit = 5 * time.Second
	h := New(t).With(questionWait + "=4s")
	asks := `read -p "one? " a; sleep 3; read -p "two? " b; sleep 3; read -p "three? " c; echo "got $a$b$c"`
	answers := []Answer{{After: "one? ", Type: "x"}, {After: "two? ", Type: "y"}, {After: "three? ", Type: "z"}}
	n.RunOnATerminal(h, nil, answers, "bash", "-c", asks).Want(0, "one? x\ntwo? y\nthree? z\ngot xyz\n", "")
}

// A run killed at its limit says so, with what it had printed; on a terminal, with what the
// terminal had shown, and what it was waiting for.
func TestLab_ARunKilledAtItsLimitSaysSo(t *testing.T) {
	t.Parallel()
	n := Lab(t)
	n.limit = 2 * time.Second
	h := New(t)
	r := n.Run(h, nil, "bash", "-c", "echo before; exec sleep 30")
	if r.Out != "before\n" || !strings.Contains(r.Err, "killed at the lab's limit for a run, 2s") {
		t.Errorf("exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
	}
	// It asks late, is answered, and then goes on past the limit (2 s, and 5 s for the question)
	h = h.With(questionWait + "=5s")
	r = n.RunOnATerminal(h, nil, []Answer{{After: "one? ", Type: "x"}}, "bash", "-c",
		`sleep 4; read -p "one? " a; echo "got $a"; exec sleep 30`)
	for _, part := range []string{"killed at the lab's limit for a run, 7s", "while it waited for the command to end"} {
		if !strings.Contains(r.Err, part) {
			t.Errorf("no %q in stderr %q", part, r.Err)
		}
	}
	if r.Out != "one? x\ngot x\n" {
		t.Errorf("stdout %q", r.Out)
	}
}

// Each question has its time: a run that asks slowly, but asks, isn't given up on, however
// long all of them take (pairing a TV is a round trip a question, and CI can be slow).
func TestLab_OnATerminal_EachQuestionHasItsTime(t *testing.T) {
	t.Parallel()
	n := Lab(t)
	h := New(t).With(questionWait + "=3s")
	asks := `read -p "one? " a; sleep 2; read -p "two? " b; sleep 2; read -p "three? " c; echo "got $a$b$c"`
	answers := []Answer{{After: "one? ", Type: "x"}, {After: "two? ", Type: "y"}, {After: "three? ", Type: "z"}}
	n.RunOnATerminal(h, nil, answers, "bash", "-c", asks).Want(0, "one? x\ntwo? y\nthree? z\ngot xyz\n", "")
	// One that never comes is given up on in that time
	start := time.Now()
	r := n.RunOnATerminal(h, nil, []Answer{{After: "four? ", Type: "w"}}, "bash", "-c", "sleep 30")
	if took := time.Since(start); r.Code != 97 || took > 15*time.Second {
		t.Errorf("a question that never comes: exit %d after %v; stderr %q", r.Code, took, r.Err)
	}
}
