//go:build linux || darwin

package caster

import (
	"fmt"
	"regexp"
	"slices"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/sim/simkit"
)

func deviceState(device *contract.Sim) object { var state object; device.State(&state); return state }

func deviceLoads(device *contract.Sim) []any { return list(deviceState(device)["loads"]) }

func mediaMessageTypes(device *contract.Sim) []string {
	var words []string
	for _, row := range list(deviceState(device)["messages"]) {
		o := obj(row)
		if o["ns"] == "media" && o["type"] != "GET_STATUS" {
			words = append(words, text(o["type"]))
		}
	}
	return words
}

func TestCastDeviceFile(t *testing.T) {
	f, device := newCastFixture(t)
	film := f.video("a film.mp4", nil, nil)
	st := f.play(film)
	equal(t, []any{st["via"], st["mode"], st["title"]}, []any{"chromecast", "direct", "a film.mp4"})
	loads := deviceLoads(device)
	if len(loads) != 1 {
		t.Fatalf("loads %v", loads)
	}
	load := obj(loads[0])
	media := obj(load["media"])
	url := text(media["contentId"])
	delete(media, "contentId")
	if !regexp.MustCompile(fmt.Sprintf(`^http://127\.0\.0\.1:%d/file/[\w-]{16}/a%%20film\.mp4$`, f.port)).MatchString(url) {
		t.Errorf("contentId %q", url)
	}
	equal(t, load, object{"media": object{"streamType": "BUFFERED", "contentType": "video/mp4", "metadata": object{"title": "a film.mp4", "metadataType": 0}}, "currentTime": nil, "autoplay": true, "activeTrackIds": nil})
	f.ok("pause")
	f.until(object{"state": "paused"})
	f.ok("resume")
	f.until(object{"state": "playing"})
	f.ok("seek", "100")
	if pos := obj(deviceState(device)["media"])["position"]; !inRange(pos, 100, 130) {
		t.Errorf("cast position %v", pos)
	}
	f.ok("stop")
	equal(t, f.status()["state"], "stopped")
	equal(t, mediaMessageTypes(device), []string{"LOAD", "PAUSE", "PLAY", "SEEK", "STOP"})
	f.play(film)
	loads = deviceLoads(device)
	if len(loads) < 2 || !inRange(obj(loads[len(loads)-1])["currentTime"], 100, 130) {
		t.Errorf("resume loads %v", loads)
	}
}

func TestCastDeviceOtherFileConvertsToMP4(t *testing.T) {
	f, device := newCastFixture(t)
	f.playWant(object{"mode": "stream"}, f.video("a.mkv", nil, nil))
	loads := deviceLoads(device)
	if len(loads) != 1 {
		t.Fatalf("loads %v", loads)
	}
	media := obj(obj(loads[0])["media"])
	if !regexp.MustCompile(fmt.Sprintf(`:%d/stream/[\w-]{16}/video\.mp4\?t=0&n=\d+$`, f.port)).MatchString(text(media["contentId"])) {
		t.Errorf("contentId %v", media["contentId"])
	}
	equal(t, media["contentType"], "video/mp4")
}

func TestCastDeviceEndStartsNext(t *testing.T) {
	f, device := newCastFixture(t)
	f.play(f.video("a.mp4", nil, nil), f.video("b.mp4", nil, nil))
	device.Set(object{"finish": true})
	f.until(object{"state": "playing", "title": "b.mp4"})
}

func TestCastDeviceForeignApp(t *testing.T) {
	f, device := newCastFixture(t)
	f.play(f.video("a.mp4", nil, nil), f.video("b.mp4", nil, nil))
	device.Set(object{"foreign": "app"})
	f.until(object{"state": "stopped", "message": "Stopped on the TV", "index": 0})
}

func TestCastDeviceRefusedVideo(t *testing.T) {
	f, device := newCastFixture(t)
	device.Set(object{"refuse_load": true})
	f.ok("play", f.video("a.mp4", nil, nil))
	f.until(object{"state": "error", "message": "The Cast device refused the video: the Cast device refused the video (LOAD_FAILED)"})
}

func TestCastDeviceUnreachable(t *testing.T) {
	f, device := newCastFixture(t)
	device.Set(object{"refuse": true})
	f.ok("play", f.video("a.mp4", nil, nil))
	f.until(object{"state": "error", "message": "can't reach the Cast device at " + device.Host()})
	if len(f.beamRuns()) != 0 {
		t.Errorf("attempted to wake Chromecast: %v", f.beamRuns())
	}
}

func youtubePlan() object {
	// The stub describes split media on the link's HTTPS origin. The fixture's
	// dead loopback proxy and sealed network keep this entirely local. A loopback
	// media address on a remote link is intentionally refused by the relay.
	return object{"link": object{"title": "A song", "duration": 100, "requested_formats": []any{
		object{"url": "https://www.youtube.com/v", "vcodec": "avc1.64", "acodec": "none", "width": 1280, "height": 720},
		object{"url": "https://www.youtube.com/a", "vcodec": "none", "acodec": "mp4a.40.2"},
	}}}
}

func TestCastDeviceYouTubeFallback(t *testing.T) {
	f, _ := newCastFixture(t)
	f.setPlan(youtubePlan())
	f.ok("play", youtubeLink)
	st := f.untilFor(120*time.Second, object{"state": "playing"})
	equal(t, []any{st["mode"], st["title"]}, []any{"stream", "A song"})
}

func (f *fixture) groupStates(want object) map[string]object {
	f.t.Helper()
	st := f.until(object{"group": func(v any) bool {
		got := object{}
		for _, row := range list(v) {
			r := obj(row)
			got[text(r["name"])] = r["state"]
		}
		return jsonEqual(got, want)
	}})
	rows := map[string]object{}
	for _, row := range list(st["group"]) {
		r := obj(row)
		rows[text(r["name"])] = r
	}
	return rows
}

func TestBroadcastFileOnBoth(t *testing.T) {
	f := newFixture(t, "living", "bedroom")
	film := f.video("a film.mp4", nil, nil)
	f.ok("play", film, "--to", "liv,bedroom")
	tvs := f.groupStates(object{"living": "playing", "bedroom": "playing"})
	living := tvs["living"]
	delete(living, "position")
	equal(t, living, object{"name": "living", "kind": "dlna", "via": "dlna", "state": "playing", "message": "", "mode": "direct", "duration": 600})
	st := f.status()
	equal(t, []any{st["state"], st["leader"], st["title"], st["index"], len(list(st["queue"]))}, []any{"playing", "living", "a film.mp4", 0, 1})
	f.cast("status").WantMatch(0, `playing  0:\d\d / 10:00\n  living   playing  0:\d\d  \[leader\]\n  bedroom  playing  0:\d\d\n▶  1\. a film\.mp4\n`, ``)
	bedroom := f.tvs["bedroom"]
	equal(t, f.tv.State().URI, bedroom.State().URI)
	for _, row := range []struct{ word, state string }{{"pause", "PAUSED_PLAYBACK"}, {"resume", "PLAYING"}, {"toggle", "PAUSED_PLAYBACK"}, {"toggle", "PLAYING"}} {
		f.ok(row.word)
		f.Until("both "+row.state, func() bool { return f.tv.State().State == row.state && bedroom.State().State == row.state })
	}
	f.ok("seek", "100")
	f.Until("both at 1:40", func() bool {
		return inRange(f.tv.State().Position, 100, 130) && inRange(bedroom.State().Position, 100, 130)
	})
	f.ok("stop")
	f.Until("both stopped", func() bool { return f.tv.State().State == "STOPPED" && bedroom.State().State == "STOPPED" })
	equal(t, f.status()["state"], "stopped")
}

func TestBroadcastConversionOnce(t *testing.T) {
	f := newFixture(t, "living", "bedroom")
	f.ok("play", f.video("a.avi", nil, aviProbe()), "--all")
	f.groupStates(object{"living": "playing", "bedroom": "playing"})
	var fetched []simkit.Fetch
	f.Within(45*time.Second, "both TVs to have the stream", func() bool {
		fetched = nil
		for _, tv := range f.tvs {
			for _, entry := range tv.State().Fetches {
				if entry.Done {
					fetched = append(fetched, entry)
				}
			}
		}
		return len(fetched) == 2
	})
	for _, entry := range fetched {
		equal(t, []any{entry.Status, entry.Bytes}, []any{200, streamBytes})
	}
	equal(t, len(f.toolRuns("ffmpeg")), 1)
}

func TestBroadcastOneFailureLeavesOther(t *testing.T) {
	f := newFixture(t, "living", "bedroom")
	bedroom := f.tvs["bedroom"]
	f.setTV(bedroom, object{"refuse": true})
	f.configure(tvConfig{"living", "dlna " + f.tv.Host()}, tvConfig{"bedroom", "dlna " + bedroom.Host()}, tvConfig{"desk", "cec"})
	f.cast("play", f.video("a.mp4", nil, nil), "--all").Want(0, "", "cast: skipping desk: it's controlled over HDMI-CEC, which can't take a video\n")
	states := f.groupStates(object{"living": "playing", "bedroom": "error", "desk": "skipped"})
	equal(t, states["bedroom"]["message"], "The TV refused the video")
	equal(t, states["desk"]["message"], "it's controlled over HDMI-CEC, which can't take a video")
	equal(t, f.status()["leader"], "living")
}

func TestBroadcastWhatItDoesNotDo(t *testing.T) {
	f := newFixture(t, "living", "bedroom")
	f.ok("play", f.video("a.mp4", nil, nil), "--all")
	f.groupStates(object{"living": "playing", "bedroom": "playing"})
	for _, args := range [][]string{{"next"}, {"prev"}, {"jump", "1"}, {"remove", "1"}, {"move", "1", "1"}} {
		f.fails("a broadcast plays one video; play something on one TV to use the queue", args...)
	}
	f.ok("play", f.video("b.mp4", nil, nil))
	st := f.until(object{"state": "playing", "title": "b.mp4"})
	if _, ok := st["group"]; ok {
		t.Error("single TV still has group")
	}
	equal(t, []string{f.tv.State().State, f.tvs["bedroom"].State().State}, []string{"PLAYING", "STOPPED"})
}

func TestBroadcastYouTubeLGApp(t *testing.T) {
	f := newFixture(t, "living", "bedroom")
	f.configure(tvConfig{"living", "lg " + f.tv.Host()}, tvConfig{"bedroom", "dlna " + f.tvs["bedroom"].Host()})
	f.setPlan(youtubePlan())
	f.ok("play", youtubeLink, "--all")
	states := f.groupStates(object{"living": "playing", "bedroom": "playing"})
	equal(t, []any{states["living"]["mode"], states["bedroom"]["mode"]}, []any{"tvapp", "stream"})
	runs := f.beamRuns()
	if !slices.Contains(runs, "living|tv youtube --stdin") || !slices.Contains(runs, youtubeLink) {
		t.Errorf("YouTube did not use TV's stdin: %v", runs)
	}
	if slices.Contains(f.actions(f.tv), "SetAVTransportURI") {
		t.Error("LG received a DLNA stream")
	}
}
