package cli

import (
	"bytes"
	"cmp"
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/doctor"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/screen"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
)

// waitTV is beam wait-tv [secs]: waits until the TV answers.
func (b *beam) waitTV(ctx context.Context, name string, args []string) int {
	secs := 40
	if len(args) > 0 {
		n, err := strconv.Atoi(args[0])
		if err != nil || !py.IsDigits(args[0]) || n > 1<<20 {
			return b.die("usage: rimokon wait-tv [seconds]")
		}
		secs = n
	}
	if !b.hasAddress(name) {
		return b.die(fmt.Sprintf("set the TV's host in %s (or run: rimokon setup)", config.ConfigFile()))
	}
	return b.stoppably(ctx, func(ctx context.Context) int {
		fmt.Fprintf(b.stdout, "waiting for the TV (up to %ds)...\n", secs)
		end := time.Now().Add(time.Duration(secs) * time.Second)
		for !b.answersBy(ctx, name, end) && ctx.Err() == nil {
			if !time.Now().Before(end) {
				return b.die(fmt.Sprintf("TV didn't come up within %ds", secs))
			}
			select {
			case <-ctx.Done():
			case <-time.After(min(2*time.Second, time.Until(end))):
			}
		}
		return 0
	})
}

// answersBy says whether the TV name answers by end, or within five seconds where that's later:
// a TV that takes the connection and says nothing mustn't hold up who waits.
func (b *beam) answersBy(ctx context.Context, name string, end time.Time) bool {
	if soonest := time.Now().Add(5 * time.Second); end.Before(soonest) {
		end = soonest
	}
	ctx, cancel := context.WithDeadline(ctx, end)
	defer cancel()
	return b.answers(ctx, name, io.Discard)
}

// hasAddress says whether there's somewhere to ask for the TV name: some are looked for
// without an address, and HDMI-CEC needs none.
func (b *beam) hasAddress(name string) bool {
	s, err := config.Settings()
	if err != nil {
		return true // what's wrong is said elsewhere
	}
	_, all := config.TVs(s)
	tv := all[name]
	if tv == nil || tv.Value("host") != "" {
		return true
	}
	kind := tv.Value("kind")
	about := device.About(kind)
	return !device.Has(kind) || about.NoNetwork || about.Searched || config.OtherAddress(kind) != ""
}

// ufwIsOn says whether ufw, the one firewall Beam knows, is on.
func ufwIsOn(ctx context.Context) bool {
	if _, err := exec.LookPath("ufw"); err != nil {
		return false
	}
	return exec.CommandContext(ctx, "systemctl", "is-active", "-q", "ufw").Run() == nil
}

// ufwDir is where ufw keeps its rules.
var ufwDir = "/etc/ufw"

// ufwRules are the file ufw keeps its rules for ip in, and what it calls any address there.
func ufwRules(ip netip.Addr) (file, anywhere string) {
	if ip.Is4() {
		return ufwDir + "/user.rules", "0.0.0.0/0"
	}
	return ufwDir + "/user6.rules", "::/0" // setup finds no such TV, but the config may have one
}

var tuples = regexp.MustCompile(`(?m)^### tuple.*$`)

// firewall is beam firewall [remove] for the TV name: the rules casting needs. The TV fetches
// files from us over TCP and answers DLNA discovery over UDP from a random port, which ufw's
// connection tracking doesn't match. dlna and cast listen on one port for both. Once the wireless
// screen has been on, it offers Sunshine's ports too (screenPorts).
//
// Nothing that came from the network goes to sudo: the TV's address does, and only as the
// numbers it's parsed to. Each command is shown before sudo asks for a password.
func (b *beam) firewall(ctx context.Context, name, action string) int {
	s, err := config.Settings()
	if err != nil {
		return b.failed(err)
	}
	_, all := config.TVs(s)
	tv := all[name]
	if tv == nil {
		tv = config.NewDict()
	}
	// CAST_HOST is where a cast goes, whatever TV is picked. The wireless screen stays with the TV.
	castTo := os.Getenv(config.CastAddressVariable)
	about := device.About(tv.Value("kind"))
	if about.ControlOnly && castTo == "" {
		fmt.Fprintf(b.stdout, "%s uses outgoing requests only. No casting firewall rule is needed.\n", name)
		return 0
	}
	if about.NoNetwork && castTo == "" {
		fmt.Fprintf(b.stdout, "%s is controlled over HDMI-CEC, with no network, so there's nothing to let through.\n", name)
		return 0
	}
	if runtime.GOOS == "darwin" {
		fmt.Fprint(b.stdout, "On a Mac there's nothing to add. When macOS asks about incoming connections,\n"+
			"allow rimokon for casting.\n")
		return 0
	}
	others, err := doctor.OtherFirewalls(ctx)
	if !ufwIsOn(ctx) {
		switch {
		case err != nil:
			fmt.Fprintf(b.stdout, "not checked: %s.\n", err)
		case others == "":
			fmt.Fprintln(b.stdout, doctor.NoFirewall+".")
		case action == "remove":
			fmt.Fprintf(b.stdout, "%s, and Rimokon only changes ufw: remove there what you let in for the TV.\n", others)
		default:
			fmt.Fprintf(b.stdout, "%s, and Rimokon only changes ufw: %s.\n", others, letIn(tv))
		}
		return 0
	}
	if others != "" && action != "remove" {
		fmt.Fprintf(b.stdout, "%s too, and Rimokon only changes ufw: %s.\n", others, letIn(tv))
	}
	// As discover.CastingPort reads it, and the caster takes it (a number as Python's int()
	// reads one); before sudo asks for a password
	if n, ok := py.Int(os.Getenv("DLNA_PORT")); ok && n.Sign() == 0 {
		return b.die("DLNA_PORT=0 has the caster take any free port as it starts casting, which a firewall rule " +
			"can't follow: set DLNA_PORT to a port of its own (8765 by default) first")
	}
	u := &ufw{beam: b, name: name, texts: map[string]string{}}
	if castTo == "" {
		ip, ok := b.tvAddress(ctx, name, tv)
		if !ok {
			return 1
		}
		return u.change(ctx, ip, action, true, about.Moonlight != "" || action == "remove") // (it may have been another kind)
	}
	ip, err := netip.ParseAddr(castTo)
	if err != nil || ip.Zone() != "" {
		return b.die(fmt.Sprintf("%s is %s; a firewall rule needs an address in numbers", config.CastAddressVariable, discover.Clean(castTo)))
	}
	_, used := screen.SunshinePorts(filepath.Dir(config.ConfigDir()))
	if about.Moonlight == "" || !used && action != "remove" {
		return u.change(ctx, ip, action, true, false)
	}
	its, ok := b.tvAddress(ctx, name, tv)
	if !ok { // casting needs no more than its own
		u.change(ctx, ip, action, true, false)
		return 1
	}
	if its == ip {
		return u.change(ctx, ip, action, true, true)
	}
	if code := u.change(ctx, ip, action, true, false); code != 0 {
		return code
	}
	return u.change(ctx, its, action, false, true)
}

// tvAddress is the TV's own address, as its commands reach it. When there's none a rule can be for,
// it's said why.
func (b *beam) tvAddress(ctx context.Context, name string, tv *config.Dict) (ip netip.Addr, ok bool) {
	host := tv.Value("host")
	if c := b.openTV(name); c != nil {
		if l, ok := c.drv.(device.Locator); ok { // an LG TV's may be looked up, or its variable's
			var err error
			if host, err = l.Host(ctx); err != nil {
				c.say(err)
				b.die("can't tell the TV's address")
				return ip, false
			}
		}
	}
	if host == "" {
		b.die(fmt.Sprintf("set the TV's host in %s (or run: rimokon setup)", config.ConfigFile()))
		return ip, false
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || ip.Zone() != "" {
		b.die(fmt.Sprintf("%s is set up as %s; a firewall rule needs its address, in numbers (or run: rimokon setup)",
			cmp.Or(name, "the TV"), discover.Clean(host)))
		return ip, false
	}
	return ip, true
}

// ufw is one run of beam firewall, with the rules it has read, each file once.
type ufw struct {
	*beam
	name  string
	texts map[string]string
}

// change adds or removes the rules for one address: casting's, the wireless screen's, or both.
func (b *ufw) change(ctx context.Context, ip netip.Addr, action string, casting, screens bool) int {
	file, anywhere := ufwRules(ip)
	rules, read := b.texts[file]
	if !read {
		text, err := os.ReadFile(file)
		if err != nil { // Debian and Ubuntu keep them readable only by root
			var out bytes.Buffer
			if !b.sudo(ctx, &out, "cat", file) {
				return b.die("can't read " + file + " to check the rules")
			}
			text = out.Bytes()
		}
		rules = string(text)
		b.texts[file] = rules
	}
	// Whole words: route:allow is about traffic passed on, and in_eth0 about one interface
	lets := func(proto, port string) bool {
		rule := " allow " + proto + " " + port + " " + anywhere + " any " + ip.String() + " in "
		return slices.ContainsFunc(tuples.FindAllString(rules, -1), func(t string) bool {
			return strings.Contains(t+" ", rule)
		})
	}
	if action == "remove" {
		return b.closeFirewall(ctx, ip, rules, lets("any", "any"), casting, screens)
	}
	if lets("any", "any") {
		fmt.Fprintf(b.stdout, "the firewall already allows everything from %s\n", ip)
		return 0
	}
	if casting {
		port := strconv.Itoa(discover.CastingPort())
		what := "rimokon cast (tcp+udp " + port + ")"
		if lets("any", port) {
			fmt.Fprintln(b.stdout, "ok:       "+what)
		} else {
			fmt.Fprintln(b.stdout, "adding:   "+what)
			if !b.sudo(ctx, io.Discard, "ufw", "allow", "from", ip.String(), "to", "any", "port", port, "comment", naming.New+": "+what) {
				return b.die("ufw didn't add it, so the TV still can't reach this machine")
			}
			fmt.Fprintf(b.stdout, "done. %s can now reach this machine for casting.\n", ip)
		}
	}
	if !screens {
		return 0
	}
	return b.screenPorts(ctx, b.name, ip, rules, lets)
}

// letIn is what a firewall Rimokon doesn't change has to let in from the TV, and from what's cast
// to. The addresses are the ones that are set; nothing is looked up for it.
func letIn(tv *config.Dict) string {
	kind := tv.Value("kind")
	about := device.About(kind)
	host := tv.Value("host")
	if !about.NoNetwork { // (HDMI-CEC's variable gives an adapter)
		host = cmp.Or(config.OtherAddress(kind), host)
	}
	there := func(host string) string {
		from := "the TV"
		if ip, err := netip.ParseAddr(host); err == nil && ip.Zone() == "" {
			from = ip.String()
		}
		return "there, let " + from + " reach "
	}
	its, castTo := there(host), there(cmp.Or(os.Getenv(config.CastAddressVariable), host))
	screens := ""
	if ports, used := screen.SunshinePorts(filepath.Dir(config.ConfigDir())); used && about.Moonlight != "" {
		screens = screen.ListPorts(ports) + " for the wireless screen"
	}
	says := castTo + fmt.Sprintf("TCP and UDP %d for casting", discover.CastingPort())
	free := false
	if n, ok := py.Int(os.Getenv("DLNA_PORT")); ok && n.Sign() == 0 {
		says, free = "casting picks a free port each time, which no rule can follow (set cast.dlna_port)", true
	}
	switch {
	case screens == "":
		return says
	case free || its != castTo:
		return says + "; " + its + screens
	}
	return says + ", and " + screens
}

// ourRule is a rule as ufw keeps it, of the shape Rimokon adds: from one address, to ports.
var ourRule = regexp.MustCompile(`^### tuple ### allow (any|tcp|udp) ([0-9][0-9,:]*) (\S+) any (\S+) in(?: comment=([0-9a-f]+))?$`)

// ourComment is what Rimokon, or Beam before it, wrote at a rule.
var ourComment = regexp.MustCompile(`^(?:rimokon: rimokon (?:cast|screen)|beam: beam cast) \(`)

// closeFirewall takes away Rimokon's rules for the TV at ip: those for today's ports, and those
// with its comment, whatever the ports were then: casting's, the wireless screen's, or both. open is
// whether another lets everything in.
func (b *beam) closeFirewall(ctx context.Context, ip netip.Addr, rules string, open, casting, screens bool) int {
	today := map[string]bool{"any " + strconv.Itoa(discover.CastingPort()): true}
	ports, _ := screen.SunshinePorts(filepath.Dir(config.ConfigDir()))
	for _, p := range ports {
		today[p.Proto+" "+p.Rule] = true
	}
	_, anywhere := ufwRules(ip)
	for _, line := range tuples.FindAllString(rules, -1) {
		m := ourRule.FindStringSubmatch(line)
		if m == nil || m[3] != anywhere || m[4] != ip.String() {
			continue
		}
		proto, port := m[1], m[2]
		if proto == "any" && !casting || proto != "any" && !screens {
			continue
		}
		if comment, _ := hex.DecodeString(m[5]); !today[proto+" "+port] && !ourComment.Match(comment) {
			continue
		}
		what, rule := "rimokon cast (tcp+udp "+port+")", []string{"ufw", "delete", "allow"}
		if proto != "any" {
			what, rule = "rimokon screen ("+proto+" "+port+")", append(rule, "proto", proto)
		}
		fmt.Fprintln(b.stdout, "removing: "+what)
		if !b.sudo(ctx, os.Stdout, append(rule, "from", ip.String(), "to", "any", "port", port)...) {
			return b.die("ufw didn't remove it")
		}
	}
	if open {
		fmt.Fprintf(b.stdout, "a rule of ufw still allows everything from %s: sudo ufw status numbered\n", ip)
	}
	return 0
}

// screenPorts is firewall for Sunshine's ports, which the TV reaches for the wireless screen:
// opened only after a yes, and for the TV's address alone. there says whether ufw has a rule.
func (b *beam) screenPorts(ctx context.Context, name string, ip netip.Addr, rules string, there func(proto, port string) bool) int {
	ports, used := screen.SunshinePorts(filepath.Dir(config.ConfigDir()))
	if !used {
		return 0
	}
	what := func(p screen.Ports) string { return "rimokon screen (" + p.Proto + " " + p.Rule + ")" }
	rule := func(p screen.Ports) []string {
		return []string{"allow", "proto", p.Proto, "from", ip.String(), "to", "any", "port", p.Rule}
	}
	var shut []screen.Ports
	late := false // whether a rule before ours decides
	for _, p := range ports {
		switch {
		case doctor.UFWLets(rules, ip.String(), p):
			fmt.Fprintln(b.stdout, "ok:       "+what(p))
		case there(p.Proto, p.Rule):
			late = true
		default:
			shut = append(shut, p)
		}
	}
	if len(shut) > 0 {
		list, yes := screen.ListPorts(shut), false
		if onTerminal(os.Stdin) {
			var err error
			if yes, err = b.yes(ctx, fmt.Sprintf("the wireless screen has been used here: let %s reach Sunshine too (%s)? (asks for sudo)", ip, list), true); err != nil {
				return 1 // (said already)
			}
		}
		if !yes {
			fmt.Fprintf(b.stdout, "the wireless screen's ports stay closed to %s (%s); to open them, run in a terminal: rimokon -t %s firewall\n", ip, list, name)
			return 0
		}
	}
	for _, p := range shut {
		fmt.Fprintln(b.stdout, "adding:   "+what(p))
		if !b.sudo(ctx, io.Discard, append(append([]string{"ufw"}, rule(p)...), "comment", naming.New+": "+what(p))...) {
			return b.die("ufw didn't add it, so the TV still can't reach this machine")
		}
		_, anywhere := ufwRules(ip)
		late = late || !doctor.UFWLets(rules+"\n### tuple ### allow "+p.Proto+" "+p.Rule+" "+anywhere+" any "+ip.String()+" in\n", ip.String(), p)
	}
	if late {
		fmt.Fprintf(b.stdout, "an earlier rule of ufw may still keep %s out: sudo ufw status numbered   (the first rule that matches wins)\n", ip)
	} else if len(shut) > 0 {
		fmt.Fprintf(b.stdout, "done. %s can now reach this machine for the wireless screen.\n", ip)
	}
	return 0
}

// sudo runs a command as root, once it's been shown word for word: whether it did what it should.
func (b *beam) sudo(ctx context.Context, out io.Writer, args ...string) bool {
	shown := "sudo"
	for _, a := range args {
		shown += " " + py.ShellQuote(a)
	}
	fmt.Fprintln(b.stderr, "running:  "+shown)
	return soon(ctx, func() bool {
		cmd := exec.Command("sudo", args...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, out, os.Stderr
		return cmd.Run() == nil
	})
}
