//go:build linux || darwin

package caster

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/textproto"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

func (f *fixture) mediaFilm(probe object, sides object) string {
	f.t.Helper()
	if probe == nil {
		probe = mediaDefault()
	}
	film := f.video("film.mp4", nil, probe)
	for ext, v := range sides {
		must(f.t, os.WriteFile(f.Path("Videos", "film."+strings.ReplaceAll(ext, "_", ".")), []byte(mediaString(f.t, v)), 0o600))
	}
	return film
}

func (f *fixture) subs() (int, []byte) {
	code, _, b := f.get("/subs/" + mediaToken(f.t, f.mediaPath()) + "/subtitles.srt")
	return code, b
}

func TestMediaSubtitlesSidecar(t *testing.T) {
	f := newFixture(t)
	mediaPlay(f, object{"subtitles": true}, f.mediaFilm(nil, object{"srt": mediaSRT}))
	path := f.mediaPath()
	token := mediaToken(t, path)
	_, h, _ := f.head(path, "Host", "tv.example:1")
	mediaEqual(t, h.Get("CaptionInfo.sec"), "http://tv.example:1/subs/"+token+"/subtitles.srt")
	p := "/subs/" + token + "/subtitles.srt"
	code, h, b := f.get(p)
	mediaEqual(t, code, 200)
	mediaEqual(t, h.Get("Content-Type"), "text/srt")
	mediaEqual(t, string(b), mediaSRT)
	mediaEqual(t, len(f.toolRuns("ffmpeg")), 0)
	code, h, b = f.head(p)
	mediaEqual(t, code, 200)
	mediaEqual(t, h.Get("Content-Length"), fmt.Sprint(len(mediaSRT)))
	mediaEqual(t, len(b), 0)
}

func TestMediaSubtitlesAsWebVTT(t *testing.T) {
	f := newFixture(t)
	f.play(f.mediaFilm(nil, object{"srt": "\ufeff" + strings.ReplaceAll(mediaSRT, "\n", "\r\n")}))
	code, h, b := f.get("/subs/" + mediaToken(t, f.mediaPath()) + "/subtitles.vtt")
	mediaEqual(t, code, 200)
	mediaEqual(t, h.Get("Content-Type"), "text/vtt")
	_, cors := h[http.CanonicalHeaderKey("Access-Control-Allow-Origin")]
	mediaEqual(t, cors, false)
	want := "WEBVTT\n\n" + strings.NewReplacer("01,000 -->", "01.000 -->", "02,500", "02.500", "40,000", "40.000", "45,000", "45.000").Replace(mediaSRT)
	mediaEqual(t, string(b), want)
}

func TestMediaSubtitlesShortestName(t *testing.T) {
	f := newFixture(t)
	f.setPlan(object{"subs": "made by ffmpeg"})
	film := f.mediaFilm(nil, object{"en_srt": "english", "ass": "ass"})
	f.play(film)
	runs := f.toolRuns("ffmpeg")
	mediaEqual(t, len(runs), 1)
	args := mediaArgs(t, runs[0])
	mediaEqual(t, args[:len(args)-1], []string{"-v", "error", "-y", "-i", f.Path("Videos", "film.ass")})
	_, b := f.subs()
	mediaEqual(t, string(b), "made by ffmpeg")
	f.setPlan(object{"subs": ""})
	f.play(film)
	f.Until("the other subtitles", func() bool { _, b := f.subs(); return string(b) == "english" })
}

func TestMediaSubtitlesEmbedded(t *testing.T) {
	f := newFixture(t)
	f.setPlan(object{"subs": "from the video"})
	probe := mediaMore(mediaInfo(mediaMKV, "h264", "aac"),
		object{"index": 2, "codec_type": "subtitle", "codec_name": "hdmv_pgs_subtitle", "disposition": object{"default": 1}},
		object{"index": 3, "codec_type": "subtitle", "codec_name": "subrip", "disposition": object{"default": 0}},
		object{"index": 4, "codec_type": "subtitle", "codec_name": "ass", "disposition": object{"default": 1}})
	film := f.mediaFilm(probe, nil)
	mediaPlay(f, object{"subtitles": true}, film)
	runs := f.toolRuns("ffmpeg")
	mediaEqual(t, len(runs), 1)
	args := mediaArgs(t, runs[0])
	mediaEqual(t, args[:len(args)-1], []string{"-v", "error", "-y", "-i", film, "-map", "0:4", "-f", "srt"})
	_, b := f.subs()
	mediaEqual(t, string(b), "from the video")
}

func TestMediaSubtitlesNone(t *testing.T) {
	f := newFixture(t)
	mediaPlay(f, object{"subtitles": false}, f.mediaFilm(mediaMore(mediaDefault(), object{"index": 2, "codec_type": "subtitle", "codec_name": "dvd_subtitle"}), nil))
	code, _ := f.subs()
	mediaEqual(t, code, 404)
	_, h, _ := f.head(f.mediaPath())
	_, captions := h[http.CanonicalHeaderKey("CaptionInfo.sec")]
	mediaEqual(t, captions, false)
	film := f.mediaFilm(mediaMore(mediaDefault(), object{"index": 2, "codec_type": "subtitle", "codec_name": "subrip"}), nil)
	mediaPlay(f, object{"subtitles": false}, film)
	must(t, os.WriteFile(f.Path("Videos", "film.srt"), []byte(mediaSRT), 0o600))
	mediaPlay(f, object{"subtitles": false}, film, "--no-subs")
}

func TestMediaSubtitlesStartWithConvertedVideo(t *testing.T) {
	f := newFixture(t)
	mediaPlay(f, object{"mode": "stream"}, f.mediaFilm(mediaInfo(mediaAVI, "mpeg4", "aac"), object{"srt": mediaSRT}))
	f.ok("seek", "101")
	f.until(object{"state": "playing", "position": func(v any) bool { return num(v) >= 101 }})
	path := f.mediaPath()
	token := mediaToken(t, path)
	want := "/subs/" + token + "/t101/subtitles.srt"
	_, h, _ := f.head(path, "Host", "h")
	mediaEqual(t, h.Get("CaptionInfo.sec"), "http://h"+want)
	_, _, b := f.get(want)
	mediaEqual(t, string(b), "2\n00:00:00,000 --> 00:00:04,000\nLater\n")
	_, _, b = f.get(strings.ReplaceAll(want, ".srt", ".vtt"))
	mediaEqual(t, string(b), "WEBVTT\n\n2\n00:00:00.000 --> 00:00:04.000\nLater\n")
	_, _, b = f.get("/subs/" + token + "/subtitles.srt")
	mediaEqual(t, string(b), mediaSRT)
}

func (f *fixture) startStream(plan object, args ...string) string {
	f.t.Helper()
	if plan == nil {
		plan = object{}
	}
	f.setPlan(object{"stream": plan})
	film := f.video("a.avi", nil, mediaInfo(mediaAVI, "mpeg4", "aac"))
	n := len(f.conversions())
	mediaPlay(f, object{"mode": "stream"}, append([]string{film}, args...)...)
	f.conversion(n)
	return film
}

func (f *fixture) fetched() {
	f.Until("the TV to have it", func() bool {
		for _, fetch := range f.tv.State().Fetches {
			if fetch.Done {
				return true
			}
		}
		return false
	})
}

func TestMediaStreamWhatTVGets(t *testing.T) {
	f := newFixture(t)
	film := f.startStream(nil)
	f.fetched()
	fetches := f.tv.State().Fetches
	mediaEqual(t, len(fetches), 1)
	mediaEqual(t, fetches[0].Status, 200)
	mediaEqual(t, fetches[0].Bytes, streamBytes)
	runs := f.conversions()
	mediaEqual(t, len(runs), 1)
	mediaEqual(t, runs[0], slices.Concat([]string{"-hide_banner", "-loglevel", "error", "-nostdin", "-i", film, "-map", "0:v:0", "-map", "0:a:0?"}, onCPU, copyAudio, matroska))
	// The stream is close-delimited and TVs require an explicit Connection
	// header. A normal Go HTTP client consumes it into Response.Close, so
	// read this one answer from the socket and check the actual header.
	c := f.mediaConn(f.mediaSource())
	_, err := io.WriteString(c, "GET "+f.mediaPath()+" HTTP/1.1\r\nHost: x\r\n\r\n")
	must(t, err)
	r := bufio.NewReader(c)
	lines := textproto.NewReader(r)
	status, err := lines.ReadLine()
	must(t, err)
	if !strings.HasPrefix(status, "HTTP/1.1 200") {
		t.Fatal(status)
	}
	h, err := lines.ReadMIMEHeader()
	must(t, err)
	b, err := io.ReadAll(r)
	must(t, err)
	var want bytes.Buffer
	must(t, writeStream(&want, streamBytes))
	mediaEqual(t, b, want.Bytes())
	mediaEqual(t, mediaHeaderMap(http.Header(h)), map[string]string{"content-type": "video/x-matroska", "connection": "close", "transfermode.dlna.org": "Streaming", "contentfeatures.dlna.org": "DLNA.ORG_OP=00;" + mediaFlags})
}

func TestMediaStreamHeadConvertsNothing(t *testing.T) {
	f := newFixture(t)
	f.startStream(nil)
	c := f.mediaConn(f.mediaSource())
	_, err := io.WriteString(c, "HEAD "+f.mediaPath()+" HTTP/1.1\r\nHost: x\r\n\r\n")
	must(t, err)
	b, err := io.ReadAll(c)
	must(t, err)
	head, body, found := bytes.Cut(b, []byte("\r\n\r\n"))
	if !found || !bytes.HasPrefix(head, []byte("HTTP/1.1 200")) || len(body) != 0 {
		t.Fatalf("HEAD response %q", b)
	}
	mediaEqual(t, len(f.conversions()), 1)
}

func TestMediaStreamAddressStartsAt(t *testing.T) {
	f := newFixture(t)
	f.startStream(nil)
	f.get("/stream/" + mediaToken(t, f.mediaPath()) + "/video.mkv?t=90")
	runs := f.conversions()
	run := runs[len(runs)-1]
	i := slices.Index(run, "-ss")
	if i < 0 || i+3 > len(run) {
		t.Fatalf("missing seek in %q", run)
	}
	mediaEqual(t, run[i:i+3], []string{"-ss", "90.0", "-i"})
}

func (f *fixture) ffmpegPIDs() []int {
	var pids []int
	for _, r := range f.toolRuns("ffmpeg") {
		pids = append(pids, num(r["pid"]))
	}
	return pids
}

func TestMediaStreamEncoderEndsWithVideo(t *testing.T) {
	f := newFixture(t)
	f.startStream(object{"hold": true})
	for _, step := range []struct {
		name string
		do   func()
	}{
		{"seek", func() { f.ok("seek", "100") }},
		{"another video", func() { f.startStream(object{"hold": true}) }},
		{"stop", func() { f.ok("stop") }}} {
		pids := f.ffmpegPIDs()
		n := len(pids)
		pid := pids[n-1]
		if !alive(pid) {
			t.Fatalf("ffmpeg wasn't running before %s", step.name)
		}
		step.do()
		f.Until("ffmpeg to end with "+step.name, func() bool { return !alive(pid) })
		if step.name != "stop" {
			f.Until("the next conversion", func() bool { return len(f.ffmpegPIDs()) > n })
		}
	}
	f.startStream(object{"hold": true})
	pids := f.ffmpegPIDs()
	if !alive(pids[len(pids)-1]) {
		t.Fatal("conversion isn't running")
	}
	f.ok("quit")
	f.Until("all ffmpeg processes to end with service", func() bool {
		for _, pid := range f.ffmpegPIDs() {
			if alive(pid) {
				return false
			}
		}
		return true
	})
}

func TestMediaStreamEncoderEndsOnReceiverHangup(t *testing.T) {
	f := newFixture(t)
	f.startStream(object{"bytes": 64 << 20})
	n := len(f.conversions())
	c := f.mediaConn(f.mediaSource())
	_, err := io.WriteString(c, "GET "+f.mediaPath()+" HTTP/1.1\r\nHost: x\r\n\r\n")
	must(t, err)
	b := make([]byte, 1000)
	if read, err := c.Read(b); read == 0 {
		t.Fatal(err)
	}
	var pid int
	f.Until("its conversion", func() bool {
		runs := f.toolRuns("ffmpeg")
		if len(runs) <= n {
			return false
		}
		pid = num(runs[n]["pid"])
		return true
	})
	c.Close()
	f.Until("ffmpeg to end", func() bool { return !alive(pid) })
}

func TestMediaStreamEncoderFailureLog(t *testing.T) {
	f := newFixture(t)
	f.startStream(object{"fails": []string{"matroska"}})
	f.Until("the log line", func() bool { return strings.Contains(f.daemonLog(), "ffmpeg: the encoder said no") })
}

func newEncoderFixture(t *testing.T) *fixture {
	nodes, _ := os.ReadDir("/dev/dri")
	for _, n := range nodes {
		if strings.HasPrefix(n.Name(), "renderD") {
			return newFixture(t)
		}
	}
	// Optional even under strict contracts: test the host path only if it exists,
	// using fake encoder trials, never asking the real hardware to encode.
	t.Skip("no graphics card here for the caster to find (/dev/dri)")
	return nil
}

func (f *fixture) encodeWith(encoders, fails []string, v, pix, hwenc string) [][]string {
	f.setPlan(object{"encoders": encoders, "stream": object{"fails": fails}})
	film := f.video("a.avi", nil, mediaInfo(mediaAVI, v, "aac", mediaPixmap(pix)))
	f.With("CAST_HWENC="+hwenc).Run("cast", "play", film).Did("", "")
	f.until(object{"state": "playing", "mode": "stream"})
	f.fetched()
	return f.conversions()
}

func conversionSegment(t *testing.T, run []string, first, last string) []string {
	t.Helper()
	i, j := slices.Index(run, first), slices.Index(run, last)
	if i < 0 || j <= i {
		t.Fatalf("%q lacks %s to %s", run, first, last)
	}
	return run[i:j]
}

func TestMediaEncoderTenBits(t *testing.T) {
	f := newEncoderFixture(t)
	runs := f.encodeWith([]string{"hevc_vaapi"}, nil, "av1", "yuv420p10le", "vaapi")
	mediaEqual(t, len(runs), 1)
	mediaEqual(t, conversionSegment(t, runs[0], "-vf", "-c:a"), []string{"-vf", "scale='min(3840,iw)':-2,format=p010,hwupload", "-c:v", "hevc_vaapi", "-profile:v", "main10", "-qp", "20"})
}

func TestMediaEncoderH264(t *testing.T) {
	f := newEncoderFixture(t)
	runs := f.encodeWith([]string{"h264_vaapi"}, nil, "mpeg4", "yuv420p", "vaapi")
	mediaEqual(t, len(runs), 1)
	mediaEqual(t, conversionSegment(t, runs[0], "-vf", "-c:a"), []string{"-vf", "scale='min(1920,iw)':-2,format=nv12,hwupload", "-c:v", "h264_vaapi", "-profile:v", "high", "-qp", "20"})
}

func TestMediaEncoderNoneWorks(t *testing.T) {
	f := newEncoderFixture(t)
	runs := f.encodeWith(nil, nil, "mpeg4", "yuv420p", "auto")
	mediaEqual(t, len(runs), 1)
	mediaEqual(t, conversionSegment(t, runs[0], "-c:v", "-c:a"), onCPU)
}

func TestMediaEncoderFallback(t *testing.T) {
	f := newEncoderFixture(t)
	runs := f.encodeWith([]string{"hevc_vaapi"}, []string{"hevc_vaapi"}, "mpeg4", "yuv420p", "vaapi")
	mediaEqual(t, len(runs), 2)
	var codecs []string
	for _, run := range runs {
		i := slices.Index(run, "-c:v")
		if i < 0 || i+1 >= len(run) {
			t.Fatalf("no encoder in %q", run)
		}
		codecs = append(codecs, run[i+1])
	}
	mediaEqual(t, codecs, []string{"hevc_vaapi", "libx264"})
	if slices.Contains(runs[1], "-vaapi_device") {
		t.Fatal("CPU fallback used VAAPI device")
	}
	fetches := f.tv.State().Fetches
	mediaEqual(t, len(fetches), 1)
	mediaEqual(t, fetches[0].Bytes, streamBytes)
}

func afterArg(t *testing.T, run []string, arg string) []string {
	t.Helper()
	i := slices.Index(run, arg)
	if i < 0 {
		t.Fatalf("missing %s in %q", arg, run)
	}
	return run[i+1:]
}

func TestMediaDLNAFormatMatrix(t *testing.T) {
	f := newFixture(t)
	for i, probe := range []object{
		mediaDefault(),
		mediaInfo(mediaMP4, "hevc", "aac", mediaPixmap("yuv420p10le")),
		mediaInfo(mediaMKV, "vp9", "opus"),
		mediaInfo(mediaTS, "h264", "ac3"),
		mediaInfo(mediaMP4, "h264", ""),
		mediaInfo(mediaMP4, "h264", "mp2"),
		mediaInfo(mediaMP4, "h264", "aac", mediaSize(7680, 4320)),
		mediaInfo(mediaMKV, "h264", "vorbis"),
	} {
		name := fmt.Sprintf("d%d.mkv", i)
		mediaPlay(f, object{"title": name, "mode": "direct"}, f.video(name, nil, probe))
	}
	mediaEqual(t, len(f.conversions()), 0)
	for i, c := range []struct {
		probe object
		v, a  []string
	}{
		{mediaInfo(mediaAVI, "h264", "aac"), copyVideo, copyAudio}, {mediaInfo(mediaMP4, "h264", "dts"), copyVideo, aacAudio},
		{mediaInfo(mediaMKV, "av1", "opus"), onCPU, aacAudio}, {mediaInfo(mediaMKV, "vp9", "flac"), onCPU, aacAudio},
		{mediaInfo(mediaMP4, "h264", "aac", mediaPixmap("yuv420p10le")), onCPU, copyAudio},
		{mediaInfo(mediaAVI, "hevc", "eac3", mediaPixmap("yuv420p10le")), copyVideo, copyAudio}, {mediaInfo(mediaMKV, "mpeg2video", ""), onCPU, aacAudio}} {
		name := fmt.Sprintf("c%d.mkv", i)
		mediaPlay(f, object{"title": name, "mode": "stream"}, f.video(name, nil, c.probe))
		run := f.conversion(i)
		mediaEqual(t, afterArg(t, run, "0:a:0?"), slices.Concat(c.v, c.a, matroska))
	}
}

func TestMediaConvertsHDRBeforeServingTheVideo(t *testing.T) {
	f := newFixture(t)
	info := mediaInfo(mediaMKV, "hevc", "aac", mediaPixmap("yuv420p10le"), func(v object) { v["color_transfer"] = "smpte2084" })
	mediaPlay(f, object{"mode": "direct"}, f.video("direct.mkv", nil, info))
	mediaEqual(t, len(f.conversions()), 0)
	f.setPlan(object{"filters": []string{"zscale", "tonemap"}})
	mediaPlay(f, object{"mode": "stream"}, f.video("converted.mkv", nil, info), "--transcode")
	args := f.conversion(0)
	graph := afterArg(t, args, "-vf")[0]
	if !strings.Contains(graph, "tonemap=") || afterArg(t, args, "-color_trc")[0] != "bt709" {
		t.Fatalf("caster served an unmapped stream: %q", args)
	}
}

func TestMediaMissingToneMappingStopsBeforeLoadingTheTV(t *testing.T) {
	f := newFixture(t)
	hdr := mediaInfo(mediaMKV, "hevc", "aac", mediaPixmap("yuv420p10le"), func(v object) { v["color_transfer"] = "arib-std-b67" })
	file := f.video("hlg.mkv", nil, hdr)
	f.setPlan(object{"filters": []string{"zscale", "tonemap_opencl"}})
	f.ok("play", file, "--transcode")
	f.Until("the plan to fail before a TV load", func() bool {
		state := f.status()
		if state["state"] == "playing" || len(f.actions()) != 0 {
			t.Fatalf("sent unsupported conversion to the TV: %v", f.actions())
		}
		if state["state"] != "error" {
			return false
		}
		msg, _ := state["message"].(string)
		if !strings.Contains(msg, "zscale") || !strings.Contains(msg, "tonemap") || !strings.Contains(msg, "SDR") {
			t.Fatalf("no usable advice: %q", msg)
		}
		return true
	})
}

func TestMediaDLNAExplicitTranscode(t *testing.T) {
	f := newFixture(t)
	mediaPlay(f, object{"mode": "stream"}, f.video("a.mp4", nil, nil), "--transcode")
	mediaEqual(t, afterArg(t, f.conversion(0), "0:a:0?"), slices.Concat(onCPU, aacAudio, matroska))
}

func castMedia(t *testing.T, sim *contract.Sim) object {
	t.Helper()
	var st object
	sim.State(&st)
	loads := list(st["loads"])
	if len(loads) == 0 {
		t.Fatalf("no loads: %#v", st)
	}
	return obj(obj(loads[len(loads)-1])["media"])
}

func castConversion(f *fixture, sim *contract.Sim, name string, probe object) []string {
	mediaPlay(f, object{"title": name, "mode": "stream"}, f.video(name, nil, probe))
	n := len(f.conversions())
	link := mediaString(f.t, castMedia(f.t, sim)["contentId"])
	code, h, b := f.mediaRequest(mediaPath(f.t, link), sim.Host(), "GET", 0)
	mediaEqual(f.t, code, 200)
	mediaEqual(f.t, h.Get("Content-Type"), "video/mp4")
	mediaEqual(f.t, len(b), streamBytes)
	return afterArg(f.t, f.conversion(n), "0:a:0?")
}

func TestMediaCastFormatMatrix(t *testing.T) {
	f, sim := newCastFixture(t)
	for _, c := range []struct {
		name  string
		probe object
	}{
		{"a.mp4", mediaDefault()},
		{"b.m4v", mediaInfo(mediaMP4, "h264", "mp3")},
		{"c.mov", mediaDefault()},
		{"d.webm", mediaInfo(mediaMKV, "vp9", "opus")},
		{"e.webm", mediaInfo(mediaMKV, "vp8", "vorbis")},
		{"f.mp4", mediaInfo(mediaMP4, "h264", "", mediaPixmap("yuvj420p"))}} {
		mediaPlay(f, object{"title": c.name, "mode": "direct"}, f.video(c.name, nil, c.probe))
		mime := "video/mp4"
		if strings.HasSuffix(c.name, "webm") {
			mime = "video/webm"
		}
		mediaEqual(t, castMedia(t, sim)["contentType"], mime)
	}
	small := mediaX264(mediaInto(1920, 1080))
	for _, c := range []struct {
		name  string
		probe object
		v, a  []string
	}{
		{"g.mkv", mediaInfo(mediaMKV, "h264", "aac"), copyVideo, copyAudio}, {"h.mp4", mediaInfo(mediaMP4, "h264", "ac3"), copyVideo, aacAudio},
		{"i.mp4", mediaInfo(mediaMP4, "hevc", "aac"), small, copyAudio}, {"j.mp4", mediaInfo(mediaMP4, "h264", "aac", mediaPixmap("yuv422p")), small, copyAudio},
		{"k.mp4", mediaInfo(mediaMKV, "h264", "aac"), copyVideo, copyAudio}} {
		mediaEqual(t, castConversion(f, sim, c.name, c.probe), slices.Concat(c.v, c.a, fragments))
	}
}

func TestMediaCastModelLimits(t *testing.T) {
	f, sim := newCastFixture(t)
	uhd := mediaInfo(mediaMP4, "h264", "aac", mediaSize(3840, 2160))
	hd60 := mediaInfo(mediaMP4, "h264", "aac", mediaSize(1280, 720), mediaFPS("60/1"))
	for _, c := range []struct {
		model string
		probe object
		scale string
	}{
		{"Google Nest Hub", mediaInfo(mediaMP4, "h264", "aac", mediaSize(1920, 1080)), mediaInto(1280, 720)},
		{"Chromecast HD", uhd, mediaInto(1920, 1080)}, {"Google Nest Hub Max", hd60, mediaInto(1280, 720) + ",fps=30"}} {
		f.end()
		sim.Set(object{"model": c.model})
		mediaEqual(t, castConversion(f, sim, "a.mp4", c.probe), slices.Concat(mediaX264(c.scale), copyAudio, fragments))
	}
	for _, c := range []struct {
		model string
		probe object
	}{{"Chromecast Ultra", uhd}, {"Chromecast", uhd}, {"Google Nest Hub", hd60}, {"Google Nest Hub Max", mediaInfo(mediaMP4, "h264", "aac", mediaFPS("30000/1001"))}} {
		f.end()
		sim.Set(object{"model": c.model})
		mediaPlay(f, object{"mode": "direct"}, f.video("a.mp4", nil, c.probe))
	}
}

func TestMediaCastRefusedHighResolution(t *testing.T) {
	f, sim := newCastFixture(t)
	sim.Set(object{"model": "Chromecast", "refuse_load": true})
	f.ok("play", f.video("a.mp4", nil, mediaInfo(mediaMP4, "h264", "aac", mediaSize(3840, 2160))))
	f.until(object{"mode": "stream", "state": func(v any) bool { return slices.Contains([]string{"error", "starting", "playing"}, text(v)) }})
	var st object
	sim.State(&st)
	loads := list(st["loads"])
	if len(loads) < 2 {
		t.Fatalf("missing loads: %#v", loads)
	}
	for i, want := range []string{"file", "stream"} {
		link := text(obj(obj(loads[i])["media"])["contentId"])
		parts := strings.Split(link, "/")
		if len(parts) < 4 {
			t.Fatalf("bad link %s", link)
		}
		mediaEqual(t, parts[3], want)
	}
}

func TestMediaCastWebVTT(t *testing.T) {
	f, sim := newCastFixture(t)
	film := f.video("a.mp4", nil, nil)
	must(t, os.WriteFile(strings.TrimSuffix(film, filepath.Ext(film))+".srt", []byte(mediaSRT), 0o600))
	f.play(film)
	tracks := list(castMedia(t, sim)["tracks"])
	mediaEqual(t, len(tracks), 1)
	link := mediaString(t, obj(tracks[0])["trackContentId"])
	code, h, b := f.mediaRequest(mediaPath(t, link), sim.Host(), "GET", 0)
	mediaEqual(t, code, 200)
	mediaEqual(t, h.Get("Content-Type"), "text/vtt")
	if !bytes.HasPrefix(b, []byte("WEBVTT\n\n")) {
		t.Fatalf("bad WebVTT: %q", b)
	}
}

func TestMediaSubtitleOffsetAndRecent(t *testing.T) {
	f := newFixture(t)
	f.beamCast("recent", "enable").Want(0, "", "")
	film := f.mediaFilm(mediaInfo(mediaAVI, "mpeg4", "aac"), object{"srt": mediaSRT})
	f.play(film)
	before := f.mediaPath()
	actions := f.actions()
	f.beamCast("sub-offset", "+0.5").Want(0, "Subtitle offset +0.500 s. This player cannot replace captions live. To apply now, run rimokon cast stop, then rimokon cast resume. This keeps your place from 30 s in until the last minute.\n", "")
	mediaEqual(t, f.mediaPath(), before)
	mediaEqual(t, f.actions(), actions)
	_, beforeSubs := f.subs()
	mediaEqual(t, string(beforeSubs), mediaSRT)
	f.ok("seek", "101")
	f.until(object{"state": "playing", "subtitle_offset_pending": false})
	token := mediaToken(t, f.mediaPath())
	_, _, b := f.get("/subs/" + token + "/t101/subtitles.srt")
	mediaEqual(t, string(b), "2\n00:00:00,000 --> 00:00:04,500\nLater\n")
	r := f.beamCast("recent", "--json")
	r.Want(0, r.Out, "")
	if strings.Count(r.Out, `"played_at"`) != 1 || !strings.Contains(r.Out, `"device":"living"`) || strings.Contains(r.Out, film) {
		t.Fatal("recent list missing confirmed play, repeated after seek, or exposed source")
	}
	f.beamCast("recent", "disable", "--purge").Want(0, "", "")
	f.beamCast("recent", "--json").Want(0, "{\"enabled\":false,\"items\":[]}\n", "")
}

func TestMediaSubtitleOffsetStopResume(t *testing.T) {
	for _, mode := range []string{"direct", "converted"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t)
			var probe object
			if mode == "converted" {
				probe = aviProbe()
			}
			const cue = "1\n00:03:20,000 --> 00:03:24,000\nAfter the break\n"
			film := f.mediaFilm(probe, object{"srt": cue})
			f.play(film)
			f.ok("seek", "120")
			f.until(object{"state": "playing", "position": func(v any) bool { return num(v) >= 120 }})
			reply := f.beamCast("sub-offset", "+0.5")
			reply.Did(reply.Out, "")
			f.until(object{"subtitle_offset_pending": true})
			old := f.mediaPath()
			f.beamCast("stop").Want(0, "", "")
			saved := obj(f.saved("positions.json")[film])["pos"]
			if !inRange(saved, 120, 150) {
				t.Fatalf("stopped at %v, expected about two minutes", saved)
			}
			f.beamCast("resume").Did("", "")
			f.until(object{"state": "playing", "resumed_from": saved, "subtitle_offset_pending": false, "subtitle_offset_ms": 500})
			uri := f.mediaPath()
			if uri == old {
				t.Fatal("TV still has the original media")
			}
			start := 0
			if mode == "converted" {
				start = num(saved)
				if !strings.Contains(uri, fmt.Sprintf("?t=%d&", start)) {
					t.Fatal("conversion did not start at the saved position")
				}
			} else if !inRange(f.tv.State().Position, num(saved), num(saved)+15) {
				t.Fatalf("TV position %v, saved %v", f.tv.State().Position, saved)
			}
			// Follow the actual caption link advertised on the TV's new media URL.
			_, h, _ := f.head(uri)
			captions := h.Get("CaptionInfo.sec")
			if captions == "" {
				t.Fatal("TV was not offered captions")
			}
			code, _, body := f.get(mediaPath(t, captions))
			mediaEqual(t, code, 200)
			at := func(s int) string { return fmt.Sprintf("00:%02d:%02d,500", s/60, s%60) }
			mediaEqual(t, string(body), "1\n"+at(200-start)+" --> "+at(204-start)+"\nAfter the break\n")
			if !strings.Contains(reply.Out, "rimokon cast stop") || !strings.Contains(reply.Out, "rimokon cast resume") {
				t.Error("pending offset response does not say how to reload at the saved position")
			}
		})
	}
}
