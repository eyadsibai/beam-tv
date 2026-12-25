//go:build linux || darwin

package setup

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// What keeps a TV out of this computer (#801): the firewall's ports for the wireless screen,
// and a VPN that takes the answers. In the lab, with simulated ip and ufw.

const (
	screenConf = "config/sunshine/tv-screen.conf" // there once the wireless screen has been on

	tcpRule  = "### tuple ### allow tcp 47984,47989,48010 0.0.0.0/0 any 192.0.2.9 in comment=00\n"
	udpRule  = "### tuple ### allow udp 47998:48000 0.0.0.0/0 any 192.0.2.9 in comment=00\n"
	addTCP   = "ufw allow proto tcp from 192.0.2.9 to any port 47984,47989,48010 comment rimokon: rimokon screen (tcp 47984,47989,48010)"
	addUDP   = "ufw allow proto udp from 192.0.2.9 to any port 47998:48000 comment rimokon: rimokon screen (udp 47998:48000)"
	delTCP   = "ufw delete allow proto tcp from 192.0.2.9 to any port 47984,47989,48010"
	delUDP   = "ufw delete allow proto udp from 192.0.2.9 to any port 47998:48000"
	okTCP    = "ok:       rimokon screen (tcp 47984,47989,48010)\n"
	okUDP    = "ok:       rimokon screen (udp 47998:48000)\n"
	okCast   = "ok:       rimokon cast (tcp+udp 8765)\n"
	addsTCP  = "adding:   rimokon screen (tcp 47984,47989,48010)\n"
	addsUDP  = "adding:   rimokon screen (udp 47998:48000)\n"
	letsIn   = "done. 192.0.2.9 can now reach this machine for the wireless screen.\n"
	allPorts = "TCP 47984, 47989, 48010 and UDP 47998 to 48000"
	notDone  = "the wireless screen's ports stay closed to 192.0.2.9 (" + allPorts + "); to open them, run in a terminal: rimokon -t box firewall\n"
	portsAsk = "the wireless screen has been used here: let 192.0.2.9 reach Sunshine too (" + allPorts + ")? (asks for sudo) [Y/n] "
)

// newScreenFirewall is newFirewall with an Android TV the wireless screen has been on.
func newScreenFirewall(t *testing.T) *home {
	t.Helper()
	h := newFirewall(t)
	h.write("default = 'box'\n[tv.box]\nkind = 'androidtv'\nhost = '192.0.2.9'\n[tv.kitchen]\nkind = 'dlna'\nhost = '192.0.2.9'\n")
	must(t, os.MkdirAll(h.Path("config/sunshine"), 0o700))
	h.File(screenConf, "", 0o600)
	return h
}

// onTerminal is beam firewall on a terminal, with these answers: what it shows, and what sudo ran.
func (h *home) onTerminal(typed string) (shown string, sudo []string) {
	h.t.Helper()
	must(h.t, removeFile(h.Path(sudoRuns)))
	r := h.lab.OnATerminal(h.Home, nil, []contract.Answer{asked(" (asks for sudo) [Y/n] ", typed)}, "firewall")
	if r.Code != 0 {
		h.t.Errorf("exit %d", r.Code)
	}
	return strings.ReplaceAll(r.Out, "\r\n", "\n"), h.sudo()
}

func TestFirewall_TheWirelessScreensPorts(t *testing.T) {
	h := newScreenFirewall(t)
	fw := []string{"firewall"}
	h.ufw(rule, false)
	// Without a terminal nothing more than casting is opened, and that's said
	h.firewall(fw, 0, okCast+notDone, asksFor())
	shown, ran := h.onTerminal("n")
	if len(ran) > 0 || !strings.HasSuffix(shown, notDone) {
		t.Errorf("after no: sudo ran %q; the terminal shows %q", ran, shown)
	}
	shown, ran = h.onTerminal("y")
	if !slices.Equal(ran, []string{addTCP, addUDP}) || !strings.Contains(shown, addsTCP) || !strings.Contains(shown, addsUDP) ||
		!strings.HasSuffix(shown, letsIn) {
		t.Errorf("after yes: sudo ran %q; the terminal shows %q", ran, shown)
	}
	h.ufw(rule+tcpRule, false)
	if shown, ran = h.onTerminal(""); !slices.Equal(ran, []string{addUDP}) || !strings.Contains(shown, "Sunshine too (UDP 47998 to 48000)?") ||
		!strings.Contains(shown, okTCP) {
		t.Errorf("with TCP there: sudo ran %q; the terminal shows %q", ran, shown)
	}
	h.ufw(rule+tcpRule+udpRule, false)
	h.firewall(fw, 0, okCast+okTCP+okUDP, asksFor())
	// A rule of the user's own that covers them will do
	h.ufw(rule+"### tuple ### allow any 47984:48010 0.0.0.0/0 any 192.0.2.0/24 in\n", false)
	h.firewall(fw, 0, okCast+okTCP+okUDP, asksFor())
	h.firewall([]string{"firewall", "remove"}, 0, "removing: rimokon cast (tcp+udp 8765)\n", asksFor(deleted), deleted)
}

func TestFirewall_TheWirelessScreensPortsClosedAgain(t *testing.T) {
	h := newScreenFirewall(t)
	h.ufw(rule+tcpRule+udpRule, false)
	h.firewall([]string{"firewall", "remove"}, 0, "removing: rimokon cast (tcp+udp 8765)\nremoving: rimokon screen (tcp 47984,47989,48010)\nremoving: rimokon screen (udp 47998:48000)\n",
		asksFor(deleted, delTCP, delUDP), deleted, delTCP, delUDP)
	// Also from a TV whose kind can't show it (it was set up as another once)
	h.firewall([]string{"-t", "kitchen", "firewall", "remove"}, 0, regexp.MustCompile(`removing: rimokon screen \(udp 47998:48000\)\n\z`),
		asksFor(deleted, delTCP, delUDP), deleted, delTCP, delUDP)
	h.ufw("", false)
	h.firewall([]string{"firewall", "remove"}, 0, "", asksFor())
}

// commented is a rule with a comment, which ufw keeps in hex.
func commented(rule, comment string) string {
	before, _, _ := strings.Cut(strings.TrimSuffix(rule, "\n"), " comment=")
	return before + " comment=" + hex.EncodeToString([]byte(comment)) + "\n"
}

// A rule that lets everything in doesn't keep Rimokon's own from going, and it's said to stay.
func TestFirewall_ClosedAgainWithEverythingAllowed(t *testing.T) {
	h := newScreenFirewall(t)
	const everything = "### tuple ### allow any any 0.0.0.0/0 any 192.0.2.9 in\n"
	const stays = "a rule of ufw still allows everything from 192.0.2.9: sudo ufw status numbered\n"
	h.ufw(rule+everything+udpRule, false)
	h.firewall([]string{"firewall", "remove"}, 0, "removing: rimokon cast (tcp+udp 8765)\nremoving: rimokon screen (udp 47998:48000)\n"+stays,
		asksFor(deleted, delUDP), deleted, delUDP)
	h.ufw(everything, false)
	h.firewall([]string{"firewall", "remove"}, 0, stays, asksFor())
}

// The ports may have changed since: Rimokon's rules for this TV go by their comment. Another
// TV's stay, and so do the user's own.
func TestFirewall_ClosedAgainAfterThePortsChanged(t *testing.T) {
	h := newScreenFirewall(t)
	other := strings.NewReplacer("47984,47989,48010", "49995,50000,50021", "47998:48000", "50009:50011", "8765", "9000").Replace
	oldCast := commented(other(rule), "beam: beam cast (tcp+udp 9000)") // from before the new name
	oldTCP := commented(other(tcpRule), "rimokon: rimokon screen (tcp 49995,50000,50021)")
	oldUDP := commented(other(udpRule), "rimokon: rimokon screen (udp 50009:50011)")
	theirs := commented(strings.Replace(oldTCP, "192.0.2.9 ", "192.0.2.99 ", 1), "rimokon: rimokon screen (tcp 49995,50000,50021)") +
		commented(strings.Replace(oldUDP, "50009:50011", "60000", 1), "my game") +
		"### tuple ### allow tcp 60001 0.0.0.0/0 any 192.0.2.9 in\n"
	h.ufw(theirs+oldCast+oldTCP+oldUDP+tcpRule, false)
	h.firewall([]string{"firewall", "remove"}, 0, "removing: rimokon cast (tcp+udp 9000)\nremoving: rimokon screen (tcp 49995,50000,50021)\n"+
		"removing: rimokon screen (udp 50009:50011)\nremoving: rimokon screen (tcp 47984,47989,48010)\n",
		asksFor(other(deleted), other(delTCP), other(delUDP), delTCP), other(deleted), other(delTCP), other(delUDP), delTCP)
}

// CAST_HOST is where a cast goes, whatever TV is picked, so the casting rule is for it. The wireless screen
// stays with the TV, and so do its rules (#855).
func TestFirewall_CastingToAnotherAddress(t *testing.T) {
	h := newScreenFirewall(t)
	other := strings.NewReplacer("192.0.2.9", "192.0.2.77").Replace
	to := h.with("CAST_HOST=192.0.2.77")
	fw, remove := []string{"firewall"}, []string{"firewall", "remove"}
	const addsCast = "adding:   rimokon cast (tcp+udp 8765)\ndone. 192.0.2.77 can now reach this machine for casting.\n"
	h.ufw(rule+tcpRule+udpRule, false)
	to.firewall(fw, 0, addsCast+okTCP+okUDP, asksFor(other(shown)), other(add))
	h.ufw(other(rule), false)
	to.firewall(fw, 0, okCast+notDone, asksFor())
	// Everything from the one says nothing of the other
	h.ufw("### tuple ### allow any any 0.0.0.0/0 any 192.0.2.77 in\n", false)
	to.firewall(fw, 0, "the firewall already allows everything from 192.0.2.77\n"+notDone, asksFor())
	// What goes again is what the same command adds
	h.ufw(rule+other(rule)+tcpRule+other(tcpRule), false)
	to.firewall(remove, 0, "removing: rimokon cast (tcp+udp 8765)\nremoving: rimokon screen (tcp 47984,47989,48010)\n",
		asksFor(other(deleted), delTCP), other(deleted), delTCP)
	// The TV's own address there is the usual case
	h.ufw(rule+tcpRule+udpRule, false)
	h.with("CAST_HOST=192.0.2.9").firewall(fw, 0, okCast+okTCP+okUDP, asksFor())
	// A TV that isn't found keeps nobody from casting
	h.write("default = 'box'\n[tv.box]\nkind = 'lg'\n")
	h.ufw("", false)
	to.firewall(fw, 1, addsCast, regexp.MustCompile(`(?s)\A(lgtv|beam): .*beam: can't tell the TV's address\n`), other(add))
	// The wireless screen is another TV's: this one can't show it
	h.write("default = 'box'\n[tv.box]\nkind = 'dlna'\nhost = '192.0.2.9'\n")
	to.firewall(fw, 0, addsCast, asksFor(other(shown)), other(add))
	// Each other kind. An LG TV isn't looked for: nothing is cast to it
	must(t, os.Remove(h.Path(screenConf)))
	h.ufw("", false)
	for _, tv := range []string{"kind = 'lg'", "kind = 'samsung'\nhost = '192.0.2.9'", "kind = 'dlna'\nhost = '192.0.2.9'",
		"kind = 'chromecast'\nhost = '192.0.2.9'", "kind = 'cec'\nhost = 'auto'"} {
		h.write("default = 'box'\n[tv.box]\n" + tv + "\n")
		to.firewall(fw, 0, addsCast, asksFor(other(shown)), other(add))
	}
}

// A TV's own variable gives this command another TV: casting and the wireless screen both go there.
func TestFirewall_AnotherTVForOneCommand(t *testing.T) {
	h := newScreenFirewall(t)
	other := strings.NewReplacer("192.0.2.9", "192.0.2.77").Replace
	h.ufw(other(rule+tcpRule+udpRule), false)
	h.with("ANDROIDTV_HOST=192.0.2.77").firewall([]string{"firewall"}, 0, okCast+okTCP+okUDP, asksFor())
	h.services("firewalld")
	const firewalld = "firewalld is running, and Rimokon only changes ufw: there, let "
	h.with("ANDROIDTV_HOST=192.0.2.77").firewall([]string{"firewall"}, 0,
		firewalld+"192.0.2.77 reach TCP and UDP 8765 for casting, and "+allPorts+" for the wireless screen.\n", "")
	h.with("CAST_HOST=192.0.2.77").firewall([]string{"firewall"}, 0,
		firewalld+"192.0.2.77 reach TCP and UDP 8765 for casting; there, let 192.0.2.9 reach "+allPorts+" for the wireless screen.\n", "")
	h.with("CAST_HOST=192.0.2.77", "DLNA_PORT=0").firewall([]string{"firewall"}, 0, "firewalld is running, and Rimokon only changes ufw: "+
		"casting picks a free port each time, which no rule can follow (set cast.dlna_port); there, let 192.0.2.9 reach "+allPorts+" for the wireless screen.\n", "")
}

// The offer is for a wireless screen that's in use, on a TV that can show it.
func TestFirewall_NoWirelessScreen(t *testing.T) {
	h := newScreenFirewall(t)
	h.ufw(rule, false)
	h.firewall([]string{"-t", "kitchen", "firewall"}, 0, okCast, asksFor())
	must(t, os.Remove(h.Path(screenConf)))
	h.firewall([]string{"firewall"}, 0, okCast, asksFor())
}

// An earlier rule that keeps the TV out wins over what's added: then it isn't "done".
func TestFirewall_AnEarlierRuleBlocksTheWirelessScreen(t *testing.T) {
	h := newScreenFirewall(t)
	const still = "an earlier rule of ufw may still keep 192.0.2.9 out: sudo ufw status numbered   (the first rule that matches wins)\n"
	h.ufw("### tuple ### deny any any 0.0.0.0/0 any 192.0.2.9 in\n"+rule, false)
	shown, ran := h.onTerminal("y")
	if !slices.Equal(ran, []string{addTCP, addUDP}) || !strings.HasSuffix(shown, still) || strings.Contains(shown, "done.") {
		t.Errorf("sudo ran %q; the terminal shows %q", ran, shown)
	}
	h.ufw("### tuple ### deny any any 0.0.0.0/0 any 192.0.2.9 in\n"+rule+tcpRule+udpRule, false)
	h.firewall([]string{"firewall"}, 0, okCast+still, asksFor())
}

// Sunshine's port= moves the ports.
func TestFirewall_TheWirelessScreenOnOtherPorts(t *testing.T) {
	h := newScreenFirewall(t)
	h.File(screenConf, "port = 50000\n", 0o600)
	h.ufw(rule, false)
	_, ran := h.onTerminal("y")
	want := []string{strings.ReplaceAll(addTCP, "47984,47989,48010", "49995,50000,50021"), strings.ReplaceAll(addUDP, "47998:48000", "50009:50011")}
	if !slices.Equal(ran, want) {
		t.Errorf("sudo ran %q, want %q", ran, want)
	}
}

func TestFirewall_TheWirelessScreensPortsThatCantBeOpened(t *testing.T) {
	h := newScreenFirewall(t)
	h.ufw(rule, false)
	h.Stub("sudo", `[ "$1" = cat ] || exit 1`+"\ncat '"+h.rules()+"'")
	r := h.lab.OnATerminal(h.Home, nil, []contract.Answer{asked(portsAsk, "y")}, "firewall")
	if r.Code != 1 || !strings.Contains(r.Out, "ufw didn't add it, so the TV still can't reach this machine") || strings.Contains(r.Out, "done.") {
		t.Errorf("exit %d; the terminal shows %q", r.Code, r.Out)
	}
}

// beam screen status, a while after the wireless screen started, names what it finds in the way.
func TestScreenStatus_WhatKeepsTheTVOut(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the wireless screen is Linux only")
	}
	h := newScreenFirewall(t)
	h.ufw("", false)
	h.Stub("systemctl", "exit 0") // Sunshine runs, and ufw
	h.vpn("tailscale0")
	must(t, os.MkdirAll(h.Path("run/tv-screen"), 0o700))
	h.File("run/tv-screen/stream-output", "eDP-1\n", 0o600)
	h.File("run/tv-screen/layout", "mirror\n", 0o600)
	h.File("run/tv-screen/sunshine.conf.running", "", 0o600)
	h.File("config/sunshine/tv-screen.log", "", 0o600)
	ago := time.Now().Add(-90 * time.Second)
	must(t, os.Chtimes(h.Path("run/tv-screen/sunshine.conf.running"), ago, ago))
	r := h.lab.Beam(h.Home, nil, "screen", "status")
	lines := strings.Split(r.Out, "\n")
	if r.Code != 0 || len(lines) != 4 || !strings.HasPrefix(lines[0], "screen:  mirroring eDP-1, waiting for Moonlight, audio: ") ||
		lines[1] != "no TV has connected in 1 minute. What's in the way:" ||
		lines[2] != "  - what this computer sends to 192.0.2.9 leaves through tailscale0, not through wlan0, where the TV is: the TV gets no answer from it, "+
			"so casting and the wireless screen don't work  → sudo tailscale set --accept-routes=false   (while you're at home)" {
		t.Errorf("exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
	}
}

// vpn is an ip that says what's sent to the TV leaves through dev, at home.
func (h *home) vpn(dev string) {
	h.Stub("ip", `case "$*" in
"-j addr show") echo '[{"ifname":"wlan0","operstate":"UP","addr_info":[{"local":"192.0.2.5","prefixlen":24}]}]' ;;
"-j route get 192.0.2.9 from 192.0.2.5") echo '[{"dst":"192.0.2.9","from":"192.0.2.5","dev":"`+dev+`"}]' ;;
*) echo "$*" >>"$HOME/odd"; exit 1 ;;
esac`)
}

// At home, with a VPN that takes the home network's own route: doctor fails. Only ip is asked,
// and no TV. (doctor's own tests have the other cases.)
func TestDoctor_AVPNThatTakesTheAnswersToTheTV(t *testing.T) {
	h := newFirewall(t)
	h.services()
	h.vpn("tailscale0")
	r := h.lab.Beam(h.Home, nil, "doctor", "--json")
	var said struct {
		Checks []struct{ Group, Status, Title, Detail, Fix string }
	}
	if err := json.Unmarshal([]byte(r.Out), &said); err != nil || r.Code != 1 {
		t.Fatalf("exit %d, %v: %q", r.Code, err, r.Out)
	}
	found := false
	for _, c := range said.Checks {
		if c.Group == "tv box" && c.Title == "route" {
			found = c.Status == "fail" && strings.Contains(c.Detail, " leaves through tailscale0, not through wlan0, where the TV is: ") &&
				c.Fix == "sudo tailscale set --accept-routes=false   (while you're at home)"
		}
	}
	if odd := h.lines("odd"); !found || len(odd) > 0 {
		t.Errorf("doctor says %+v; ip was asked %q", said.Checks, odd)
	}
}
