//go:build linux || darwin

package caster

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
)

func musicProbe(format, codec string) object {
	return mediaInfo(format, "", codec)
}

func TestMusicDirectDLNA(t *testing.T) {
	for _, tc := range []struct {
		name, format, codec, mime string
		cover                     bool
	}{
		{"song.mp3", "mp3", "mp3", "audio/mpeg", true},
		{"song.m4a", mediaMP4, "aac", "audio/mp4", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			probe := musicProbe(tc.format, tc.codec)
			if tc.cover {
				probe = mediaMore(probe, object{"index": 0, "codec_type": "video", "codec_name": "mjpeg",
					"disposition": object{"attached_pic": 1}})
			}
			data := []byte("music file bytes")
			song := f.video(tc.name, data, probe)
			f.File("Videos/song.srt", mediaSRT, 0o600)
			f.beamCast(song).Want(0, "", "")
			st := f.until(object{"state": "playing"})
			mediaEqual(t, st["mode"], "direct")
			mediaEqual(t, st["subtitles"], false)
			metadata := f.metadata()
			if !strings.Contains(metadata, "<upnp:class>object.item.audioItem</upnp:class>") ||
				!strings.Contains(metadata, "http-get:*:"+tc.mime+":") || !strings.Contains(metadata, tc.name) {
				t.Fatal("audio DIDL metadata missing media class, MIME or title")
			}
			code, headers, got := f.get(f.mediaPath(), "Range", "bytes=0-4")
			mediaEqual(t, code, 206)
			mediaEqual(t, headers.Get("Content-Type"), tc.mime)
			mediaEqual(t, got, data[:5])
			mediaEqual(t, f.conversions(), [][]string(nil))
			f.Until("DLNA receiver fetched the song", func() bool {
				return slices.ContainsFunc(f.tv.State().Fetches, func(fetch simkit.Fetch) bool {
					return fetch.Done && fetch.Bytes == int64(len(data))
				})
			})
		})
	}
}

func TestMusicFolderQueue(t *testing.T) {
	f := newFixture(t)
	f.clockStands()
	first := f.video("album/track2.mp3", nil, musicProbe("mp3", "mp3"))
	last := f.video("album/track10.M4A", nil, musicProbe(mediaMP4, "aac"))
	f.video("album/.hidden.mp3", nil, nil)
	f.video("album/notes.txt", nil, nil)
	f.video("album/subdir/extra.mp3", nil, nil)
	f.beamCast(filepath.Dir(first)).Want(0, "", "")
	st := f.until(object{"state": "playing", "title": filepath.Base(first)})
	mediaEqual(t, len(list(st["queue"])), 2)
	mediaEqual(t, obj(list(st["queue"])[1])["src"], last)
	f.beamCast("pause").Want(0, "", "")
	f.until(object{"state": "paused"})
	f.Until("the TV received Pause", func() bool { return slices.Contains(f.actions(), "Pause") })
	f.beamCast("resume").Want(0, "", "")
	f.until(object{"state": "playing"})
	f.beamCast("seek", "30").Want(0, "", "")
	f.Until("the TV received Seek", func() bool { return slices.Contains(f.actions(), "Seek") })
	f.until(object{"position": 30})
	f.beamCast("next").Want(0, "", "")
	f.until(object{"state": "playing", "title": filepath.Base(last), "index": 1})
	if !strings.HasSuffix(f.tv.State().URI, "/track10.M4A") {
		t.Fatal("receiver did not receive the next song")
	}
	f.beamCast("prev").Want(0, "", "")
	f.until(object{"state": "playing", "title": filepath.Base(first), "index": 0})
	f.beamCast("play", "--folder", last).Want(0, "", "")
	f.until(object{"state": "playing", "title": filepath.Base(last), "index": 1})
}

func TestMusicRefusesMissingOrVideoStream(t *testing.T) {
	for _, tc := range []struct {
		name string
		info object
	}{
		{"empty", musicProbe("mp3", "")},
		{"picture", mediaInfo("mp3", "mjpeg", "")},
		{"video", mediaInfo("mp3", "h264", "mp3")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.beamCast(f.video("bad.mp3", nil, tc.info)).Want(0, "", "")
			st := f.until(object{"state": func(v any) bool { return v == "error" || v == "playing" }})
			mediaEqual(t, st["state"], "error")
			if !strings.Contains(st["message"].(string), "audio-only") {
				t.Fatalf("missing refusal: %v", st)
			}
			if slices.Contains(f.actions(), "SetAVTransportURI") {
				t.Fatal("invalid music reached the receiver")
			}
		})
	}
}

func TestOggVideoStillPlays(t *testing.T) {
	f := newFixture(t)
	f.beamCast(f.video("old-film.ogg", nil, mediaInfo("ogg", "theora", "vorbis"))).Want(0, "", "")
	st := f.until(object{"state": func(v any) bool { return v == "playing" || v == "error" }})
	mediaEqual(t, st["state"], "playing")
	mediaEqual(t, st["mode"], "stream")
	_, headers, _ := f.head(f.mediaPath())
	mediaEqual(t, headers.Get("Content-Type"), "video/x-matroska")
}

func TestMusicCastAudioContent(t *testing.T) {
	f, sim := newCastFixture(t)
	song := f.video("song.m4a", []byte("music"), musicProbe(mediaMP4, "aac"))
	f.beamCast(song).Want(0, "", "")
	st := f.until(object{"state": "playing"})
	mediaEqual(t, st["mode"], "direct")
	media := castMedia(t, sim)
	mediaEqual(t, media["contentType"], "audio/mp4")
	mediaEqual(t, obj(media["metadata"])["title"], "song.m4a")
	code, headers, got := f.mediaRequest(mediaPath(t, mediaString(t, media["contentId"])), sim.Host(), "GET", 0)
	mediaEqual(t, code, 200)
	mediaEqual(t, headers.Get("Content-Type"), "audio/mp4")
	mediaEqual(t, got, []byte("music"))
}

func TestMusicAudioConversion(t *testing.T) {
	for _, tc := range []struct {
		name, format, codec string
		args                []string
	}{
		{"flac.flac", "flac", "flac", nil},
		{"raw.aac", "aac", "aac", nil},
		{"audio.ogg", "ogg", "vorbis", nil},
		{"forced.mp3", "mp3", "mp3", []string{"--transcode"}},
		{"wrong.mp3", "flac", "flac", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			song := f.video(tc.name, nil, musicProbe(tc.format, tc.codec))
			f.beamCast(append(append([]string{"play"}, tc.args...), song)...).Want(0, "", "")
			st := f.until(object{"state": "playing"})
			mediaEqual(t, st["mode"], "stream")
			path := f.mediaPath()
			if !strings.Contains(path, "/audio.mp3?") {
				t.Fatal("stream path does not name an audio MP3")
			}
			if !strings.Contains(f.metadata(), "object.item.audioItem") {
				t.Fatal("converted media did not have the audio item class")
			}
			code, headers, got := f.get(path)
			mediaEqual(t, code, 200)
			mediaEqual(t, headers.Get("Content-Type"), "audio/mpeg")
			mediaEqual(t, len(got), streamBytes)
			args := f.conversion(0)
			want := []string{"-map", "0:a:0", "-vn", "-c:a", "libmp3lame", "-b:a", "320k", "-ar", "48000", "-ac", "2", "-f", "mp3", "pipe:1"}
			if len(args) < len(want) {
				t.Fatalf("incomplete conversion args: %v", args)
			}
			mediaEqual(t, args[len(args)-len(want):], want)
		})
	}
}

func TestMusicConvertedSeek(t *testing.T) {
	f := newFixture(t)
	f.clockStands()
	f.beamCast(f.video("song.flac", nil, musicProbe("flac", "flac"))).Want(0, "", "")
	f.until(object{"state": "playing", "mode": "stream"})
	f.beamCast("seek", "30").Want(0, "", "")
	f.Until("TV receives audio stream at 30 seconds", func() bool {
		return strings.Contains(f.mediaPath(), "/audio.mp3?t=30&")
	})
	code, headers, _ := f.get(f.mediaPath())
	mediaEqual(t, code, 200)
	mediaEqual(t, headers.Get("Content-Type"), "audio/mpeg")
	f.Until("audio conversion starts at 30 seconds", func() bool {
		return slices.ContainsFunc(f.conversions(), func(args []string) bool {
			i := slices.Index(args, "-ss")
			return i >= 0 && i+1 < len(args) && args[i+1] == "30.0"
		})
	})
}

// Real generated media confirms the exact bytes the Cast receiver can fetch
// are audio only, including conversion of a FLAC source.
func TestMusicRealCastFLAC(t *testing.T) {
	f, sim := newCastFixture(t)
	f.realMediaTools("ffmpeg", "ffprobe")
	dir := t.TempDir()
	song := filepath.Join(dir, "song.flac")
	cmd := f.mediaCommand("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=d=2", "-c:a", "flac", song)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("generate FLAC: %v %s", err, out)
	}
	f.beamCast(song).Want(0, "", "")
	st := f.until(object{"state": "playing"})
	mediaEqual(t, st["mode"], "stream")
	media := castMedia(t, sim)
	mediaEqual(t, media["contentType"], "audio/mpeg")
	code, headers, got := f.mediaRequest(mediaPath(t, mediaString(t, media["contentId"])), sim.Host(), "GET", 0)
	mediaEqual(t, code, 200)
	mediaEqual(t, headers.Get("Content-Type"), "audio/mpeg")
	path := filepath.Join(dir, "served.mp3")
	must(t, os.WriteFile(path, got, 0o600))
	probe, err := f.mediaCommand("ffprobe", "-v", "error", "-show_entries", "stream=codec_name,codec_type", "-of", "json", path).Output()
	must(t, err)
	var info object
	must(t, json.Unmarshal(probe, &info))
	mediaEqual(t, info["streams"], []object{{"codec_name": "mp3", "codec_type": "audio"}})
}

// Embedded picture disposition must come from real ffprobe, not just a
// hand-built JSON fixture. The receiver gets the original, cover included.
func TestMusicRealDLNADirect(t *testing.T) {
	for _, tc := range []struct {
		name, mime string
		args       []string
	}{
		{"cover.mp3", "audio/mpeg", []string{"-f", "lavfi", "-i", "color=c=red:s=64x64:d=0.1",
			"-map", "0:a", "-map", "1:v", "-c:a", "libmp3lame", "-c:v", "mjpeg", "-frames:v", "1", "-disposition:v", "attached_pic"}},
		{"song.m4a", "audio/mp4", []string{"-c:a", "aac"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.realMediaTools("ffmpeg", "ffprobe")
			path := filepath.Join(t.TempDir(), tc.name)
			args := append([]string{"-v", "error", "-f", "lavfi", "-i", "sine=d=2"}, tc.args...)
			out, err := f.mediaCommand("ffmpeg", append(args, path)...).CombinedOutput()
			if err != nil {
				t.Fatalf("generate music: %v %s", err, out)
			}
			f.beamCast(path).Want(0, "", "")
			st := f.until(object{"state": func(v any) bool { return v == "playing" || v == "error" }})
			mediaEqual(t, st["state"], "playing")
			mediaEqual(t, st["mode"], "direct")
			code, headers, got := f.get(f.mediaPath())
			mediaEqual(t, code, 200)
			mediaEqual(t, headers.Get("Content-Type"), tc.mime)
			mediaEqual(t, got, mediaFileBytes(t, path))
		})
	}
}

// Several TVs get the music as sound too, converted once for those that share a stream.
func TestMusicOnSeveralTVs(t *testing.T) {
	f := newFixture(t, "living", "bedroom")
	f.ok("play", f.video("song.flac", nil, musicProbe("flac", "flac")), "--all")
	tvs := f.groupStates(object{"living": "playing", "bedroom": "playing"})
	equal(t, []any{tvs["living"]["mode"], tvs["bedroom"]["mode"]}, []any{"stream", "stream"})
	if !strings.Contains(f.metadata(), "object.item.audioItem") || !strings.Contains(f.metadata(), "http-get:*:audio/mpeg:") {
		t.Errorf("the last TV was told %s", f.metadata())
	}
	for name, tv := range f.tvs {
		if uri := tv.State().URI; !strings.Contains(uri, "/audio.mp3?") {
			t.Errorf("%s was given %q", name, uri)
		}
		f.Within(45*time.Second, name+" to have the song", func() bool {
			return slices.ContainsFunc(tv.State().Fetches, func(got simkit.Fetch) bool { return got.Done && got.Bytes == streamBytes })
		})
	}
	mediaEqual(t, len(f.conversions()), 1)
}
