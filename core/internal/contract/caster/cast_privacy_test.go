//go:build linux || darwin

package caster

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

// With DEBUG lines on, casting to a Cast device leaves no media token, subtitle address,
// YouTube video id or the media server's address in beam.log, the service's own log or
// any command's stderr (test_cast_pipe.py's test_no_token_video_or_subtitles_in_the_log).
func TestCastDeviceLogKeepsItsSecrets(t *testing.T) {
	f, device := newCastFixture(t)
	f.Home = f.With("BEAM_LOG_DEBUG=1")
	var stderr strings.Builder
	run := func(args ...string) {
		t.Helper()
		r := f.cast(args...)
		stderr.WriteString(r.Err)
		if r.Code != 0 {
			t.Fatalf("cast %v: exit %d, %q", args, r.Code, r.Err)
		}
	}
	film := f.mediaFilm(nil, object{"srt": mediaSRT})
	run("play", film)
	f.until(object{"state": "playing", "title": "film.mp4"})
	loads := deviceLoads(device)
	if len(loads) != 1 {
		t.Fatalf("loads %v", loads)
	}
	media := obj(obj(loads[0])["media"])
	content := text(media["contentId"])
	tracks := list(media["tracks"])
	if len(tracks) != 1 {
		t.Fatalf("subtitle tracks %v", tracks)
	}
	subs := text(obj(tracks[0])["trackContentId"])
	address, err := url.Parse(content)
	if err != nil || address.Hostname() == "" {
		t.Fatalf("contentId %q: %v", content, err)
	}
	token := mediaToken(t, address.Path)
	run("stop")
	f.until(object{"state": "stopped"})

	// a YouTube link: its id goes to the device's YouTube app, and nowhere else
	f.setPlan(youtubePlan())
	run("play", youtubeLink)
	f.untilFor(120*time.Second, object{"state": "playing", "title": "A song"})
	video := strings.TrimPrefix(youtubeLink, "https://www.youtube.com/watch?v=")
	run("status")
	run("stop")

	beamLog, daemonLog := f.beamText(), f.daemonLog()
	if !strings.Contains(beamLog, " DEBUG ") {
		t.Fatalf("no DEBUG lines in beam.log, so this checks nothing:\n%s", beamLog)
	}
	secrets := map[string]string{"token": token, "subtitle address": subs, "video id": video}
	// The TV's own address is logged on purpose ("switching to the TV at ..."); with one
	// loopback address the media server is on it too, and only its port is the server's
	if address.Hostname() != device.Host() {
		secrets["media server's address"] = address.Hostname()
	} else {
		secrets["media server's address"] = address.Host
	}
	for name, log := range map[string]string{"beam.log": beamLog, "daemon.log": daemonLog, "stderr": stderr.String()} {
		for what, secret := range secrets {
			if strings.Contains(log, secret) {
				t.Errorf("%s has the %s %q:\n%s", name, what, secret, log)
			}
		}
	}
}
