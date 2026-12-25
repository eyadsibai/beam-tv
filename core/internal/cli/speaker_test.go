package cli

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// sonosFake is a Sonos on 127.0.0.1 (BEAM_SONOS_PORT points at it): what it was sent, as
// "<action> <the last argument's value>", and a fault for the actions in refuse.
type sonosFake struct {
	mu      sync.Mutex
	got     []string
	refuse  map[string]string // action: the fault's errorCode, as sent (may hold escapes)
	volume  int
	muted   bool
	playing string // what it says it's doing
	before  func() // run as each request comes
}

var soapAction = regexp.MustCompile(`#(\w+)"$`)
var lastArg = regexp.MustCompile(`<(\w+)>([^<]*)</(\w+)></u:`)

func newSonosFake(t *testing.T) *sonosFake {
	f := &sonosFake{refuse: map[string]string{}, volume: 25, playing: "PAUSED_PLAYBACK"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		action := soapAction.FindStringSubmatch(r.Header.Get("Soapaction"))[1]
		value := ""
		if m := lastArg.FindStringSubmatch(string(body)); m != nil && m[1] != "InstanceID" && m[1] != "Channel" {
			value = m[2]
		}
		if f.before != nil {
			f.before()
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.got = append(f.got, strings.TrimSpace(action+" "+value))
		if code, ok := f.refuse[action]; ok {
			w.WriteHeader(500)
			fmt.Fprintf(w, "<s:Fault><detail><errorCode>%s</errorCode></detail></s:Fault>", code)
			return
		}
		out := ""
		switch action {
		case "GetVolume":
			out = fmt.Sprintf("<CurrentVolume>%d</CurrentVolume>", f.volume)
		case "SetVolume":
			f.volume, _ = strconv.Atoi(value)
		case "SetRelativeVolume":
			n, _ := strconv.Atoi(value)
			f.volume = max(0, min(100, f.volume+n))
			out = fmt.Sprintf("<NewVolume>%d</NewVolume>", f.volume)
		case "GetMute":
			out = fmt.Sprintf("<CurrentMute>%d</CurrentMute>", map[bool]int{true: 1}[f.muted])
		case "SetMute":
			f.muted = value == "1"
		case "GetTransportInfo":
			out = "<CurrentTransportState>" + f.playing + "</CurrentTransportState>"
		}
		fmt.Fprintf(w, "<s:Envelope><s:Body>%s</s:Body></s:Envelope>", out)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("BEAM_SONOS_PORT", strconv.Itoa(srv.Listener.Addr().(*net.TCPAddr).Port))
	return f
}

func (f *sonosFake) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	got := f.got
	f.got = nil
	return got
}

// runBeam runs beam with args and captures its output and exit status.
func runBeam(t *testing.T, args ...string) (code int, stdout, stderr string, b *beam) {
	t.Helper()
	var out, errs bytes.Buffer
	b = &beam{stdout: &out, stderr: &errs}
	// what export() sets for the programs beam runs (every setting it read) mustn't reach
	// the next run: the environment is put back as it was
	before := os.Environ()
	defer func() {
		os.Clearenv()
		for _, kv := range before {
			k, v, _ := strings.Cut(kv, "=")
			os.Setenv(k, v)
		}
	}()
	code = b.run(context.Background(), args)
	return code, out.String(), errs.String(), b
}

const speakers = "speaker.arc.kind = \"sonos\"\nspeaker.arc.host = \"127.0.0.1\"\nspeaker.den.kind = \"heos\"\nspeaker.den.host = \"127.0.0.6\"\n"

// beam vol, mute and unmute go to a linked Sonos, whatever the TV (here a Samsung, whose
// driver isn't in Go), as sonos.py did them.
func TestVolThroughASonos(t *testing.T) {
	sandbox(t, "default = \"living\"\ntv.living.kind = \"samsung\"\ntv.living.host = \"127.0.0.9\"\ntv.living.speaker = \"arc\"\n"+speakers)
	f := newSonosFake(t)
	for _, c := range []struct {
		args         []string
		code         int
		stdout, sent string
		stderr       string
	}{
		{[]string{"vol"}, 0, "25\n", "GetVolume", ""},
		{[]string{"volume", ""}, 0, "25\n", "GetVolume", ""},
		{[]string{"vol", "30", "40"}, 0, "", "SetVolume 30", ""}, // only the first counts
		{[]string{"vol", "150"}, 0, "", "SetVolume 100", ""},
		{[]string{"vol", " ٤٢ "}, 0, "", "SetVolume 42", ""},
		{[]string{"vol", "up"}, 0, "", "SetRelativeVolume 5", ""},
		{[]string{"vol", "down"}, 0, "", "SetRelativeVolume -5", ""},
		{[]string{"vol", "-5"}, 1, "", "", "sonos: usage: volume [0-100]\n"},
		{[]string{"vol", "+"}, 1, "", "", "sonos: usage: volume [0-100]\n"}, // not up, as for a TV
		{[]string{"vol", "1.5"}, 1, "", "", "sonos: usage: volume [0-100]\n"},
		{[]string{"mute", "x"}, 0, "", "SetMute 1", ""},
		{[]string{"unmute"}, 0, "", "SetMute 0", ""},
		{[]string{"living", "mute"}, 0, "", "SetMute 1", ""},
	} {
		code, out, errs, _ := runBeam(t, c.args...)
		sent := strings.Join(f.take(), ",")
		if code != c.code || out != c.stdout || errs != c.stderr || sent != c.sent {
			t.Errorf("%q: exit %d %q %q, sent %q", c.args, code, out, errs, sent)
		}
	}
}

func TestBeamSonos(t *testing.T) {
	sandbox(t, speakers) // no TV, none linked: -s picks
	f := newSonosFake(t)
	f.muted = true
	for _, c := range []struct {
		args         []string
		code         int
		stdout, sent string
		stderr       string
	}{
		{[]string{"-s", "arc", "sonos", "volume"}, 0, "25\n", "GetVolume", ""},
		{[]string{"-s", "arc", "sonos", "volume", "150"}, 0, "", "SetVolume 100", ""},
		{[]string{"-s", "arc", "sonos", "relative_volume", "+10"}, 0, "", "SetRelativeVolume 10", ""},
		{[]string{"-s", "arc", "sonos", "relative_volume", " -3"}, 0, "", "SetRelativeVolume -3", ""},
		// sent as it is: the speaker says whether it takes it, as with sonos.py
		{[]string{"-s", "arc", "sonos", "relative_volume", "99999999999"}, 0, "", "SetRelativeVolume 99999999999", ""},
		{[]string{"-s", "arc", "sonos", "relative_volume", "-٣"}, 0, "", "SetRelativeVolume -3", ""},
		{[]string{"-s", "arc", "sonos", "relative_volume", "9223372036854775808"}, 1, "", "", "sonos: usage: relative_volume <+/-N>\n"},
		{[]string{"-s", "arc", "sonos", "mute"}, 0, "on\n", "GetMute", ""},
		{[]string{"-s", "arc", "sonos", "mute", "off"}, 0, "", "SetMute 0", ""},
		{[]string{"-s", "127.0.0.1", "sonos", "playback"}, 0, "PAUSED_PLAYBACK\n", "GetTransportInfo", ""},
		{[]string{"-s", "arc", "sonos", "volume", "-5"}, 1, "", "", "sonos: usage: volume [0-100]\n"},
		{[]string{"-s", "arc", "sonos", "relative_volume", "x"}, 1, "", "", "sonos: usage: relative_volume <+/-N>\n"},
		{[]string{"-s", "arc", "sonos", "relative_volume"}, 1, "", "",
			"sonos: usage: rimokon sonos relative_volume N\n"},
		{[]string{"-s", "arc", "sonos", "mute", "maybe"}, 1, "", "", "sonos: usage: rimokon sonos mute [on|off]\n"},
		{[]string{"-s", "arc", "sonos", "volume", "1", "2"}, 1, "", "", "sonos: usage: rimokon sonos volume [N]\n"},
		{[]string{"-s", "arc", "sonos"}, 1, "", "", "rimokon: usage: rimokon sonos volume [N] | relative_volume N | mute [on|off] | playback | state | play | pause | stop | track\n"},
		{[]string{"-s", "arc", "sonos", ""}, 1, "", "", "rimokon: usage: rimokon sonos volume [N] | relative_volume N | mute [on|off] | playback | state | play | pause | stop | track\n"},
		// which speaker
		{[]string{"sonos", "volume"}, 1, "", "", "rimokon: which speaker? rimokon -s <name> ... (arc, den)\n"},
		{[]string{"-s", "den", "sonos", "play"}, 1, "", "", "rimokon: den is a heos speaker, not a Sonos; rimokon vol and rimokon mute work on it\n"},
		{[]string{"-s", "heos:127.0.0.7", "sonos"}, 1, "", "", "rimokon: 127.0.0.7 is a heos speaker, not a Sonos; rimokon vol and rimokon mute work on it\n"},
		{[]string{"-s", "attic", "sonos", "volume"}, 2, "", "", "rimokon: no speaker called 'attic' (known: arc, den)\n"},
		{[]string{"-s", "attic", "status"}, 2, "", "", "rimokon: no speaker called 'attic' (known: arc, den)\n"},
		{[]string{"-s", "heos:bad..host", "vol"}, 2, "", "", "rimokon: not a host name or IP address: 'bad..host'\n"},
	} {
		code, out, errs, _ := runBeam(t, c.args...)
		sent := strings.Join(f.take(), ",")
		if code != c.code || out != c.stdout || errs != c.stderr || sent != c.sent {
			t.Errorf("%q: exit %d %q %q, sent %q", c.args, code, out, errs, sent)
		}
	}
}

func TestBeamSonosTheOnlySpeaker(t *testing.T) {
	f := newSonosFake(t)
	for _, c := range []struct {
		config, stdout, stderr string
		code                   int
	}{
		{"speaker.arc.kind = \"sonos\"\nspeaker.arc.host = \"127.0.0.1\"\n", "25\n", "", 0},
		{"", "", "rimokon: no speaker set up (rimokon setup finds them)\n", 1},
		// the only one, not a Sonos: said by its address, as the bash beam's require_speaker has it
		{"speaker.den.kind = \"heos\"\nspeaker.den.host = \"127.0.0.6\"\n", "", "rimokon: 127.0.0.6 is a heos speaker, not a Sonos; rimokon vol and rimokon mute work on it\n", 1},
	} {
		sandbox(t, c.config)
		code, out, errs, _ := runBeam(t, "sonos", "volume")
		f.take()
		if code != c.code || out != c.stdout || errs != c.stderr {
			t.Errorf("%q: exit %d %q %q", c.config, code, out, errs)
		}
	}
}

// What the speaker says reaches stderr (made printable), never the log: there, Beam's own
// words for what went wrong.
func TestSpeakerErrorsLogBeamsWordsOnly(t *testing.T) {
	home := sandbox(t, "default = \"living\"\nlog.debug = true\ntv.living.kind = \"lg\"\ntv.living.host = \"127.0.0.9\"\ntv.living.speaker = \"arc\"\n"+speakers)
	f := newSonosFake(t)
	f.refuse["GetVolume"] = "501"
	f.refuse["SetMute"] = "5\x1b]0;pwned\x07"
	code, _, errs, b := runBeam(t, "vol")
	if code != 1 || errs != "sonos: the speaker refused GetVolume (UPnP error 501)\n" ||
		b.logErr != "the Sonos refused it (its message is on stderr)" {
		t.Errorf("exit %d %q, logged %q", code, errs, b.logErr)
	}
	code, _, errs, b = runBeam(t, "mute") // no digits only: no UPnP error then
	if code != 1 || errs != "sonos: the speaker refused SetMute (HTTP 500)\n" {
		t.Errorf("exit %d %q", code, errs)
	}
	t.Setenv("BEAM_SONOS_PORT", "1") // nothing there
	code, _, errs, b = runBeam(t, "vol", "3")
	if code != 1 || !strings.HasPrefix(errs, "sonos: no answer from the Sonos at 127.0.0.1 (") ||
		b.logErr != "the Sonos didn't answer (its message is on stderr)" {
		t.Errorf("exit %d %q, logged %q", code, errs, b.logErr)
	}
	log, err := os.ReadFile(filepath.Join(home, "state", "rimokon", "beam.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(log), " sonos DEBUG [") || strings.Contains(string(log), "pwned") ||
		strings.Contains(string(log), "GetVolume") {
		t.Errorf("the log:\n%s", log)
	}
}

// heosFake is a HEOS speaker's CLI on 127.0.0.1, with one player (pid 5, volume 30), which
// refuses everything once refuse is set: its port, and what it was asked since last time.
func heosFake(t *testing.T, refuse string) (port int, take func() string) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	var mu sync.Mutex
	var got []string
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			in := bufio.NewScanner(c)
			for in.Scan() {
				ask := strings.TrimPrefix(in.Text(), "heos://player/")
				mu.Lock()
				got = append(got, ask)
				mu.Unlock()
				name, _, _ := strings.Cut(ask, "?")
				result, message := "success", "level=30"
				if refuse != "" {
					result, message = "fail", "text="+refuse
				}
				fmt.Fprintf(c, `{"heos": {"command": "player/%s", "result": "%s", "message": "%s"}, "payload": [{"pid": 5}]}`+"\r\n", name, result, message)
			}
			c.Close()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port, func() string {
		mu.Lock()
		defer mu.Unlock()
		s := strings.Join(got, ",")
		got = nil
		return s
	}
}

// beam vol, mute and unmute through a HEOS speaker, as speaker.py did them: a volume past
// 100 is refused, not held to it, and bad usage exits 2.
func TestVolThroughAHeosSpeaker(t *testing.T) {
	port, take := heosFake(t, "")
	sandbox(t, "default = \"living\"\ntv.living.speaker = \"den\"\ntv.living.kind = \"samsung\"\ntv.living.host = \"127.0.0.9\"\n"+
		fmt.Sprintf("speaker.den.kind = \"heos\"\nspeaker.den.host = \"127.0.0.1\"\nspeaker.den.port = %d\nspeaker.den.pid = \"5\"\nspeaker.alone.kind = \"heos\"\nspeaker.alone.host = \"127.0.0.1\"\nspeaker.alone.port = %d\n", port, port)+
		"speaker.zone.zone = \"x\"\nspeaker.zone.kind = \"musiccast\"\nspeaker.zone.host = \"127.0.0.1\"\n")
	if err := os.MkdirAll(filepath.Dir(config.LearnedFile()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.LearnedFile(), []byte("BEAM_SPEAKER_odd='heos 127.0.0.1 port=x'\nBEAM_SPEAKER_room='musiccast 127.0.0.1 port=0'\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	bad := "speaker: the volume is a number from 0 to 100\n"
	for _, c := range []struct {
		args           []string
		code           int
		stdout, stderr string
		sent           string
	}{
		{[]string{"vol"}, 0, "30\n", "", "get_volume?pid=5"},
		{[]string{"volume", ""}, 0, "30\n", "", "get_volume?pid=5"},
		{[]string{"-s", "alone", "vol"}, 0, "30\n", "", "get_players,get_volume?pid=5"},
		{[]string{"vol", "40", "50"}, 0, "", "", "set_volume?pid=5&level=40"}, // only the first counts
		{[]string{"vol", "100"}, 0, "", "", "set_volume?pid=5&level=100"},
		{[]string{"vol", "٤٢"}, 0, "", "", "set_volume?pid=5&level=42"},
		{[]string{"vol", "005"}, 0, "", "", "set_volume?pid=5&level=5"},
		{[]string{"vol", "up"}, 0, "", "", "volume_up?pid=5&step=5"},
		{[]string{"vol", "down"}, 0, "", "", "volume_down?pid=5&step=5"},
		{[]string{"mute", "x"}, 0, "", "", "set_mute?pid=5&state=on"},
		{[]string{"unmute"}, 0, "", "", "set_mute?pid=5&state=off"},
		{[]string{"vol", "101"}, 2, "", bad, ""},
		{[]string{"vol", "0005"}, 2, "", bad, ""},
		{[]string{"vol", " 5"}, 2, "", bad, ""},
		{[]string{"vol", "-5"}, 2, "", bad, ""},
		{[]string{"vol", "²"}, 2, "", bad, ""},
		// a speaker line that can't be used: after the volume, before anything is asked
		{[]string{"-s", "odd", "vol", "x"}, 2, "", bad, ""},
		{[]string{"-s", "odd", "vol"}, 2, "", "speaker: not a port: 'x'\n", ""},
		{[]string{"-s", "odd", "mute"}, 2, "", "speaker: not a port: 'x'\n", ""},
		{[]string{"-s", "room", "vol", "up"}, 2, "", "speaker: not a port: '0'\n", ""},
		{[]string{"-s", "room", "unmute"}, 2, "", "speaker: not a port: '0'\n", ""},
		{[]string{"-s", "zone", "vol", "5"}, 1, "", "speaker: not a MusicCast zone: 'x' (main, zone2, zone3 or zone4)\n", ""},
	} {
		code, out, errs, _ := runBeam(t, c.args...)
		if sent := take(); code != c.code || out != c.stdout || errs != c.stderr || sent != c.sent {
			t.Errorf("%q: exit %d %q %q, sent %q", c.args, code, out, errs, sent)
		}
	}
}

func TestSpeakerPyErrorsLogBeamsWordsOnly(t *testing.T) {
	port, _ := heosFake(t, "a secret")
	odd := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "a secret") }))
	defer odd.Close()
	home := sandbox(t, "log.debug = true\n"+fmt.Sprintf("speaker.den.kind = \"heos\"\nspeaker.den.host = \"127.0.0.1\"\nspeaker.den.port = %d\nspeaker.den.pid = \"5\"\n", port)+
		"speaker.zone.zone = \"x\"\nspeaker.zone.kind = \"musiccast\"\nspeaker.zone.host = \"127.0.0.1\"\nspeaker.off.port = 1\nspeaker.off.kind = \"musiccast\"\nspeaker.off.host = \"127.0.0.1\"\n"+
		"speaker.gone.port = 1\nspeaker.gone.kind = \"heos\"\nspeaker.gone.host = \"127.0.0.1\"\n"+
		fmt.Sprintf("speaker.odd.kind = \"musiccast\"\nspeaker.odd.host = \"127.0.0.1\"\nspeaker.odd.port = %d\n", odd.Listener.Addr().(*net.TCPAddr).Port))
	for id, want := range map[string]struct{ said, logged string }{
		"den":  {"speaker: 127.0.0.1 refused player/set_mute: a secret\n", "the HEOS speaker refused it"},
		"zone": {"speaker: not a MusicCast zone: 'x' (main, zone2, zone3 or zone4)\n", "the MusicCast speaker can't be used as it's set up"},
		"gone": {"speaker: can't reach 127.0.0.1 (HEOS, port 1): Connection refused\n", "the HEOS speaker didn't answer"},
		"odd":  {"speaker: 127.0.0.1 answered something that isn't MusicCast\n", "the MusicCast speaker answered something odd"},
		"off":  {"speaker: can't reach 127.0.0.1 (MusicCast): Connection refused\n", "the MusicCast speaker didn't answer"},
	} {
		code, _, errs, b := runBeam(t, "-s", id, "mute")
		if code != 1 || errs != want.said || b.logErr != want.logged+" (its message is on stderr)" {
			t.Errorf("%s: exit %d %q, logged %q", id, code, errs, b.logErr)
		}
	}
	log, err := os.ReadFile(filepath.Join(home, "state", "rimokon", "beam.log"))
	if err != nil || !strings.Contains(string(log), " speaker DEBUG [") || strings.Contains(string(log), "secret") {
		t.Errorf("%v, the log:\n%s", err, log)
	}
}

// Unknown TV kinds and malformed speaker settings get direct diagnostics.
func TestSpeakerCommandErrors(t *testing.T) {
	refuseLocalPorts(t, "::1", 3001)
	sandbox(t, "default = \"living\"\ntv.living.kind = \"lg\"\ntv.living.host = \"::1\"\ntv.living.speaker = \"arc\"\n"+
		"tv.odd.kind = \"toaster\"\ntv.odd.host = \"127.0.0.7\"\ntv.odd.speaker = \"arc\"\n"+speakers)
	newSonosFake(t)
	for _, args := range [][]string{
		{"odd", "vol"},
		{"odd", "status"},
		{"-t", "odd", "sonos", "volume"},
	} {
		code, _, errs, _ := runBeam(t, args...)
		if code != 1 || errs != "rimokon: TV 'odd' has an unknown kind 'toaster' "+
			"(lg, samsung, androidtv, roku, chromecast, dlna or cec)\n" {
			t.Errorf("%q: exit %d %q", args, code, errs)
		}
	}
	t.Setenv("BEAM_SONOS_PORT", "x")
	if code, _, errs, _ := runBeam(t, "mute"); code != 1 || errs != "sonos: BEAM_SONOS_PORT isn't a port: 'x'\n" {
		t.Errorf("BEAM_SONOS_PORT=x: exit %d %q", code, errs)
	}
	if code, out, _, _ := runBeam(t, "status"); code != 0 || !strings.HasSuffix(out, "sonos:   volume ?, ?\n") {
		t.Errorf("BEAM_SONOS_PORT=x status: exit %d %q", code, out)
	}
	// a speaker with no address isn't one: vol is the TV's, as in the bash beam
	if _, ok := speakerOf(config.ParseSpeaker("sonos")); ok {
		t.Error("a speaker without an address")
	}
	if c, ok := speakerOf(config.ParseSpeaker("127.0.0.1")); !ok || c.Kind != "sonos" || c.Host != "127.0.0.1" {
		t.Errorf("speakerOf = %+v %v", c, ok)
	}
}

// A step past ±9223372036854775807 is refused; leading zeros don't count.
func TestSignedNumberLimits(t *testing.T) {
	for in, want := range map[string]int{"9223372036854775807": math.MaxInt, "-9223372036854775807": -math.MaxInt,
		"0009223372036854775807": math.MaxInt, "1000000000000000000": 1e18} {
		if got, ok := signedNumber(in); !ok || got != want {
			t.Errorf("signedNumber(%q) = %d %v", in, got, ok)
		}
	}
	for _, in := range []string{"9223372036854775808", "-9223372036854775808"} {
		if _, ok := signedNumber(in); ok {
			t.Errorf("signedNumber(%q) is a number", in)
		}
	}
}

type sonosOutputFixture struct {
	device.Speaker
	device.SonosCommander
}

func (sonosOutputFixture) TransportCommand(context.Context, string) (string, error) {
	return "PLAYING\n", nil
}

type closedSonosOutput struct{}

func (closedSonosOutput) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestNativeSonosOutputWriteFailure(t *testing.T) {
	b := &beam{stdout: closedSonosOutput{}, stderr: io.Discard}
	c := &speakerCommand{beam: b, sp: sonosOutputFixture{}}
	if code := c.sonosCommand(context.Background(), "state", nil); code != 1 {
		t.Fatalf("closed output: exit %d, want 1", code)
	}
}
