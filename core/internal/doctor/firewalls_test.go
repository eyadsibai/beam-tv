package doctor

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

const asksOthers = "is-active firewalld nftables iptables ip6tables netfilter-persistent shorewall firewall"

// services has the lab's systemctl say that only these firewall services are on. Asked about
// anything else, or changing anything, is an error.
func (l *lab) services(on ...string) {
	was := l.run
	active := func(unit string) string {
		for _, o := range on {
			if o == unit {
				return "active"
			}
		}
		return "inactive"
	}
	l.run = func(ctx context.Context, program string, args ...string) (string, error) {
		if program != "systemctl" {
			return was(ctx, program, args...)
		}
		var says []string
		switch asked := strings.Join(args, " "); asked {
		case "is-active -q ufw":
			if active("ufw") == "active" {
				return "", nil
			}
			return "", errors.New("exit status 3")
		case asksOthers:
			for _, unit := range args[1:] {
				says = append(says, active(unit))
			}
		default:
			l.t.Errorf("systemctl %s", asked)
		}
		if out := strings.Join(says, "\n"); strings.Contains("\n"+out, "\nactive") {
			return out, nil
		} else {
			return out, errors.New("exit status 3")
		}
	}
}

// Only what was asked is said: never that nothing is blocked (#833).
func TestAnotherFirewallThanUfw(t *testing.T) {
	const (
		casting = "; casting needs TCP and UDP 8765 from the TV"
		screen  = ", and the wireless screen TCP 47984, 47989, 48010 and UDP 47998 to 48000"
	)
	for _, tc := range []struct {
		name  string
		on    []string
		conf  string
		used  bool // the wireless screen has been on
		check Check
	}{
		{"none", nil, oneTV, true, Check{Status: OK, Detail: "no firewall service is running that Rimokon knows (ufw, firewalld, nftables, iptables)"}},
		{"firewalld", []string{"firewalld"}, oneTV, false, Check{Status: Skip,
			Detail: "not checked: firewalld is running, and Rimokon only reads ufw's rules" + casting}},
		{"firewalld, and the wireless screen", []string{"firewalld"}, oneTV, true, Check{Status: Skip,
			Detail: "not checked: firewalld is running, and Rimokon only reads ufw's rules" + casting + screen}},
		{"a TV that can't be a screen", []string{"firewalld"}, "tv.box.kind = \"dlna\"\ntv.box.host = \"192.0.2.10\"\n", true, Check{Status: Skip,
			Detail: "not checked: firewalld is running, and Rimokon only reads ufw's rules" + casting}},
		{"a TV on HDMI alone", []string{"firewalld"}, "tv.desk.kind = \"cec\"\ntv.desk.host = \"auto\"\n", true, Check{Status: Skip,
			Detail: "not checked: firewalld is running, and Rimokon only reads ufw's rules"}},
		{"a Roku, and a TV on HDMI", []string{"firewalld"}, "tv.desk.kind = \"cec\"\ntv.desk.host = \"auto\"\n" +
			"tv.den.kind = \"roku\"\ntv.den.host = \"192.0.2.11\"\n", true, Check{Status: Skip,
			Detail: "not checked: firewalld is running, and Rimokon only reads ufw's rules"}},
		{"several, in one order", []string{"iptables", "ip6tables", "nftables"}, oneTV, false, Check{Status: Skip,
			Detail: "not checked: nftables, iptables and ip6tables are running, and Rimokon only reads ufw's rules" + casting}},
		{"Debian's", []string{"netfilter-persistent"}, oneTV, false, Check{Status: Skip,
			Detail: "not checked: netfilter-persistent is running, and Rimokon only reads ufw's rules" + casting}},
		{"NixOS's", []string{"firewall"}, oneTV, false, Check{Status: Skip,
			Detail: "not checked: NixOS's firewall is running, and Rimokon only reads ufw's rules" + casting}},
		{"another casting port", []string{"shorewall"}, oneTV + "cast.dlna_port = 9000\n", false, Check{Status: Skip,
			Detail: "not checked: shorewall is running, and Rimokon only reads ufw's rules; casting needs TCP and UDP 9000 from the TV"}},
		{"a port chosen each time", []string{"firewalld"}, oneTV + "cast.dlna_port = 0\n", true, Check{Status: Skip,
			Detail: "not checked: firewalld is running, and Rimokon only reads ufw's rules; casting picks a free port each time, which no rule can follow " +
				"(set cast.dlna_port)" + screen}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newLab(t, tc.conf)
			l.tools["ufw"] = true
			l.services(tc.on...)
			if tc.used {
				l.write(os.Getenv("HOME")+sunshine, "")
			}
			tc.check.Group, tc.check.Title = "casting", "firewall"
			if got := l.check("casting", "firewall"); got != tc.check {
				t.Errorf("got  %+v\nwant %+v", got, tc.check)
			}
			if got := l.check("casting", "other firewall"); got != (Check{}) {
				t.Errorf("said twice: %+v", got)
			}
		})
	}
}

// With ufw on too, its rules are checked as ever, and the other is still said.
func TestUfwAndAnotherFirewall(t *testing.T) {
	l := newLab(t, oneTV)
	l.tools["ufw"] = true
	l.services("ufw", "nftables")
	l.write(l.root+"/etc/ufw/user.rules", "### tuple ### allow any 8765 0.0.0.0/0 any 192.0.2.10 in\n")
	if got := l.check("casting", "firewall lets box in"); got.Status != OK {
		t.Errorf("%+v", got)
	}
	want := Check{"casting", Skip, "other firewall", "not checked: nftables is running, and Rimokon only reads ufw's rules; casting needs TCP and UDP 8765 from the TV", ""}
	if got := l.check("casting", "other firewall"); got != want {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	l.services("ufw")
	if got := l.check("casting", "other firewall"); got != (Check{}) {
		t.Errorf("ufw alone: %+v", got)
	}
}

func TestFirewallsThatCantBeAsked(t *testing.T) {
	l := newLab(t, oneTV)
	l.tools["ufw"], l.tools["systemctl"] = true, false
	if got := l.check("casting", "firewall"); got.Status != Skip || got.Detail != "not checked: systemctl isn't there to ask" {
		t.Errorf("no systemctl: %+v", got)
	}
	l.tools["systemctl"] = true
	l.run = func(context.Context, string, ...string) (string, error) { return "", errors.New("exit status 1") }
	if got := l.check("casting", "firewall"); got.Status != Skip || got.Detail != "not checked: systemctl didn't say which firewall is on" {
		t.Errorf("a system without systemd: %+v", got)
	}
}
