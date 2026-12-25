package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/screen"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// The TV connects to this computer, to fetch what's cast and for the wireless screen. What keeps
// it out is on this computer: the firewall, or a VPN that takes the answers another way.

// ScreenReach is what this computer can tell of whether the TV reaches Sunshine on it: the route
// and the firewall. A check that couldn't be made is there as Skip.
func ScreenReach(ctx context.Context, tv *config.Dict) []Check {
	if tv == nil {
		return nil
	}
	d, r := New(), &Report{}
	d.checkRoute(ctx, r, tv, nil)
	d.checkSunshinePorts(ctx, r, []*config.Dict{tv}, tv.Value("name"), nil)
	return r.Checks
}

// checkRoute is about which way this computer's answers to the TV leave. Another computer may
// offer the home network over a VPN (Tailscale's subnet routes): at home too, they'd go there.
func (d *Doctor) checkRoute(ctx context.Context, r *Report, tv *config.Dict, answered map[address]portReply) {
	host := tv.Value("host")
	if !d.linux || host == "" || device.About(tv.Value("kind")).NoNetwork {
		return
	}
	add := func(status Status, detail, fix string) { r.add("tv "+tv.Value("name"), status, "route", detail, fix) }
	at := addressOf(tv, answered)
	switch {
	case at.IsLoopback() || at.IsLinkLocalUnicast(): // on this computer, or with no way but its own network
		return
	case !d.which("ip"):
		add(Skip, "not checked: ip isn't installed", "")
		return
	case !at.IsValid():
		add(Skip, "not checked: the address behind its name isn't known", "")
		return
	}
	way, ok := d.wayTo(ctx, at)
	switch {
	case !ok:
		add(Skip, "not checked: ip didn't say which way it goes", "")
	case way.home == "":
		add(OK, "through "+way.dev+"; this computer isn't in the TV's network now", "")
	case way.dev == way.home:
		add(OK, "through "+way.dev+", in the TV's own network", "")
	default:
		fix := "turn off the VPN on " + way.dev + " while you're at home, or leave " + way.net.String() + " out of its networks"
		if strings.HasPrefix(way.dev, "tailscale") {
			fix = "sudo tailscale set --accept-routes=false   (while you're at home)"
		}
		add(Fail, "what this computer sends to "+at.String()+" leaves through "+way.dev+", not through "+way.home+
			", where the TV is: the TV gets no answer from it, so casting and the wireless screen don't work", fix)
	}
}

// WayTo is how this computer reaches a TV of this kind ("": it isn't known) at address, for one
// that didn't answer (#758). It's the zero Way where the system can't say (a Mac, a name).
func WayTo(ctx context.Context, kind, address string) device.Way {
	return New().wayFor(ctx, kind, address)
}

func (d *Doctor) wayFor(ctx context.Context, kind, address string) device.Way {
	at, err := netip.ParseAddr(address)
	if err != nil || at.IsLoopback() || at.IsLinkLocalUnicast() || !d.linux || !d.which("ip") {
		return device.Way{}
	}
	w, ok := d.wayTo(ctx, at.Unmap())
	if !ok || w.home == "" || w.dev == w.home {
		return device.Way{}
	}
	ports := device.About(kind).Ports
	if kind == "" {
		for _, each := range device.Kinds() {
			ports = append(ports, device.About(each).Ports...)
		}
	}
	return device.Way{Silent: len(ports) > 0 && d.silent(ctx, address, ports), Through: w.dev, Home: w.home}
}

// silent is whether nothing at address takes a connection at these ports, or refuses one.
func (d *Doctor) silent(ctx context.Context, address string, ports []int) bool {
	answers := make(chan bool, len(ports))
	for _, p := range ports {
		go func() {
			reply := d.probe(ctx, address, p)
			answers <- reply.open || errors.Is(reply.err, syscall.ECONNREFUSED)
		}()
	}
	silent := true
	for range ports {
		if <-answers {
			silent = false
		}
	}
	return silent && ctx.Err() == nil
}

// addressOf is the TV's address: the one it's set up with, or for a name the one it answered at,
// the zero one when that isn't known.
func addressOf(tv *config.Dict, answered map[address]portReply) netip.Addr {
	host := tv.Value("host")
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Unmap()
	}
	ports, _ := portsOf(tv)
	for _, p := range ports {
		if ip, err := netip.ParseAddr(answered[address{host, p}].peer); err == nil {
			return ip.Unmap().WithZone("")
		}
	}
	return netip.Addr{}
}

// ruleHost is the TV as a rule of ufw has it, its address where that's known (else named is
// true, and ufw takes no rule for it), and what adds the rules it's missing: rimokon firewall
// refuses a name too.
func ruleHost(tv *config.Dict, answered map[address]portReply) (host, fix string, named bool) {
	host, fix = tv.Value("host"), "rimokon -t "+tv.Value("name")+" firewall"
	if _, err := netip.ParseAddr(host); err == nil {
		return host, fix, false
	}
	fix = "a firewall rule needs its address, in numbers (or run: rimokon setup)"
	if at := addressOf(tv, answered); at.IsValid() {
		return at.String(), fix, false
	}
	return host, fix, true
}

// way is how this computer's answers reach an address: the interface they leave through, and
// the one that's in the address's network, "" when none is.
type way struct {
	dev, home string
	net       netip.Prefix
}

// wayTo asks ip, which reads the system's tables and sends nothing.
func (d *Doctor) wayTo(ctx context.Context, to netip.Addr) (w way, ok bool) {
	var links []struct {
		Name  string `json:"ifname"`
		State string `json:"operstate"`
		Addrs []struct {
			Local string `json:"local"`
			Bits  int    `json:"prefixlen"`
		} `json:"addr_info"`
	}
	if out, err := d.run(ctx, "ip", "-j", "addr", "show"); err != nil || json.Unmarshal([]byte(out), &links) != nil {
		return w, false
	}
	type own struct {
		dev  string
		addr netip.Addr
		net  netip.Prefix
	}
	var home []own
	for _, l := range links {
		if l.State == "DOWN" { // (a cable that's pulled out)
			continue
		}
		for _, a := range l.Addrs {
			ip, err := netip.ParseAddr(a.Local)
			if err != nil || a.Bits == ip.BitLen() { // an address with no network, as a VPN gives
				continue
			}
			if net, err := ip.Prefix(a.Bits); err == nil && net.Contains(to) {
				home = append(home, own{l.Name, ip, net})
			}
		}
	}
	if len(home) == 0 {
		w.dev = d.leaves(ctx, to)
		return w, w.dev != ""
	}
	// What answers the TV is sent from the address it asked at
	for _, h := range home {
		dev := d.leaves(ctx, to, "from", h.addr.String())
		if dev == "" {
			return w, false
		}
		for _, any := range home { // a cable and Wi-Fi in one network: either will do
			if dev == any.dev {
				return way{dev, dev, any.net}, true
			}
		}
		if w.dev == "" {
			w = way{dev, h.dev, h.net}
		}
	}
	return w, true
}

// leaves is the interface that what's sent to this address leaves through, "" when ip can't say.
func (d *Doctor) leaves(ctx context.Context, to netip.Addr, from ...string) string {
	out, err := d.run(ctx, "ip", append([]string{"-j", "route", "get", to.String()}, from...)...)
	var routes []struct {
		Dev string `json:"dev"`
	}
	if err != nil || json.Unmarshal([]byte(out), &routes) != nil || len(routes) == 0 {
		return ""
	}
	return routes[0].Dev
}

// checkSunshinePorts is whether the firewall lets the TVs reach Sunshine, once the wireless
// screen has been on. picked is the TV it goes to; another may never be meant for it.
func (d *Doctor) checkSunshinePorts(ctx context.Context, r *Report, tvs []*config.Dict, picked string, answered map[address]portReply) {
	ports, used := screen.SunshinePorts(filepath.Dir(config.ConfigDir()))
	if !used || !d.ufwIsOn(ctx) {
		return
	}
	rules := d.readUFW()
	if !rules.ok4 && !rules.ok6 {
		r.add("screen", Skip, "firewall", "not checked: ufw's rules can't be read without sudo",
			"rimokon firewall   (checks and adds what's missing)")
		return
	}
	for _, tv := range tvs {
		name, host := tv.Value("name"), tv.Value("host")
		if kind := tv.Value("kind"); kind != "lg" && kind != "androidtv" {
			continue
		}
		title := "firewall lets " + name + " in"
		if host == "" {
			r.add("screen", Skip, title, "not checked: its address isn't in the config", "rimokon setup")
			continue
		}
		host, fix, named := ruleHost(tv, answered)
		var shut, unclear []screen.Ports
		denied := true // by a rule before one that allows it
		for _, p := range ports {
			switch rules.lets(host, p, false) {
			case blocked:
				shut = append(shut, p)
				denied = denied && rules.lets(host, p, true) == allowed
			case unsettled:
				unclear = append(unclear, p)
			}
		}
		status := Fail
		if name != picked {
			status = Warn
		}
		switch {
		case len(shut) > 0 && denied:
			var insert []string
			for _, p := range shut {
				insert = append(insert, "sudo ufw insert 1 allow proto "+p.Proto+" from "+host+" to any port "+p.Rule)
			}
			first := " or: " + strings.Join(insert, " && ")
			if named {
				first = "; " + fix
			}
			r.add("screen", status, title, "an earlier ufw rule blocks "+host+" from Sunshine ("+screen.ListPorts(shut)+"), before the one that allows it",
				"sudo ufw status numbered, then delete that rule"+first)
		case len(shut) > 0:
			r.add("screen", status, title, "ufw blocks "+host+" from Sunshine ("+screen.ListPorts(shut)+")", fix)
		case len(unclear) > 0:
			r.add("screen", Warn, title, "can't tell from ufw's rules whether "+host+" may reach Sunshine ("+screen.ListPorts(unclear)+")",
				"sudo ufw status numbered   (the first rule that matches wins)")
		default:
			r.add("screen", OK, title, "", "")
		}
	}
}

// ufwRules are ufw's own files of rules: those for IPv6 are kept apart.
type ufwRules struct {
	four, six string
	ok4, ok6  bool // whether it could be read
}

func (d *Doctor) readUFW() ufwRules {
	four, err := os.ReadFile(d.root + "/etc/ufw/user.rules")
	six, err6 := os.ReadFile(d.root + "/etc/ufw/user6.rules")
	return ufwRules{string(four), string(six), err == nil, err6 == nil}
}

// of are the rules for this address, and whether they could be read.
func (u ufwRules) of(host string) (string, bool) {
	if ip, err := netip.ParseAddr(host); err == nil && ip.Is6() {
		return u.six, u.ok6
	}
	return u.four, u.ok4
}

func (u ufwRules) lets(host string, p screen.Ports, allowsOnly bool) verdict {
	rules, readable := u.of(host)
	if !readable {
		return unsettled
	}
	return portsVerdict(rules, host, p, allowsOnly)
}

// portsVerdict is ufwVerdict for all of these ports: one that's blocked is enough.
func portsVerdict(rules, host string, p screen.Ports, allowsOnly bool) verdict {
	all := allowed
	for _, n := range p.Nums {
		switch protoVerdict(rules, host, p.Proto, strconv.Itoa(n), allowsOnly) {
		case blocked:
			return blocked
		case unsettled:
			all = unsettled
		}
	}
	return all
}

// UFWLets says whether these rules of ufw surely let host reach all of these ports.
func UFWLets(rules, host string, p screen.Ports) bool {
	return portsVerdict(rules, host, p, false) == allowed
}

// screensTV is the name of the TV the wireless screen goes to: the only one that can show it,
// else the one commands go to ("" when that isn't settled).
func (d *Doctor) screensTV(h house) string {
	var can []string
	for _, tv := range h.tvs {
		if kind := tv.Value("kind"); kind == "lg" || kind == "androidtv" {
			can = append(can, tv.Value("name"))
		}
	}
	if len(can) == 1 {
		return can[0]
	}
	if tv, err := config.ResolveTV(d.TV, h.settings); err == nil {
		return tv.Value("name")
	}
	return ""
}
