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

	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

// sonosFake is a Sonos on 127.0.0.1 (BEAM_SONOS_PORT points at it): what it was sent, as
// "<action> <the last argument's value>", and a fault for the actions in refuse.
type sonosFake struct {
	mu     sync.Mutex
	got    []string
	refuse map[string]string // action: the fault's errorCode, as sent (may hold escapes)
	volume int
	muted  bool
}

var soapAction = regexp.MustCompile(`#(\w+)"$`)
var lastArg = regexp.MustCompile(`<(\w+)>([^<]*)</(\w+)></u:`)

func newSonosFake(t *testing.T) *sonosFake {
	f := &sonosFake{refuse: map[string]string{}, volume: 25}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		action := soapAction.FindStringSubmatch(r.Header.Get("Soapaction"))[1]
		value := ""
		if m := lastArg.FindStringSubmatch(string(body)); m != nil && m[1] != "InstanceID" && m[1] != "Channel" {
			value = m[2]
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
			out = "<CurrentTransportState>PAUSED_PLAYBACK</CurrentTransportState>"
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

// runBeam runs the Go beam with args: its exit code, stdout and stderr, and whether it
// handed the command to the bash beam.
func runBeam(t *testing.T, args ...string) (code int, stdout, stderr string, b *beam, handed bool) {
	t.Helper()
	got := handedOver(t)
	script := filepath.Join(t.TempDir(), "beam")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	var out, errs bytes.Buffer
	b = &beam{argv: args, script: script, stdout: &out, stderr: &errs}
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
	return code, out.String(), errs.String(), b, len(*got) > 0
}

const speakers = "BEAM_SONOS_arc=127.0.0.1\nBEAM_SPEAKER_den=\"heos 127.0.0.6\"\n"

// beam vol, mute and unmute go to a linked Sonos, whatever the TV (here a Samsung, whose
// driver isn't in Go), as sonos.py did them.
func TestVolThroughASonos(t *testing.T) {
	sandbox(t, "BEAM_TV=living\nBEAM_TV_living=\"samsung 127.0.0.9 sonos=arc\"\n"+speakers)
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
		code, out, errs, _, handed := runBeam(t, c.args...)
		sent := strings.Join(f.take(), ",")
		if handed || code != c.code || out != c.stdout || errs != c.stderr || sent != c.sent {
			t.Errorf("%q: exit %d %q %q, sent %q, handed back %v", c.args, code, out, errs, sent, handed)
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
			"sonos: usage: sonos.py HOST relative_volume ... (see sonos.py --help)\n"},
		{[]string{"-s", "arc", "sonos", "mute", "maybe"}, 1, "", "", "sonos: usage: sonos.py HOST mute ... (see sonos.py --help)\n"},
		{[]string{"-s", "arc", "sonos", "volume", "1", "2"}, 1, "", "", "sonos: usage: sonos.py HOST volume ... (see sonos.py --help)\n"},
		{[]string{"-s", "arc", "sonos"}, 1, "", "", "beam: usage: beam sonos volume [N] | relative_volume N | mute [on|off] | playback\n"},
		{[]string{"-s", "arc", "sonos", ""}, 1, "", "", "beam: usage: beam sonos volume [N] | relative_volume N | mute [on|off] | playback\n"},
		// which speaker
		{[]string{"sonos", "volume"}, 1, "", "", "beam: which speaker? beam -s <name> ... (arc, den)\n"},
		{[]string{"-s", "den", "sonos", "play"}, 1, "", "", "beam: den is a heos speaker, not a Sonos; beam vol and beam mute work on it\n"},
		{[]string{"-s", "heos:127.0.0.7", "sonos"}, 1, "", "", "beam: 127.0.0.7 is a heos speaker, not a Sonos; beam vol and beam mute work on it\n"},
		{[]string{"-s", "attic", "sonos", "volume"}, 2, "", "", "beam: no speaker called 'attic' (known: arc, den)\n"},
		{[]string{"-s", "attic", "status"}, 2, "", "", "beam: no speaker called 'attic' (known: arc, den)\n"},
		{[]string{"-s", "heos:bad..host", "vol"}, 2, "", "", "beam: not a host name or IP address: 'bad..host\n"},
	} {
		code, out, errs, _, handed := runBeam(t, c.args...)
		sent := strings.Join(f.take(), ",")
		if handed || code != c.code || out != c.stdout || errs != c.stderr || sent != c.sent {
			t.Errorf("%q: exit %d %q %q, sent %q, handed back %v", c.args, code, out, errs, sent, handed)
		}
	}
}

func TestBeamSonosTheOnlySpeaker(t *testing.T) {
	f := newSonosFake(t)
	for _, c := range []struct {
		config, stdout, stderr string
		code                   int
	}{
		{"BEAM_SONOS_arc=127.0.0.1\n", "25\n", "", 0},
		{"", "", "beam: no speaker set up (beam setup finds them)\n", 1},
		// the only one, not a Sonos: said by its address, as the bash beam's require_speaker has it
		{"BEAM_SPEAKER_den=\"heos 127.0.0.6\"\n", "", "beam: 127.0.0.6 is a heos speaker, not a Sonos; beam vol and beam mute work on it\n", 1},
	} {
		sandbox(t, c.config)
		code, out, errs, _, handed := runBeam(t, "sonos", "volume")
		f.take()
		if handed || code != c.code || out != c.stdout || errs != c.stderr {
			t.Errorf("%q: exit %d %q %q, handed back %v", c.config, code, out, errs, handed)
		}
	}
}

// What the speaker says reaches stderr (made printable), never the log: there, Beam's own
// words for what went wrong.
func TestSpeakerErrorsLogBeamsWordsOnly(t *testing.T) {
	home := sandbox(t, "BEAM_LOG_DEBUG=1\nBEAM_TV=living\nBEAM_TV_living=\"lg 127.0.0.9 sonos=arc\"\n"+speakers)
	f := newSonosFake(t)
	f.refuse["GetVolume"] = "501"
	f.refuse["SetMute"] = "5\x1b]0;pwned\x07"
	code, _, errs, b, _ := runBeam(t, "vol")
	if code != 1 || errs != "sonos: the speaker refused GetVolume (UPnP error 501)\n" ||
		b.logErr != "the Sonos refused it (its message is on stderr)" {
		t.Errorf("exit %d %q, logged %q", code, errs, b.logErr)
	}
	code, _, errs, b, _ = runBeam(t, "mute") // no digits only: no UPnP error then
	if code != 1 || errs != "sonos: the speaker refused SetMute (HTTP 500)\n" {
		t.Errorf("exit %d %q", code, errs)
	}
	t.Setenv("BEAM_SONOS_PORT", "1") // nothing there
	code, _, errs, b, _ = runBeam(t, "vol", "3")
	if code != 1 || !strings.HasPrefix(errs, "sonos: no answer from the Sonos at 127.0.0.1 (") ||
		b.logErr != "the Sonos didn't answer (its message is on stderr)" {
		t.Errorf("exit %d %q, logged %q", code, errs, b.logErr)
	}
	log, err := os.ReadFile(filepath.Join(home, "state", "beam", "beam.log"))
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
	sandbox(t, "BEAM_TV=living\nBEAM_TV_living=\"samsung 127.0.0.9 speaker=den\"\n"+
		fmt.Sprintf("BEAM_SPEAKER_den=\"heos 127.0.0.1 port=%d pid=5\"\nBEAM_SPEAKER_alone=\"heos 127.0.0.1 port=%d\"\n", port, port)+
		"BEAM_SPEAKER_odd=\"heos 127.0.0.1 port=x\"\nBEAM_SPEAKER_room=\"musiccast 127.0.0.1 port=0\"\n"+
		"BEAM_SPEAKER_zone=\"musiccast 127.0.0.1 zone=x\"\n")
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
		code, out, errs, _, handed := runBeam(t, c.args...)
		if sent := take(); handed || code != c.code || out != c.stdout || errs != c.stderr || sent != c.sent {
			t.Errorf("%q: exit %d %q %q, sent %q, handed back %v", c.args, code, out, errs, sent, handed)
		}
	}
}

func TestSpeakerPyErrorsLogBeamsWordsOnly(t *testing.T) {
	port, _ := heosFake(t, "a secret")
	odd := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "a secret") }))
	defer odd.Close()
	home := sandbox(t, "BEAM_LOG_DEBUG=1\n"+fmt.Sprintf("BEAM_SPEAKER_den=\"heos 127.0.0.1 port=%d pid=5\"\n", port)+
		"BEAM_SPEAKER_zone=\"musiccast 127.0.0.1 zone=x\"\nBEAM_SPEAKER_off=\"musiccast 127.0.0.1 port=1\"\n"+
		"BEAM_SPEAKER_gone=\"heos 127.0.0.1 port=1\"\n"+
		fmt.Sprintf("BEAM_SPEAKER_odd=\"musiccast 127.0.0.1 port=%d\"\n", odd.Listener.Addr().(*net.TCPAddr).Port))
	for id, want := range map[string]struct{ said, logged string }{
		"den":  {"speaker: 127.0.0.1 refused player/set_mute: a secret\n", "the HEOS speaker refused it"},
		"zone": {"speaker: not a MusicCast zone: 'x' (main, zone2, zone3 or zone4)\n", "the MusicCast speaker can't be used as it's set up"},
		"gone": {"speaker: can't reach 127.0.0.1 (HEOS, port 1): Connection refused\n", "the HEOS speaker didn't answer"},
		"odd":  {"speaker: 127.0.0.1 answered something that isn't MusicCast\n", "the MusicCast speaker answered something odd"},
		"off":  {"speaker: can't reach 127.0.0.1 (MusicCast): Connection refused\n", "the MusicCast speaker didn't answer"},
	} {
		code, _, errs, b, _ := runBeam(t, "-s", id, "mute")
		if code != 1 || errs != want.said || b.logErr != want.logged+" (its message is on stderr)" {
			t.Errorf("%s: exit %d %q, logged %q", id, code, errs, b.logErr)
		}
	}
	log, err := os.ReadFile(filepath.Join(home, "state", "beam", "beam.log"))
	if err != nil || !strings.Contains(string(log), " speaker DEBUG [") || strings.Contains(string(log), "secret") {
		t.Errorf("%v, the log:\n%s", err, log)
	}
}

// What Go doesn't do yet goes back to the bash beam.
func TestSpeakerCommandsHandedBack(t *testing.T) {
	sandbox(t, "BEAM_TV=living\nBEAM_TV_living=\"lg 127.0.0.9 sonos=arc\"\nBEAM_TV_den=\"lg 127.0.0.8 speaker=den\"\n"+
		"BEAM_TV_odd=\"roku 127.0.0.7 sonos=arc\"\nBEAM_TV_desk=\"cec auto sonos=arc\"\n"+
		"BEAM_TV_hall=\"lg 127.0.0.6 speaker=bare\"\nBEAM_SPEAKER_bare=\"sonos\"\n"+speakers)
	newSonosFake(t)
	for _, args := range [][]string{
		{"sonos", "play"},            // soco-cli's
		{"sonos", "list_queue", "x"}, // soco-cli's
		{"status"},                   // status with a speaker (part 4)
		{"den", "status"},
		{"pipe"},
		{"odd", "vol"}, // a kind of TV the bash beam stops at
		{"-t", "odd", "sonos", "volume"},
		// beam tv <command> is the TV's tool's: with a speaker, still the bash beam's
		{"desk", "tv", "vol", "5"},
		{"desk", "tv", "mute"},
		{"-t", "desk", "tv", "unmute"},
		// a linked speaker with no address: the TV's volume, which bash works out
		{"hall", "vol", "5"},
		{"hall", "mute"},
	} {
		code, _, errs, _, handed := runBeam(t, args...)
		if !handed || code != 127 {
			t.Errorf("%q: exit %d %q, handed back %v", args, code, errs, handed)
		}
	}
	// a port for the Sonos that isn't one: sonos.py's to say
	t.Setenv("BEAM_SONOS_PORT", "x")
	if code, _, errs, _, handed := runBeam(t, "mute"); !handed || code != 127 {
		t.Errorf("BEAM_SONOS_PORT=x: exit %d %q, handed back %v", code, errs, handed)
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
