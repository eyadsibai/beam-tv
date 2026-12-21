//go:build linux || darwin

package speakers

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A HEOS speaker, den, linked to the TV (speaker=den).

func newHEOS(t *testing.T) *home { return newLinked(t, "den") }

// heosUnreachable is what beam says when nothing answers on the HEOS port, a pattern: the
// system's words last.
func heosUnreachable(port int) string {
	return `speaker: can't reach 127\.0\.0\.1 \(HEOS, port ` + strconv.Itoa(port) + `\): .+\n`
}

func TestHEOS_Vol(t *testing.T) {
	h := newHEOS(t)
	h.ok("30\n", "vol")
	want(t, "calls", calls(h.heos), []string{"heos://player/get_players", "heos://player/get_volume?pid=-1234"})
	h.tvUntouched()
}

func TestHEOS_Set(t *testing.T) {
	h := newHEOS(t)
	for _, n := range []string{"42", "0", "100"} {
		set(t, h.heos, to{"clear": true})
		h.ok("", "vol", n)
		want(t, "vol "+n, calls(h.heos), []string{"heos://player/get_players", "heos://player/set_volume?pid=-1234&level=" + n})
	}
	if v, _ := h.heosVolume(); v != 100 {
		t.Errorf("den's volume %d, want 100", v)
	}
	h.tvUntouched()
}

func TestHEOS_AVolumeOutOfRangeIsRefusedBeforeAsking(t *testing.T) {
	// (.5 and 1.5e0 for a decimal: the seal reads 1.5 as the address 1.0.0.5)
	h := newHEOS(t)
	for _, n := range []string{"150", "101", "-5", "abc", ".5", "1.5e0", "0100"} {
		h.failsWith(2, badVolume, "vol", n)
	}
	want(t, "calls", calls(h.heos), []string{})
	h.tvUntouched()
}

func TestHEOS_UpAndDown(t *testing.T) {
	h := newHEOS(t)
	h.ok("", "vol", "up")
	h.ok("", "vol", "down")
	h.ok("", "vol", "down")
	want(t, "calls", without(calls(h.heos)), []string{"heos://player/volume_up?pid=-1234&step=5",
		"heos://player/volume_down?pid=-1234&step=5", "heos://player/volume_down?pid=-1234&step=5"})
	if v, _ := h.heosVolume(); v != 25 {
		t.Errorf("den's volume %d, want 25", v)
	}
}

func TestHEOS_MuteAndUnmute(t *testing.T) {
	h := newHEOS(t)
	h.ok("", "mute")
	if _, m := h.heosVolume(); !m {
		t.Error("den isn't muted")
	}
	h.ok("", "unmute")
	if _, m := h.heosVolume(); m {
		t.Error("den is still muted")
	}
	want(t, "calls", without(calls(h.heos)), []string{"heos://player/set_mute?pid=-1234&state=on",
		"heos://player/set_mute?pid=-1234&state=off"})
	h.tvUntouched()
}

func TestHEOS_APIDInTheConfigSkipsTheLookup(t *testing.T) {
	h := newHEOS(t)
	h.configured("den", []string{speakerTable("den", "heos", loopback, "pid = '77'", fmt.Sprintf("port = %d", h.heos.Port()))})
	h.ok("10\n", "vol")
	want(t, "calls", calls(h.heos), []string{"heos://player/get_volume?pid=77"})
}

func TestHEOS_TheOnlyPlayerWithoutAnAddress(t *testing.T) {
	h := newHEOS(t)
	set(t, h.heos, to{"players": []to{{"name": "Den", "pid": -1234, "model": "HEOS 1"}}})
	h.ok("30\n", "vol")
}

func TestHEOS_SeveralPlayersAndNoneHere(t *testing.T) {
	h := newHEOS(t)
	set(t, h.heos, to{"players": []to{{"name": "A\x1b[2J room", "pid": -1234, "ip": "192.0.2.1"},
		{"name": "Kitchen", "pid": 77, "ip": "192.0.2.2"}}})
	err := "speaker: several HEOS players and none at 127.0.0.1: A[2J room (pid=-1234), Kitchen (pid=77); " +
		"set pid = \"<id>\" in its [speaker.<name>] table\n"
	h.fails(err, "vol")
	h.fails(err, "mute")
	want(t, "calls", calls(h.heos), []string{"heos://player/get_players", "heos://player/get_players"})
}

func TestHEOS_PlayerIDsAsStrings(t *testing.T) {
	// (a real one sends numbers; some firmware strings)
	h := newHEOS(t)
	set(t, h.heos, to{"string_pids": true})
	h.ok("30\n", "vol")
	h.ok("", "mute")
	if _, m := h.heosVolume(); !m {
		t.Error("den isn't muted")
	}
}

func TestHEOS_RepliesAsRealFirmwareSendsThem(t *testing.T) {
	// Command names unpadded, and an event with no "result" before each answer
	h := newHEOS(t)
	set(t, h.heos, to{"mode": "terse"})
	h.ok("30\n", "vol")
	h.ok("", "vol", "up")
	h.ok("", "unmute")
	if v, _ := h.heosVolume(); v != 35 {
		t.Errorf("den's volume %d, want 35", v)
	}
}

func TestHEOS_EventsInBetween(t *testing.T) {
	h := newHEOS(t)
	set(t, h.heos, to{"mode": "chatty"})
	h.ok("30\n", "vol")
	h.ok("", "vol", "up")
	if v, _ := h.heosVolume(); v != 35 {
		t.Errorf("den's volume %d, want 35", v)
	}
}

func TestHEOS_TheSpeakerRefuses(t *testing.T) {
	h := newHEOS(t)
	set(t, h.heos, to{"refuse": to{"eid": 2, "text": "ID Not Valid"}})
	h.fails("speaker: 127.0.0.1 refused player/get_volume: ID Not Valid\n", "vol")
	h.fails("speaker: 127.0.0.1 refused player/set_volume: ID Not Valid\n", "vol", "20")
	h.fails("speaker: 127.0.0.1 refused player/volume_up: ID Not Valid\n", "vol", "up")
	h.fails("speaker: 127.0.0.1 refused player/set_mute: ID Not Valid\n", "mute")
	set(t, h.heos, to{"refuse": to{"eid": 12}})
	h.fails("speaker: 127.0.0.1 refused player/set_mute: error 12\n", "unmute")
	h.tvUntouched()
}

func TestHEOS_ARefusalHoldingControlCharacters(t *testing.T) {
	h := newHEOS(t)
	set(t, h.heos, to{"refuse": to{"eid": 2, "text": "Bad\x1b]0;pwned\x07 ID\nNot\tValid\u009b" + strings.Repeat("x", 300)}})
	said := "Bad]0;pwned ID Not Valid" // on one line, without the control characters, 200 at most
	h.fails("speaker: 127.0.0.1 refused player/get_volume: "+said+strings.Repeat("x", 200-len(said))+"\n", "vol")
}

func TestHEOS_RepliesThatArentHEOS(t *testing.T) {
	h := newHEOS(t)
	for _, mode := range []string{"garbled", "not-an-object"} {
		set(t, h.heos, to{"mode": mode})
		h.fails("speaker: 127.0.0.1 answered something that isn't HEOS\n", "vol")
	}
}

func TestHEOS_AnOversizedReply(t *testing.T) {
	h := newHEOS(t)
	set(t, h.heos, to{"mode": "huge"})
	h.fails("speaker: 127.0.0.1 sent an answer that's too long (HEOS)\n", "vol")
}

func TestHEOS_Silence(t *testing.T) {
	h := newHEOS(t)
	set(t, h.heos, to{"mode": "silent"})
	start := time.Now()
	h.fails("speaker: 127.0.0.1 didn't answer in time (HEOS)\n", "vol")
	if took := time.Since(start); took >= 30*time.Second {
		t.Errorf("it took %v", took)
	}
}

func TestHEOS_NothingAtTheAddress(t *testing.T) {
	h := newHEOS(t)
	port := closedPort(t)
	h.configured("den", []string{speakerTable("den", "heos", loopback, fmt.Sprintf("port = %d", port))})
	h.Beam("vol").WantMatch(1, "", heosUnreachable(port))
	h.Beam("mute").WantMatch(1, "", heosUnreachable(port))
	h.tvUntouched()
}

func TestHEOS_HangingUp(t *testing.T) {
	h := newHEOS(t)
	set(t, h.heos, to{"mode": "hangup"})
	h.fails("speaker: 127.0.0.1 closed the connection (HEOS)\n", "vol")
	h.fails("speaker: 127.0.0.1 closed the connection (HEOS)\n", "mute")
}

func TestHEOS_Volume0(t *testing.T) {
	h := newHEOS(t)
	set(t, h.heos, to{"volume": to{pid: 0}})
	h.ok("0\n", "vol")
}

func TestHEOS_AReplyOnlyPythonReadsAsJSON(t *testing.T) {
	h := newHEOS(t)
	set(t, h.heos, to{"mode": "nan"}) // NaN, which isn't JSON
	h.fails("speaker: 127.0.0.1 answered something that isn't HEOS\n", "vol")
}

func TestNativeSpeakerPortsAreValidatedBeforeRequests(t *testing.T) {
	h := newHEOS(t)
	for _, port := range []string{"'x'", "0", "-1", "70000"} {
		h.configured("den", []string{speakerTable("den", "heos", loopback, "port = "+port)})
		h.Beam("vol").WantMatch(2, "", `beam: .*config\.toml:\d+: invalid or unknown TOML setting 'speaker.den.port'\n`)
	}
	want(t, "calls", calls(h.heos), []string{})
	h.tvUntouched()
}

func TestHEOS_ASpeakerLineThatCantBeUsed(t *testing.T) {
	// An invalid volume is reported before an invalid port or player ID.
	// TestDrivers_AHostThatIsntOne checks malformed hosts directly.
	h := newHEOS(t)
	for _, c := range []struct {
		line string
		code int
		err  string
	}{{"127.0.0.1 port=x", 2, "speaker: not a port: 'x'\n"},
		{"127.0.0.1 port=0 pid=x", 2, "speaker: not a port: '0'\n"},
		{"127.0.0.1 port=70000", 2, "speaker: not a port: '70000'\n"},
		{fmt.Sprintf("127.0.0.1 port=%d pid=x", h.heos.Port()), 2, "speaker: not a HEOS player id: 'x'\n"}} {
		h.configured("den", nil)
		h.File("state/beam/learned", `BEAM_SPEAKER_den="heos `+c.line+`"`+"\n", 0o600)
		for _, args := range [][]string{{"vol"}, {"vol", "20"}, {"vol", "up"}, {"mute"}, {"unmute"}} {
			h.failsWith(c.code, c.err, args...)
		}
		h.failsWith(2, badVolume, "vol", "abc")
	}
	want(t, "calls", calls(h.heos), []string{})
	h.tvUntouched()
}

func TestHEOS_AProxyInTheEnvironmentIsntUsed(t *testing.T) {
	h := newHEOS(t)
	h.with(proxies()...).ok("30\n", "vol")
}

// proxies are variables that name a proxy nobody's at, and say nothing is to go round it.
func proxies() []string {
	return []string{"http_proxy=" + deadProxy, "HTTP_PROXY=" + deadProxy, "all_proxy=" + deadProxy, "ALL_PROXY=" + deadProxy,
		"no_proxy=", "NO_PROXY="}
}

// beam status, with a HEOS speaker.

const heosLine = "heos:    volume 30, PLAYING\n"

func TestHEOSStatus(t *testing.T) {
	newHEOS(t).ok(tvStatus+heosLine, "status")
}

func TestHEOSStatus_MutedAndEachPlayState(t *testing.T) {
	h := newHEOS(t)
	set(t, h.heos, to{"muted": to{pid: true}})
	for _, c := range [][2]string{{"play", ", PLAYING"}, {"pause", ", PAUSED_PLAYBACK"}, {"stop", ", STOPPED"}} {
		set(t, h.heos, to{"play": c[0]})
		h.ok(tvStatus+"heos:    volume 30, muted"+c[1]+"\n", "status")
	}
}

func TestHEOSStatus_RepliesAsRealFirmwareSendsThem(t *testing.T) {
	h := newHEOS(t)
	set(t, h.heos, to{"mode": "terse", "volume": to{pid: 35}})
	h.ok(tvStatus+"heos:    volume 35, PLAYING\n", "status")
}

func TestHEOSStatus_OneConnectionForAllThree(t *testing.T) {
	h := newHEOS(t)
	h.ok(tvStatus+heosLine, "status")
	want(t, "calls", calls(h.heos), []string{"heos://player/get_players", "heos://player/get_volume?pid=-1234",
		"heos://player/get_mute?pid=-1234", "heos://player/get_play_state?pid=-1234"})
}

func TestHEOSStatus_UnreachableOrBroken(t *testing.T) {
	h := newHEOS(t)
	for _, mode := range []string{"garbled", "silent"} {
		set(t, h.heos, to{"mode": mode})
		h.ok(tvStatus+"heos:    volume ?\n", "status")
	}
	set(t, h.heos, to{"mode": "ok", "refuse": to{"eid": 2, "text": "ID Not Valid"}})
	h.ok(tvStatus+"heos:    volume ?\n", "status")
}

func TestHEOSStatus_JSON(t *testing.T) {
	h := newHEOS(t)
	h.ok(jq(t, h.status(speaker("den", "heos", 30, false, "PLAYING"))), "status", "--json")
	set(t, h.heos, to{"muted": to{pid: true}, "play": "stop"})
	h.ok(jq(t, h.status(speaker("den", "heos", 30, true, "STOPPED"))), "status", "--json")
}

func TestHEOSStatus_JSONUnreachable(t *testing.T) {
	h := newHEOS(t)
	set(t, h.heos, to{"mode": "garbled"})
	h.ok(jq(t, h.status(speaker("den", "heos", -1, false, ""))), "status", "--json")
}

// HEOS picked with -s, linked to nothing.

func TestHEOSPicked_ByNameAndKindAndAddress(t *testing.T) {
	// heos:<address> finds the speaker set up there (and so its port=)
	h := newLinked(t, "")
	for _, args := range [][]string{{"-s", "den"}, {"-s", "de"}, {"--speaker", "den"}, {"-s", "heos:127.0.0.1"}} {
		h.ok("30\n", append(args, "vol")...)
	}
	h.with("BEAM_SPEAKER=den").ok("", "vol", "44")
	if v, _ := h.heosVolume(); v != 44 {
		t.Errorf("den's volume %d, want 44", v)
	}
}

func TestHEOSPicked_ItsStatus(t *testing.T) {
	newLinked(t, "").ok(tvStatus+heosLine, "-s", "den", "status")
}

func TestHEOSPicked_BeamSonosOnAHEOSSpeaker(t *testing.T) {
	h := newLinked(t, "")
	h.fails(notSonos, "-s", "den", "sonos", "volume")
	want(t, "calls", calls(h.heos), []string{})
}
