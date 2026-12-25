package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/remotecontrol"
	"github.com/eyadsibai/rimokon/core/internal/schedule"
	"github.com/eyadsibai/rimokon/core/internal/shared/apps"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/route"
)

// statusJSON is beam status --json, for the bar, the Mac app and the web remote: the TV,
// the speaker, the wireless screen, the sleep timers, and what's set up. The TV, the
// speaker, the screen and the timers are asked at once; an unreachable TV or speaker is
// reported, not fatal.
func (c *command) statusJSON(ctx context.Context, tv *config.Dict, withTarget, withControls bool) int {
	var (
		wg          sync.WaitGroup
		reachable   bool
		tvStatus    device.Status
		notPaired   bool
		screen, slp any
	)
	snames, sall := config.Speakers(c.settings)
	speakerOnly := tv == nil && len(snames) > 0
	said, canPlayPause, speakerDevice := c.askSpeaker(ctx)
	wg.Add(1)
	screen = py.NewObject()
	// LGTV_HOST can explicitly select an unconfigured TV. Keep honoring it.
	if !speakerOnly || config.OtherAddress(config.DefaultKind) != "" {
		wg.Add(2)
		go func() {
			defer wg.Done()
			var err error
			tvStatus, err = c.tvStatusResult(ctx, io.Discard, io.Discard)
			reachable, notPaired = err == nil, tvStatus.NotPaired || errors.Is(err, device.ErrNotPaired)
		}()
		go func() {
			defer wg.Done()
			screen = c.screenStatus()
		}()
	}
	go func() {
		defer wg.Done()
		slp = c.sleeping(ctx)
	}()
	wg.Wait()
	answers := answersOf(tvStatus)
	power, app := oneLine(answers.power), oneLine(answers.app)
	appName, appBuiltin := c.screenName(app)
	sleepOf := func(name, key string) any {
		if o := py.AsObject(py.AsObject(slp).Get(name)); o != nil && o.Get(key) != nil && o.Get(key) != false {
			return o.Get(key)
		}
		return nil
	}
	var level any // null when the TV didn't say one
	muted := false
	if v := answers.volume; v != nil {
		if v.Known && v.Level >= 0 {
			level = py.Number(strconv.Itoa(v.Level))
		}
		muted = v.Muted && !c.voice().plainVolume // (which has never said that it's muted)
	}
	var playing any // what plays: only the TVs whose status says (an Android TV with ADB)
	if p := answers.playing; p != nil && oneLine(p.State) != "" {
		var position any
		if secs := int(p.Position / time.Second); secs >= 0 {
			position = py.Number(strconv.Itoa(secs))
		}
		playing = py.NewObject().Set("app", app).Set("title", oneLine(p.Title)).Set("channel", oneLine(p.Channel)).
			Set("state", oneLine(p.State)).Set("position", position).Set("duration", nil)
	}
	t := py.NewObject().
		Set("id", c.tv).Set("backend", or(c.kind, config.DefaultKind)).Set("reachable", reachable).
		Set("power", power).Set("app", app).Set("name", oneLine(answers.name)).
		Set("app_name", appName).Set("app_builtin", appBuiltin).
		Set("on", reachable && powerOn(power)).Set("screen_off", reachable && asciiLower(power) == "screen off").
		Set("volume", level).Set("muted", muted).
		Set("sleep_at", sleepOf(c.tv, "sleep_at")).Set("sleep_in", sleepOf(c.tv, "sleep_in")).
		Set("playing", playing)
	via := route.Unknown
	if tv != nil {
		via = route.To(tv.Value("host"), tv.Value("remote"))
	}
	about := device.About(or(c.kind, config.DefaultKind))
	t.Set("kind_name", about.Name).Set("can_cast", about.Casts() && !via.Remote()).Set("can_keys", about.Remote).Set("can_type", about.TypesText).
		Set("can_youtube", about.YouTube).Set("can_youtube_search", about.YouTubeSearch).Set("can_level", !about.NoLevel)
	if via.Remote() {
		t.Set("via", string(via))
	}
	if notPaired {
		t.Set("paired", false)
	}
	coming := c.comingUp(c.settings, time.Now())
	setNext := func(o *py.Object, kind, name string) *py.Object { // only when there's one, as most have none
		if next, there := coming[schedule.Selection{Type: kind, Name: name}]; there {
			o.Set("schedule", next.object())
		}
		return o
	}
	setNext(t, "tv", c.tv)
	if withTarget {
		var endpoint any
		if tvStatus.Endpoint != "" {
			endpoint = tvStatus.Endpoint
		}
		t.Set("endpoint", endpoint)
		var wakeTarget any
		if reporter, ok := c.drv.(device.WakeTargetReporter); ok {
			wakeTarget = reporter.WakeTarget(tvStatus.Endpoint)
		}
		t.Set("wake_target", wakeTarget)
	}
	speakerID := ""
	if c.spk != nil {
		speakerID = c.spk.Value("name")
	}
	spk, hasSpeaker := speakerOf(c.spk)
	st := <-said
	var level100 any // the speaker's level; null when it didn't say one
	if hasSpeaker && st.Answered.Volume && !device.AboutSpeaker(spk.Kind).NativeDB {
		level100 = py.Number(strconv.Itoa(st.Volume.Level))
	}
	speaker := py.NewObject().Set("id", speakerID).Set("kind", spk.Kind).Set("host", spk.Host).
		Set("reachable", level100 != nil).Set("volume", level100).Set("muted", st.Volume.Muted).
		Set("playback", noSpaces(st.Playback)).Set("can_play_pause", canPlayPause)
	if device.AboutSpeaker(spk.Kind).NativeDB {
		var db any
		var minimum bool
		var power, input, mode string
		if st.Receiver != nil {
			power, input, mode = st.Receiver.Power, st.Receiver.Input, st.Receiver.SoundMode
			if v := st.Receiver.Volume; v != nil {
				minimum = v.Minimum
				if !minimum {
					db = py.Number(strconv.FormatFloat(float64(v.HalfDB)/2, 'f', -1, 64))
				}
			}
		}
		speaker.Set("volume_db", db).Set("volume_minimum", minimum).Set("reachable", power != "").
			Set("power", power).Set("input", input).Set("sound_mode", mode)
	}
	setNext(speaker, "speaker", speakerID)
	tvs := []any{}
	names, all := config.TVs(c.settings)
	// The saved default, apart from the TV this reports on (-t or BEAM_TV can pick another):
	// the bar's picker controls one TV and offers to make it the default.
	// With none saved it is the first, as for plain beam; one saved that names no TV, or the
	// start of several, makes none the default, as plain beam refuses it.
	saved := c.settings.Value("BEAM_TV")
	if saved == "" && len(names) > 0 {
		saved = names[0]
	} else if name, err := config.Pick(saved, names, "TV"); err == nil {
		saved = name
	} else {
		saved = ""
	}
	for _, n := range names {
		d := all[n]
		link := ""
		if v, ok := d.Get("speaker"); ok {
			link = v
		} else if v, ok := d.Get("sonos"); ok {
			link = v
		}
		name := d.Value("name")
		tvs = append(tvs, setNext(py.NewObject().Set("id", name).Set("kind", valueOrNull(d, "kind")).
			Set("can_cast", device.About(d.Value("kind")).Casts() && d.Value("remote") != "1").Set("host", valueOrNull(d, "host")).Set("speaker", link).Set("sonos", link).
			Set("current", name == c.tv).Set("default", name == saved).Set("sleep_at", sleepOf(name, "sleep_at")).Set("sleep_in", sleepOf(name, "sleep_in")), "tv", name))
	}
	speakers := []any{}
	for _, n := range snames {
		d := sall[n]
		speakers = append(speakers, py.NewObject().Set("id", valueOrNull(d, "name")).Set("kind", valueOrNull(d, "kind")).
			Set("host", valueOrNull(d, "host")).Set("current", d.Value("name") == speakerID))
	}
	out := py.NewObject().Set("tv", t).Set("speaker", speaker).Set("screen", screen).
		Set("setup", py.NewObject().Set("configured", tv != nil || len(snames) > 0)).
		Set("tvs", tvs).Set("speakers", speakers).Set("scenes", scenes()).Set("sonos", speaker)
	// The bar polls this too. Do not ask the TV for its app list on
	// every poll. Reuse what apps --json last learnt, if available.
	if names := config.ShowNames(c.settings); len(names) > 0 && tv != nil && c.tv != "" && about.OpensApps {
		which := &apps.TV{Name: c.tv, Kind: c.kind, MissingList: about.MissingAppList}
		var listed []apps.Listed
		if about.ListsApps {
			listed, _ = cacheForTV(tv).read(0)
		}
		out.Set("shows", showButtons(c.settings, names, which, listed, listed != nil))
	}
	// The phone uses the same reads as the bar. Keep the actual peer, and
	// which parts of status answered, inside this process.
	if withControls {
		var report remotecontrol.Report
		if speakerOnly && config.OtherAddress(config.DefaultKind) == "" {
			if speakerDevice != nil {
				report.Target = remotecontrol.SpeakerTarget(speakerDevice)
				report.Speaker = remotecontrol.ObserveSpeaker(speakerDevice, st)
			}
		} else if c.drv != nil {
			info := c.drv.Info()
			if host, _, err := net.SplitHostPort(tvStatus.Endpoint); err == nil {
				tvStatus.Endpoint = host
			}
			report.Target = remotecontrol.Target{Output: remotecontrol.TV, Name: c.tv, Kind: info.Kind, Endpoint: controlsHost(info, tvStatus.Endpoint)}
			report.TV = &tvStatus
		}
		data, err := json.Marshal(remotecontrol.Decide(report))
		if err == nil {
			if controls, err := py.Load(data); err == nil {
				out.Set("contextual", controls)
			}
		}
	}
	io.WriteString(c.stdout, jqDump(out))
	return 0
}

// controlsHost is the address the TV is expected at. A TV saved by a name is wherever that name led the
// connection, unless an address given for this command (LGTV_HOST) took its place.
func controlsHost(info device.Info, connected string) string {
	if _, err := netip.ParseAddr(info.Host); err != nil && info.Host != "" && config.OtherAddress(info.Kind) == "" {
		return connected
	}
	return info.Host
}

// oneLine is what a TV said as the JSON has it: its first line, with no spaces around it.
func oneLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	return strings.Trim(s, " ")
}

// noSpaces is tr -d '[:space:]'.
func noSpaces(s string) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune(" \t\n\v\f\r", r) {
			return -1
		}
		return r
	}, s)
}

// offWords is jq's test("standby|suspend|off$"): a TV that answers in standby isn't on.
var offWords = regexp.MustCompile(`standby|suspend|off$`)

// powerOn is whether a power state the TV answers counts as on: not standby, but an LG
// TV in Screen Off is on, playing sound with the panel dark (#131). off$ is for "Power
// Off"; with Quick Start+ an off LG TV says "Active Standby" (#91, and the simulator).
func powerOn(power string) bool {
	p := asciiLower(power)
	return p == "screen off" || !offWords.MatchString(p)
}

// asciiLower is jq's ascii_downcase.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

// valueOrNull is a field of a TV or speaker as jq reads it from tvcommon's JSON: null
// when it isn't there.
func valueOrNull(d *config.Dict, k string) any {
	if v, ok := d.Get(k); ok {
		return v
	}
	return nil
}

// screenStatus is `tv-screen status --json`, or {} when it can't say.
func (c *command) screenStatus() any {
	path, err := exec.LookPath("tv-screen")
	if err != nil {
		return py.NewObject()
	}
	out, err := exec.Command(path, "status", "--json").Output()
	if err != nil || strings.TrimSpace(string(out)) == "" {
		return py.NewObject()
	}
	v, err := py.Load(out)
	if err != nil {
		return py.NewObject()
	}
	return v
}

// screenName is what to call the app on screen, the same in every remote (shared/apps).
func (c *command) screenName(app string) (name, builtin string) {
	if labels := device.About(c.kind).ScreenLabels; labels != nil {
		for _, known := range apps.Known(c.kind) {
			if slices.Contains(known.IDs(c.kind), app) {
				return known.Label, ""
			}
		}
		if label := labels[app]; label != "" {
			return label, ""
		}
	}
	return apps.ScreenName(app)
}

// scenes are ~/.config/beam/scenes/*, each with its first comment line.
func scenes() []any {
	out := []any{}
	dir := filepath.Join(config.ConfigDir(), "scenes")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	var names []string
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for _, n := range names {
		path := filepath.Join(dir, n)
		if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() {
			continue
		}
		desc := ""
		if f, err := os.Open(path); err == nil {
			sc := bufio.NewScanner(f)
			for sc.Scan() {
				if rest, ok := strings.CutPrefix(sc.Text(), "#"); ok {
					desc = strings.TrimLeft(rest, " ")
					break
				}
			}
			f.Close()
		}
		desc, _, _ = strings.Cut(desc, "\t")
		out = append(out, py.NewObject().Set("name", n).Set("description", desc))
	}
	return out
}
