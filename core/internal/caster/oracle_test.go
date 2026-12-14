package caster

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

// What Go decides is compared with what the Python `cast` does, on a wide table of videos. Its
// answers are in testdata/golden.json: every one of the small tables, and of the big one a
// sample and a checksum of the whole. So they stay once `cast` is gone. While it's here, a test
// checks that they're still its answers. BEAM_GOLDEN=write writes them anew: the Python's while
// it's here, and then Go's own, so that a change made on purpose shows in the file's diff. The
// file says whose they are.

type answers = map[string][]json.RawMessage

type obj = map[string]any

// videoCase is a video and the TV it's for.
type videoCase struct {
	Info      obj        `json:"info"`
	Ext       string     `json:"ext"`
	Cast      bool       `json:"cast"`
	Model     string     `json:"model"`
	Kind      string     `json:"kind"`
	HD        bool       `json:"hd"` // it was sent as it is before, and the device couldn't play it
	Transcode bool       `json:"transcode"`
	Encoder   *[3]string `json:"encoder"` // kind, name, device
}

type linkCase struct {
	URL string `json:"url"`
	videoCase
	Code int    `json:"code"`
	Out  string `json:"out"`
	Err  string `json:"err"`
}

var encoders = []*[3]string{nil, {"vaapi", "hevc_vaapi", "/dev/dri/renderD129"}, {"vaapi", "h264_vaapi", "/dev/dri/renderD128"},
	{"nvenc", "hevc_nvenc", ""}, {"nvenc", "h264_nvenc", ""}, {"videotoolbox", "hevc_videotoolbox", ""}, {"videotoolbox", "h264_videotoolbox", ""}}

func stream(kind, codec string, more obj) obj {
	o := obj{"codec_type": kind}
	if codec != "" {
		o["codec_name"] = codec
	}
	maps.Copy(o, more)
	return o
}

func infoWith(format string, streams ...obj) obj {
	return obj{"format": obj{"format_name": format, "duration": "600.040000"}, "streams": append([]obj{}, streams...)}
}

// videoCases is the table: every picture on every TV with every encoder, then every sound
// track, container and odd answer of ffprobe's on a few.
func videoCases() []videoCase {
	const mov, mkv = "mov,mp4,m4a,3gp,3g2,mj2", "matroska,webm"
	tvs := []videoCase{{}, {Cast: true, Kind: "chromecast", Model: "Chromecast"}, {Cast: true, Kind: "chromecast", Model: "Chromecast HD"},
		{Cast: true, Kind: "chromecast", Model: "Google Nest Hub Max"}, {Cast: true, Kind: "androidtv", Model: "BRAVIA 4K", HD: true}}
	var out []videoCase
	add := func(c videoCase, info obj, ext string, enc *[3]string, transcode bool) {
		c.Info, c.Ext, c.Encoder, c.Transcode = info, ext, enc, transcode
		out = append(out, c)
	}
	for _, codec := range []string{"h264", "hevc", "vp9", "vp8", "av1", "mpeg2video", ""} {
		// 8-bit, HDR10 and Dolby Vision (both 10-bit), 12-bit, 4:2:2, and the card's own names
		for _, pix := range []string{"", "yuv420p", "yuvj420p", "nv12", "yuv420p10le", "p010le", "yuv420p12le", "yuv422p", "yuv444p10le"} {
			for _, size := range [][2]int{{0, 0}, {720, 576}, {1920, 1080}, {3840, 2160}, {1080, 1920}, {1922, 800}} {
				for _, rate := range []string{"24000/1001", "60000/1001"} {
					if rate == "60000/1001" && size[0] > 0 && size[0] < 1920 {
						continue
					}
					for _, enc := range encoders {
						for _, tv := range tvs {
							v := obj{"index": 0, "avg_frame_rate": rate, "r_frame_rate": rate}
							if pix != "" {
								v["pix_fmt"] = pix
							}
							if size[0] != 0 {
								v["width"], v["height"] = size[0], size[1]
							}
							ext, format := ".mp4", mov
							if codec == "vp9" || codec == "vp8" {
								ext, format = ".webm", mkv
							}
							add(tv, infoWith(format, stream("video", codec, v), stream("audio", "aac", nil)), ext, enc, false)
						}
					}
				}
			}
		}
	}
	hd := obj{"width": 1920, "height": 1080, "pix_fmt": "yuv420p"}
	for _, tv := range tvs {
		for _, transcode := range []bool{false, true} {
			for _, f := range [][2]string{{".mp4", mov}, {".MP4", mov}, {".m4v", mov}, {".mov", mov}, {".mkv", mkv}, {".webm", mkv}, {".mp4", mkv},
				{".webm", mov}, {".ts", "mpegts"}, {".avi", "avi"}, {".flv", "flv"}, {"", mov}, {".mp4", ""}} {
				for _, sound := range []string{"aac", "ac3", "eac3", "mp3", "mp2", "opus", "vorbis", "dts", "truehd", "flac", "pcm_s16le", ""} {
					for _, codec := range []string{"h264", "vp9"} {
						add(tv, infoWith(f[1], stream("video", codec, hd), stream("audio", sound, nil)), f[0], encoders[1], transcode)
					}
				}
				add(tv, infoWith(f[1], stream("video", "h264", hd)), f[0], nil, transcode) // silent
			}
			for _, odd := range []obj{
				{}, {"streams": []obj{}}, {"format": obj{}}, infoWith(mov), infoWith(mov, stream("audio", "aac", nil)),
				infoWith(mov, stream("audio", "dts", nil), stream("audio", "aac", nil), stream("video", "h264", hd)), // the first track counts
				infoWith(mov, stream("video", "mjpeg", hd), stream("video", "h264", hd)),
				infoWith(mov, stream("subtitle", "subrip", nil), stream("video", "h264", hd), stream("data", "bin_data", nil)),
			} {
				add(tv, odd, ".mp4", encoders[3], transcode)
			}
			for _, v := range []obj{
				{"avg_frame_rate": "0/0", "r_frame_rate": "30000/1001"}, {"avg_frame_rate": "0/0", "r_frame_rate": "90000/1"},
				{"avg_frame_rate": "30/1"}, {"avg_frame_rate": "61/2"}, {"avg_frame_rate": "x/1", "r_frame_rate": "60"}, {"avg_frame_rate": ""},
				{"width": 1280, "height": 721}, {"width": 1281, "height": 720}, {"width": 1920, "height": 1081}, {"width": nil, "height": 2160},
				{"width": "3840", "height": "2160"}, {"width": "wide", "height": 2160},
			} {
				add(tv, infoWith(mov, stream("video", "h264", v), stream("audio", "aac", nil)), ".mp4", encoders[4], transcode)
			}
		}
	}
	return out
}

func ytdlp(o obj) string {
	b, _ := json.Marshal(o)
	return string(b) + "\n"
}

func linkCases() []linkCase {
	headers := obj{"User-Agent": "Mozilla/5.0", "Referer": "https://example.com/"}
	v := func(codec string, more obj) obj {
		o := obj{"url": "https://cdn.example/v", "vcodec": codec, "acodec": "none", "width": 1920, "height": 1080, "fps": 25, "http_headers": headers}
		maps.Copy(o, more)
		return o
	}
	sound := func(codec string) obj {
		return obj{"url": "https://cdn.example/a", "vcodec": "none", "acodec": codec}
	}
	two := func(a, b obj) string {
		return ytdlp(obj{"title": "A talk", "duration": 61, "http_headers": obj{"X-All": "1"}, "requested_formats": []obj{a, b}})
	}
	var out []linkCase
	answers := []string{
		two(v("avc1.64002a", nil), sound("mp4a.40.2")), two(v("vp09.00.50.08", obj{"width": 3840, "height": 2160, "fps": 59.94}), sound("opus")),
		two(v("avc1.64002a", obj{"width": 2560, "height": 1440, "fps": 60}), sound("mp3")), two(v("av01.0.08M.10", nil), sound("ec-3")),
		two(v("avc1", obj{"width": nil, "height": nil, "fps": nil}), sound("none")), two(v("hevc", nil), sound("ac3")),
		ytdlp(obj{"title": "One file", "duration": 12.5, "url": "https://cdn.example/one.mp4?token=s", "vcodec": "avc1.4d401f", "acodec": "mp4a.40.2", "width": 640, "height": 360}),
		ytdlp(obj{"title": "", "url": "https://cdn.example/live.m3u8", "is_live": true, "vcodec": "avc1.4d401f", "acodec": "mp4a.40.2"}),
		ytdlp(obj{"title": nil, "duration": nil, "url": "https://cdn.example/x", "vcodec": nil, "acodec": nil}),
		ytdlp(obj{"title": "Sound", "url": "https://cdn.example/x", "vcodec": "none", "acodec": "opus", "requested_formats": []obj{}}),
		"[warning] something\n" + ytdlp(obj{"title": "Last line", "url": "https://cdn.example/x", "duration": 0}),
	}
	for _, a := range answers {
		for _, tv := range []videoCase{{}, {Transcode: true}, {Cast: true, Kind: "chromecast", Model: "Nest Hub Max"}, {Cast: true, Kind: "androidtv"}} {
			for _, enc := range encoders[:2] {
				tv.Encoder = enc
				out = append(out, linkCase{URL: "https://example.com/watch/some%20talk/?key=s#x", videoCase: tv, Out: a})
			}
		}
	}
	for _, e := range []string{"", "ERROR: [generic] Unable to download https://example.com/v?token=abc: HTTP Error 404\n",
		"WARNING: first\nERROR: Unsupported URL: https://example.com/\n", "ERROR: " + strings.Repeat("é", 300)} {
		out = append(out, linkCase{URL: "https://example.com/v", Code: 1, Err: e})
	}
	return append(out, linkCase{URL: "https://example.com/a\nhttps://example.com/b"}, linkCase{URL: "https://example.com/a\rhttps://example.com/b"})
}

// libraryCase is a video on a Jellyfin or Plex server, with the address a TV would fetch it at.
type libraryCase struct {
	videoCase
	MIME  string `json:"mime"`
	TVURL string `json:"tv_url"`
}

func libraryCases() []libraryCase {
	const mov, mkv = "mov,mp4,m4a,3gp,3g2,mj2", "matroska,webm"
	sd := obj{"width": 1280, "height": 720, "pix_fmt": "yuv420p"}
	uhd := obj{"width": 3840, "height": 2160, "pix_fmt": "yuv420p"}
	fast := obj{"width": 1920, "height": 1080, "pix_fmt": "yuv420p", "avg_frame_rate": "60/1"}
	files := []libraryCase{
		{videoCase{Info: infoWith(mov, stream("video", "h264", sd), stream("audio", "aac", nil)), Ext: ".mp4"}, "video/mp4", ""},
		{videoCase{Info: infoWith(mov, stream("video", "h264", uhd), stream("audio", "aac", nil)), Ext: ".mp4"}, "video/mp4", ""},
		{videoCase{Info: infoWith(mov, stream("video", "h264", fast), stream("audio", "ac3", nil)), Ext: ".mov"}, "video/quicktime", ""},
		{videoCase{Info: infoWith(mkv, stream("video", "hevc", uhd), stream("audio", "eac3", nil)), Ext: ".mkv"}, "video/x-matroska", ""},
		{videoCase{Info: infoWith(mkv, stream("video", "vp9", sd), stream("audio", "opus", nil)), Ext: ".webm"}, "video/webm", ""},
		{videoCase{Info: infoWith(mov, stream("video", "h264", sd)), Ext: ""}, "video/unheard-of", ""},
		{videoCase{Info: obj{}, Ext: ".mp4"}, "video/mp4", ""}, // the server doesn't say what it is
	}
	var out []libraryCase
	for _, f := range files {
		for _, at := range []string{"http://192.0.2.5:8096/v?ApiKey=s", "http://127.0.0.1:8096/v", "http://localhost:32400/v", "https://nas.example/v"} {
			for _, tv := range []videoCase{{}, {Transcode: true}, {Cast: true, Kind: "chromecast", Model: "Chromecast"},
				{Cast: true, Kind: "chromecast", Model: "Nest Hub"}, {Cast: true, Kind: "androidtv", HD: true}} {
				tv.Info, tv.Ext, tv.Encoder = f.Info, f.Ext, encoders[1]
				out = append(out, libraryCase{tv, f.MIME, at})
			}
		}
	}
	return out
}

// broadcastCase is a video for the TVs of a broadcast that take one format (Cast, or not).
type broadcastCase struct {
	videoCase
	TVs  [][3]string `json:"tvs"`  // how each is cast to, its kind and its model
	Link bool        `json:"link"` // and not a file
	Live bool        `json:"live"`
	At   int         `json:"at"` // where it starts
}

func broadcastCases() []broadcastCase {
	const mov = "mov,mp4,m4a,3gp,3g2,mj2"
	size := func(w, h int, rate string) obj {
		return obj{"width": w, "height": h, "pix_fmt": "yuv420p", "avg_frame_rate": rate}
	}
	lg, hd := [3]string{"dlna", "lg", ""}, [3]string{"chromecast", "chromecast", "Chromecast HD"}
	uhd, hub := [3]string{"chromecast", "androidtv", "BRAVIA 4K"}, [3]string{"chromecast", "chromecast", "Google Nest Hub"}
	hubMax := [3]string{"chromecast", "chromecast", "Google Nest Hub Max"}
	unknown := [3]string{"chromecast", "chromecast", "Chromecast"}
	var out []broadcastCase
	for _, info := range []obj{
		infoWith(mov, stream("video", "h264", size(1280, 720, "25/1")), stream("audio", "aac", nil)),
		infoWith(mov, stream("video", "h264", size(1920, 1080, "60/1")), stream("audio", "ac3", nil)),
		infoWith(mov, stream("video", "hevc", size(3840, 2160, "24/1")), stream("audio", "eac3", nil)),
		infoWith(mov, stream("video", "h264", size(3840, 2160, "30/1")), stream("audio", "mp3", nil)),
	} {
		for _, tvs := range [][][3]string{{lg, hub}, {lg, uhd}, {uhd, hd}, {hd, uhd}, {uhd, hub, unknown}, {unknown}, {hd, hub}, {hub, hd}, {hubMax}, {uhd, hubMax}} {
			for _, cast := range []bool{false, true} {
				for _, from := range []broadcastCase{{At: 0}, {At: 90}, {At: 90, Link: true}, {At: 90, Link: true, Live: true}} {
					from.videoCase = videoCase{Info: info, Ext: ".mp4", Cast: cast, Encoder: encoders[1], Transcode: from.At == 0 && len(tvs) == 1}
					from.TVs = tvs
					out = append(out, from)
				}
			}
		}
	}
	return out
}

type shiftCase struct {
	Text string  `json:"text"`
	By   float64 `json:"by"`
}

const srt = "1\r\n00:00:01,000 --> 00:00:04,500\r\nHello, at 10:30:00,5 of them\r\n\r\n2\r\n00:01:29,900 --> 00:01:31,005\r\n<i>Over it</i>\r\ntwo lines\r\n\r\n\r\n3\r\n01:00:00,000 --> 01:00:02,1\r\nLater\r\n"
const vtt = "WEBVTT - a title\n\nSTYLE\n::cue { color: red }\n\nNOTE no --> cue here\n\nid\n01:29.500 --> 01:32.000 line:90% align:start\nShort times\n\n100:00:00.000 --> 100:00:01.000\nLong ones\n"

var texts = []string{"", srt, vtt, "\ufeff" + srt, "\ufeff" + vtt, strings.ReplaceAll(srt, "\r\n", "\r"), "\n\n " + vtt, "no cues", "1\n--> \nbroken\n\n2\n00:00:05,000 -->\nhalf\n"}

// positionCase is a positions file, and what's done to it: remember or forget, and look.
type positionCase struct {
	File string   `json:"file"`
	Do   [][4]any `json:"do"`
}

func positionCases() []positionCase {
	full := py.NewObject()
	for i := range 1000 {
		full.Set(fmt.Sprintf("/v/%d.mkv", i), py.NewObject().Set("pos", 100).Set("dur", 600).Set("t", 5000-i%7))
	}
	return []positionCase{
		{"", [][4]any{{"look", "/v/a.mkv", 0, 0}, {"remember", "/v/a.mkv", 29.9, 600.04}, {"remember", "/v/a.mkv", 30.0, 600.04}, {"remember", "/v/a.mkv", 539.9, 600.04},
			{"remember", "/v/a.mkv", 540.2, 600}, {"remember", "/v/\u00e9 \U0001f4fa.mkv", 90, 0}, {"forget", "/v/a.mkv", 0, 0}, {"forget", "/v/never.mkv", 0, 0},
			{"remember", "library:jf:12", 90, 600}, {"forget", "library:jf:12", 0, 0}, {"remember", "https://example.com/v?t=s", 90, 600}}},
		{"not JSON", [][4]any{{"remember", "/v/a.mkv", 90, 600}}},
		{`{"/v/old.mkv": {"pos": 90, "dur": 600, "t": 1, "more": [1.50, null]}, "/v/float.mkv": {"pos": 95.5}, "/v/none.mkv": {}}`, [][4]any{
			{"look", "/v/old.mkv", 0, 0}, {"look", "/v/none.mkv", 0, 0}, {"remember", "/v/a.mkv", 90, 600}, {"remember", "/v/old.mkv", 91, 600}}},
		{py.Dumps(full, true), [][4]any{{"remember", "/v/new.mkv", 90, 600}, {"remember", "/v/3.mkv", 90, 600}, {"remember", "/v/newer.mkv", 90, 600}}},
	}
}

func oracleCases() map[string]any {
	var shifts []shiftCase
	for _, t := range texts {
		for _, by := range []float64{-1, 0, 1, 90.5, 91.0049, 3599.9995, 400000} {
			shifts = append(shifts, shiftCase{t, by})
		}
	}
	type tv struct {
		Model string `json:"model"`
		Kind  string `json:"kind"`
	}
	var targets []tv
	for _, m := range []string{"", "Chromecast", "Chromecast HD", "Chromecast Ultra", "Google TV Streamer", "Google Home Hub", "Google Nest Hub", "Google Nest Hub Max", "BRAVIA 4K VH2", "CHROMECAST HD"} {
		for _, k := range []string{"", "chromecast", "androidtv"} {
			targets = append(targets, tv{m, k})
		}
	}
	return map[string]any{
		"positions": positionCases(),
		"videos":    videoCases(), "links": linkCases(), "library": libraryCases(), "broadcasts": broadcastCases(), "targets": targets, "shifts": shifts, "vtt": texts,
		"titles": []string{"", "https://Example.com/a/b/?t=s", "https://user:pw@example.com:8443/v", "http://[x/", "https://example.com", "https://",
			"https://example.com/" + strings.Repeat("é", 60), "https://[::1]:80/x/", "https://example.com/" + strings.Repeat("a ", 60), "nonsense"},
		"reach": []string{"http://192.0.2.5:8096/v", "https://192.0.2.5/v", "http://localhost/v", "http://LOCALHOST./v", "http://a.localhost/v", "http://localhost.localdomain/",
			"http://127.1.2.3/v", "http://[::1]/v", "http://[::ffff:127.0.0.1]/", "http://nas.lan/v", "http://nas/v", "http:///v", "ftp://nas/v", "", "http://127.1/v"},
		"urls": []string{"", "http://x", "HTTPS://x", " http://x", "ftp://x", "/v/http://x", "http:/x"},
		"exts": []string{"a.mkv", "a.MKV", ".mkv", "a.mkv.txt", "a", "a.b.webm", "/v.mp4/x", "a.mpeg", "a.jpg"},
		"orders": [][]string{{"e10.mkv", "e2.mkv", "E1.mkv", "e02b.mkv"}, {"2.mkv", "10.mkv", "1.mkv", "a.mkv"}, {"Show S2E1", "Show S1E12", "Show S1E3", "show s1e"},
			{"99999999999999999999998", "99999999999999999999999", "5"}, {"é2", "É10", "e3"}, {"x1", "x1a", "x"}},
	}
}

const castScript = "../../../.local/bin/cast"

// castIsHere says whether the Python cast is still in Beam.
func castIsHere() bool {
	_, err := os.Stat(castScript)
	return err == nil
}

// python are the Python cast's answers, or a skip when it, or python3, isn't here.
func python(t *testing.T, cases map[string]any) answers {
	t.Helper()
	if !castIsHere() {
		t.Skip("the Python cast is gone")
	}
	exe, err := exec.LookPath("python3")
	if err != nil && rewrite() {
		t.Fatal("no python3 to ask what the Python cast answers")
	} else if err != nil {
		t.Skip("no python3 to compare with")
	}
	script, _ := filepath.Abs(castScript)
	home := t.TempDir()
	if err := os.Chmod(home, 0o700); err != nil {
		t.Fatal(err)
	}
	in, err := json.Marshal(cases)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-I", "-B", "testdata/oracle.py", script)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "XDG_RUNTIME_DIR=" + home, "XDG_CONFIG_HOME=" + home,
		"XDG_STATE_HOME=" + home, "TMPDIR=" + home, "BEAM_NO_DISCOVERY=1", "CAST_HWENC=off", "LC_ALL=C.UTF-8"}
	cmd.Stdin, cmd.Stderr = strings.NewReader(string(in)), os.Stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("python3: %v", err)
	}
	var a answers
	if err := json.Unmarshal(out, &a); err != nil {
		t.Fatal(err)
	}
	return a
}

// canonical is an answer written one way, whoever wrote it.
func canonical(t *testing.T, v any) string {
	t.Helper()
	if raw, ok := v.(json.RawMessage); ok {
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatal(err)
		}
	}
	b, err := json.Marshal(v) // a map's keys in order
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const goldenFile = "testdata/golden.json"

// rewrite is asked in a test, not before them: go test then knows not to answer from its cache.
func rewrite() bool { return os.Getenv("BEAM_GOLDEN") == "write" }

// golden is the file: each small table's answers; of the videos, one in sampleEvery, and the
// SHA-256 of all of them, a line each.
type golden struct {
	By     string              `json:"by"` // who answered: byPython or byGo
	Tables map[string][]string `json:"tables"`
	Videos int                 `json:"videos"`
	Sample []string            `json:"sample"`
	All    string              `json:"all"`
}

const (
	sampleEvery = 997
	byPython    = "the Python cast"
	byGo        = "Go, once the Python cast was gone"
)

func goldenOf(by string, tables map[string][]string) golden {
	g := golden{By: by, Tables: map[string][]string{}}
	for k, lines := range tables {
		if k != "videos" {
			g.Tables[k] = lines
			continue
		}
		g.Videos, g.All = len(lines), fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(lines, "\n"))))
		for i := 0; i < len(lines); i += sampleEvery {
			g.Sample = append(g.Sample, lines[i])
		}
	}
	return g
}

var answered map[string][]string // by goAnswers, once

func goAnswers(t *testing.T, cases map[string]any) map[string][]string {
	t.Helper()
	if answered != nil {
		return answered
	}
	out := map[string][]string{}
	defer func() { answered = out }()
	add := func(kind string, v any) { out[kind] = append(out[kind], canonical(t, v)) }
	for _, c := range cases["videos"].([]videoCase) {
		raw, _ := json.Marshal(c.Info)
		info, err := ParseInfo(raw)
		if err != nil {
			t.Fatal(err)
		}
		add("videos", sent(c, Job{Info: info, Ext: c.Ext, Transcode: c.Transcode}, []string{"/v/film" + c.Ext}, py.FloatRepr(info.Duration)))
	}
	for _, c := range cases["links"].([]linkCase) {
		add("links", linkAnswer(t, c))
	}
	for _, c := range cases["library"].([]libraryCase) {
		raw, _ := json.Marshal(c.Info)
		info, err := ParseInfo(raw)
		if err != nil {
			t.Fatal(err)
		}
		j := Job{Info: info, Ext: c.Ext, Stream: !TVCanReach(c.TVURL), Transcode: c.Transcode}
		add("library", sent(c.videoCase, j, []string{"http://relay/0"}, "600.04"))
	}
	for _, c := range cases["broadcasts"].([]broadcastCase) {
		add("broadcasts", broadcastAnswer(t, c))
	}
	for _, s := range cases["shifts"].([]shiftCase) {
		add("shifts", string(ShiftSubs([]byte(s.Text), s.By)))
	}
	for _, c := range cases["positions"].([]positionCase) {
		now := time.Unix(1000000, 9e8)
		p := &Positions{Path: filepath.Join(t.TempDir(), "state", "positions.json"), now: func() time.Time { return now }}
		if c.File != "" {
			if err := config.WritePrivate(p.Path, []byte(c.File)); err != nil {
				t.Fatal(err)
			}
		}
		said := [][]any{}
		for _, d := range c.Do {
			src, err := d[1].(string), error(nil)
			seconds := func(v any) float64 {
				if i, ok := v.(int); ok {
					return float64(i)
				}
				return v.(float64)
			}
			switch d[0] {
			case "remember":
				err = p.Remember(src, seconds(d[2]), seconds(d[3]))
			case "forget":
				err = p.Forget(src)
			}
			if err != nil {
				t.Fatal(err)
			}
			said = append(said, []any{p.Saved(src), p.Has(src)})
			now = now.Add(time.Second)
		}
		b, _ := os.ReadFile(p.Path)
		if st, err := os.Stat(p.Path); err != nil || st.Mode().Perm() != 0o600 {
			t.Errorf("the positions file: %v, %v", st, err)
		}
		add("positions", obj{"said": said, "file": string(b)})
	}
	for _, s := range texts {
		add("vtt", string(ToVTT([]byte(s))))
	}
	for _, s := range cases["titles"].([]string) {
		add("titles", LinkTitle(s))
	}
	for _, s := range cases["reach"].([]string) {
		add("reach", TVCanReach(s))
	}
	for _, s := range cases["urls"].([]string) {
		add("urls", IsURL(s))
	}
	for _, s := range cases["exts"].([]string) {
		add("exts", IsVideo(s))
	}
	for _, names := range cases["orders"].([][]string) {
		names = slices.Clone(names)
		slices.SortStableFunc(names, func(a, b string) int {
			if naturalLess(a, b) {
				return -1
			} else if naturalLess(b, a) {
				return 1
			}
			return 0
		})
		add("orders", names)
	}
	b, _ := json.Marshal(cases["targets"])
	var targets []videoCase
	json.Unmarshal(b, &targets)
	for _, c := range targets {
		tv := CastTarget(c.Model, c.Kind)
		add("targets", []int{tv.MaxHeight, tv.MaxFPS})
	}
	return out
}

// sent is how Go sends a video, as the oracle writes it.
func sent(c videoCase, j Job, inputs []string, duration string) obj {
	var tv Target
	if c.Cast {
		tv = CastTarget(c.Model, c.Kind)
		if c.HD {
			tv = tv.And(Target{MaxHeight: 1080})
		}
	}
	r := Prepare(j, tv, c.encoder)
	out := obj{"mode": "direct", "uhd": r.UHD, "duration": duration}
	maps.Copy(out, commands(r, inputs))
	return out
}

func (c videoCase) encoder() *Encoder {
	if c.Encoder == nil {
		return nil
	}
	return &Encoder{Kind: c.Encoder[0], Name: c.Encoder[1], Device: c.Encoder[2]}
}

// commands are the ffmpeg commands of a converted video, as the oracle writes them.
func commands(r Ready, inputs []string) obj {
	if r.Convert == nil {
		return nil
	}
	r.Convert.Inputs = inputs
	return obj{"mode": "stream", "fallback": r.Convert.Fallback != nil,
		"args": [][]string{asPython(r.Convert.Args(0, false)), asPython(r.Convert.Args(90.5, false)), asPython(r.Convert.Args(0, true))}}
}

// asPython is ffmpeg's arguments without the one thing the Python cast doesn't say: what a link
// may be read by (TestWhatFFmpegMayRead).
func asPython(args []string) []string {
	out := slices.Clone(args)
	for i := 0; i < len(out); i++ {
		if i+2 <= len(out) && slices.Equal(out[i:i+2], relayOnly) {
			out = slices.Delete(out, i, i+2)
		}
	}
	return out
}

func broadcastAnswer(t *testing.T, c broadcastCase) obj {
	t.Helper()
	raw, _ := json.Marshal(c.Info)
	info, err := ParseInfo(raw)
	if err != nil {
		t.Fatal(err)
	}
	tv, inputs := Target{Cast: c.Cast}, []string{"/v/film" + c.Ext}
	for _, d := range c.TVs {
		if c.Cast && d[0] == "chromecast" {
			tv = tv.And(CastTarget(d[2], d[1]))
		}
	}
	if c.Link {
		inputs = []string{"http://relay/0"}
	}
	r := Prepare(Job{Info: info, Ext: c.Ext, Stream: c.Link, Transcode: c.Transcode, Live: c.Live}, tv, c.encoder)
	out := obj{"mode": "direct"}
	maps.Copy(out, commands(r, inputs))
	if r.Convert != nil {
		out["start"] = asPython(r.Convert.Args(float64(c.At), false))
	}
	return out
}

// linkAnswer asks a stand-in for yt-dlp about the link, and answers as the oracle does.
func linkAnswer(t *testing.T, c linkCase) obj {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("ORACLE", dir)
	script(t, dir, "yt-dlp", `for a in "$@"; do printf '%s\n' "$a"; done >"$ORACLE/args"; cat >"$ORACLE/in"; cat "$ORACLE/out"; cat "$ORACLE/err" >&2; exit `+fmt.Sprint(c.Code))
	os.WriteFile(filepath.Join(dir, "out"), []byte(c.Out), 0o600)
	os.WriteFile(filepath.Join(dir, "err"), []byte(c.Err), 0o600)
	l, err := ResolveLink(context.Background(), c.URL, c.encoder())
	out := obj{}
	if err != nil {
		out["error"], out["log"] = err.Error(), ""
		if e, ok := err.(*Error); ok {
			out["log"] = e.LogMessage
		}
	} else {
		var inputs []string
		media := []any{}
		for i, m := range l.Media {
			inputs = append(inputs, fmt.Sprintf("http://relay/%d", i))
			headers := [][]string{}
			if m.Headers != nil {
				for _, k := range m.Headers.Keys {
					headers = append(headers, []string{k, py.Str(m.Headers.Vals[k])})
				}
			}
			media = append(media, []any{m.URL, headers})
		}
		out = sent(c.videoCase, Job{Info: l.Info, Stream: true, Transcode: c.Transcode, Live: l.Live}, inputs, string(l.Duration))
		out["media"], out["title"] = media, l.Title
	}
	out["ran"] = []any{}
	if args, err := os.ReadFile(filepath.Join(dir, "args")); err == nil {
		in, _ := os.ReadFile(filepath.Join(dir, "in"))
		out["ran"] = []any{[]any{append([]string{"yt-dlp"}, strings.Split(strings.TrimSuffix(string(args), "\n"), "\n")...), 90, string(in)}}
	}
	return out
}

var bash, _ = exec.LookPath("bash") // now: a test's PATH may have only its stand-ins

// script writes a stand-in program.
func script(t *testing.T, dir, name, body string) {
	t.Helper()
	if bash == "" {
		t.Skip("no bash")
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!"+bash+"\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func readGolden(t *testing.T) golden {
	t.Helper()
	var g golden
	b, err := os.ReadFile(goldenFile)
	if err == nil {
		err = json.Unmarshal(b, &g)
	}
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestItDecidesAsThePythonCastDid(t *testing.T) {
	cases := oracleCases()
	if rewrite() {
		g := goldenOf(byGo, goAnswers(t, cases))
		if castIsHere() {
			got := map[string][]string{}
			for kind, list := range python(t, cases) {
				for _, a := range list {
					got[kind] = append(got[kind], canonical(t, a))
				}
			}
			g = goldenOf(byPython, got)
		}
		b, _ := json.MarshalIndent(g, "", " ")
		if err := os.WriteFile(goldenFile, append(b, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, got := readGolden(t), goldenOf("", goAnswers(t, cases))
	if want.By != byPython && want.By != byGo {
		t.Errorf("%s says %q answered", goldenFile, want.By)
	}
	if got.Videos != want.Videos {
		t.Fatalf("the table has %d videos, and %s the answers for %d", got.Videos, goldenFile, want.Videos)
	}
	for kind, lines := range got.Tables {
		if len(lines) != len(want.Tables[kind]) {
			t.Fatalf("%s: the table has %d cases, and %s the answers for %d", kind, len(lines), goldenFile, len(want.Tables[kind]))
		}
		for i, g := range lines {
			if w := want.Tables[kind][i]; g != w {
				t.Errorf("%s %d:\n got %s\nwant %s", kind, i, g, w)
			}
		}
	}
	if len(want.Tables) != len(got.Tables) {
		t.Errorf("%s has %d tables, want %d", goldenFile, len(want.Tables), len(got.Tables))
	}
	for i, w := range want.Sample {
		if got.Sample[i] != w {
			t.Fatalf("video %d:\n got %s\nwant %s", i*sampleEvery, got.Sample[i], w)
		}
	}
	if got.All != want.All {
		t.Error("a video that isn't in the sample is sent differently. While the Python cast is here, TestTheAnswersAreThePythonCasts says which;" +
			" without it, run both commits' tables")
	}
}

// While the Python cast is here, each of the table's answers is compared with its own.
func TestTheAnswersAreThePythonCasts(t *testing.T) {
	cases := oracleCases()
	theirs, ours := python(t, cases), goAnswers(t, cases)
	lines := map[string][]string{}
	for kind, list := range theirs {
		bad := 0
		for i, a := range list {
			w := canonical(t, a)
			lines[kind] = append(lines[kind], w)
			if ours[kind][i] != w {
				if bad++; bad <= 3 {
					t.Errorf("%s %d:\n go     %s\n python %s", kind, i, ours[kind][i], w)
				}
			}
		}
		if bad > 3 {
			t.Errorf("%s: %d of %d differ", kind, bad, len(list))
		}
	}
	if g, w := goldenOf(byPython, lines), readGolden(t); canonical(t, g) != canonical(t, w) {
		t.Errorf("%s isn't the Python cast's answers any more: BEAM_GOLDEN=write go test ./internal/caster", goldenFile)
	}
}
