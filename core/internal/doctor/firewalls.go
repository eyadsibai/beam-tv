package doctor

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/screen"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// Rimokon reads and changes the rules of ufw alone. That another firewall is on is known by its
// service, not by its rules: Docker, libvirt and Tailscale add rules where there's no firewall,
// and reading them takes root.

// otherFirewalls are the services of the others, in the order they're named.
var otherFirewalls = []struct{ service, name string }{
	{"firewalld", "firewalld"}, {"nftables", "nftables"}, {"iptables", "iptables"}, {"ip6tables", "ip6tables"},
	{"netfilter-persistent", "netfilter-persistent"}, // Debian's, for iptables
	{"shorewall", "shorewall"}, {"firewall", "NixOS's firewall"},
}

// NoFirewall is what's said when neither ufw nor another is on. Rules may have been loaded by
// hand, so it isn't that nothing is blocked.
const NoFirewall = "no firewall service is running that Rimokon knows (ufw, firewalld, nftables, iptables)"

// OtherFirewalls says which firewalls other than ufw are on: "firewalld is running", "" for none.
func OtherFirewalls(ctx context.Context) (string, error) { return New().others(ctx) }

func (d *Doctor) others(ctx context.Context) (string, error) {
	if !d.which("systemctl") {
		return "", errors.New("systemctl isn't there to ask")
	}
	args := []string{"is-active"}
	for _, f := range otherFirewalls {
		args = append(args, f.service)
	}
	out, _ := d.run(ctx, "systemctl", args...) // fails when none is on; a line for each either way
	states := strings.Fields(out)
	if len(states) != len(otherFirewalls) {
		return "", errors.New("systemctl didn't say which firewall is on")
	}
	var on []string
	for i, f := range otherFirewalls {
		if states[i] == "active" || states[i] == "reloading" {
			on = append(on, f.name)
		}
	}
	switch n := len(on); n {
	case 0:
		return "", nil
	case 1:
		return on[0] + " is running", nil
	default:
		return strings.Join(on[:n-1], ", ") + " and " + on[n-1] + " are running", nil
	}
}

// unread is what's said of firewalls whose rules aren't read, with what they'd have to let in.
func unread(running, port string, tvs []*config.Dict) string {
	casts, screens := false, false
	for _, tv := range tvs {
		casts = casts || !device.About(tv.Value("kind")).NoNetwork
		screens = screens || tv.Value("kind") == "lg" || tv.Value("kind") == "androidtv"
	}
	says := "not checked: " + running + ", and Rimokon only reads ufw's rules"
	if !casts {
		return says
	}
	if n, ok := py.Int(port); ok && n.Sign() == 0 {
		says += "; casting picks a free port each time, which no rule can follow (set cast.dlna_port)"
	} else {
		says += "; casting needs TCP and UDP " + port + " from the TV"
	}
	if ports, used := screen.SunshinePorts(filepath.Dir(config.ConfigDir())); used && screens {
		says += ", and the wireless screen " + screen.ListPorts(ports)
	}
	return says
}
