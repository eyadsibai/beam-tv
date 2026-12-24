//go:build linux || darwin

package speakers

import (
	"os"
	"regexp"
	"strings"
	"testing"
	"unicode"
)

// These cases exercise real Beam commands and all three native simulators;
// unlike the other speaker contracts they deliberately use no reachable TV.
func logHome(t *testing.T) *home {
	t.Helper()
	h := newSpeakers(t)
	h.ConfigTOML(strings.Join(append([]string{"log.debug = true", "default = 'living'", "[tv.living]\nkind = 'lg'\nhost = '127.0.0.9'\nspeaker = 'den'\n"}, h.speakerLines()...), "\n") + "\n")
	return h
}

const privateWord = "s3cretT0ken"

var logLine = regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}[+-]\d{4} [a-z][a-z0-9-]* (DEBUG|INFO|WARN|ERROR) \[\d+\] .*$`)

func privateLog(t *testing.T, h *home, words ...string) string {
	t.Helper()
	data, err := os.ReadFile(h.Path("state/beam/beam.log"))
	must(t, err)
	text := string(data)
	for _, r := range text {
		if r != '\n' && !unicode.IsPrint(r) {
			t.Fatal("a non-printable character reached the log")
		}
	}
	for _, word := range words {
		if strings.Contains(text, word) {
			t.Fatal("a device's text reached the log")
		}
	}
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		if !logLine.MatchString(line) {
			t.Fatal("invalid Rimokon log line")
		}
	}
	return text
}

func TestLog_HEOSRefusalTextStaysOut(t *testing.T) {
	h := logHome(t)
	set(t, h.heos, to{"refuse": to{"eid": 2, "text": "Bad\x1b]0;pwned\x07 " + privateWord + "\nrefusal"}})
	for _, args := range [][]string{{"vol"}, {"vol", "20"}, {"vol", "up"}, {"mute"}, {"unmute"}} {
		r := h.Beam(args...)
		if r.Code != 1 || !strings.Contains(r.Err, "refused player/") || strings.Contains(r.Err, "\x1b") {
			t.Errorf("%v: exit %d, unexpected refusal diagnostic", args, r.Code)
		}
	}
	if !strings.Contains(privateLog(t, h, privateWord, "pwned", "refusal"), "vol: exit 1") {
		t.Error("missing volume failure log")
	}
}

func TestLog_HEOSPlayerNamesStayOut(t *testing.T) {
	h := logHome(t)
	set(t, h.heos, to{"players": []to{
		{"name": "Room\x1b[2J" + privateWord, "pid": "1", "ip": "192.0.2.1"},
		{"name": "Den\x07", "pid": "2", "ip": "192.0.2.2"},
	}})
	r := h.Beam("vol")
	if r.Code != 1 || !strings.Contains(r.Err, "Room[2J"+privateWord+" (pid=1)") {
		t.Errorf("volume: exit %d, player diagnostic missing", r.Code)
	}
	if !strings.Contains(privateLog(t, h, privateWord, "Room"), "vol: exit 1") {
		t.Error("missing volume failure log")
	}
}

func TestLog_BrokenSpeakerRepliesStayOut(t *testing.T) {
	h := logHome(t)
	set(t, h.mc, to{"mode": "bad-status"})
	set(t, h.sonos, to{"garbled": to{"GetVolume": "badstatus", "SetMute": "badstatus", "GetTransportInfo": "badstatus"}})
	for _, args := range [][]string{{"-s", "study", "vol"}, {"-s", "study", "mute"}, {"-s", "arc", "vol"}, {"-s", "arc", "mute"}, {"-s", "arc", "sonos", "playback"}} {
		r := h.Beam(args...)
		if r.Code != 1 || !strings.Contains(r.Err, "device nonsense") || strings.Contains(r.Err, "\x1b") {
			t.Errorf("%v: exit %d, unexpected malformed reply diagnostic", args, r.Code)
		}
	}
	if !strings.Contains(privateLog(t, h, "nonsense", "owned"), "vol: exit 1") {
		t.Error("missing volume failure log")
	}
}

func wantSpeakerFailureLog(t *testing.T, h *home, verb, component, said string) {
	t.Helper()
	text := privateLog(t, h)
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if len(lines) < 2 {
		t.Fatal("missing failure log lines")
	}
	if !regexp.MustCompile(` beam-core ERROR \[\d+\] ` + regexp.QuoteMeta(verb) + `: exit 1 in .*: ` + regexp.QuoteMeta(said) + ` \(its message is on stderr\)$`).MatchString(lines[len(lines)-1]) {
		t.Error("unexpected command failure log")
	}
	if !regexp.MustCompile(` ` + regexp.QuoteMeta(component) + ` DEBUG \[\d+\] failed: ` + regexp.QuoteMeta(said) + ` `).MatchString(lines[len(lines)-2]) {
		t.Error("unexpected driver failure log")
	}
}

func TestLog_SonosFailureReasons(t *testing.T) {
	h := logHome(t)
	set(t, h.sonos, to{"errors": to{"GetVolume": 501}, "garbled": to{"SetMute": "badstatus"}})
	for _, c := range []struct{ verb, said string }{{"vol", "the Sonos refused it"}, {"mute", "the Sonos didn't answer"}} {
		r := h.Beam("-s", "arc", c.verb)
		if r.Code != 1 {
			t.Errorf("%s: exit %d, want 1", c.verb, r.Code)
		}
		wantSpeakerFailureLog(t, h, c.verb, "sonos", c.said)
	}
	privateLog(t, h, "nonsense", "owned")
}

func TestLog_OtherSpeakerFailureReasons(t *testing.T) {
	h := logHome(t)
	set(t, h.heos, to{"refuse": to{"eid": 2, "text": privateWord + " refusal"}})
	set(t, h.mc, to{"mode": "bad-header"})
	for _, c := range []struct {
		args []string
		said string
	}{{[]string{"vol"}, "the HEOS speaker refused it"}, {[]string{"-s", "study", "mute"}, "the MusicCast speaker answered something odd"}} {
		r := h.Beam(c.args...)
		if r.Code != 1 || strings.Contains(r.Err, "secret") {
			t.Errorf("%v: exit %d, unexpected diagnostic", c.args, r.Code)
		}
		wantSpeakerFailureLog(t, h, c.args[len(c.args)-1], "speaker", c.said)
	}
	privateLog(t, h, privateWord, "refusal", "secret")
}
