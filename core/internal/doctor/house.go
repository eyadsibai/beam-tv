package doctor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/drivers/speakerutil"
	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
	"github.com/eyadsibai/beam-tv/core/internal/shared/installhint"
	"github.com/eyadsibai/beam-tv/core/internal/shared/pair"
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

// readHouse is what's set up, from the files as they are: settings from before Beam aren't
// brought over, since that writes.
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
	p, _ := speakerutil.Port(c, def)
	return p
}

// readable is config.Readable, and also says when a file opens but can't be read (a folder),
// which config.Settings takes for an empty one.
func readable() error {
	if err := config.Readable(); err != nil {
		return err
	}
	for _, p := range []string{config.LearnedFile(), config.ConfigFile()} {
		if _, err := os.ReadFile(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return config.Unreadable{Path: p, Err: err}
		}
	}
	return nil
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
	var unreadable config.Unreadable
	if err := readable(); errors.As(err, &unreadable) {
		detail, fix := unreadable.Path+" isn't readable", "chmod u+r "+unreadable.Path
		if !errors.Is(unreadable.Err, fs.ErrPermission) { // a folder, say
			detail, fix = unreadable.Error(), "make "+unreadable.Path+" a file you can read"
		}
		r.add("config", Fail, "config", detail, fix)
		return house{settings: config.NewDict()}
	}
	var notPlain config.NotPlain
	if err := config.Plain(); errors.As(err, &notPlain) { // every command stops there
		why := strings.TrimPrefix(notPlain.Why, "settings are plain values, which Beam doesn't run as shell: ")
		if strings.HasPrefix(why, "settings are plain NAME=value lines,") { // not a setting at all
			why = "make it a NAME=value line, a comment or a blank line"
		}
		r.add("config", Fail, "plain settings", fmt.Sprintf("line %d of %s isn't a plain value", notPlain.Line, notPlain.Path),
			why)
		return house{settings: config.NewDict()}
	}
	h, err := readHouse()
	if err != nil {
		var odd config.NotUTF8
		if errors.As(err, &odd) {
			conf = odd.Path
		}
		r.add("config", Fail, "config", fmt.Sprintf("%s isn't plain text (%v)", conf, err), "save it again as UTF-8 text")
		return h
	}
	if config.NeedsMigration() {
		r.add("config", Warn, "old settings", "~/.config/media, lgtv or samsungtv haven't been brought over to "+
			config.ConfigDir()+" yet, so what's below may be missing TVs or keys",
			"beam tvs   (copies them over once; the old files stay)")
	}
	if len(h.tvs) == 0 {
		r.add("config", Fail, "a TV", "no TV set up in "+conf, "beam setup")
	} else {
		r.add("config", OK, "config", count(len(h.tvs), "TV")+", "+count(len(h.speakers), "speaker"), "")
		if tv, err := config.ResolveTV(d.TV, h.settings); err == nil {
			r.add("config", OK, "commands go to", tv.Value("name"), "")
		} else {
			fix := "beam use <tv>   (see: beam tvs)"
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
			r.add("config", Fail, "speaker "+name, "no address", "beam setup")
		case speakerPort(sp) == 0:
			r.add("config", Fail, "speaker "+name, "port="+sp.Value("port")+" isn't a port (1-65535)",
				"fix or remove port= in BEAM_SPEAKER_"+name)
		}
	}
	d.checkScenes(r)
	checkKeys(r)
	return h
}

// checkTVLine is what's wrong with a TV's line in the config.
func checkTVLine(r *Report, tv *config.Dict, h house) {
	name, kind := tv.Value("name"), tv.Value("kind")
	switch _, known := tvPorts[kind]; {
	case !known && kind != "dlna" && kind != "cec":
		r.add("config", Fail, name, "unknown kind "+py.Repr(kind), "use lg, samsung, androidtv, chromecast, dlna or cec")
	case tv.Value("host") == "":
		r.add("config", Fail, name, "no address", "beam setup")
	case kind != "androidtv" && castOn(tv.Value("cast")):
		r.add("config", Warn, name, "cast= is ignored on a "+kind+" TV (only androidtv takes it)", "remove cast= from BEAM_TV_"+name)
	}
	if kind == "androidtv" {
		for _, key := range []string{"api_port", "pair_port"} {
			if _, ok := port(tv.Value(key)); !ok {
				r.add("config", Fail, name, key+"="+tv.Value(key)+" isn't a port number, so beam won't connect",
					"set "+key+"= to a port from 1 to 65535 in "+config.ConfigFile()+", or remove it for the usual one")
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
	r.add("config", Fail, name, "linked to a speaker that isn't set up: "+linked, "beam -t "+name+" link <speaker|none>")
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
		fix := fmt.Sprintf("mv %s %s   (then: beam %s-scene)", py.ShellQuote(path), py.ShellQuote(path+"-scene"), name)
		detail := "`beam " + name + "` is a beam command, so it runs instead " +
			"(the bar's and the Mac app's scene buttons too), and beam web and the MCP server hide the scene"
		if name == "youtube" { // beam youtube alone still runs it
			detail = "`beam youtube` is a beam command; with nothing after it, it " +
				"still runs the scene, but beam web and the MCP server hide it"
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
func (d *Doctor) knockOnAll(ctx context.Context, h house) map[address]bool {
	all := map[address]bool{}
	for _, tv := range h.tvs {
		ports, _ := portsOf(tv)
		for _, p := range ports {
			all[address{tv.Value("host"), p}] = true
		}
	}
	for _, sp := range h.speakers {
		all[address{sp.Value("host"), speakerPort(sp)}] = true
	}
	answered := map[address]bool{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for a := range all {
		if a.host == "" || a.port == 0 {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			yes := d.answers(ctx, a.host, a.port)
			mu.Lock()
			defer mu.Unlock()
			answered[a] = yes
		}()
	}
	wg.Wait()
	return answered
}

// paired says whether the TV's pairing key is there; known is false for a kind without one.
func paired(tv *config.Dict) (is, known bool) {
	there := func(path string) bool {
		st, err := os.Stat(path)
		return err == nil && st.Mode().IsRegular()
	}
	name := tv.Value("name")
	switch tv.Value("kind") {
	case "lg":
		return there(pair.Path("lg", name, "client-key")), true
	case "samsung":
		return there(pair.Path("samsung", name, "token")), true
	case "androidtv": // one for every Android TV
		dir := config.KeysDir()
		return there(filepath.Join(dir, "androidtv-cert.pem")) && there(filepath.Join(dir, "androidtv-key.pem")), true
	}
	return false, false
}

func (d *Doctor) checkTV(r *Report, tv *config.Dict, answered map[address]bool) {
	name, kind, host := tv.Value("name"), tv.Value("kind"), tv.Value("host")
	group := "tv " + name
	if kind == "cec" {
		d.checkCEC(r, group, cmp.Or(host, "auto"))
		return
	}
	if host == "" || tvPorts[kind] == nil && kind != "dlna" {
		return // checkConfig said what's wrong
	}
	if is, known := paired(tv); is {
		r.add(group, OK, "paired", "", "")
	} else if known {
		r.add(group, Fail, "paired", "no pairing key", "beam setup   (pairs it; accept the prompt on the TV)")
	}
	if kind == "androidtv" && config.FlagOn(tv.Value("adb")) { // optional, so a missing adb only loses its extras
		if d.which("adb") {
			r.add(group, OK, "network debugging", "adb installed; beam -t "+name+" tv adb status checks the TV", "")
		} else {
			r.add(group, Warn, "network debugging", "adb=1 is set but adb isn't installed, so shot, peek, "+
				"the installed apps and what's playing don't work",
				installhint.ADB.Hint())
		}
	}
	if kind == "dlna" {
		r.add(group, Skip, "answers", host+": a casting-only TV is checked when you cast", "")
		return
	}
	ports, ok := portsOf(tv)
	if !ok {
		r.add(group, Skip, "answers", "its api_port= isn't a port number (see config)", "")
		return
	}
	on := false
	for _, p := range ports {
		on = on || answered[address{host, p}]
	}
	mac := tv.Value("mac") != ""
	switch {
	case on:
		r.add(group, OK, "answers", host, "")
	case kind == "chromecast": // no standby to wake it from: it's off with its TV
		r.add(group, Warn, "answers", host+" doesn't answer: its TV is off, or it has a new address",
			"turn its TV on; if it is, beam setup finds its new address")
	case mac:
		r.add(group, Warn, "answers", host+" doesn't answer: off, asleep or a new address",
			"beam -t "+name+" tv on   (wakes it); if it's on, beam setup finds its new address")
	default:
		r.add(group, Fail, "answers", host+" doesn't answer, and with no MAC address Beam can't wake it",
			"turn the TV on, then: beam setup   (saves its address and MAC)")
	}
	if on && kind != "chromecast" && !mac {
		r.add(group, Warn, "can be woken", "no MAC address saved, so `beam tv on` can't wake it from standby",
			"run beam setup while the TV is on")
	}
}

func checkSpeakers(r *Report, speakers []*config.Dict, answered map[address]bool) {
	for _, sp := range speakers {
		host, p := sp.Value("host"), speakerPort(sp)
		if host == "" || p == 0 || speakerPorts[sp.Value("kind")] == 0 {
			continue // checkConfig said what's wrong
		}
		if answered[address{host, p}] {
			r.add("speaker "+sp.Value("name"), OK, "answers", host+" ("+sp.Value("kind")+")", "")
		} else {
			r.add("speaker "+sp.Value("name"), Fail, "answers", host+" doesn't answer",
				"check it's on this network; beam setup finds a new address")
		}
	}
}
