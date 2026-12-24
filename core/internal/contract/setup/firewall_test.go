//go:build linux || darwin

package setup

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

// What's asked of ufw through sudo, word for word: people are shown it. In the lab, which
// hides this computer's own rules.

const (
	rule    = "### tuple ### allow any 8765 0.0.0.0/0 any 192.0.2.9 in comment=00\n"
	add     = "ufw allow from 192.0.2.9 to any port 8765 comment rimokon: rimokon cast (tcp+udp 8765)"
	shown   = "ufw allow from 192.0.2.9 to any port 8765 comment 'rimokon: rimokon cast (tcp+udp 8765)'"
	deleted = "ufw delete allow from 192.0.2.9 to any port 8765"
)

func newFirewall(t *testing.T) *home {
	t.Helper()
	h := newHome(t)
	h.write("default = 'box'\n[tv.box]\nkind = 'dlna'\nhost = '192.0.2.9'\n[tv.desk]\nkind = 'cec'\nhost = 'auto'\n")
	return h
}

// firewall is beam <args> in the lab, the search off: it ended so, and sudo was asked to run
// these (but for reading the rules).
func (h *home) firewall(args []string, code int, out, err any, sudo ...string) {
	h.t.Helper()
	must(h.t, removeFile(h.Path(sudoRuns)))
	want(h.t, h.lab.Beam(h.Home, nil, args...), code, out, err)
	if ran := h.sudo(); !slices.Equal(ran, sudo) {
		h.t.Errorf("beam %s: sudo ran %q, want %q", strings.Join(args, " "), ran, sudo)
	}
}

// asksFor is what's shown before sudo asks for a password: each command, word for word.
func asksFor(commands ...string) string {
	var b strings.Builder
	for _, c := range append([]string{"cat /etc/ufw/user.rules"}, commands...) {
		b.WriteString("running:  sudo " + c + "\n")
	}
	return b.String()
}

var adding = regexp.MustCompile(`\Aadding: `)

func TestFirewall_LettingTheTVInAndOut(t *testing.T) {
	h := newFirewall(t)
	fw := []string{"firewall"}
	h.ufw("", false)
	h.firewall(fw, 0, "adding:   rimokon cast (tcp+udp 8765)\ndone. 192.0.2.9 can now reach this machine for casting.\n", asksFor(shown), add)
	h.firewall([]string{"firewall", "remove"}, 0, "", asksFor())
	h.with("DLNA_PORT=8799").firewall(fw, 0, regexp.MustCompile(`\Aadding:   rimokon cast \(tcp\+udp 8799\)\n`),
		asksFor(strings.ReplaceAll(shown, "8765", "8799")), strings.ReplaceAll(add, "8765", "8799"))
	h.ufw(rule, false)
	h.firewall(fw, 0, "ok:       rimokon cast (tcp+udp 8765)\n", asksFor())
	h.firewall([]string{"firewall", "remove"}, 0, "removing: rimokon cast (tcp+udp 8765)\n", asksFor(deleted), deleted)
	h.ufw("### tuple ### allow any any 0.0.0.0/0 any 192.0.2.9 in\n", false)
	h.firewall(fw, 0, "the firewall already allows everything from 192.0.2.9\n", asksFor())
}

// DLNA_PORT=0 has the caster take any free port as it starts casting, which no rule can
// follow: beam firewall says so before sudo asks for a password (#625).
func TestFirewall_APortChosenEachTime(t *testing.T) {
	h := newFirewall(t)
	refused := "beam: DLNA_PORT=0 has the caster take any free port as it starts casting, which a firewall rule can't follow: set DLNA_PORT to a port of its own (8765 by default) first\n"
	h.ufw("", false)
	h.with("DLNA_PORT=0").firewall([]string{"firewall"}, 1, "", refused)
	h.ufw(rule, false)
	h.with("DLNA_PORT=0").firewall([]string{"firewall", "remove"}, 1, "", refused)
	h.services()
	h.with("DLNA_PORT=0").firewall([]string{"firewall"}, 0, "no firewall service is running that Rimokon knows (ufw, firewalld, nftables, iptables).\n", "")
}

func TestFirewall_AnotherTVsRuleIsntThisOnes(t *testing.T) {
	h := newFirewall(t)
	h.ufw(strings.Replace(rule, "192.0.2.9 ", "192.0.2.99 ", 1), false)
	h.firewall([]string{"firewall"}, 0, adding, asksFor(shown), add)
}

func TestFirewall_ARuleAboutSomethingElseIsntOne(t *testing.T) {
	// Traffic passed on to other computers, and one network interface's alone
	h := newFirewall(t)
	for _, port := range []string{"any", "8765"} {
		for _, r := range []string{"route:allow any " + port + " 0.0.0.0/0 any 192.0.2.9 in", "allow any " + port + " 0.0.0.0/0 any 192.0.2.9 in_eth0"} {
			h.ufw("### tuple ### "+r+"\n", false)
			h.firewall([]string{"firewall"}, 0, adding, asksFor(shown), add)
		}
	}
}

func TestFirewall_AnIPv6Address(t *testing.T) {
	// Only from a config written by hand: ufw keeps these rules in a file of their own. A
	// link-local one, which is the lab's
	h := newFirewall(t)
	h.write("default = 'box'\n[tv.box]\nkind = 'dlna'\nhost = 'fe80::9'\n")
	v6 := strings.NewReplacer("192.0.2.9", "fe80::9", "0.0.0.0/0", "::/0", "user.rules", "user6.rules").Replace
	fw := []string{"firewall"}
	h.ufw("", true)
	h.firewall(fw, 0, adding, v6(asksFor(shown)), v6(add))
	h.ufw(v6(rule), true)
	h.firewall(fw, 0, "ok:       rimokon cast (tcp+udp 8765)\n", v6(asksFor()))
	h.firewall([]string{"firewall", "remove"}, 0, "removing: rimokon cast (tcp+udp 8765)\n", v6(asksFor(deleted)), v6(deleted))
	h.ufw("### tuple ### allow any any ::/0 any fe80::9 in\n", true)
	h.firewall(fw, 0, "the firewall already allows everything from fe80::9\n", v6(asksFor()))
}

func TestFirewall_NothingToDo(t *testing.T) {
	h := newFirewall(t)
	h.ufw("", false)
	h.firewall([]string{"-t", "desk", "firewall"}, 0, "desk is controlled over HDMI-CEC, with no network, so there's nothing to let through.\n", "")
	h.services()
	h.firewall([]string{"firewall"}, 0, "no firewall service is running that Rimokon knows (ufw, firewalld, nftables, iptables).\n", "")
}

// services has systemctl say that only these firewall services are on.
func (h *home) services(on ...string) {
	says := ""
	for _, unit := range []string{"firewalld", "nftables", "iptables", "ip6tables", "netfilter-persistent", "shorewall", "firewall"} {
		if slices.Contains(on, unit) {
			says += "active\\n"
		} else {
			says += "inactive\\n"
		}
	}
	h.Stub("systemctl", `case "$*" in
"is-active -q ufw") exit `+map[bool]string{true: "0", false: "3"}[slices.Contains(on, "ufw")]+` ;;
"is-active firewalld nftables iptables ip6tables netfilter-persistent shorewall firewall") printf '`+says+`'; exit `+map[bool]string{true: "0", false: "3"}[len(on) > 0]+` ;;
*) echo "$*" >>"$HOME/odd"; exit 1 ;;
esac`)
}

// Another firewall than ufw isn't Rimokon's to change: what to let in there is said, and
// nothing is asked of sudo (#833).
func TestFirewall_AnotherThanUfw(t *testing.T) {
	h := newScreenFirewall(t)
	const (
		firewalld = "firewalld is running, and Rimokon only changes ufw: "
		sunshine  = ", and TCP 47984, 47989, 48010 and UDP 47998 to 48000 for the wireless screen"
	)
	h.ufw("", false)
	h.services("firewalld")
	h.firewall([]string{"firewall"}, 0, firewalld+"there, let 192.0.2.9 reach TCP and UDP 8765 for casting"+sunshine+".\n", "")
	h.firewall([]string{"-t", "kitchen", "firewall"}, 0, firewalld+"there, let 192.0.2.9 reach TCP and UDP 8765 for casting.\n", "")
	h.with("DLNA_PORT=8799").firewall([]string{"-t", "kitchen", "firewall"}, 0, firewalld+"there, let 192.0.2.9 reach TCP and UDP 8799 for casting.\n", "")
	h.with("DLNA_PORT=0").firewall([]string{"-t", "kitchen", "firewall"}, 0,
		firewalld+"casting picks a free port each time, which no rule can follow (set cast.dlna_port).\n", "")
	h.with("DLNA_PORT=0").firewall([]string{"firewall"}, 0, firewalld+"casting picks a free port each time, which no rule can follow (set cast.dlna_port); "+
		"there, let 192.0.2.9 reach TCP 47984, 47989, 48010 and UDP 47998 to 48000 for the wireless screen.\n", "")
	h.firewall([]string{"firewall", "remove"}, 0, firewalld+"remove there what you let in for the TV.\n", "")
	h.write("default = 'living'\n[tv.living]\nkind = 'lg'\n")
	h.firewall([]string{"firewall"}, 0, firewalld+"there, let the TV reach TCP and UDP 8765 for casting"+sunshine+".\n", "")
	h.Stub("systemctl", "exit 1")
	h.firewall([]string{"firewall"}, 0, "not checked: systemctl didn't say which firewall is on.\n", "")
	if odd := h.lines("odd"); len(odd) > 0 {
		t.Errorf("systemctl was asked %q", odd)
	}
}

// With ufw on as well, its rules are seen to, and the other firewall is said first.
func TestFirewall_UfwAndAnother(t *testing.T) {
	h := newFirewall(t)
	h.ufw("", false)
	h.services("ufw", "nftables")
	h.firewall([]string{"firewall"}, 0, "nftables is running too, and Rimokon only changes ufw: there, let 192.0.2.9 reach TCP and UDP 8765 for casting.\n"+
		"adding:   rimokon cast (tcp+udp 8765)\ndone. 192.0.2.9 can now reach this machine for casting.\n", asksFor(shown), add)
	h.ufw(rule, false)
	h.services("ufw", "nftables")
	h.firewall([]string{"firewall", "remove"}, 0, "removing: rimokon cast (tcp+udp 8765)\n", asksFor(deleted), deleted)
}

func TestFirewall_AUFWThatFailsIsSaid(t *testing.T) {
	h := newFirewall(t)
	notes := `echo "$*" >> '` + h.Path(sudoRuns) + "'\n"
	h.ufw("", false)
	h.Stub("sudo", notes+`[ "$1" = cat ] || exit 1`)
	h.firewall([]string{"firewall"}, 1, "adding:   rimokon cast (tcp+udp 8765)\n",
		asksFor(shown)+"beam: ufw didn't add it, so the TV still can't reach this machine\n", add)
	h.ufw(rule, false)
	h.Stub("sudo", notes+`[ "$1" = cat ] || exit 1`+"\ncat '"+h.rules()+"'")
	h.firewall([]string{"firewall", "remove"}, 1, "removing: rimokon cast (tcp+udp 8765)\n", asksFor(deleted)+"beam: ufw didn't remove it\n", deleted)
	h.Stub("sudo", "exit 1")
	h.firewall([]string{"firewall"}, 1, "", asksFor()+"beam: can't read /etc/ufw/user.rules to check the rules\n")
}

// Only an address in numbers goes to sudo: cli's TestFirewallOnlyAnAddressInNumbers, as the
// seal refuses a config with a TV set up by name.

func TestFirewall_Usage(t *testing.T) {
	h := newFirewall(t)
	h.firewall([]string{"firewall", "open"}, 1, "", "beam: usage: rimokon firewall [remove]\n")
}

// The first command somebody runs, without the lab, so on macOS too: the simulated LG TV is
// on this computer's own loopback address, which setup asks even with BEAM_NO_DISCOVERY=1.

// lgHome is a home whose TV, living, is a simulated LG TV of its own, already paired.
type lgHome struct {
	*home
	sim  *contract.Sim
	host string
}

func newLGHome(t *testing.T) *lgHome {
	t.Helper()
	t.Parallel()
	h := &lgHome{home: newHomeOnly(t)}
	h.sim = contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
	})
	h.host = h.sim.Host()
	h.home = h.with("no_proxy="+h.host, "NO_PROXY="+h.host)
	h.write("default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '" + h.host + "'\n")
	if r := h.Beam("tv", "status"); r.Code != 0 { // pairs
		t.Fatalf("beam tv status: exit %d, stderr %q", r.Code, r.Err)
	}
	must(t, removeFile(h.Path(logFile)))
	return h
}

type to = map[string]any

func TestOnThisComputer_AFirstTVAndASecondRunThatsStopped(t *testing.T) {
	h := newLGHome(t)
	h.forget()
	r := h.OnATerminal([]contract.Answer{asked("(one word, like living_room) [lg] ", "Den TV")}, "setup", h.host)
	if r.Code != 0 || !strings.Contains(r.Out, " — "+h.host+"  (LG webOS: full control)\n") || !strings.HasSuffix(r.Out, "\ndone. Try: rimokon status\n") {
		t.Fatalf("exit %d; the terminal shows %q, stderr %q", r.Code, r.Out, r.Err)
	}
	conf, key := h.conf(), keys+"/den_tv.lg-client-key"
	if !regexp.MustCompile(`\Adefault = 'den_tv'\n\[tv\.den_tv\]\nkind = 'lg'\nhost = '` + regexp.QuoteMeta(h.host) + `'\n(mac = '[0-9a-f:]+'\n)?\z`).MatchString(conf) {
		t.Errorf("the config is %q", conf)
	}
	was := h.read(key)
	h.Beam("wait-tv", "5").Want(0, "waiting for the TV (up to 5s)...\n", "")
	// The TV forgets this computer, and takes its time to ask again
	h.sim.Set(to{"forget": true, "stall_handshakes": 3})
	r = h.OnATerminal([]contract.Answer{asked("accept it)...", "\x03")}, "setup", h.host)
	if r.Code != 130 || h.conf() != conf || h.read(key) != was || !strings.Contains(r.Out, "[set up as den_tv]") {
		t.Errorf("exit %d, the config %q; the terminal shows %q", r.Code, h.conf(), r.Out)
	}
}

func TestOnThisComputer_ASecondCtrlC(t *testing.T) {
	// A TV that doesn't answer: the settings are back before anything ends setup
	h := newLGHome(t)
	h.forget()
	for _, old := range []string{"", "default = 'box'\n[tv.box]\nkind = 'dlna'\nhost = '127.250.250.250'\n"} {
		for _, twice := range []struct {
			answer contract.Answer
			code   int
		}{{contract.Answer{Type: "\x03", Twice: true}, 130}, {contract.Answer{Signal: syscall.SIGHUP, Twice: true}, 129}} {
			h.write(old)
			h.sim.Set(to{"forget": true, "stall_handshakes": 3})
			a := twice.answer
			a.After = "accept it)..."
			r := h.OnATerminal([]contract.Answer{asked("(one word, like living_room) [lg] ", "den"), a}, "setup", h.host)
			if r.Code != twice.code || h.conf() != old || strings.Count(r.Out, "\nstopping, and putting your settings back...\n") != 1 {
				t.Errorf("config %q, %+v: exit %d, the config %q; the terminal shows %q", old, twice.answer, r.Code, h.conf(), r.Out)
			}
			for _, k := range h.keyFiles() {
				if strings.HasPrefix(k, "den.") {
					t.Errorf("config %q, %+v: a key %s", old, twice.answer, k)
				}
			}
		}
	}
}

// forget is the TV knowing this computer no more, with no keys or config left here.
func (h *lgHome) forget() {
	h.sim.Set(to{"forget": true})
	for _, k := range h.keyFiles() {
		must(h.t, removeFile(h.Path(keys, k)))
	}
	h.write("")
}

func TestWaitTV_ATVThatComesUp(t *testing.T) {
	h := newLGHome(t)
	h.sim.Set(to{"power": "off"})
	up := time.AfterFunc(3*time.Second, func() { h.sim.Set(to{"power": "Active"}) })
	defer up.Stop()
	start := time.Now()
	h.Beam("wait-tv", "40").Want(0, "waiting for the TV (up to 40s)...\n", "")
	if took := time.Since(start); took < 3*time.Second { // not before it was up
		t.Errorf("it took %v", took)
	}
}

func TestWaitTV_OneThatDoesnt(t *testing.T) {
	h := newLGHome(t)
	h.sim.Set(to{"power": "off"})
	start := time.Now()
	h.Beam("wait-tv", "1").Want(1, "waiting for the TV (up to 1s)...\n", "beam: TV didn't come up within 1s\n")
	if took := time.Since(start); took >= 18*time.Second { // 1 s, and the last time it asked the TV
		t.Errorf("it took %v", took)
	}
}

func TestWaitTV_Usage(t *testing.T) {
	h := newLGHome(t)
	for _, word := range []string{"soon", "-1", ""} { // 1.5, which the seal reads as 1.0.0.5: cli's TestFirewallWithoutUfw
		h.Beam("wait-tv", word).Want(1, "", "beam: usage: rimokon wait-tv [seconds]\n")
	}
}

func TestWaitTV_AsLongAsItSays(t *testing.T) {
	// Off, and on but answering nothing: neither much less nor much more
	h := newLGHome(t)
	for _, c := range []struct {
		changes   to
		secs      int
		mostSecs  int
		resetting to
	}{{to{"power": "off"}, 5, 12, to{"power": "Active"}}, {to{"stall_handshakes": 99}, 6, 12, to{"stall_handshakes": 0}}} {
		h.sim.Set(c.changes)
		start := time.Now()
		n := strconv.Itoa(c.secs)
		h.Beam("wait-tv", n).Want(1, "waiting for the TV (up to "+n+"s)...\n", "beam: TV didn't come up within "+n+"s\n")
		if took := time.Since(start); took < time.Duration(c.secs)*time.Second || took >= time.Duration(c.mostSecs)*time.Second {
			t.Errorf("%v: it took %v", c.changes, took)
		}
		h.sim.Set(c.resetting)
	}
}

func TestWaitTV_ATVWithNoAddress(t *testing.T) {
	// It can't come up, so there's nothing to wait for
	h := newLGHome(t)
	for _, kind := range []string{"samsung", "androidtv", "chromecast", "dlna"} {
		h.write("default = 'den'\n[tv.den]\nkind = '" + kind + "'\n")
		must(t, removeFile(h.Path(logFile)))
		start := time.Now()
		h.Beam("wait-tv").Want(1, "", "beam: set the TV's host in "+h.Path(config)+" (or run: rimokon setup)\n")
		if took := time.Since(start); took >= 5*time.Second {
			t.Errorf("%s: it took %v", kind, took)
		}
	}
}

func TestWaitTV_HowLongByDefault(t *testing.T) {
	h := newLGHome(t)
	h.Beam("wait-tv").Want(0, "waiting for the TV (up to 40s)...\n", "")
}
