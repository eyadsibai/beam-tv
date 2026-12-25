//go:build linux || darwin

package caster

import (
	"encoding/binary"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
)

const usage = "usage: cast %s <file|dir|url>...  (or --stdin: one a line on stdin)"
const toUsage = "--to takes the TVs' names, with commas between them: --to living,bedroom"

func aviProbe() object {
	return object{"format": object{"duration": "600.0", "format_name": "avi"}, "streams": []any{
		object{"index": 0, "codec_type": "video", "codec_name": "mpeg4", "pix_fmt": "yuv420p", "width": 640, "height": 480},
		object{"index": 1, "codec_type": "audio", "codec_name": "mp3"},
	}}
}

func wordsFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	t.Cleanup(func() {
		if _, err := os.Stat(f.Path("run/cast/control.sock")); !os.IsNotExist(err) {
			t.Errorf("a command that can't work started the service: %v", err)
		}
	})
	return f
}

func TestWordsHelp(t *testing.T) {
	f := wordsFixture(t)
	r := f.cast("--help")
	r.Want(0, r.Out, "")
	for _, word := range []string{"play", "add", "--folder", "--stdin", "--to", "seek", "status", "watch", "quit"} {
		if !strings.Contains(r.Out, word) {
			t.Errorf("help missing %q", word)
		}
	}
	for _, args := range [][]string{{}, {"-h"}, {"help"}} {
		f.cast(args...).Want(0, r.Out, "")
	}
}

func TestWordsWhatStartsNoService(t *testing.T) {
	f := wordsFixture(t)
	f.cast("stop").Want(0, "nothing is playing\n", "")
	f.cast("status").Want(0, "nothing queued\n", "")
	f.ok("quit")
}

func TestEmptyQueueControlsReportNothingPlaying(t *testing.T) {
	f := newFixture(t)
	const why = "cast: nothing is playing\n"
	f.Beam("seek", "10").Want(1, "", why)
	f.cast("next").Want(1, "", why)
	f.cast("pause").Want(1, "", why)
	f.Beam("-t", "living", "tv", "cast", "pause").Want(1, "", why)
}

func TestSeekAcceptsMinutesAndSeconds(t *testing.T) {
	f := newFixture(t)
	f.play(f.video("a.mp4", nil, nil))
	f.Beam("seek", "0:30").Did("", "")
	f.until(object{"state": "playing", "position": func(v any) bool { return num(v) >= 30 }})
}

func TestWordsUnknownCommands(t *testing.T) {
	f := wordsFixture(t)
	f.fails("unknown command 'dance'; see: cast --help", "dance")
	f.fails("unknown option --loud", "play", "--loud", "x.mp4")
	f.fails("unknown option --aa", "add", "--zz", "--aa")
	for _, args := range [][]string{{"seek"}, {"seek", "1", "2"}, {"jump"}, {"remove"}, {"move", "1"}} {
		f.fails("usage: see cast --help", args...)
	}
	f.fails(fmt.Sprintf(usage, "play"), "play")
	f.fails(fmt.Sprintf(usage, "add"), "add", "--folder")
	f.Input("\n\n").Run("cast", "play", "--stdin").Want(1, "", "cast: nothing came on stdin\n")
}

func TestWordsMissingFiles(t *testing.T) {
	f := wordsFixture(t)
	empty := f.Path("Videos/empty")
	must(t, os.MkdirAll(empty, 0o700))
	f.File("Videos/empty/.hidden.mp4", "x", 0o600)
	f.File("Videos/empty/notes.txt", "x", 0o600)
	f.fails("no such file: gone.mp4", "play", "gone.mp4")
	f.fails("no videos or music in "+empty, "play", empty)
	good := f.video("a.mp4", nil, nil)
	f.Input(good+"\n/secret/gone.mp4\n").Run("cast", "play", "--stdin").Want(1, "", "cast: no such file: line 2 of stdin\n")
	f.Input(empty+"\n").Run("cast", "add", good, "--stdin").Want(1, "", "cast: no videos or music in line 1 of stdin\n")
}

func TestWordsTVWithNoAddress(t *testing.T) {
	f := wordsFixture(t)
	good := f.video("a.mp4", nil, nil)
	f.With("BEAM_TV=attic").Run("cast", "play", good).Want(1, "", "cast: can't find the address of the TV 'attic'; is it on? (`rimokon tvs` lists them)\n")
}

func TestWordsBroadcast(t *testing.T) {
	f := wordsFixture(t)
	a, b := f.video("a.mp4", nil, nil), f.video("b.mp4", nil, nil)
	f.configure(tvConfig{"living", "dlna", f.tv.Host()}, tvConfig{"desk", "cec", ""})
	for _, args := range [][]string{{"play", a, "--to"}, {"play", "--to", "--all", a}, {"play", "--to", " , ", a}} {
		f.fails(toUsage, args...)
	}
	f.fails("--to or --all, not both", "play", "--to=living", "--all", a)
	f.fails("a broadcast plays one video now; use: cast play <file|link> --to A,B (or --all)", "add", "--to", "living", a)
	f.fails("a broadcast plays one video at a time", "play", "--all", a, b)
	f.fails("skipping desk: it's controlled over HDMI-CEC, which can't take a video\ncast: none of those TVs can take a video", "play", "--to", "desk", a)
	f.configure()
	f.fails("no TVs are set up yet; run: rimokon setup", "play", "--all", a)
}

func TestWordsStatusAndQuitStartNothing(t *testing.T) {
	f := wordsFixture(t)
	equal(t, f.status(), idle)
	f.cast("status").Want(0, "nothing queued\n", "")
	f.ok("quit")
}

func TestThroughBeamFileAndCommands(t *testing.T) {
	f := newFixture(t)
	film := f.video("a film.mp4", nil, nil)
	f.clockStands()
	f.beamCast(film).Did("", "")
	f.until(object{"state": "playing", "title": "a film.mp4"})
	f.beamCast("pause").Did("", "")
	f.until(object{"state": "paused"})
	f.beamCast("add", f.video("b.mp4", nil, nil)).Want(0, "", "")
	f.beamCast("status").Want(0, "paused  0:00 / 10:00\n▶  1. a film.mp4\n   2. b.mp4\n", "")
}

func TestThroughBeamCommandWinsOverFile(t *testing.T) {
	f := newFixture(t)
	f.File("next", "not a video", 0o600)
	f.beamCast("next").Want(1, "", "cast: nothing is playing\n")
	equal(t, f.status()["queue"], []any{})
	f.beamCast("./next").Did("", "")
	f.until(object{"state": "playing", "title": "next"})
}

func TestThroughBeamCECRefusal(t *testing.T) {
	f := wordsFixture(t)
	film := f.video("a film.mp4", nil, nil)
	f.configure(tvConfig{"desk", "cec", ""}, tvConfig{"living", "dlna", f.tv.Host()})
	f.beamCast(film).Want(1, "", "beam: desk is controlled over HDMI-CEC, which can't cast; cast to another TV: rimokon -t <tv> cast ...\n")
}

func TestPlayerFilePlaysAsItIs(t *testing.T) {
	f := newFixture(t)
	film := f.video("a film.mp4", nil, nil)
	f.clockStands()
	st := f.play(film)
	equal(t, st, object{"state": "playing", "message": "", "waiting": false, "index": 0, "title": "a film.mp4", "src": film, "kind": "file", "position": 0, "duration": 600, "mode": "direct", "subtitles": false, "resumed_from": 0, "via": "dlna", "tv": "living", "queue": []any{object{"title": "a film.mp4", "src": film, "kind": "file", "duration": 600}}})
	equal(t, f.actions(), []string{"Stop", "SetAVTransportURI", "Play"})
	if uri := f.tv.State().URI; !regexp.MustCompile(fmt.Sprintf(`^http://127\.0\.0\.1:%d/file/[\w-]{16}/a%%20film\.mp4$`, f.port)).MatchString(uri) {
		t.Errorf("video URI %q", uri)
	}
	var fetch simkit.Fetch
	f.Until("the TV to fetch the video", func() bool {
		for _, got := range f.tv.State().Fetches {
			if got.Done {
				fetch = got
				return true
			}
		}
		return false
	})
	info, err := os.Stat(film)
	must(t, err)
	equal(t, []any{fetch.Status, fetch.Bytes}, []any{206, info.Size()})
	f.cast("status").Want(0, "playing  0:00 / 10:00\n▶  1. a film.mp4\n", "")
}

func TestPlayerPauseResumeToggleStop(t *testing.T) {
	f := newFixture(t)
	f.play(f.video("a.mp4", nil, nil))
	for _, row := range []struct{ word, state, told string }{
		{"pause", "paused", "Pause"}, {"pause", "paused", ""}, {"resume", "playing", "Play"}, {"resume", "playing", ""}, {"toggle", "paused", "Pause"}, {"toggle", "playing", "Play"}, {"stop", "stopped", "Stop"}, {"pause", "stopped", ""},
	} {
		before := len(f.actions())
		f.ok(row.word)
		equal(t, f.status()["state"], row.state)
		want := []string{}
		if row.told != "" {
			want = append(want, row.told)
			f.Until("the TV to be told "+row.told, func() bool { return len(f.actions()) > before })
		}
		equal(t, f.actions()[before:], want)
	}
	f.ok("resume")
	f.until(object{"state": "playing"})
}

func TestPlayerSeek(t *testing.T) {
	f := newFixture(t)
	f.play(f.video("a.mp4", nil, nil))
	for _, row := range []struct {
		to string
		at int
	}{{"100", 100}, {"+30", 130}, {"-100", 30}, {"-500", 0}, {"0:02:30", 150}, {"1:30", 90}, {"9:59:59", 597}} {
		f.ok("seek", row.to)
		here, tv := f.status()["position"], f.tv.State().Position
		if !inRange(here, row.at, row.at+20) || !inRange(tv, row.at, row.at+20) {
			t.Errorf("seek %s: position %v TV %v", row.to, here, tv)
		}
	}
	for _, word := range []string{"later", "1:x"} {
		f.fails("can't read '"+word+"' as a time", "seek", word)
	}
	f.ok("stop")
	told := f.actions()
	f.ok("seek", "10")
	equal(t, f.actions(), told)
}

func TestPlayerRefusedVideo(t *testing.T) {
	f := newFixture(t)
	f.setTV(f.tv, object{"refuse": true})
	f.ok("play", f.video("a.mp4", nil, nil), f.video("b.mp4", nil, nil))
	f.until(object{"state": "error", "message": "The TV refused the video", "index": 0})
	f.cast("status").Want(0, "error  (The TV refused the video)\n▶  1. a.mp4\n   2. b.mp4\n", "")
	f.setTV(f.tv, object{"refuse": false})
	f.ok("next")
	f.until(object{"state": "playing", "title": "b.mp4"})
}

func TestPlayerTVRemotePauseResume(t *testing.T) {
	f := newFixture(t)
	f.play(f.video("a.mp4", nil, nil))
	code, _ := f.tv.Do("Pause", "")
	equal(t, code, 200)
	f.until(object{"state": "paused"})
	code, _ = f.tv.Do("Play", "")
	equal(t, code, 200)
	f.until(object{"state": "playing"})
}

func TestPlayerTVRemoteStop(t *testing.T) {
	f := newFixture(t)
	film := f.video("a.mp4", nil, nil)
	f.play(film, f.video("b.mp4", nil, nil))
	f.ok("seek", "200")
	f.tv.Ends(0)
	f.until(object{"state": "stopped", "message": "Stopped on the TV", "index": 0})
	if pos := obj(f.saved("positions.json")[film])["pos"]; !inRange(pos, 200, 230) {
		t.Errorf("saved position %v", pos)
	}
}

func TestPlayerEndStartsNext(t *testing.T) {
	f := newFixture(t)
	a, b := f.video("a.mp4", nil, nil), f.video("b.mp4", nil, nil)
	f.play(a, b)
	f.ok("seek", "595")
	f.tv.Ends(0)
	f.until(object{"state": "playing", "index": 1, "title": "b.mp4"})
	f.ok("seek", "595")
	f.tv.Ends(0)
	f.until(object{"state": "idle", "message": "Finished", "index": 1})
	for _, film := range []string{a, b} {
		if p := obj(f.saved("positions.json")[film]); p["watched"] != true || num(p["pos"]) != 0 {
			t.Errorf("%s isn't watched: %v", film, p)
		}
	}
}

func TestPlayerEndOfConvertedVideo(t *testing.T) {
	f := newFixture(t)
	probe := aviProbe()
	probe["format"] = object{"format_name": "avi"}
	st := f.play(f.video("a.avi", nil, probe), f.video("b.mp4", nil, nil))
	equal(t, []any{st["mode"], st["duration"]}, []any{"stream", 0})
	f.Until("the TV to have the stream", func() bool {
		return slices.ContainsFunc(f.tv.State().Fetches, func(fetch simkit.Fetch) bool { return fetch.Done })
	})
	f.tv.Ends(0)
	f.until(object{"state": "playing", "title": "b.mp4"})
}

func TestPlayerConvertedSeekRestarts(t *testing.T) {
	f := newFixture(t)
	f.playWant(object{"mode": "stream"}, f.video("a.avi", nil, aviProbe()))
	f.Until("first conversion", func() bool { return len(f.toolRuns("ffmpeg")) > 0 })
	first := f.tv.State().URI
	f.ok("seek", "100")
	st := f.until(object{"state": "playing", "position": func(v any) bool { return num(v) >= 100 }})
	if !inRange(st["position"], 100, 130) {
		t.Errorf("position %v", st["position"])
	}
	second := f.tv.State().URI
	pattern := regexp.MustCompile(fmt.Sprintf(`^http://127\.0\.0\.1:%d/stream/([\w-]{16})/video\.mkv\?t=(\d+)&n=\d+$`, f.port))
	a, b := pattern.FindStringSubmatch(first), pattern.FindStringSubmatch(second)
	if len(a) < 3 || len(b) < 3 {
		t.Fatalf("stream URIs %q %q", first, second)
	}
	equal(t, []string{a[2], b[2]}, []string{"0", "100"})
	if a[1] == b[1] {
		t.Error("seek kept old token")
	}
	if slices.Contains(f.actions(), "Seek") {
		t.Error("converted video sought on TV")
	}
	f.Until("second conversion", func() bool { return len(f.toolRuns("ffmpeg")) > 1 })
	runs := f.toolRuns("ffmpeg")
	firstArgs, secondArgs := stringsOf(runs[0]["args"]), stringsOf(runs[1]["args"])
	if slices.Contains(firstArgs, "-ss") {
		t.Errorf("initial conversion seeks: %v", firstArgs)
	}
	i := slices.Index(secondArgs, "-ss")
	if i < 0 || i+1 >= len(secondArgs) || secondArgs[i+1] != "100.0" {
		t.Errorf("second conversion %v", secondArgs)
	}
}

func TestPlayerNewerPlayWins(t *testing.T) {
	f := newFixture(t)
	f.setPlan(object{"hold": []string{"ffprobe"}})
	a, b := f.video("a.mp4", nil, nil), f.video("b.mp4", nil, nil)
	f.ok("play", a)
	f.Until("first video looked at", func() bool { return exists(f.Path("tools/held-ffprobe")) })
	f.until(object{"state": "preparing"})
	f.ok("play", b)
	f.Until("second video looked at", func() bool { return len(f.toolRuns("ffprobe")) == 2 })
	f.File("tools/go-ffprobe", "", 0o600)
	f.until(object{"state": "playing", "title": "b.mp4"})
	equal(t, count(f.actions(), "SetAVTransportURI"), 1)
	if !strings.HasSuffix(f.tv.State().URI, "/b.mp4") {
		t.Errorf("old video reached TV: %s", f.tv.State().URI)
	}
}

func TestPlayerStopWhilePreparing(t *testing.T) {
	f := newFixture(t)
	f.setPlan(object{"hold": []string{"ffprobe"}})
	f.ok("play", f.video("a.mp4", nil, nil))
	f.Until("video looked at", func() bool { return exists(f.Path("tools/held-ffprobe")) })
	f.ok("stop")
	f.File("tools/go-ffprobe", "", 0o600)
	f.until(object{"state": "stopped"})
	f.ok("play", f.video("b.mp4", nil, nil))
	f.until(object{"state": "playing", "title": "b.mp4"})
	equal(t, count(f.actions(), "SetAVTransportURI"), 1)
}

func TestPlayerWakesOffTV(t *testing.T) {
	f := newFixture(t)
	f.setTV(f.tv, object{"power": "off"})
	f.ok("play", f.video("a.mp4", nil, nil))
	f.Until("TV to be woken", func() bool { return slices.Contains(f.beamRuns(), "living|wait-tv 45") })
	equal(t, f.beamRuns(), []string{"living|tv on", "living|wait-tv 45"})
	f.setTV(f.tv, object{"power": "on"})
	f.until(object{"state": "playing"})
}

func TestPlayerTVStaysOff(t *testing.T) {
	f := newFixture(t)
	f.configure(tvConfig{"living", "dlna", offHost})
	f.ok("play", f.video("a.mp4", nil, nil))
	st := f.until(object{"state": "error"})
	equal(t, st["message"], offHost+" didn't answer DLNA discovery. Is the TV on? If it is, the firewall is\nprobably dropping the reply. Fix it once with:  rimokon firewall")
	equal(t, f.beamRuns(), []string{"living|tv on", "living|wait-tv 45"})
}

func TestPlayerFileGone(t *testing.T) {
	f := newFixture(t)
	a := f.video("a.mp4", nil, nil)
	f.play(f.video("b.mp4", nil, nil), a)
	must(t, os.Remove(a))
	f.ok("next")
	f.until(object{"state": "error", "message": "file is gone: " + a})
}

func TestPlayerUnreadableProbe(t *testing.T) {
	f := newFixture(t)
	f.ok("play", f.video("holiday.mp4", nil, object{"fails": "holiday.mp4: Invalid data found"}))
	f.until(object{"state": "error", "message": "can't read holiday.mp4: holiday.mp4: Invalid data found"})
	log := f.beamText()
	if !strings.Contains(log, "error (file, 1 of 1): can't read the file") || strings.Contains(log, "holiday") {
		t.Errorf("unsafe probe log: %s", log)
	}
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

func count(rows []string, value string) int {
	n := 0
	for _, row := range rows {
		if row == value {
			n++
		}
	}
	return n
}

// With nothing done to the TV: it comes to a video's end by itself, and the queue goes on.
func TestPlayerQueueGoesOnByItself(t *testing.T) {
	f := newFixture(t)
	const seconds = 4
	// As much of an MP4 as a TV needs to know its length: moov with an mvhd of 1000 units a second
	head := binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32(make([]byte, 12), 1000), seconds*1000)
	mvhd := append(append(binary.BigEndian.AppendUint32(nil, uint32(8+len(head))), "mvhd"...), head...)
	film := append(append(binary.BigEndian.AppendUint32(nil, uint32(8+len(mvhd))), "moov"...), mvhd...)
	probe := func() object {
		p := mediaDefault()
		p["format"].(object)["duration"] = strconv.Itoa(seconds)
		return p
	}
	f.play(f.video("a.mp4", film, probe()), f.video("b.mp4", film, probe()))
	f.until(object{"state": "playing", "index": 1, "title": "b.mp4"})
	f.until(object{"state": "idle", "message": "Finished", "index": 1})
}
