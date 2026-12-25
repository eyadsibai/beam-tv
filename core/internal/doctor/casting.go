package doctor

import (
	"cmp"
	"context"
	"errors"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/runtime"
)

// checkCasting is about the cast service, and whether the firewall lets each TV fetch from it.
func (d *Doctor) checkCasting(ctx context.Context, r *Report, h house, answered map[address]portReply) {
	dir, err := runtime.Find("cast")
	switch {
	case err != nil:
		why := err.Error()
		var refused *runtime.RefusedError
		fix := "set XDG_RUNTIME_DIR to a folder of yours"
		if errors.As(err, &refused) {
			fix = "remove that folder, or set XDG_RUNTIME_DIR"
		}
		r.add("casting", Fail, "cast service", why, fix)
	case dir != "" && listens(filepath.Join(dir, "control.sock")):
		r.add("casting", OK, "cast service", "running", "")
	default:
		r.add("casting", OK, "cast service", "not running; it starts with the next cast", "")
	}
	// A control-only player never fetches media from the computer.
	if !d.linux || len(h.tvs) > 0 && !slices.ContainsFunc(h.tvs, func(tv *config.Dict) bool { return !device.About(tv.Value("kind")).ControlOnly }) {
		return
	}
	port := cmp.Or(h.settings.Value("DLNA_PORT"), os.Getenv("DLNA_PORT"), "8765") // the config wins, as for every command
	others, err := d.others(ctx)
	if !d.ufwIsOn(ctx) {
		switch {
		case err != nil:
			r.add("casting", Skip, "firewall", "not checked: "+err.Error(), "")
		case others != "":
			r.add("casting", Skip, "firewall", unread(others, port, h.tvs), "")
		default:
			r.add("casting", OK, "firewall", NoFirewall, "")
		}
		return
	}
	if others != "" {
		r.add("casting", Skip, "other firewall", unread(others, port, h.tvs), "")
	}
	if n, ok := py.Int(port); ok && n.Sign() == 0 {
		for _, tv := range h.tvs {
			if tv.Value("host") == "" || (device.About(tv.Value("kind")).NoNetwork || device.About(tv.Value("kind")).ControlOnly) {
				continue
			}
			r.add("casting", Warn, "firewall", "ufw is running. A firewall rule can't follow a randomly selected casting port. Firewall reachability was not assessed",
				"set cast.dlna_port in config.toml (or DLNA_PORT if it is unset there) to a fixed port such as 8765")
			break
		}
		return
	}
	all := d.readUFW()
	if !all.ok4 && !all.ok6 {
		r.add("casting", Skip, "firewall", "ufw is running but its rules can't be read without sudo",
			"rimokon firewall   (checks and adds what's missing)")
		return
	}
	for _, tv := range h.tvs {
		name, host := tv.Value("name"), tv.Value("host")
		if host == "" || (device.About(tv.Value("kind")).NoNetwork || device.About(tv.Value("kind")).ControlOnly) { // (no network to let through)
			continue
		}
		title := "firewall lets " + name + " in"
		host, fix, named := ruleHost(tv, answered)
		rules, readable := all.of(host)
		said := unsettled
		if readable {
			said = ufwVerdict(rules, host, port, false)
		}
		switch {
		case said == allowed:
			r.add("casting", OK, title, "", "")
		case said == unsettled:
			r.add("casting", Warn, title, "can't tell from ufw's rules whether "+host+" may fetch what's cast (port "+port+")",
				"sudo ufw status numbered   (the first rule that matches wins)")
		case ufwVerdict(rules, host, port, true) == allowed:
			first := " or: sudo ufw insert 1 allow from " + host + " to any port " + port
			if named {
				first = "; " + fix
			}
			r.add("casting", Fail, title, "an earlier ufw rule blocks "+host+" from fetching what's cast (port "+port+
				"), before the one that allows it", "sudo ufw status numbered, then delete that rule"+first)
		default:
			r.add("casting", Fail, title, "ufw blocks "+host+" from fetching what's cast (port "+port+")",
				fix)
		}
	}
}

// listens says whether a program answers on this socket.
func listens(socket string) bool {
	c, err := net.DialTimeout("unix", socket, knock)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func (d *Doctor) ufwIsOn(ctx context.Context) bool {
	if !d.which("ufw") || !d.which("systemctl") {
		return false
	}
	_, err := d.run(ctx, "systemctl", "is-active", "-q", "ufw")
	return err == nil
}

// verdict is what a firewall does with a connection.
type verdict int

const (
	blocked verdict = iota
	allowed
	unsettled // the rules can't say: one is for an interface, an app, a name
)

// ufwVerdict is what ufw does when host fetches from our port, by its rules (the "### tuple"
// lines of user.rules). The first rule that matches wins, so an earlier deny beats a later
// allow; with none, ufw's default blocks. allowsOnly leaves the deny rules out: is there an
// allow at all?
func ufwVerdict(rules, host, port string, allowsOnly bool) verdict {
	return protoVerdict(rules, host, "tcp", port, allowsOnly)
}

// protoVerdict is ufwVerdict for a port of either protocol, tcp or udp.
func protoVerdict(rules, host, by, port string, allowsOnly bool) verdict {
	for _, line := range strings.Split(rules, "\n") {
		words, ok := strings.CutPrefix(line, "### tuple ### ")
		if !ok {
			continue
		}
		var f []string
		for _, w := range strings.Fields(words) {
			if !strings.HasPrefix(w, "comment=") {
				f = append(f, w)
			}
		}
		if len(f) < 7 || strings.HasPrefix(f[0], "route:") { // forwarding, not traffic to this computer
			continue
		}
		action, _, _ := strings.Cut(f[0], "_") // allow_log, deny_log-all: logging doesn't change what it does
		proto, dport, dst, sport, src, way := f[1], f[2], f[3], f[4], f[5], f[len(f)-1]
		lets := action == "allow" || action == "limit"
		if allowsOnly && !lets || !strings.HasPrefix(way, "in") || proto != "any" && proto != by {
			continue
		}
		from, to := addressIn(src, host), portIn(dport, port)
		if from == no || to == no {
			continue
		}
		// A rule narrower than "from the TV to our port" (one interface, one of our addresses,
		// the TV's own port, an app's profile) may apply or not
		if from == unknown || to == unknown || way != "in" || len(f) != 7 || !anywhere(dst) || sport != "any" {
			return unsettled
		}
		if lets {
			return allowed
		}
		return blocked
	}
	return blocked
}

// match is whether a field of a rule covers what's asked.
type match int

const (
	no match = iota
	yes
	unknown // an app's profile, or a name in place of an address
)

func is(covers bool) match {
	if covers {
		return yes
	}
	return no
}

func anywhere(field string) bool { return field == "any" || field == "0.0.0.0/0" || field == "::/0" }

// addressIn: the field is an address or a network.
func addressIn(field, host string) match {
	if anywhere(field) || field == host {
		return yes
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return unknown
	}
	ip = ip.WithZone("") // fe80::1%eth0: rules have no interface in the address, and a zone is in no network
	if one, err := netip.ParseAddr(field); err == nil {
		return is(one == ip)
	}
	if net, err := netip.ParsePrefix(field); err == nil {
		return is(net.Contains(ip)) // (whatever the bits past its length)
	}
	return unknown
}

// portIn: the field is 8765, 8000:9000 or 80,443,8000:9000.
func portIn(field, port string) match {
	if anywhere(field) {
		return yes
	}
	want, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		return unknown
	}
	for _, part := range strings.Split(field, ",") {
		from, to, ranged := strings.Cut(part, ":")
		if !ranged || to == "" {
			to = from
		}
		low, err := strconv.ParseUint(from, 10, 16)
		high, err2 := strconv.ParseUint(to, 10, 16)
		if err != nil || err2 != nil {
			return unknown
		}
		if low <= want && want <= high {
			return yes
		}
	}
	return no
}
