//go:build linux || darwin

package speakers

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// A MusicCast speaker linked to the TV: study, the main zone, volume 80 of 0-161; upstairs,
// zone2, 30 of 0-60 in steps of 2.

func newMusicCast(t *testing.T) *home { return newLinked(t, "study", "speaker") }

const musicCastUnreachable = `speaker: can't reach 127\.0\.0\.1 \(MusicCast\): .+\n`

func (h *home) studyLine(fields string) []string {
	return []string{fmt.Sprintf(`BEAM_SPEAKER_study="musiccast 127.0.0.1 %sport=%d"`, fields, h.mc.Port())}
}

func TestMusicCast_VolIsAPercentageOfTheZonesRange(t *testing.T) {
	h := newMusicCast(t)
	h.ok("50\n", "vol")
	want(t, "requests", paths(h.mc), []string{"main/getStatus", "system/getFeatures"})
	h.tvUntouched()
}

func TestMusicCast_Set(t *testing.T) {
	h := newMusicCast(t)
	for _, c := range []struct {
		n   string
		raw int
	}{{"25", 40}, {"0", 0}, {"100", 161}, {"33", 53}} {
		set(t, h.mc, to{"clear": true})
		h.ok("", "vol", c.n)
		want(t, "vol "+c.n, paths(h.mc), []string{"main/getStatus", "system/getFeatures", fmt.Sprintf("main/setVolume?volume=%d", c.raw)})
	}
	h.tvUntouched()
}

func TestMusicCast_AVolumeOutOfRangeIsRefusedBeforeAsking(t *testing.T) {
	h := newMusicCast(t)
	for _, n := range []string{"150", "-5", "abc"} {
		h.failsWith(2, badVolume, "vol", n)
	}
	want(t, "requests", paths(h.mc), []string{})
}

func setVolumes(paths []string) []string {
	return slices.DeleteFunc(paths, func(p string) bool { return !strings.Contains(p, "setVolume") })
}

func TestMusicCast_UpAndDown(t *testing.T) {
	h := newMusicCast(t)
	h.ok("", "vol", "up") // 50% -> 55%: 88.55 of 161
	want(t, "the volume", h.zone("main").Volume, 89)
	h.ok("", "vol", "down") // 55% -> 50%
	h.ok("", "vol", "down") // -> 45%: 72.45
	want(t, "the volume", h.zone("main").Volume, 72)
	want(t, "requests", setVolumes(paths(h.mc)), []string{"main/setVolume?volume=89", "main/setVolume?volume=80",
		"main/setVolume?volume=72"})
}

func TestMusicCast_MuteAndUnmute(t *testing.T) {
	h := newMusicCast(t)
	h.ok("", "mute")
	want(t, "muted", h.zone("main").Mute, true)
	h.ok("", "unmute")
	want(t, "muted", h.zone("main").Mute, false)
	want(t, "requests", paths(h.mc), []string{"main/setMute?enable=true", "main/setMute?enable=false"})
	h.tvUntouched()
}

func TestMusicCast_Zone2RoundsToItsStep(t *testing.T) {
	h := newMusicCast(t)
	h.configured("upstairs", "speaker", h.speakerLines())
	h.ok("50\n", "vol")
	h.ok("", "vol", "25") // 7.5 steps of 2: rounded half to even, 8
	want(t, "zone2's volume", h.zone("zone2").Volume, 16)
	h.ok("", "vol", "up") // 27% -> 32%: 9.6 steps, 10
	want(t, "zone2's volume", h.zone("zone2").Volume, 20)
	set(t, h.mc, to{"zones": to{"zone2": to{"volume": 30}}})
	h.ok("", "vol", "up") // 50% -> 55%: 16.5 steps, rounded half to even, 16
	want(t, "zone2's volume", h.zone("zone2").Volume, 32)
	h.ok("", "mute")
	if z2, main := h.zone("zone2").Mute, h.zone("main").Mute; !z2 || main {
		t.Errorf("zone2 muted %v and main %v, want zone2 alone", z2, main)
	}
	if !slices.Contains(paths(h.mc), "zone2/setMute?enable=true") {
		t.Errorf("requests %q", paths(h.mc))
	}
}

// A range that doesn't start at 0 (dB, on some receivers): the percentage is of the way from its
// min, and a level is sent counted from there too.
func TestMusicCast_ARangeFromBelowZero(t *testing.T) {
	h := newMusicCast(t)
	set(t, h.mc, to{"zones": to{"main": to{"min": -80, "max": 16, "step": 3, "volume": -32}}})
	h.ok("50\n", "vol")   // 48 of 96
	h.ok("", "vol", "33") // 31.68 of 96: 10.56 steps of 3, 11, so -80 + 33
	want(t, "the volume", h.zone("main").Volume, -47)
	h.ok("", "vol", "0")
	want(t, "the volume", h.zone("main").Volume, -80)
	h.ok("", "vol", "100")
	want(t, "the volume", h.zone("main").Volume, 16)
	want(t, "requests", setVolumes(paths(h.mc)), []string{"main/setVolume?volume=-47", "main/setVolume?volume=-80",
		"main/setVolume?volume=16"})
}

func TestMusicCast_WithoutARangeTheMaxVolume(t *testing.T) {
	h := newMusicCast(t)
	set(t, h.mc, to{"no_range": true})
	h.configured("upstairs", "speaker", h.speakerLines())
	h.ok("50\n", "vol")
	h.ok("", "vol", "25") // 0-60 in steps of 1
	want(t, "zone2's volume", h.zone("zone2").Volume, 15)
}

func TestMusicCast_AZoneThatIsntOne(t *testing.T) {
	h := newMusicCast(t)
	h.configured("study", "speaker", h.studyLine("zone=zone9 "))
	for _, cmd := range []string{"vol", "mute"} {
		h.fails("speaker: not a MusicCast zone: 'zone9' (main, zone2, zone3 or zone4)\n", cmd)
	}
	want(t, "requests", paths(h.mc), []string{})
}

func TestMusicCast_ASpeakerLineThatCantBeUsed(t *testing.T) {
	h := newMusicCast(t)
	for _, c := range []struct {
		line string
		code int
		err  string
	}{{"127.0.0.1 port=x", 2, "speaker: not a port: 'x'\n"},
		{"127.0.0.1 zone=zone9 port=-1", 2, "speaker: not a port: '-1'\n"},
		{"127.0.0.1 zone=zone9", 1, "speaker: not a MusicCast zone: 'zone9' (main, zone2, zone3 or zone4)\n"}} {
		h.configured("study", "speaker", []string{`BEAM_SPEAKER_study="musiccast ` + c.line + `"`})
		for _, args := range [][]string{{"vol"}, {"vol", "20"}, {"vol", "up"}, {"mute"}, {"unmute"}} {
			h.failsWith(c.code, c.err, args...)
		}
		h.failsWith(2, badVolume, "vol", "abc")
	}
	want(t, "requests", paths(h.mc), []string{})
	h.tvUntouched()
}

func TestMusicCast_AZoneTheDeviceHasnt(t *testing.T) {
	h := newMusicCast(t)
	h.configured("study", "speaker", h.studyLine("zone=zone3 "))
	h.fails("speaker: 127.0.0.1 refused zone3/getStatus (MusicCast response_code 3)\n", "vol")
	h.fails("speaker: 127.0.0.1 refused zone3/setMute (MusicCast response_code 3)\n", "mute")
}

func TestMusicCast_TheDeviceRefuses(t *testing.T) {
	h := newMusicCast(t)
	set(t, h.mc, to{"code": 5})
	h.fails("speaker: 127.0.0.1 refused main/getStatus (MusicCast response_code 5)\n", "vol")
	h.fails("speaker: 127.0.0.1 refused main/getStatus (MusicCast response_code 5)\n", "vol", "20")
	h.fails("speaker: 127.0.0.1 refused main/setMute (MusicCast response_code 5)\n", "mute")
	h.tvUntouched()
}

func TestMusicCast_AnHTTPError(t *testing.T) {
	h := newMusicCast(t)
	set(t, h.mc, to{"mode": "http500"})
	h.fails("speaker: 127.0.0.1 answered HTTP 500 (MusicCast)\n", "vol")
}

func TestMusicCast_ARedirectIsntFollowed(t *testing.T) {
	h := newMusicCast(t)
	set(t, h.mc, to{"mode": "redirect"})
	h.fails("speaker: 127.0.0.1 answered HTTP 302 (MusicCast)\n", "vol")
	h.fails("speaker: 127.0.0.1 answered HTTP 302 (MusicCast)\n", "unmute")
	want(t, "redirected", h.mc.State().Redirected, 0)
}

func TestMusicCast_AReplyThatIsntMusicCast(t *testing.T) {
	h := newMusicCast(t)
	set(t, h.mc, to{"mode": "not-json"})
	h.fails("speaker: 127.0.0.1 answered something that isn't MusicCast\n", "vol")
}

func TestMusicCast_HangingUp(t *testing.T) {
	h := newMusicCast(t)
	set(t, h.mc, to{"mode": "hangup"})
	for _, cmd := range []string{"vol", "mute"} {
		h.fails("speaker: can't reach 127.0.0.1 (MusicCast): Remote end closed connection without response\n", cmd)
	}
}

func TestMusicCast_AReplyShorterThanItSaid(t *testing.T) {
	h := newMusicCast(t)
	set(t, h.mc, to{"mode": "short"})
	h.ok("50\n", "vol")
}

func TestMusicCast_Volume0(t *testing.T) {
	h := newMusicCast(t)
	set(t, h.mc, to{"zones": to{"main": to{"volume": 0}}})
	h.ok("0\n", "vol")
}

func TestMusicCast_RepliesOnlyPythonReads(t *testing.T) {
	// A header line that isn't one, and NaN, which isn't JSON: Python's http.client and
	// json.loads read on past them
	h := newMusicCast(t)
	for _, mode := range []string{"bad-header", "nan"} {
		set(t, h.mc, to{"mode": mode})
		h.fails("speaker: 127.0.0.1 answered something that isn't MusicCast\n", "vol")
	}
}

func TestMusicCast_MoreHeadersThanPythonTakes(t *testing.T) {
	h := newMusicCast(t)
	set(t, h.mc, to{"mode": "many-headers"})
	h.ok("50\n", "vol")
}

func TestMusicCast_AChunkCutShort(t *testing.T) {
	h := newMusicCast(t)
	set(t, h.mc, to{"mode": "cut-chunk"})
	h.fails("speaker: 127.0.0.1 answered something that isn't MusicCast\n", "mute")
}

func TestMusicCast_NumbersPastAnyVolume(t *testing.T) {
	// (more than a float holds)
	h := newMusicCast(t)
	set(t, h.mc, to{"zones": to{"main": to{"max": json.Number("1" + strings.Repeat("0", 400))}}, "no_range": true})
	h.fails("speaker: 127.0.0.1 didn't say its volume range (MusicCast)\n", "vol", "20")
}

func TestMusicCast_AnOversizedReply(t *testing.T) {
	h := newMusicCast(t)
	set(t, h.mc, to{"mode": "huge"})
	h.fails("speaker: 127.0.0.1 sent an answer that's too long (MusicCast)\n", "vol")
}

func TestMusicCast_AReplyThatDripsIn(t *testing.T) {
	// Each byte in time, the whole reply not: one deadline covers the whole command
	h := newMusicCast(t)
	set(t, h.mc, to{"mode": "drip"})
	start := time.Now()
	h.fails("speaker: 127.0.0.1 didn't answer in time (MusicCast)\n", "vol")
	if took := time.Since(start); took >= 15*time.Second {
		t.Errorf("it took %v", took)
	}
}

func TestMusicCast_AReplyThatIsntHTTP(t *testing.T) {
	h := newMusicCast(t)
	set(t, h.mc, to{"mode": "bad-status"})
	r := h.Beam("vol")
	r.WantMatch(1, "", musicCastUnreachable)
	for _, c := range []byte(strings.TrimSuffix(r.Err, "\n")) {
		if c < 32 || c >= 127 {
			t.Errorf("what reached the terminal isn't printable: %q", r.Err)
			break
		}
	}
}

func TestMusicCast_Silence(t *testing.T) {
	h := newMusicCast(t)
	set(t, h.mc, to{"mode": "silent"})
	h.fails("speaker: 127.0.0.1 didn't answer in time (MusicCast)\n", "vol")
}

func TestMusicCast_NothingAtTheAddress(t *testing.T) {
	h := newMusicCast(t)
	h.configured("study", "speaker", []string{fmt.Sprintf(`BEAM_SPEAKER_study="musiccast 127.0.0.1 port=%d"`, closedPort(t))})
	for _, cmd := range []string{"vol", "mute"} {
		h.Beam(cmd).WantMatch(1, "", musicCastUnreachable)
	}
	h.tvUntouched()
}

func TestMusicCast_AProxyInTheEnvironmentIsntUsed(t *testing.T) {
	h := newMusicCast(t)
	proxied := h.with(proxies()...)
	proxied.ok("50\n", "vol")
	proxied.ok("", "mute")
	want(t, "muted", h.zone("main").Mute, true)
}

// beam status, with a MusicCast speaker.

func TestMusicCastStatus(t *testing.T) {
	h := newMusicCast(t)
	h.ok(tvStatus+"musiccast: volume 50\n", "status")
	set(t, h.mc, to{"zones": to{"main": to{"mute": true}}})
	h.ok(tvStatus+"musiccast: volume 50, muted\n", "status")
}

func TestMusicCastStatus_UnreachableOrBroken(t *testing.T) {
	h := newMusicCast(t)
	for _, mode := range []string{"not-json", "http500"} {
		set(t, h.mc, to{"mode": mode})
		h.ok(tvStatus+"musiccast: volume ?\n", "status")
	}
}

func TestMusicCastStatus_JSON(t *testing.T) {
	h := newMusicCast(t)
	h.ok(jq(t, h.status(speaker("study", "musiccast", 50, false, ""))), "status", "--json")
	set(t, h.mc, to{"zones": to{"main": to{"mute": true, "volume": 161}}})
	h.ok(jq(t, h.status(speaker("study", "musiccast", 100, true, ""))), "status", "--json")
}

func TestMusicCastStatus_JSONUnreachable(t *testing.T) {
	h := newMusicCast(t)
	set(t, h.mc, to{"mode": "http500"})
	h.ok(jq(t, h.status(speaker("study", "musiccast", -1, false, ""))), "status", "--json")
}

// MusicCast picked with -s, linked to nothing.

func TestMusicCastPicked_ByNameAndKindAndAddress(t *testing.T) {
	// musiccast:127.0.0.1 is the first set up there: study
	h := newLinked(t, "", "")
	for _, args := range [][]string{{"-s", "study"}, {"-s", "musiccast:127.0.0.1"}, {"--speaker=study"}} {
		h.ok("50\n", append(args, "vol")...)
	}
	h.ok("50\n", "-s", "upstairs", "vol")
	h.ok("", "-s", "up", "vol", "100")
	want(t, "zone2's volume", h.zone("zone2").Volume, 60)
}

func TestMusicCastPicked_ItsStatus(t *testing.T) {
	newLinked(t, "", "").ok(tvStatus+"musiccast: volume 50\n", "-s", "upstairs", "status")
}

// A zone whose range doesn't start at 0 (in dB, say): beam's percentages are of the range
// from its min, both ways.
func TestMusicCast_ARangeBelowZero(t *testing.T) {
	h := newMusicCast(t)
	set(t, h.mc, to{"zones": map[string]any{"main": map[string]any{"min": -80, "max": 16, "step": 3, "volume": -32}}})
	h.ok("50\n", "vol")
	set(t, h.mc, to{"clear": true})
	h.ok("", "vol", "33") // 33% of 96 is 31.68, 11 steps of 3 from -80
	want(t, "requests", setVolumes(paths(h.mc)), []string{"main/setVolume?volume=-47"})
	want(t, "the volume", h.zone("main").Volume, -47)
}
