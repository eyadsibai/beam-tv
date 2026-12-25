//go:build linux || darwin

package caster

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

var mp3Out = []string{"-c:a", "libmp3lame", "-b:a", "320k", "-ar", "48000", "-ac", "2", "-f", "mp3", "pipe:1"}

// onlySound checks a conversion's end: the first sound, no picture, as MP3.
func onlySound(t *testing.T, args []string) {
	t.Helper()
	want := slices.Concat([]string{"-map", "0:a:0", "-vn"}, mp3Out)
	if len(args) < len(want) || !slices.Equal(args[len(args)-len(want):], want) {
		t.Fatalf("not only the sound: %q", args)
	}
}

// soundLink plays the sound of the link, with yt-dlp's answer as in playLink.
func (f *mediaLinks) soundLink(path string, changes object, more ...string) object {
	f.t.Helper()
	plan := object{"title": "A song", "duration": 100, "vcodec": "none", "acodec": "mp4a.40.2", "url": f.web.URL + path + "?token=" + mediaSecret}
	for k, v := range changes {
		plan[k] = v
	}
	f.setPlan(object{"link": plan})
	f.Input(f.link+"\n").Run("cast", append([]string{"play", "--audio", "--stdin"}, more...)...).Want(0, "", "")
	return f.until(object{"state": func(v any) bool { return v == "playing" || v == "error" }})
}

// radio is a station's endless stream: it says no length.
func radio(t *testing.T) *httptest.Server {
	gone := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		w.WriteHeader(200)
		w.Write([]byte("music without an end"))
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-gone:
		}
	}))
	t.Cleanup(func() { close(gone); s.Close() })
	return s
}

func TestSoundOfALink(t *testing.T) {
	f := newMediaLinks(t)
	f.clockStands()
	f.web.put("/sound.m4a", mediaPage{kind: "audio/mp4", data: []byte("sound")})
	st := f.soundLink("/sound.m4a", nil)
	mediaEqual(t, []any{st["state"], st["mode"], st["title"], st["duration"], st["kind"], st["live"]}, []any{"playing", "stream", "A song", 100, "url", nil})
	runs := f.toolRuns("yt-dlp")
	mediaEqual(t, len(runs), 1)
	args := mediaArgs(t, runs[0])
	mediaEqual(t, args[slices.Index(args, "-f")+1], "ba[acodec^=mp4a]/ba/b")
	run := f.conversion(0)
	onlySound(t, run)
	if link := run[slices.Index(run, "-i")+1]; !strings.HasPrefix(link, "http://127.0.0.1:") || !strings.Contains(link, "/relay/") {
		t.Fatalf("ffmpeg reads %q, not the relay", link)
	}
	if !strings.Contains(f.metadata(), "object.item.audioItem") || !strings.Contains(f.mediaPath(), "/audio.mp3?") {
		t.Fatalf("the TV was told %q", f.metadata())
	}
	f.beamCast("seek", "30").Want(0, "", "")
	f.Until("the sound from 30 seconds", func() bool { return strings.Contains(f.mediaPath(), "/audio.mp3?t=30&") })
	mediaNoSecret(t, f.daemonLog()+f.beamText(), mediaSecret)

	// Asked for again without --audio, it's the video
	f.playLink("/media.mp4", object{"vcodec": "avc1.64"})
	if !strings.Contains(f.metadata(), "videoItem") {
		t.Errorf("the video came as %q", f.metadata())
	}
}

// A video whose sound isn't offered by itself comes whole, and only its sound goes on.
func TestSoundOfALinkWithAPicture(t *testing.T) {
	f := newMediaLinks(t)
	st := f.soundLink("/media.mp4", object{"vcodec": "avc1.64"})
	mediaEqual(t, st["state"], "playing")
	onlySound(t, f.conversion(0))
}

func TestSoundOfALinkWithNone(t *testing.T) {
	f := newMediaLinks(t)
	st := f.soundLink("/media.mp4", object{"vcodec": "avc1.64", "acodec": "none"})
	mediaEqual(t, []any{st["state"], st["message"]}, []any{"error", "there's no sound at the link"})
}

// A station says no length: it's live, isn't jumped in, and leaves no place behind.
func TestSoundOfARadioStation(t *testing.T) {
	f := newMediaLinks(t)
	f.link = radio(t).URL + "/listen?token=" + mediaSecret
	f.setPlan(object{"stream": object{"hold": true}})
	st := f.soundLink("", object{"title": "Radio", "duration": nil, "acodec": nil, "url": f.link})
	mediaEqual(t, []any{st["state"], st["live"], st["duration"]}, []any{"playing", true, 0})
	f.fails("a live stream can't be jumped in", "seek", "+30")
	if out := f.beamCast("status").Out; !strings.HasPrefix(out, "playing  live\n") {
		t.Errorf("status says %q", out)
	}
	if args := f.conversion(0); slices.Contains(args, "-ss") || len(f.conversions()) != 1 {
		t.Errorf("the station was started over: %q", f.conversions())
	}
	f.ok("stop")
	f.beamCast("history").Want(0, "Nothing has been cast yet.\n", "")
}

// One that its page calls live is, whatever the server says.
func TestSoundOfALiveVideo(t *testing.T) {
	f := newMediaLinks(t)
	mediaEqual(t, f.soundLink("/media.mp4", object{"is_live": true, "duration": nil})["live"], true)
	f.fails("a live stream can't be jumped in", "seek", "50")
}

// A file whose length nobody told isn't live: its server says how big it is.
func TestSoundOfALinkOfUnknownLength(t *testing.T) {
	f := newMediaLinks(t)
	st := f.soundLink("/media.mp4", object{"duration": nil})
	mediaEqual(t, []any{st["state"], st["live"]}, []any{"playing", nil})
}

// A Cast device's YouTube app would show the picture.
func TestSoundOfAYouTubeVideoOnACastDevice(t *testing.T) {
	f, sim := newCastFixture(t)
	f.setPlan(object{"link": object{"title": "A song", "duration": 1000, "vcodec": "none", "acodec": "mp4a", "url": "https://www.youtube.com/v.m4a"}})
	f.beamCast("--audio", youtubeLink).Want(0, "", "")
	mediaEqual(t, f.until(object{"state": "playing"})["mode"], "stream")
	mediaEqual(t, castMedia(t, sim)["contentType"], "audio/mpeg")
}

func TestSoundOfAVideoFile(t *testing.T) {
	f := newFixture(t)
	film := f.mediaFilm(nil, object{"srt": mediaSRT})
	f.beamCast("--audio", film).Want(0, "", "")
	st := f.until(object{"state": "playing"})
	mediaEqual(t, []any{st["mode"], st["subtitles"], st["duration"]}, []any{"stream", false, 600})
	onlySound(t, f.conversion(0))
	// Its place in the queue's file says so too, for the next service
	mediaEqual(t, obj(list(f.saved("queue.json")["items"])[0])["audio"], true)

	silent := f.video("silent.mp4", nil, mediaInfo(mediaMP4, "h264", ""))
	f.beamCast("--audio", silent).Want(0, "", "")
	mediaEqual(t, f.until(object{"state": "error"})["message"], "there's no sound in silent.mp4")

	// Music goes as it does without the option
	f.beamCast("--audio", f.video("song.mp3", nil, musicProbe("mp3", "mp3"))).Want(0, "", "")
	mediaEqual(t, f.until(object{"state": "playing"})["mode"], "direct")
}

// What the computer plays, from its sound system's monitor of whichever output it uses.
func TestSoundOfThisComputer(t *testing.T) {
	f := newFixture(t)
	if runtime.GOOS == "darwin" {
		f.cast("play", "--audio", "desktop").Want(1, "", "cast: "+macSound+"\n")
		return
	}
	f.setPlan(object{"stream": object{"hold": true}})
	f.beamCast("--audio", "desktop").Want(0, "", "")
	st := f.until(object{"state": "playing"})
	mediaEqual(t, []any{st["title"], st["kind"], st["mode"], st["live"], st["duration"]}, []any{"This computer's sound", "desktop", "stream", true, 0})
	run := f.conversion(0)
	onlySound(t, run)
	mediaEqual(t, run[:len(run)-len(mp3Out)-3], []string{"-hide_banner", "-loglevel", "error", "-nostdin", "-f", "pulse", "-name", "Rimokon", "-i", "@DEFAULT_MONITOR@", "-flush_packets", "1"})
	if !strings.Contains(f.metadata(), "object.item.audioItem") {
		t.Errorf("the TV was told %q", f.metadata())
	}
	f.fails("a live stream can't be jumped in", "seek", "10")
	f.ok("pause")
	f.until(object{"state": "paused"})
	f.ok("resume")
	f.until(object{"state": "playing"})
	f.ok("stop")
	f.until(object{"state": "stopped"})
	f.beamCast("history").Want(0, "Nothing has been cast yet.\n", "")

	// The next service has it in its queue still
	f.ok("quit")
	mediaEqual(t, obj(list(f.saved("queue.json")["items"])[0])["kind"], "desktop")
	f.ok("resume")
	mediaEqual(t, f.until(object{"state": "playing"})["kind"], "desktop")
}

const macSound = "this computer's sound can't be cast from a Mac yet; play the music's file or link instead"

// It's over when the sound system goes away, and not an error; one that was never there is.
func TestSoundOfThisComputerEnds(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("refused on a Mac")
	}
	f := newFixture(t)
	f.setPlan(object{"stream": object{"breaks": true}})
	f.ok("play", "--audio", "desktop")
	f.until(object{"state": "playing"})
	f.tv.Ends(0)
	mediaEqual(t, f.until(object{"state": "idle"})["message"], "Finished")

	f.setPlan(object{"stream": object{"bytes": 0, "breaks": true}})
	f.ok("play", "--audio", "desktop")
	mediaEqual(t, f.until(object{"state": "error"})["message"], "can't get this computer's sound: is PipeWire or PulseAudio running?")
}

func TestSoundOfThisComputerNeedsFFmpegsPulse(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("refused on a Mac")
	}
	f := newFixture(t)
	f.setPlan(object{"no_pulse": true})
	f.fails("this computer's ffmpeg can't take in its sound; install one with PulseAudio input", "play", "--audio", "desktop")

}

func TestSoundOfThisComputerOnSeveralTVs(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("refused on a Mac")
	}
	f := newFixture(t, "living", "bedroom")
	f.setPlan(object{"stream": object{"hold": true}})
	f.ok("play", "--audio", "desktop", "--all")
	f.groupStates(object{"living": "playing", "bedroom": "playing"})
	mediaEqual(t, len(f.conversions()), 1)
	mediaEqual(t, f.status()["live"], true)
	f.fails("a live stream can't be jumped in", "seek", "10")
	f.ok("stop")
	f.beamCast("history").Want(0, "Nothing has been cast yet.\n", "")
}

func TestSoundOfWhatIsntThere(t *testing.T) {
	f := newFixture(t)
	f.fails("no such file: desktop", "play", "desktop") // it's the option that makes it the computer's
	if p := f.saved("queue.json"); len(p) != 0 {
		t.Errorf("queued: %v", p)
	}
}

// The real ffmpeg takes the sound out of a video at a link, through the relay.
func TestSoundOfALinkWithRealFFmpeg(t *testing.T) {
	f := newMediaLinks(t)
	f.realMediaTools("ffmpeg", "ffprobe")
	film := f.makeMedia(t.TempDir(), "film.mp4", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-movflags", "+faststart")
	f.web.put("/film.mp4", mediaPage{kind: "video/mp4", data: mediaFileBytes(t, film)})
	mediaEqual(t, f.soundLink("/film.mp4", object{"vcodec": "avc1.64", "duration": 2})["state"], "playing")
	var got []byte
	f.Within(45*time.Second, "the whole sound", func() bool {
		_, _, got = f.get(f.mediaPath())
		return len(got) > 0
	})
	path := filepath.Join(t.TempDir(), "served.mp3")
	must(t, os.WriteFile(path, got, 0o600))
	probe, err := f.mediaCommand("ffprobe", "-v", "error", "-show_entries", "stream=codec_name,codec_type", "-of", "json", path).Output()
	must(t, err)
	var info object
	must(t, json.Unmarshal(probe, &info))
	mediaEqual(t, info["streams"], []object{{"codec_name": "mp3", "codec_type": "audio"}})
}

func TestSoundOfALibrarysVideo(t *testing.T) {
	f := newMediaLibrary(t)
	st := f.play("--audio", "library:jf:m1")
	mediaEqual(t, []any{st["title"], st["mode"], st["resumed_from"], st["subtitles"]}, []any{"Arrival (2016)", "stream", 600, false})
	onlySound(t, f.conversion(0))
}
