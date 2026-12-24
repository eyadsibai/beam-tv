package doctor

import (
	"cmp"
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// The lab's computer is 192.0.2.5 on wlan0, and Tailscale has its one address.
const (
	atHome = `[{"ifname":"lo","operstate":"UNKNOWN","addr_info":[{"family":"inet","local":"127.0.0.1","prefixlen":8}]},
		{"ifname":"wlan0","operstate":"UP","addr_info":[{"family":"inet","local":"192.0.2.5","prefixlen":24},
			{"family":"inet6","local":"fe80::5","prefixlen":64}]},
		{"ifname":"tailscale0","operstate":"UNKNOWN","addr_info":[{"family":"inet","local":"100.64.0.5","prefixlen":32}]}]`
	away = `[{"ifname":"wlan0","operstate":"UP","addr_info":[{"family":"inet","local":"198.51.100.5","prefixlen":24}]},
		{"ifname":"eth0","operstate":"DOWN","addr_info":[{"family":"inet","local":"192.0.2.5","prefixlen":24}]},
		{"ifname":"tailscale0","operstate":"UNKNOWN","addr_info":[{"family":"inet","local":"100.64.0.5","prefixlen":32}]}]`
)

// ip has the lab's computer answer ip: with these addresses, and what's sent leaves through dev
// ("": ip fails). Anything else asked of it is an error.
func (l *lab) ip(addresses, dev string) {
	l.tools["ip"] = true
	was := l.run
	l.run = func(ctx context.Context, program string, args ...string) (string, error) {
		if program != "ip" {
			return was(ctx, program, args...)
		}
		switch asked := strings.Join(args, " "); {
		case asked == "-j addr show":
			return addresses, nil
		case !strings.HasPrefix(asked, "-j route get 192.0.2.10"):
			l.t.Errorf("ip %s", asked)
		}
		if dev == "" {
			return "", errors.New("exit status 2")
		}
		return `[{"dst":"192.0.2.10","dev":"` + dev + `","flags":[],"cache":[]}]`, nil
	}
}

const (
	oneTV    = "tv.box.kind = \"androidtv\"\ntv.box.host = \"192.0.2.10\"\n"
	sunshine = "/config/sunshine/tv-screen.conf" // there once the wireless screen has been on
)

func TestTheRouteToTheTV(t *testing.T) {
	for _, tc := range []struct {
		name, addresses, dev string
		want                 Check
	}{
		{"over the Wi-Fi", atHome, "wlan0", Check{Status: OK, Detail: "through wlan0, in the TV's own network"}},
		{"over Tailscale while at home", atHome, "tailscale0", Check{Status: Fail,
			Detail: "what this computer sends to 192.0.2.10 leaves through tailscale0, not through wlan0, where the TV is: " +
				"the TV gets no answer from it, so casting and the wireless screen don't work",
			Fix: "sudo tailscale set --accept-routes=false   (while you're at home)"}},
		{"over another VPN while at home", atHome, "wg0", Check{Status: Fail,
			Detail: "what this computer sends to 192.0.2.10 leaves through wg0, not through wlan0, where the TV is: " +
				"the TV gets no answer from it, so casting and the wireless screen don't work",
			Fix: "turn off the VPN on wg0 while you're at home, or leave 192.0.2.0/24 out of its networks"}},
		{"over a VPN while away", away, "tailscale0", Check{Status: OK,
			Detail: "through tailscale0; this computer isn't in the TV's network now"}},
		{"no route", atHome, "", Check{Status: Skip, Detail: "not checked: ip didn't say which way it goes"}},
		{"addresses that say nothing", "?", "wlan0", Check{Status: Skip, Detail: "not checked: ip didn't say which way it goes"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newLab(t, oneTV)
			l.ip(tc.addresses, tc.dev)
			tc.want.Group, tc.want.Title = "tv box", "route"
			if got := l.check("tv box", "route"); got != tc.want {
				t.Errorf("got  %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

// Two ways into the TV's network: either is fine.
func TestTheRouteWithACableAndWiFi(t *testing.T) {
	l := newLab(t, oneTV)
	l.ip(strings.Replace(atHome, `[{"ifname":"lo"`, `[{"ifname":"eth0","operstate":"UP","addr_info":[{"family":"inet","local":"192.0.2.6","prefixlen":24}]},{"ifname":"lo"`, 1), "wlan0")
	if got := l.check("tv box", "route"); got.Status != OK {
		t.Errorf("%+v", got)
	}
}

func TestTheRouteThatIsntChecked(t *testing.T) {
	l := newLab(t, "tv.box.kind = \"androidtv\"\ntv.box.host = \"tv.home.example\"\ntv.desk.kind = \"cec\"\ntv.desk.host = \"auto\"\n"+
		"tv.here.kind = \"lg\"\ntv.here.host = \"127.0.0.9\"\n")
	if got := l.check("tv box", "route"); got.Status != Skip || got.Detail != "not checked: ip isn't installed" {
		t.Errorf("no ip: %+v", got)
	}
	l.ip(atHome, "wlan0")
	l.probe = func(context.Context, string, int) portReply { return portReply{err: errors.New("off")} }
	if got := l.check("tv box", "route"); got.Status != Skip || got.Detail != "not checked: the address behind its name isn't known" {
		t.Errorf("a name: %+v", got)
	}
	l.probe = func(context.Context, string, int) portReply { return portReply{open: true, peer: "192.0.2.10"} }
	if got := l.check("tv box", "route"); got.Status != OK {
		t.Errorf("a name whose address is known: %+v", got)
	}
	for _, name := range []string{"desk", "here"} { // a cable, and this computer itself
		if got := l.check("tv "+name, "route"); got != (Check{}) {
			t.Errorf("%+v", got)
		}
	}
	l.linux = false
	if got := l.check("tv box", "route"); got != (Check{}) {
		t.Errorf("a Mac: %+v", got)
	}
}

func TestTheFirewallAndSunshine(t *testing.T) {
	const (
		title   = "firewall lets box in"
		casting = "### tuple ### allow any 8765 0.0.0.0/0 any 192.0.2.10 in\n"
		tcp     = "### tuple ### allow tcp 47984,47989,48010 0.0.0.0/0 any 192.0.2.10 in comment=00\n"
		udp     = "### tuple ### allow udp 47998:48000 0.0.0.0/0 any 192.0.2.10 in\n"
		all     = "TCP 47984, 47989, 48010 and UDP 47998 to 48000"
		insert  = "sudo ufw status numbered, then delete that rule or: sudo ufw insert 1 allow proto tcp from 192.0.2.10 to any port 47984,47989,48010" +
			" && sudo ufw insert 1 allow proto udp from 192.0.2.10 to any port 47998:48000"
	)
	for _, tc := range []struct {
		name, rules string
		want        Check
	}{
		{"all ports open", casting + tcp + udp, Check{Status: OK}},
		{"everything from the TV", "### tuple ### allow any any 0.0.0.0/0 any 192.0.2.10 in\n", Check{Status: OK}},
		{"a rule for the whole network, port by port", "### tuple ### allow tcp 47984:48010 0.0.0.0/0 any 192.0.2.0/24 in\n" +
			"### tuple ### allow udp 47998 0.0.0.0/0 any 192.0.2.0/24 in\n### tuple ### limit any 47999:48000 0.0.0.0/0 any 0.0.0.0/0 in\n", Check{Status: OK}},
		{"only casting open", casting, Check{Status: Fail, Detail: "ufw blocks 192.0.2.10 from Sunshine (" + all + ")", Fix: "rimokon -t box firewall"}},
		{"no UDP", casting + tcp, Check{Status: Fail, Detail: "ufw blocks 192.0.2.10 from Sunshine (UDP 47998 to 48000)", Fix: "rimokon -t box firewall"}},
		{"TCP rules don't do for UDP", tcp + "### tuple ### allow tcp 47998:48000 0.0.0.0/0 any 192.0.2.10 in\n",
			Check{Status: Fail, Detail: "ufw blocks 192.0.2.10 from Sunshine (UDP 47998 to 48000)", Fix: "rimokon -t box firewall"}},
		{"another TV's", strings.ReplaceAll(tcp+udp, "192.0.2.10 ", "192.0.2.11 "),
			Check{Status: Fail, Detail: "ufw blocks 192.0.2.10 from Sunshine (" + all + ")", Fix: "rimokon -t box firewall"}},
		{"blocked by an earlier rule", "### tuple ### deny any any 0.0.0.0/0 any 192.0.2.10 in\n" + tcp + udp, Check{Status: Fail,
			Detail: "an earlier ufw rule blocks 192.0.2.10 from Sunshine (" + all + "), before the one that allows it", Fix: insert}},
		{"for one interface", strings.ReplaceAll(tcp, " in ", " in_wlan0 ") + udp, Check{Status: Warn,
			Detail: "can't tell from ufw's rules whether 192.0.2.10 may reach Sunshine (TCP 47984, 47989, 48010)",
			Fix:    "sudo ufw status numbered   (the first rule that matches wins)"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newLab(t, oneTV)
			l.tools["ufw"], l.tools["sunshine"] = true, true
			l.write(os.Getenv("HOME")+sunshine, "")
			l.write(l.root+"/etc/ufw/user.rules", tc.rules)
			tc.want.Group, tc.want.Title = "screen", title
			if got := l.check("screen", title); got != tc.want {
				t.Errorf("got  %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

func TestTheFirewallAndSunshineNotChecked(t *testing.T) {
	const title = "firewall lets box in"
	l := newLab(t, oneTV+"tv.lg.kind = \"lg\"\ntv.cast.kind = \"dlna\"\ntv.cast.host = \"192.0.2.12\"\n")
	l.DevMode = func(context.Context, *config.Dict) (string, bool) { return "", true }
	l.tools["ufw"], l.tools["sunshine"] = true, true
	rules := l.root + "/etc/ufw/user.rules"
	l.write(rules, "")
	if got := l.check("screen", title); got != (Check{}) {
		t.Errorf("a wireless screen that's never been on: %+v", got)
	}
	l.write(os.Getenv("HOME")+sunshine, "")
	l.TV = "lg"
	if got := l.check("screen", title); got.Status != Warn { // the screen goes to the other
		t.Errorf("one of two TVs: %+v", got)
	}
	l.TV = "box"
	if got := l.check("screen", title); got.Status != Fail {
		t.Errorf("the TV that's picked: %+v", got)
	}
	if got := l.check("screen", "firewall lets lg in"); got.Status != Skip || got.Detail != "not checked: its address isn't in the config" {
		t.Errorf("no address: %+v", got)
	}
	if got := l.check("screen", "firewall lets cast in"); got != (Check{}) {
		t.Errorf("a TV with no Moonlight: %+v", got)
	}
	if err := os.Remove(rules); err != nil {
		t.Fatal(err)
	}
	if got := l.check("screen", "firewall"); got.Status != Skip || got.Detail != "not checked: ufw's rules can't be read without sudo" ||
		got.Fix != "rimokon firewall   (checks and adds what's missing)" {
		t.Errorf("rules only root reads: %+v", got)
	}
	if got := l.check("screen", title); got != (Check{}) {
		t.Errorf("rules only root reads: %+v", got)
	}
	l.tools["ufw"] = false
	for _, title := range []string{title, "firewall"} {
		if got := l.check("screen", title); got != (Check{}) {
			t.Errorf("a firewall that's off: %+v", got)
		}
	}
}

// A TV set up by its name: ufw takes only addresses, so the advice has the one it answered at.
func TestTheFirewallAndATVByName(t *testing.T) {
	const (
		title   = "firewall lets box in"
		numbers = "a firewall rule needs its address, in numbers (or run: rimokon setup)"
	)
	l := newLab(t, "tv.box.kind = \"androidtv\"\ntv.box.host = \"den.local\"\n")
	l.tools["ufw"], l.tools["sunshine"] = true, true
	l.write(os.Getenv("HOME")+sunshine, "")
	rules := l.root + "/etc/ufw/user.rules"
	denied := "### tuple ### deny any any 0.0.0.0/0 any 0.0.0.0/0 in\n### tuple ### allow any any 0.0.0.0/0 any 0.0.0.0/0 in\n"
	for _, peer := range []string{"192.0.2.10", ""} {
		l.probe = func(context.Context, string, int) portReply { return portReply{open: peer != "", peer: peer} }
		who := cmp.Or(peer, "den.local")
		for _, tc := range []struct{ rules, casting, screen string }{
			{denied, "sudo ufw insert 1 allow from " + peer + " to any port 8765", "sudo ufw insert 1 allow proto udp from " + peer + " to any port 47998:48000"},
			{"", numbers, numbers},
		} {
			if peer == "" {
				tc.casting, tc.screen = numbers, numbers
			}
			l.write(rules, tc.rules)
			for group, fix := range map[string]string{"casting": tc.casting, "screen": tc.screen} {
				if got := l.check(group, title); got.Status != Fail || !strings.Contains(got.Detail, " "+who+" ") || !strings.HasSuffix(got.Fix, fix) {
					t.Errorf("at %q, %s: %+v; want the fix to end %q", peer, group, got, fix)
				}
			}
		}
	}
	// The rule for its address is found too
	l.probe = func(context.Context, string, int) portReply { return portReply{open: true, peer: "192.0.2.10"} }
	l.write(rules, "### tuple ### allow any any 0.0.0.0/0 any 192.0.2.10 in\n")
	for _, group := range []string{"casting", "screen"} {
		if got := l.check(group, title); got.Status != OK {
			t.Errorf("allowed by its address, %s: %+v", group, got)
		}
	}
}

// Sunshine's port= moves them all.
func TestTheFirewallAndSunshineOnOtherPorts(t *testing.T) {
	l := newLab(t, oneTV)
	l.tools["ufw"], l.tools["sunshine"] = true, true
	l.write(os.Getenv("HOME")+sunshine, "port = 50000\n")
	l.write(l.root+"/etc/ufw/user.rules", "")
	if got := l.check("screen", "firewall lets box in"); got.Detail != "ufw blocks 192.0.2.10 from Sunshine (TCP 49995, 50000, 50021 and UDP 50009 to 50011)" {
		t.Errorf("%+v", got)
	}
}
