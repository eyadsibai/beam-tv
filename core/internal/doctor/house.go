package doctor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/drivers/speaker"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/installhint"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
)

// tvPorts are the ports each kind of TV answers on while it's on (any one will do).
var tvPorts = map[string][]int{"lg": {3001, 3000}, "samsung": {8002, 8001}, "androidtv": {6466}, "chromecast": {8009}}

// speakerPorts are the port each kind of speaker is controlled on: Sonos's UPnP, the HEOS
// CLI, MusicCast's HTTP.
var speakerPorts = map[string]int{"sonos": 1400, "heos": 1255, "musiccast": 80}

// house is what's set up.
type house struct {
	settings      *config.Dict
	tvs, speakers []*config.Dict
}

// readHouse loads a single snapshot of the current user TOML and learned settings.
func readHouse() (house, error) {
	s, err := config.Settings()
	if err != nil {
		return house{settings: config.NewDict()}, err
	}
	h := house{settings: s}
	names, tvs := config.TVs(s)
	for _, name := range names {
		h.tvs = append(h.tvs, tvs[name])
	}
	names, speakers := config.Speakers(s)
	for _, name := range names {
		h.speakers = append(h.speakers, speakers[name])
	}
	return h, nil
}

// port is a port number as the config may give one: 1-65535, in plain digits. "" is 0.
func port(v string) (n int, ok bool) {
	if v == "" {
		return 0, true
	}
	if len(v) > 5 || strings.Trim(v, "0123456789") != "" {
		return 0, false
	}
	n, _ = strconv.Atoi(v)
	return n, n > 0 && n < 65536
}

// portsOf are the ports to try a TV on: its kind's, or an Android TV's api_port= (an
// emulator's). ok is false when that isn't a port, so there's nothing right to try.
func portsOf(tv *config.Dict) (ports []int, ok bool) {
	if tv.Value("kind") == "androidtv" {
		if p, ok := port(tv.Value("api_port")); !ok {
			return nil, false
		} else if p > 0 {
			return []int{p}, true
		}
	}
	return tvPorts[tv.Value("kind")], true
}

// speakerPort is the port to ask a speaker on: its port=, else its kind's. 0 when port= isn't
// one (as the speakers' drivers read it) or the kind is unknown: checkConfig says which.
func speakerPort(sp *config.Dict) int {
	def, known := speakerPorts[sp.Value("kind")]
	if !known {
		return 0
	}
	c := device.SpeakerConfig{Fields: map[string]string{"port": sp.Value("port")}}
	p, _ := speaker.Port(c, def)
	return p
}

func count(n int, what string) string {
	if n != 1 {
		what += "s"
	}
	return strconv.Itoa(n) + " " + what
}

// checkConfig is about the config, the TV commands go to, and who can read the keys.
func (d *Doctor) checkConfig(r *Report) house {
	conf := config.ConfigFile()
	h, err := readHouse()
	if err != nil {
		var unreadable config.Unreadable
		var legacy config.LegacyConfig
		var notPlain config.NotPlain
		var odd config.NotUTF8
		switch {
		case errors.As(err, &unreadable):
			detail, fix := unreadable.Path+" isn't readable", "chmod u+r "+unreadable.Path
			if !errors.Is(unreadable.Err, fs.ErrPermission) {
				detail, fix = unreadable.Error(), "make "+unreadable.Path+" a file you can read"
			}
			r.add("config", Fail, "config", detail, fix)
		case errors.As(err, &legacy):
			r.add("config", Fail, "config", err.Error(), "")
		case errors.As(err, &notPlain):
			if notPlain.Path == conf {
				r.add("config", Fail, "TOML settings", fmt.Sprintf("line %d of %s: %s", notPlain.Line, conf, notPlain.Why), "edit config.toml")
			} else {
				why := strings.TrimPrefix(notPlain.Why, "settings are plain values, which Rimokon doesn't run as shell: ")
				if strings.HasPrefix(why, "settings are plain NAME=value lines,") {
					why = "make it a NAME=value line, a comment or a blank line"
				}
				r.add("config", Fail, "plain settings", fmt.Sprintf("line %d of %s isn't a plain value", notPlain.Line, notPlain.Path), why)
			}
		case errors.As(err, &odd):
			r.add("config", Fail, "config", fmt.Sprintf("%s isn't plain text (%v)", odd.Path, err), "save it again as UTF-8 text")
		default:
			r.add("config", Fail, "config", err.Error(), "edit config.toml")
		}
		return h
	}

	if len(h.tvs) == 0 {
		r.add("config", Fail, "a TV", "no TV set up in "+conf, "rimokon setup")
	} else {
		r.add("config", OK, "config", count(len(h.tvs), "TV")+", "+count(len(h.speakers), "speaker"), "")
		if tv, err := config.ResolveTV(d.TV, h.settings); err == nil {
			r.add("config", OK, "commands go to", tv.Value("name"), "")
		} else {
			fix := "rimokon use <tv>   (see: rimokon tvs)"
			if d.TV != "" {
				fix += "; BEAM_TV is set in the environment or by -t"
			}
			r.add("config", Fail, "commands go to", strings.Trim(err.Error(), "'"), fix)
		}
	}
	for _, tv := range h.tvs {
		checkTVLine(r, tv, h)
	}
	for _, sp := range h.speakers {
		name := sp.Value("name")
		switch {
		case speakerPorts[sp.Value("kind")] == 0:
			r.add("config", Fail, "speaker "+name, "unknown kind "+py.Repr(sp.Value("kind")), "use sonos, heos or musiccast")
		case sp.Value("host") == "":
			r.add("config", Fail, "speaker "+name, "no address", "rimokon setup")
		case speakerPort(sp) == 0:
			r.add("config", Fail, "speaker "+name, "port = "+sp.Value("port")+" isn't a port (1-65535)",
				"set kind, host and a port from 1 to 65535 in [speaker."+name+"] in "+conf)
		}
	}
	unknown := h.settings.UnknownVolumeTargets()
	for _, kind := range []struct{ key, label, command string }{
		{"speaker", "speaker", "rimokon speakers"},
		{"tv", "TV", "rimokon tvs"},
	} {
		for _, name := range unknown[kind.key] {
			r.add("config", Warn, "volume limits", fmt.Sprintf("[volume_limits.%s.%s] names an unknown %s; this limit is not applied", kind.key, name, kind.label), "use a name from "+kind.command)
		}
	}
	for _, tv := range h.tvs {
		checkStartupApps(r, tv, h.settings.VolumeLimits())
	}

	d.checkScenes(r)
	checkKeys(r)
	return h
}

// checkTVLine is what's wrong with a TV's line in the config.
func checkTVLine(r *Report, tv *config.Dict, h house) {
	name, kind := tv.Value("name"), tv.Value("kind")
	if tv.KindTaken() {
		r.add("config", Warn, name, "no kind, so it's taken for an LG TV",
			"write kind = \"lg\" in [tv."+name+"] in "+config.ConfigFile()+", or its own: samsung, androidtv, chromecast, dlna or cec")
	}
	switch _, known := tvPorts[kind]; {
	case !known && kind != "dlna" && kind != "cec":
		r.add("config", Fail, name, "unknown kind "+py.Repr(kind), "use lg, samsung, androidtv, chromecast, dlna or cec")
	case tv.Value("host") == "":
		r.add("config", Fail, name, "no address", "rimokon setup")
	case kind != "androidtv" && castOn(tv.Value("cast")):
		r.add("config", Warn, name, "the cast field is ignored on a "+kind+" TV (only androidtv takes it)", "remove cast from [tv."+name+"] or set cast = \"no\" there")
	}
	if kind == "androidtv" {
		for _, key := range []string{"api_port", "pair_port"} {
			if _, ok := port(tv.Value(key)); !ok {
				r.add("config", Fail, name, key+" = "+tv.Value(key)+" isn't a port number, so rimokon won't connect",
					"set tv."+name+"."+key+" to a port from 1 to 65535 in "+config.ConfigFile())
			}
		}
	}
	linked := config.LinkedSpeaker(tv)
	if linked == "" {
		return
	}
	for _, sp := range h.speakers {
		if sp.Value("name") == linked {
			return
		}
	}
	r.add("config", Fail, name, "linked to a speaker that isn't set up: "+linked, "rimokon -t "+name+" link <speaker|none>")
}

// castOn says whether cast= asks for Google Cast.
func castOn(v string) bool {
	switch py.Lower(v) {
	case "", "0", "no", "off", "false", "dlna":
		return false
	}
	return true
}

// files are the files in a folder that match, a name's first dot included, and links followed.
func files(dir string) (names []string) {
	entries, _ := os.ReadDir(dir) // (sorted; none when it isn't there)
	for _, e := range entries {
		if st, err := os.Stat(filepath.Join(dir, e.Name())); err == nil && st.Mode().IsRegular() {
			names = append(names, e.Name())
		}
	}
	return names
}

// checkScenes is about scenes called like one of beam's commands, which can't be run by name.
func (d *Doctor) checkScenes(r *Report) {
	dir := filepath.Join(config.ConfigDir(), "scenes")
	for _, name := range files(dir) {
		if !d.Command(name) {
			continue
		}
		path := filepath.Join(dir, name)
		fix := fmt.Sprintf("mv %s %s   (then: rimokon %s-scene)", py.ShellQuote(path), py.ShellQuote(path+"-scene"), name)
		detail := "`rimokon " + name + "` is a rimokon command, so it runs instead " +
			"(the bar's and the Mac app's scene buttons too), and rimokon web and the MCP server hide the scene"
		if name == "youtube" { // beam youtube alone still runs it
			detail = "`rimokon youtube` is a rimokon command; with nothing after it, it " +
				"still runs the scene, but rimokon web and the MCP server hide it"
		}
		r.add("config", Warn, "scene "+name, detail, fix)
	}
}

// checkKeys is about pairing keys that others on this computer can read.
func checkKeys(r *Report) {
	dir := config.KeysDir()
	var loose []string
	for _, name := range files(dir) {
		if st, err := os.Stat(filepath.Join(dir, name)); err == nil && st.Mode().Perm()&0o077 != 0 {
			loose = append(loose, name)
		}
	}
	if len(loose) > 0 {
		r.add("config", Fail, "pairing keys", "others can read "+strings.Join(loose, ", "), "chmod 600 "+dir+"/*")
	}
}

// address is one device's port.
type address struct {
	host string
	port int
}

// knockOnAll says which TVs and speakers take a connection. They're all tried at once, so a
// few that are off cost one wait, not one each.
func (d *Doctor) knockOnAll(ctx context.Context, h house) map[address]portReply {
	all := map[address]bool{} // whether a TV at this port has a saved MAC to compare
	for _, tv := range h.tvs {
		ports, _ := portsOf(tv)
		for _, p := range ports {
			a := address{tv.Value("host"), p}
			all[a] = all[a] || config.NormMAC(tv.Value("mac")) != ""
		}
	}
	for _, sp := range h.speakers {
		a := address{sp.Value("host"), speakerPort(sp)}
		if _, already := all[a]; !already {
			all[a] = false
		}
	}
	answered := map[address]portReply{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for a, compareMAC := range all {
		if a.host == "" || a.port == 0 {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			reply := d.probe(ctx, a.host, a.port)
			// Compare only a numeric connected peer's local neighbour cache.
			// No ARP scan, DNS lookup or TV protocol request is needed.
			if ip, err := netip.ParseAddr(reply.peer); reply.open && compareMAC && err == nil && !ip.Unmap().IsLoopback() {
				reply.mac = d.mac(reply.peer)
			}
			mu.Lock()
			defer mu.Unlock()
			answered[a] = reply
		}()
	}
	wg.Wait()
	return answered
}

func (d *Doctor) checkTV(ctx context.Context, r *Report, tv *config.Dict, answered map[address]portReply) {
	name, kind, host := tv.Value("name"), tv.Value("kind"), tv.Value("host")
	group := "tv " + name
	if kind == "cec" {
		d.checkCEC(r, group, cmp.Or(host, "auto"))
		return
	}
	if host == "" || tvPorts[kind] == nil && kind != "dlna" {
		return // checkConfig said what's wrong
	}
	ports, portsOK := portsOf(tv)
	var replies []portReply
	for _, p := range ports {
		replies = append(replies, answered[address{host, p}])
	}
	identity := tvIdentity(tv.Value("mac"), replies)
	if is, known := pair.Paired(kind, name); known {
		// A saved key says nothing about whether the TV still accepts it.
		// Pairing to a possibly reassigned address could affect another TV.
		if is {
			detail := "local pairing key file present; TV acceptance not checked"
			if identity != otherMAC {
				detail += "; if the TV refuses it, confirm its address, then: rimokon -t " + name + " pair"
			}
			r.add(group, OK, "paired", detail, "")
		} else {
			fix := "with the TV on, confirm its address, then: rimokon -t " + name + " pair   (accept the prompt on the TV)"
			if identity == otherMAC {
				fix = "confirm the TV's address before pairing; rimokon setup finds its new address"
			}
			r.add(group, Fail, "paired", "no pairing key saved on this computer", fix)
		}
	}
	if kind == "androidtv" && config.FlagOn(tv.Value("adb")) { // optional, so a missing adb only loses its extras
		if d.which("adb") {
			r.add(group, OK, "network debugging", "adb installed; rimokon -t "+name+" tv adb status checks the TV", "")
		} else {
			r.add(group, Warn, "network debugging", "adb = true is set but adb isn't installed, so shot, peek, "+
				"the installed apps and what's playing don't work",
				installhint.ADB.Hint())
		}
	}
	if kind == "dlna" {
		r.add(group, Skip, "answers", host+": a casting-only TV is checked when you cast", "")
		return
	}
	if !portsOK {
		r.add(group, Skip, "answers", "its api_port field isn't a port number (see config)", "")
		return
	}
	on := false
	for _, reply := range replies {
		on = on || reply.open
	}
	mac := config.NormMAC(tv.Value("mac")) != ""
	if !on {
		status, detail, fix := unreachableTV(name, kind, host, mac, commonFailure(replies))
		r.add(group, status, "answers", detail, fix)
		return
	}
	switch identity {
	case otherMAC:
		r.add(group, Warn, "answers", host+" accepts a TCP connection, but its neighbour MAC differs; the address may belong to another device or a changed network interface",
			"confirm the TV's address, then: rimokon setup")
		return
	}
	if cause := d.notReady(ctx, tv, answered); cause != device.PairUnknown {
		detail, fix, _ := portShut(kind)
		if cause == device.PairStandby {
			detail, fix = "The TV is in standby.", "turn it on"
			if mac {
				fix = "rimokon -t " + name + " tv on"
			}
		}
		r.add(group, Warn, "answers", detail+noMAC(mac), fix)
		return
	}
	switch identity {
	case sameMAC:
		r.add(group, OK, "answers", host+" accepts a TCP connection; neighbour MAC matches the saved one", "")
	default:
		r.add(group, OK, "answers", host+" accepts a TCP connection; device identity not checked", "")
	}
	if kind != "chromecast" && !mac {
		r.add(group, Warn, "can be woken", "no MAC address saved, so `rimokon tv on` can't wake it from standby",
			"run rimokon setup while the TV is on")
	}
}

// notReady is why a Samsung TV that answers can't be controlled: it says it's in standby, or its
// remote's port refuses while the one that says what it is answers. That one is asked once, only to
// read (#758). PairUnknown is nothing known.
func (d *Doctor) notReady(ctx context.Context, tv *config.Dict, answered map[address]portReply) device.PairCause {
	const info, remote = 8001, 8002
	host := tv.Value("host")
	if tv.Value("kind") != "samsung" || !answered[address{host, info}].open {
		return device.PairUnknown
	}
	ctx, stop := context.WithTimeout(ctx, knock)
	defer stop()
	switch {
	case d.InStandby != nil && d.InStandby(ctx, tv):
		return device.PairStandby
	case failedPort(answered[address{host, remote}].err) == refusedPort:
		return device.PairPortShut
	}
	return device.PairUnknown
}

// portShut is what to say of this kind of TV when its remote's port refuses, with the likely cause
// that pair and setup give; ok is false for a kind that has none.
func portShut(kind string) (detail, fix string, ok bool) {
	advice, ok := device.PairAdviceFor(kind, device.PairPortShut)
	return "The TV's address answers, but refuses the remote's port. Likely: " + advice.Likely,
		strings.TrimSuffix(advice.Try, ".") + "; rimokon setup if its address changed", ok
}

func noMAC(saved bool) string {
	if saved {
		return ""
	}
	return " No MAC address is saved, so Rimokon can't wake it."
}

type identityEvidence int

const (
	noIdentity identityEvidence = iota
	sameMAC
	otherMAC
)

// tvIdentity compares only MACs actually observed for connected ports. The
// neighbour cache is evidence about the address, not proof of a TV identity.
func tvIdentity(saved string, replies []portReply) identityEvidence {
	known := config.NormMAC(saved)
	if known == "" {
		return noIdentity
	}
	result := noIdentity
	for _, reply := range replies {
		if observed := config.NormMAC(reply.mac); reply.open && observed != "" {
			if known != observed {
				return otherMAC
			}
			result = sameMAC
		}
	}
	return result
}

type portFailure int

const (
	unknownFailure portFailure = iota
	noName
	noRoute
	deniedPort
	refusedPort
)

func failedPort(err error) portFailure {
	var dns *net.DNSError
	switch {
	case errors.As(err, &dns) && dns.IsNotFound:
		return noName
	case errors.Is(err, syscall.ENETUNREACH):
		return noRoute
	case errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM):
		return deniedPort
	case errors.Is(err, syscall.ECONNREFUSED):
		return refusedPort
	default:
		return unknownFailure
	}
}

// Different failures on alternative ports support no single explanation.
func commonFailure(replies []portReply) portFailure {
	if len(replies) == 0 {
		return unknownFailure
	}
	first := failedPort(replies[0].err)
	for _, reply := range replies[1:] {
		if failedPort(reply.err) != first {
			return unknownFailure
		}
	}
	return first
}

func unreachableTV(name, kind, host string, mac bool, why portFailure) (Status, string, string) {
	switch why {
	case noName:
		return Fail, "can't resolve " + host, "check the TV's address or hostname; rimokon setup if it changed"
	case noRoute:
		return Fail, "no network route to " + host, "connect to the TV's network and check its address"
	case deniedPort:
		return Fail, "TCP connection to " + host + " was denied", "check network permissions or firewall rules for TV control"
	}
	status, fix := Fail, "turn the TV on; check its network and current address, then rimokon setup"
	if kind == "chromecast" {
		status, fix = Warn, "turn its TV on; check the TV's network and current address; rimokon setup if it changed"
	} else if mac {
		status, fix = Warn, "if it's asleep, rimokon -t "+name+" tv on; if it's on, check its network and address; rimokon setup if it changed"
	}
	detail := host + " doesn't answer: can't tell whether it's off, asleep, at a new address, or blocked by the network or a firewall"
	if shut, try, ok := portShut(kind); ok && why == refusedPort {
		return status, shut + noMAC(mac), try
	}
	if why == refusedPort {
		detail = host + ": TCP connection refused; a control service or firewall may be rejecting it"
	}
	if !mac && kind != "chromecast" {
		detail += "; no MAC address saved, so Rimokon can't wake it"
	}
	return status, detail, fix
}

func checkSpeakers(r *Report, speakers []*config.Dict, answered map[address]portReply) {
	for _, sp := range speakers {
		host, p := sp.Value("host"), speakerPort(sp)
		if host == "" || p == 0 || speakerPorts[sp.Value("kind")] == 0 {
			continue // checkConfig said what's wrong
		}
		if answered[address{host, p}].open {
			r.add("speaker "+sp.Value("name"), OK, "answers", host+" ("+sp.Value("kind")+")", "")
		} else {
			r.add("speaker "+sp.Value("name"), Fail, "answers", host+" doesn't answer",
				"check it's on this network; rimokon setup finds a new address")
		}
	}
}
