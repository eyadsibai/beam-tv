//go:build linux || darwin

package e2e

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/sim/sonos"
)

type speakerSound struct {
	Volume int
	Muted  bool
}

func sound(s *sonos.Sim) speakerSound {
	st := s.State()
	return speakerSound{st.Volume, st.Muted}
}

func tvSound(h *journey) speakerSound {
	st := h.tv.State()
	status := h.statusJSON()["tv"].(map[string]any)
	want(h.t, status["volume"], float64(st.Volume))
	want(h.t, status["muted"], st.Muted)
	return speakerSound{st.Volume, st.Muted}
}

func tvUntouched(h *journey, before speakerSound) {
	h.t.Helper()
	want(h.t, tvSound(h), before)
	// contract.Home's built-in gone-tool tripwire also checks that the old
	// lgtv tool was never invoked, for volume or for any other command.
}

const goAgent = "Go-http-client"

func speakerAgents(h *journey, writesOnly bool) {
	h.t.Helper()
	for _, s := range []*sonos.Sim{h.den, h.kitchen} {
		for _, a := range s.State().Actions {
			if writesOnly && !strings.HasPrefix(a.Action, "Set") {
				continue
			}
			agent, _, _ := strings.Cut(a.Agent, "/")
			want(h.t, agent, goAgent)
		}
	}
}

func TestSpeakerJourneyVolumeUpDownAndSet(t *testing.T) {
	h := newSpeakerJourney(t)
	before := tvSound(h)
	h.ok("vol", "up")
	want(t, sound(h.den), speakerSound{30, false})
	h.ok("vol", "down")
	want(t, h.den.State().Volume, 25)
	h.ok("vol", "42")
	want(t, h.den.State().Volume, 42)
	h.ok("volume", "43")
	want(t, h.den.State().Volume, 43)
	h.ok("vol").Want(0, "43\n", "")
	var acts [][2]string
	for _, a := range h.den.State().Actions {
		if strings.HasPrefix(a.Action, "Set") {
			v := a.Args.Get("Adjustment")
			if v == "" {
				v = a.Args.Get("DesiredVolume")
			}
			acts = append(acts, [2]string{a.Action, v})
		}
	}
	want(t, acts, [][2]string{{"SetRelativeVolume", "5"}, {"SetRelativeVolume", "-5"}, {"SetVolume", "42"}, {"SetVolume", "43"}})
	want(t, h.kitchen.State().Volume, 40)
	tvUntouched(h, before)
	speakerAgents(h, true)
	h.ok("vol", "100")
	h.ok("vol", "up")
	want(t, h.den.State().Volume, 100)
}

func TestSpeakerJourneyVolumeSet(t *testing.T) {
	h := newSpeakerJourney(t)
	before := tvSound(h)
	h.ok("vol", "27")
	h.Until("speaker at 27", func() bool { return h.den.State().Volume == 27 })
	h.ok("vol").Want(0, "27\n", "")
	h.ok("vol", "25")
	h.Until("speaker restored to 25", func() bool { return h.den.State().Volume == 25 })
	tvUntouched(h, before)
	speakerAgents(h, true)
}

func TestSpeakerJourneyMuteAndUnmute(t *testing.T) {
	h := newSpeakerJourney(t)
	before := tvSound(h)
	h.ok("mute")
	h.Until("speaker muted", func() bool { return h.den.State().Muted })
	h.ok("sonos", "mute").Want(0, "on\n", "")
	h.ok("unmute")
	h.Until("speaker unmuted", func() bool { return !h.den.State().Muted })
	h.ok("sonos", "mute").Want(0, "off\n", "")
	tvUntouched(h, before)
	speakerAgents(h, true)
}

func TestSpeakerJourneyPickSpeaker(t *testing.T) {
	h := newSpeakerJourney(t)
	before := tvSound(h)
	vols := func(den, kitchen int) {
		t.Helper()
		want(t, []int{h.den.State().Volume, h.kitchen.State().Volume}, []int{den, kitchen})
	}
	for _, c := range []struct {
		args  []string
		value int
	}{
		{[]string{"-s", "kitchen", "vol", "20"}, 20},
		{[]string{"--speaker", "kitchen", "vol", "21"}, 21},
		{[]string{"--speaker=kitchen", "vol", "22"}, 22},
		{[]string{"--sonos", "kitchen", "vol", "23"}, 23},
		{[]string{"-s", "kit", "vol", "24"}, 24},
	} {
		h.ok(c.args...)
		vols(25, c.value)
	}
	h.With("BEAM_SPEAKER=kitchen").Beam("vol", "26").Want(0, "", "")
	vols(25, 26)
	h.With("BEAM_SONOS=kitchen").Beam("vol", "27").Want(0, "", "")
	vols(25, 27)
	h.ok("-s", "kitchen", "mute")
	want(t, []bool{h.den.State().Muted, h.kitchen.State().Muted}, []bool{false, true})
	h.ok("-s", "kitchen", "vol").Want(0, "27\n", "")
	h.ok("-s", "kitchen", "unmute")
	want(t, h.kitchen.State().Muted, false)
	h.ok("vol", "30")
	vols(30, 27)
	tvUntouched(h, before)
	speakerAgents(h, true)
	h.writeConfig("")
	h.ok("-s", "den", "vol", "31")
	vols(31, 27)
	tvUntouched(h, before)
	h.ok("vol", "15")
	h.Until("TV's own volume 15", func() bool { return h.tv.State().Volume == 15 })
	vols(31, 27)
	r := h.Beam("-s", "attic", "vol", "20")
	want(t, r.Code, 2)
	contains(t, r.Err, "no speaker called 'attic'")
	r = h.Beam("sonos", "volume")
	want(t, r.Code, 1)
	contains(t, r.Err, "which speaker? rimokon -s <name> ... (den, kitchen)")
	vols(31, 27)
}

func TestSpeakerJourneyBeamSonosOwnCommands(t *testing.T) {
	h := newSpeakerJourney(t)
	before := tvSound(h)
	must(t, h.den.Set(map[string]any{"clear": true}))
	h.ok("sonos", "volume").Want(0, "25\n", "")
	h.ok("sonos", "relative_volume", "2")
	h.Until("speaker at 27", func() bool { return h.den.State().Volume == 27 })
	h.ok("sonos", "relative_volume", "-2")
	h.Until("speaker restored to 25", func() bool { return h.den.State().Volume == 25 })
	h.ok("sonos", "volume", "27")
	h.Until("speaker set to 27", func() bool { return h.den.State().Volume == 27 })
	h.ok("sonos", "volume").Want(0, "27\n", "")
	h.ok("sonos", "volume", "25")
	h.ok("sonos", "mute").Want(0, "off\n", "")
	h.ok("sonos", "mute", "on")
	h.Until("speaker muted", func() bool { return h.den.State().Muted })
	h.ok("sonos", "mute", "off")
	h.Until("speaker unmuted", func() bool { return !h.den.State().Muted })
	h.ok("sonos", "playback").Want(0, "PLAYING\n", "")
	gotTransport := false
	for _, a := range h.den.State().Actions {
		if a.Action == "GetTransportInfo" {
			gotTransport = true
			agent, _, _ := strings.Cut(a.Agent, "/")
			want(t, agent, goAgent)
		}
	}
	want(t, gotTransport, true)
	for _, c := range []struct {
		args []string
		err  string
	}{
		{[]string{"sonos"}, "usage: rimokon sonos volume [N]"},
		{[]string{"sonos", "volume", "-5"}, "usage: volume [0-100]"},
		{[]string{"sonos", "relative_volume", "x"}, "usage: relative_volume <+/-N>"},
		{[]string{"sonos", "mute", "maybe"}, "usage: rimokon sonos mute [on|off]"},
	} {
		before := len(h.den.State().Actions)
		r := h.Beam(c.args...)
		if r.Code == 0 {
			t.Errorf("%v unexpectedly succeeded", c.args)
		}
		contains(t, r.Err, c.err)
		want(t, len(h.den.State().Actions), before)
	}
	want(t, sound(h.den), speakerSound{25, false})
	tvUntouched(h, before)
	speakerAgents(h, true)
}

// The optional soco-cli's actual acceptance checks remain in its opt-in lane.
// This native test executable exercises Beam's external argv/exit boundary and
// performs real UPnP calls to the Sonos simulators, with a distinct User-Agent.
const socoAgent = "beam-e2e-soco"
const avtService = "urn:schemas-upnp-org:service:AVTransport:1"

type socoInvocation struct {
	Args       []string
	Unbuffered string
}

func e2eSoco(args []string) int {
	fail := func(err error) int {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if len(args) != 2 || net.ParseIP(args[0]) == nil || !net.ParseIP(args[0]).IsLoopback() {
		return fail(fmt.Errorf("sonos fixture needs one simulator address and command"))
	}
	action := map[string]string{"state": "GetTransportInfo", "track": "GetPositionInfo", "pause": "Pause", "play": "Play", "stop": "Stop", "start": "Play"}[args[1]]
	if action == "" {
		return fail(fmt.Errorf("unexpected sonos fixture command"))
	}
	path := filepath.Join(os.Getenv("HOME"), "soco-argv.jsonl")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fail(err)
	}
	err = json.NewEncoder(f).Encode(socoInvocation{Args: args, Unbuffered: os.Getenv("PYTHONUNBUFFERED")})
	closeErr := f.Close()
	if err != nil {
		return fail(err)
	}
	if closeErr != nil {
		return fail(closeErr)
	}
	body := `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:` + action + ` xmlns:u="` + avtService + `"><InstanceID>0</InstanceID>`
	if action == "Play" {
		body += `<Speed>1</Speed>`
	}
	body += `</u:` + action + `></s:Body></s:Envelope>`
	req, err := http.NewRequest(http.MethodPost, "http://"+net.JoinHostPort(args[0], "1400")+"/MediaRenderer/AVTransport/Control", strings.NewReader(body))
	if err != nil {
		return fail(err)
	}
	req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	req.Header.Set("SOAPACTION", `"`+avtService+`#`+action+`"`)
	req.Header.Set("User-Agent", socoAgent+"/1")
	client := &http.Client{Transport: &http.Transport{}, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return fail(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return fail(err)
	}
	var envelope struct {
		Body struct {
			Fault struct {
				Code string `xml:"detail>UPnPError>errorCode"`
			} `xml:"Fault"`
			State struct {
				Playback string `xml:"CurrentTransportState"`
			} `xml:"GetTransportInfoResponse"`
			Track struct {
				Meta string `xml:"TrackMetaData"`
			} `xml:"GetPositionInfoResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &envelope); err != nil {
		return fail(err)
	}
	if resp.StatusCode != http.StatusOK {
		if envelope.Body.Fault.Code != "" {
			return fail(fmt.Errorf("UPnP Error %s", envelope.Body.Fault.Code))
		}
		return fail(fmt.Errorf("sonos fixture HTTP status %d", resp.StatusCode))
	}
	switch action {
	case "GetTransportInfo":
		if envelope.Body.State.Playback == "" {
			return fail(fmt.Errorf("missing transport state"))
		}
		fmt.Println(envelope.Body.State.Playback)
	case "GetPositionInfo":
		var track struct {
			Title string `xml:"item>title"`
		}
		if err := xml.Unmarshal([]byte(envelope.Body.Track.Meta), &track); err != nil {
			return fail(err)
		}
		if track.Title == "" {
			return fail(fmt.Errorf("missing track title"))
		}
		fmt.Println(track.Title)
	}
	return 0
}

func TestSpeakerJourneySocoPassthrough(t *testing.T) {
	h := newSpeakerJourney(t)
	before := tvSound(h)
	h.Install("sonos")
	h.ok("sonos", "pause")
	want(t, h.den.State().Playback, "PAUSED_PLAYBACK")
	h.ok("sonos", "state").Want(0, "PAUSED_PLAYBACK\n", "")
	h.ok("sonos", "playback").Want(0, "PAUSED_PLAYBACK\n", "")
	h.ok("sonos", "play")
	want(t, h.den.State().Playback, "PLAYING")
	h.ok("sonos", "stop")
	want(t, h.den.State().Playback, "STOPPED")
	contains(t, h.ok("sonos", "track").Out, "Beam test tone")
	r := h.Beam("sonos", "pause")
	want(t, r.Code, 1)
	contains(t, r.Err, "UPnP Error 701")
	h.ok("-s", "kitchen", "sonos", "pause")
	want(t, []string{h.den.State().Playback, h.kitchen.State().Playback}, []string{"STOPPED", "PAUSED_PLAYBACK"})
	// All five commands use only the native driver, even with a soco-cli
	// executable installed. Its start alias remains an external command.
	speakerAgents(h, false)
	want(t, len(h.den.State().Unknown), 0)
	tvUntouched(h, before)
	if _, err := os.Stat(h.Path("soco-argv.jsonl")); !os.IsNotExist(err) {
		t.Fatal("native transport unexpectedly invoked the optional executable")
	}
	h.ok("sonos", "start")
	want(t, h.den.State().Playback, "PLAYING")
	data, err := os.Open(h.Path("soco-argv.jsonl"))
	must(t, err)
	defer data.Close()
	dec := json.NewDecoder(data)
	var argv []socoInvocation
	for {
		var row socoInvocation
		err := dec.Decode(&row)
		if err == io.EOF {
			break
		}
		must(t, err)
		argv = append(argv, row)
	}
	want(t, argv, []socoInvocation{{[]string{h.den.Host(), "start"}, "1"}})
	must(t, os.Remove(h.Path("bin/sonos")))
	r = h.Beam("sonos", "start")
	want(t, r.Code, 1)
	contains(t, r.Err, "rimokon sonos knows volume, relative_volume, mute, playback, state, play, pause, stop and track; for 'start', install soco-cli")
	h.ok("sonos", "stop")
	want(t, h.den.State().Playback, "STOPPED")
}

func currentJSONValues(st map[string]any, list, key string) []any {
	var out []any
	for _, value := range st[list].([]any) {
		item := value.(map[string]any)
		if item["current"] == true {
			out = append(out, item[key])
		}
	}
	return out
}

func TestSpeakerJourneyStatus(t *testing.T) {
	h := newSpeakerJourney(t)
	before := tvSound(h)
	spk := sound(h.den)
	must(t, h.den.Set(map[string]any{"clear": true}))
	text := h.ok("status").Out
	contains(t, text, "sonos:   volume 25, PLAYING\n")
	if !regexp.MustCompile(fmt.Sprintf(`(?m)^volume: +%d\b`, before.Volume)).MatchString(text) {
		t.Fatal("missing TV volume in status")
	}
	st := h.statusJSON()
	s := st["speaker"].(map[string]any)
	for key, value := range map[string]any{"id": "den", "kind": "sonos", "host": h.den.Host(), "reachable": true, "volume": float64(spk.Volume), "muted": spk.Muted, "playback": "PLAYING"} {
		want(t, s[key], value)
	}
	want(t, st["sonos"], st["speaker"])
	want(t, st["tv"].(map[string]any)["volume"], float64(before.Volume))
	want(t, st["tv"].(map[string]any)["muted"], before.Muted)
	want(t, currentJSONValues(st, "tvs", "speaker"), []any{"den"})
	want(t, currentJSONValues(st, "speakers", "id"), []any{"den"})
	speakerAgents(h, false)
	must(t, h.den.Set(map[string]any{"muted": true}))
	contains(t, h.ok("status").Out, "sonos:   volume 25, muted, PLAYING\n")
	want(t, h.statusJSON()["speaker"].(map[string]any)["muted"], true)
	must(t, h.den.Set(map[string]any{"errors": map[string]any{"GetVolume": 501, "GetMute": 501, "GetTransportInfo": 501}}))
	contains(t, h.ok("status").Out, "sonos:   volume ?, ?\n")
	sp := h.statusJSON()["speaker"].(map[string]any)
	want(t, sp["reachable"], false)
	want(t, sp["volume"], nil)
	want(t, sp["playback"], "")
	want(t, h.statusJSON()["tv"].(map[string]any)["reachable"], true)
}

type barSound struct {
	HasSpeaker       bool
	Brand            string
	Reachable, Muted bool
	Volume           float64
}

// Same selection as Service.qml, whose expression and command bindings are
// asserted just below. A missing reported volume shows zero.
func barView(status map[string]any) barSound {
	speaker, _ := status["speaker"].(map[string]any)
	if len(speaker) == 0 {
		speaker, _ = status["sonos"].(map[string]any)
	}
	tv := status["tv"].(map[string]any)
	host, _ := speaker["host"].(string)
	brand := "Sonos"
	switch speaker["kind"] {
	case "heos":
		brand = "HEOS"
	case "musiccast":
		brand = "MusicCast"
	}
	if host != "" {
		v, _ := speaker["volume"].(float64)
		return barSound{true, brand, speaker["reachable"] == true, speaker["muted"] == true, v}
	}
	v, _ := tv["volume"].(float64)
	return barSound{false, brand, tv["on"] == true, tv["muted"] == true, v}
}

func TestSpeakerJourneyBarVolume(t *testing.T) {
	h := newSpeakerJourney(t)
	before := tvSound(h)
	plugin := filepath.Join("..", "..", "..", "..", ".config/omarchy/plugins/eyad.rimokon")
	app := filepath.Join("..", "..", "..", "..", "apps", "linux")
	for _, path := range []string{plugin, app} {
		service, err := os.ReadFile(filepath.Join(path, "Service.qml"))
		must(t, err)
		for _, line := range []string{
			"readonly property bool hasSonos: !!sonos.host",
			"readonly property var _reportedVolume: hasSonos ? sonos.volume : tv.volume",
			"readonly property bool volumeReachable: hasSonos ? sonosReachable : tvOn",
			"readonly property bool muted: _muted >= 0 ? _muted === 1 : (hasSonos ? sonosMuted : tv.muted === true)",
			// A linked speaker follows its selected TV. Delayed and queued edits for a
			// speaker that's picked, or a speaker-only home's, retain that exact speaker.
			`readonly property string standaloneSpeaker: pickedSpeaker || (!target && hasSonos ? String(sonos.id || "") : "")`,
			"takeSpeaker(parsed.speaker || parsed.sonos || {}, parsed.speakers)",
			"_volumeSpeakerFor = standaloneSpeaker",
			`onTriggered: root.runVolume(["vol", String(root._volume)], root._volumeFor, root._volumeSpeakerFor)`,
			`root.runVolume(next.args, next.target, next.speaker)`,
			`volumeProcess.command = ["beam"].concat(speaker ? ["-s", "=" + speaker].concat(args) : targetedFor(name, args))`,
			`function targetedFor(name, args) { return name ? ["-t", "=" + name].concat(args) : args }`,
			// Both surfaces show an immediate mute change, but a refusal
			// restores the reported value unless a newer mute was accepted.
			"var next = !muted",
			"_muted = next ? 1 : 0",
			`runVolume([next ? "mute" : "unmute"])`,
			`root.rollbackVolume(volumeProcess.args, volumeProcess.forTarget, volumeProcess.forSpeaker)`,
			"if (name !== target || speaker !== standaloneSpeaker) return",
			"if (!here || !isMute(pending.args[0])) _muted = -1",
		} {
			if !strings.Contains(string(service), line) {
				t.Errorf("%s/Service.qml does not contain %q", path, line)
			}
		}
		contains(t, strings.ReplaceAll(string(service), "'", `"`), `command: ["beam", "status", "--json"]`)
	}
	remote, err := os.ReadFile(filepath.Join(app, "RemoteWindow.qml"))
	must(t, err)
	contains(t, string(remote), "win.svc.volume")
	want(t, barView(h.statusJSON()), barSound{true, "Sonos", true, false, 25})
	h.ok("vol", "27")
	want(t, barView(h.statusJSON()).Volume, float64(27))
	h.ok("mute")
	want(t, barView(h.statusJSON()).Muted, true)
	h.ok("unmute")
	want(t, barView(h.statusJSON()).Muted, false)
	h.ok("vol", "25")
	tvUntouched(h, before)
	speakerAgents(h, true)
	h.writeConfig("")
	view := barView(h.statusJSON())
	want(t, view.HasSpeaker, false)
	want(t, view.Volume, float64(12))
	want(t, view.Muted, false)
	h.writeConfig("den")
	must(t, h.den.Set(map[string]any{"errors": map[string]any{"GetVolume": 501, "GetMute": 501, "GetTransportInfo": 501}}))
	view = barView(h.statusJSON())
	want(t, view.HasSpeaker, true)
	want(t, view.Reachable, false)
	want(t, view.Volume, float64(0))
}

// With a speaker linked, the bar's pipe still says the TV's own volume when it changes on
// the TV, and nothing is sent to the speaker, whose level stays the one the bar shows; the
// bar applies the line to the TV only (plugin's TestVolume_ThePipesVolumeLineIsTheTVsOnly) (#617).
func TestSpeakerJourneyPipeSaysTheTVsVolumeOnly(t *testing.T) {
	h := newSpeakerJourney(t)
	before := sound(h.den)
	p := h.Start("tv", "pipe")
	h.Within(15*time.Second, "the pipe to open", func() bool { return strings.Contains(p.Out(), `{"power": "Active"}`) })
	h.setTV(map[string]any{"volume": 31, "muted": true})
	h.Within(2*time.Second, "the TV's volume line", func() bool { return strings.Contains(p.Out(), `{"volume": 31, "muted": true}`+"\n") })
	p.CloseInput()
	p.Wait().Want(0, p.Out(), "")
	want(t, sound(h.den), before)
	for _, a := range h.den.State().Actions {
		if strings.HasPrefix(a.Action, "Set") {
			t.Errorf("the speaker was sent %s", a.Action)
		}
	}
	want(t, barView(h.statusJSON()), barSound{true, "Sonos", true, before.Muted, float64(before.Volume)})
}
