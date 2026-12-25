package caster

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// tools is a folder of stand-in programs, the only ones there are, with a file `ran` that each
// adds its command line to.
func tools(t *testing.T, scripts map[string]string) (dir string, ran func() []string) {
	t.Helper()
	dir = t.TempDir()
	log := filepath.Join(dir, "ran")
	for name, body := range scripts {
		script(t, dir, name, `printf '%s\n' "`+name+` $*" >>'`+log+"'\n"+body)
	}
	t.Setenv("PATH", dir)
	return dir, func() []string {
		b, _ := os.ReadFile(log)
		os.Remove(log)
		return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	}
}

func TestTheFirstEncoderThatWorks(t *testing.T) {
	dir := t.TempDir()
	dri, nvidia := filepath.Join(dir, "dri"), filepath.Join(dir, "nvidia0")
	os.Mkdir(dri, 0o755)
	for _, f := range []string{nvidia, dri + "/card1", dri + "/renderD129", dri + "/renderD128"} {
		os.WriteFile(f, nil, 0o600)
	}
	black := "-f lavfi -i color=c=black:s=640x360:d=0.1 -frames:v 1"
	plain := func(name string) string {
		return "-hide_banner -loglevel error " + black + " -c:v " + name + " -f null -"
	}
	vaapi := func(node, name string) string {
		return "-hide_banner -loglevel error -vaapi_device " + dri + "/" + node + " " + black +
			" -vf format=nv12,hwupload -c:v " + name + " -f null -"
	}
	all := []string{plain("hevc_videotoolbox"), plain("h264_videotoolbox"), plain("hevc_nvenc"), plain("h264_nvenc"),
		vaapi("renderD128", "hevc_vaapi"), vaapi("renderD128", "h264_vaapi"), vaapi("renderD129", "hevc_vaapi"), vaapi("renderD129", "h264_vaapi")}
	for _, c := range []struct {
		name, pref, goos string
		works            int // which of all, -1 for none
		tried            []string
		want             *Encoder
		log              string
	}{
		{"none works", "", "darwin", -1, all, nil, ""},
		{"a Mac's", "auto", "darwin", 1, all[:2], &Encoder{"videotoolbox", "h264_videotoolbox", ""}, "hardware encoder: h264_videotoolbox"},
		{"not a Mac", "auto", "linux", 2, all[2:3], &Encoder{"nvenc", "hevc_nvenc", ""}, "hardware encoder: hevc_nvenc"},
		{"the second node", " VAAPI ", "linux", 6, all[4:7], &Encoder{"vaapi", "hevc_vaapi", dri + "/renderD129"}, "hardware encoder: hevc_vaapi " + dri + "/renderD129"},
		{"only NVENC", "nvenc", "darwin", 4, all[2:4], nil, ""},
		{"only a Mac's, elsewhere", "videotoolbox", "linux", 0, nil, nil, ""},
		{"off", "Off", "darwin", 0, nil, nil, ""}, {"0", "0", "darwin", 0, nil, nil, ""}, {"false", "false", "darwin", 0, nil, nil, ""},
		{"cpu", "cpu", "darwin", 0, nil, nil, ""}, {"none", "none", "darwin", 0, nil, nil, ""},
		{"a name it doesn't know", "quicksync", "darwin", 0, nil, nil, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", dir)
			t.Setenv("XDG_STATE_HOME", dir)
			t.Setenv("CAST_HWENC", c.pref)
			var tried []string
			var log string
			e := &Encoders{goos: c.goos, nvidia: nvidia, dri: dri, Log: func(l string) { log += l },
				works: func(_ context.Context, args ...string) bool {
					tried = append(tried, strings.Join(args, " "))
					return c.works >= 0 && tried[len(tried)-1] == all[c.works]
				}}
			for range 2 { // asked again, nothing is tried again
				got := e.Get(context.Background())
				if (got == nil) != (c.want == nil) || got != nil && *got != *c.want {
					t.Errorf("got %v, want %v", got, c.want)
				}
			}
			if !slices.Equal(tried, c.tried) {
				t.Errorf("tried:\n%s\nwant:\n%s", strings.Join(tried, "\n"), strings.Join(c.tried, "\n"))
			}
			if log != c.log {
				t.Errorf("log: %q, want %q", log, c.log)
			}
		})
	}
}

// An encoder is tried on a picture it can take: AMD's hevc_vaapi wants one at least 130 wide,
// so a 128x128 try found only h264_vaapi, and a 4K video went to a DLNA TV at 1080p.
func TestAnEncoderWithALeastSize(t *testing.T) {
	dir := t.TempDir()
	dri := filepath.Join(dir, "dri")
	os.Mkdir(dri, 0o755)
	os.WriteFile(dri+"/renderD128", nil, 0o600)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("CAST_HWENC", "vaapi")
	size := regexp.MustCompile(`:s=(\d+)x(\d+)`)
	e := &Encoders{goos: "linux", dri: dri, works: func(_ context.Context, args ...string) bool {
		m := size.FindStringSubmatch(strings.Join(args, " "))
		w, _ := strconv.Atoi(m[1])
		h, _ := strconv.Atoi(m[2])
		return w >= 130 && w <= 8192 && h >= 128 && h <= 4352
	}}
	if got := e.Get(context.Background()); got == nil || got.Name != "hevc_vaapi" {
		t.Errorf("got %v", got)
	}
}

func TestVAAPIUsesHEVCBeforeH264(t *testing.T) {
	dir := t.TempDir()
	node := filepath.Join(dir, "renderD128")
	if err := os.WriteFile(node, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("CAST_HWENC", "vaapi")

	var probes [][]string
	encoders := &Encoders{
		goos: "linux",
		dri:  dir,
		works: func(_ context.Context, args ...string) bool {
			probes = append(probes, slices.Clone(args))
			return true
		},
	}
	source := Job{
		Ext: ".avi",
		Info: Info{Format: "avi", Streams: []Stream{
			{Type: "video", Codec: "mpeg4", PixFmt: "yuv420p", Width: 1280, Height: 720},
			{Type: "audio", Codec: "aac"},
		}},
	}
	ready := Prepare(source, Target{}, func() *Encoder { return encoders.Get(context.Background()) })
	wantProbe := []string{"-hide_banner", "-loglevel", "error", "-vaapi_device", node, "-f", "lavfi", "-i",
		"color=c=black:s=640x360:d=0.1", "-frames:v", "1", "-vf", "format=nv12,hwupload",
		"-c:v", "hevc_vaapi", "-f", "null", "-"}
	if len(probes) != 1 || !slices.Equal(probes[0], wantProbe) {
		t.Errorf("encoder probes = %q, want only %q", probes, wantProbe)
	}
	if ready.Convert == nil {
		t.Fatal("the AVI was prepared for direct playback")
	}
	ready.Convert.Inputs = []string{filepath.Join(dir, "a.avi")}
	args := ready.Convert.Args(0, false)
	if len(args) < 6 || !slices.Equal(args[4:6], []string{"-vaapi_device", node}) {
		t.Fatalf("conversion has no VA-API device before the input: %q", args)
	}
	video, audio := slices.Index(args, "-vf"), slices.Index(args, "-c:a")
	wantVideo := []string{"-vf", "scale='min(3840,iw)':-2,format=nv12,hwupload", "-c:v", "hevc_vaapi", "-qp", "20"}
	if video < 0 || audio < video || !slices.Equal(args[video:audio], wantVideo) {
		t.Errorf("conversion = %q, want video arguments %q", args, wantVideo)
	}
}

func TestNoGraphicsCard(t *testing.T) {
	dir, ran := tools(t, map[string]string{"ffmpeg": "exit 0"})
	e := &Encoders{goos: "linux", nvidia: dir + "/none", dri: dir + "/none"}
	if got := e.Get(context.Background()); got != nil || ran()[0] != "" {
		t.Errorf("got %v", got)
	}
}

// Stopped while it looks, it knows nothing yet: the next one looks again.
func TestEncoderLookedForAgainAfterAStop(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	e := &Encoders{goos: "darwin", nvidia: "/none", dri: "/none"}
	e.works = func(context.Context, ...string) bool { stop(); return false }
	if e.Get(ctx) != nil {
		t.Error("found one")
	}
	e.works = func(context.Context, ...string) bool { return true }
	if got := e.Get(context.Background()); got == nil || got.Name != "hevc_videotoolbox" {
		t.Errorf("got %v", got)
	}
}

func TestProbe(t *testing.T) {
	dir, ran := tools(t, map[string]string{"ffprobe": `
case $* in
  *good.mkv) echo '{"streams": [{"index": 3, "codec_type": "subtitle", "codec_name": "ass", "disposition": {"default": 1}}], "format": {"format_name": "matroska,webm", "duration": "12.5"}}';;
  *odd.mkv) printf '{"streams": [], "format": {"format_name": "a\377"}}';;
  *text.mkv) echo hello;;
  *) printf '  %s: Invalid data\r\n' "${*: -1}" >&2; exit 1;;
esac`})
	info, err := Probe(context.Background(), "/v/good.mkv")
	if err != nil || info.Format != "matroska,webm" || info.Duration != 12.5 || len(info.Streams) != 1 ||
		info.Streams[0] != (Stream{Index: 3, Type: "subtitle", Codec: "ass", Default: true}) {
		t.Errorf("%+v, %v", info, err)
	}
	want := "ffprobe -v error -show_entries format=duration,format_name:stream=index,codec_type,codec_name,pix_fmt,width,height," +
		"avg_frame_rate,r_frame_rate,color_transfer:stream_tags=language,title:stream_disposition=default,attached_pic -of json /v/good.mkv"
	if got := ran(); !slices.Equal(got, []string{want}) {
		t.Errorf("ran %q", got)
	}
	if info, err = Probe(context.Background(), "/v/odd.mkv"); err != nil || info.Format != "a�" {
		t.Errorf("%+v, %v", info, err)
	}
	for path, want := range map[string]string{
		"/v/a film.mkv": "can't read a film.mkv: /v/a film.mkv: Invalid data",
		"/v/text.mkv":   "can't read text.mkv: ffprobe's answer isn't JSON",
	} {
		_, err := Probe(context.Background(), path)
		var e *Error
		if !errors.As(err, &e) || e.Message != want || e.LogMessage != "can't read the file" {
			t.Errorf("%s: %#v", path, err)
		}
	}
	os.Remove(filepath.Join(dir, "ffprobe"))
	if _, err := Probe(context.Background(), "/v/a.mkv"); err == nil || err.Error() != "[Errno 2] No such file or directory: 'ffprobe'" {
		t.Errorf("without ffprobe: %v", err)
	}
}

// A program past its time, or no longer wanted, is ended; and one that leaves a child of its
// own with its output doesn't hold Beam.
func TestAProgramThatDoesntEnd(t *testing.T) {
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("no sleep")
	}
	dir, _ := tools(t, map[string]string{"stuck": `echo $$ >"$0.pid"; exec ` + sleep + " 60", "parent": sleep + " 20 & echo $! >\"$0.pid\"; echo said"})
	pidOf := func(name string) int {
		t.Helper()
		b, _ := os.ReadFile(filepath.Join(dir, name+".pid"))
		pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
		if err != nil || pid <= 1 {
			t.Fatalf("%s didn't start: %v", name, err)
		}
		return pid
	}
	gone := func(name string) {
		t.Helper()
		if pid := pidOf(name); syscall.Kill(pid, 0) == nil {
			t.Errorf("%s (%d) still runs", name, pid)
		}
	}
	start := time.Now()
	if _, err := run(context.Background(), 500*time.Millisecond, "", "stuck"); !errors.Is(err, errTimedOut) || err.Error() != "timed out" {
		t.Errorf("%v", err)
	}
	gone("stuck")
	why := errors.New("a newer command")
	ctx, stop := context.WithCancelCause(context.Background())
	time.AfterFunc(500*time.Millisecond, func() { stop(why) })
	if _, err := run(ctx, time.Minute, "", "stuck"); err != why {
		t.Errorf("%v", err)
	}
	gone("stuck")
	r, err := run(context.Background(), time.Minute, "", "parent")
	if err != nil || r.code != 0 || r.out != "said\n" {
		t.Errorf("%+v, %v", r, err)
	}
	syscall.Kill(pidOf("parent"), syscall.SIGKILL) // its child, the test's own
	if took := time.Since(start); took > 15*time.Second {
		t.Errorf("took %v", took)
	}
}

// A program that fails before it reads its stdin has failed for its own reason.
func TestAProgramThatDoesntRead(t *testing.T) {
	tools(t, map[string]string{"deaf": "exec <&-; echo why >&2; exit 3"})
	r, err := run(context.Background(), time.Minute, strings.Repeat("x", 1<<20), "deaf")
	if err != nil || r.code != 3 || r.err != "why\n" {
		t.Errorf("%+v, %v", r, err)
	}
}

func TestFindSubs(t *testing.T) {
	cat, err := exec.LookPath("cat")
	if err != nil {
		t.Skip("no cat")
	}
	// ffmpeg writes its last argument, but fails on a file that says so
	dir, ran := tools(t, map[string]string{"ffmpeg": `
for a in "$@"; do last=$a; done
case $5 in *.mkv) echo track >"$last";; *) read -r l <"$5"; [ "$l" != bad ] || exit 1; ` + cat + ` "$5" >"$last";; esac
[ "$l" != empty ] || : >"$last"`})
	track := func(index int, codec string, def bool) Stream {
		return Stream{Index: index, Type: "subtitle", Codec: codec, Default: def}
	}
	for _, c := range []struct {
		name  string
		files map[string]string
		info  []Stream
		want  string // the file's name in the folder, "subs.srt" for a converted one
		ran   []string
	}{
		{"none", map[string]string{"film.txt": "", "filmed.srt": "", "other.srt": ""}, []Stream{{Type: "audio"}}, "", nil},
		{"beside it", map[string]string{"film.srt": "x", "film.en.srt": "x", "film.ass": "x"}, nil, "", nil}, // below
		{"in a language", map[string]string{"film.pt-BR.srt": "x", "film.en.SRT": "x"}, nil, "film.en.SRT", nil},
		{"converted", map[string]string{"film.ass": "x", "film.en.srt": "x"}, nil, "subs.srt", []string{"-i V/film.ass T/subs.srt"}},
		{"one that can't be", map[string]string{"film.ass": "bad", "film.en.vtt": "x"}, nil, "subs.srt", []string{"-i V/film.ass T/subs.srt", "-i V/film.en.vtt T/subs.srt"}},
		{"a track", nil, []Stream{{Type: "video"}, track(2, "hdmv_pgs_subtitle", true), track(3, "subrip", false), track(4, "ass", false)}, "subs.srt",
			[]string{"-i V/film.mkv -map 0:3 -f srt T/subs.srt"}},
		{"the default track", nil, []Stream{track(2, "mov_text", false), track(5, "webvtt", true), track(6, "text", true)}, "subs.srt",
			[]string{"-i V/film.mkv -map 0:5 -f srt T/subs.srt"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			v, tmp := t.TempDir(), t.TempDir()
			for n, text := range c.files {
				os.WriteFile(filepath.Join(v, n), []byte(text+"\n"), 0o600)
			}
			got := FindSubs(context.Background(), filepath.Join(v, "film.mkv"), Info{Streams: c.info}, tmp)
			want := filepath.Join(v, c.want)
			switch {
			case c.name == "beside it": // film.ass and film.srt are as short: by name, so the .ass
				want, c.ran = filepath.Join(tmp, "subs.srt"), []string{"-i V/film.ass T/subs.srt"}
			case c.want == "":
				want = ""
			case c.want == "subs.srt":
				want = filepath.Join(tmp, "subs.srt")
			}
			if got != want {
				t.Errorf("got %q, want %q", got, want)
			}
			did := ran()
			if did[0] == "" {
				did = nil
			}
			for i, line := range did {
				did[i] = strings.TrimPrefix(strings.NewReplacer(v, "V", tmp, "T").Replace(line), "ffmpeg -v error -y ")
			}
			if !slices.Equal(did, c.ran) {
				t.Errorf("ran %q, want %q", did, c.ran)
			}
		})
	}
	script(t, dir, "ffmpeg", `for a in "$@"; do last=$a; done; : >"$last"`) // a track with nothing in it
	if got := FindSubs(context.Background(), "/none/film.mkv", Info{Streams: []Stream{track(1, "subrip", true)}}, t.TempDir()); got != "" {
		t.Errorf("an empty track: %q", got)
	}
}

func TestFolderMedia(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"e10.mkv", "e2.MP4", ".hidden.mkv", "notes.txt", "E1.mkv"} {
		os.WriteFile(filepath.Join(dir, n), nil, 0o600)
	}
	os.Mkdir(filepath.Join(dir, "folder.mkv"), 0o755)
	os.Symlink("none", filepath.Join(dir, "broken.mkv"))
	os.Symlink("e10.mkv", filepath.Join(dir, "e3.mkv"))
	want := []string{dir + "/E1.mkv", dir + "/e2.MP4", dir + "/e3.mkv", dir + "/e10.mkv"}
	if got := FolderMedia(dir); !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
	if got := FolderMedia(dir + "/none"); got != nil {
		t.Errorf("got %q", got)
	}
}

func TestAnd(t *testing.T) {
	a, b := Target{Cast: true, MaxHeight: 720, MaxFPS: 30}, Target{Cast: true, MaxHeight: 1080}
	if got := a.And(b); got != a {
		t.Errorf("%+v", got)
	}
	if got := b.And(a); got != a {
		t.Errorf("%+v", got)
	}
	if got := (Target{Cast: true}).And(b); got != b {
		t.Errorf("%+v", got)
	}
}

// The arguments work with the real ffmpeg: a second of video, probed, converted on the CPU for
// a DLNA TV and for a Cast device from half way, and probed again.
func TestRealFFmpeg(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	ctx, dir := context.Background(), t.TempDir()
	film := filepath.Join(dir, "film.avi")
	r, err := run(ctx, time.Minute, "", "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=size=160x120:rate=10:duration=2",
		"-f", "lavfi", "-i", "sine=duration=2", "-c:v", "mpeg4", "-c:a", "mp2", film)
	if err != nil || r.code != 0 {
		t.Skipf("this ffmpeg can't make the video: %v %s", err, r.err)
	}
	info, err := Probe(ctx, film)
	if err != nil || info.Format != "avi" || info.Duration < 1.9 || info.Duration > 2.2 || len(info.Streams) != 2 || info.Streams[0].Width != 160 {
		t.Fatalf("%+v, %v", info, err)
	}
	for _, c := range []struct {
		tv                    Target
		format, audio, ext    string
		at, shortest, longest float64
	}{{Target{}, "matroska", "mp2", ".mkv", 0, 0, 0}, {Target{Cast: true}, "mov,mp4", "aac", ".mp4", 1, 0.8, 1.3}} {
		ready := Prepare(Job{Info: info, Ext: ".avi"}, c.tv, func() *Encoder { return nil })
		if ready.Convert == nil {
			t.Fatal("not converted")
		}
		ready.Convert.Inputs = []string{film}
		r, err := exec.Command("ffmpeg", ready.Convert.Args(c.at, false)...).Output()
		if err != nil && strings.Contains(string(err.(*exec.ExitError).Stderr), "libx264") {
			t.Skip("this ffmpeg has no libx264")
		}
		out := filepath.Join(dir, "out"+c.ext)
		os.WriteFile(out, r, 0o600)
		got, perr := Probe(ctx, out)
		if err != nil || perr != nil || !strings.HasPrefix(got.Format, c.format) || len(got.Streams) != 2 ||
			got.Streams[0].Codec != "h264" || got.Streams[1].Codec != c.audio {
			t.Errorf("%v, %v: %+v", err, perr, got)
		}
		if c.longest != 0 && (got.Duration < c.shortest || got.Duration > c.longest) {
			t.Errorf("it lasts %v s", got.Duration)
		}
	}
}

// The relay reads the web only, so a link, and what yt-dlp finds for it, is there or nowhere.
func TestOnlyLinksToTheWeb(t *testing.T) {
	for _, s := range []string{"http://c/\r\nX: 1", "http://c/\n", "http://c/\r"} {
		if IsURL(s) {
			t.Errorf("%q is a link", s)
		}
	}
	for _, c := range []struct{ link, found, want string }{
		{"https://example.com/v", `{"title": "x", "url": "HTTPS://cdn.example/v"}`, ""},
		{"https://example.com/v", `{"title": "x", "url": "file:///etc/passwd"}`, "the link's video isn't at a web address"},
		{"https://example.com/v", `{"title": "x", "requested_formats": [{"url": "https://cdn.example/v"}, {"url": "rtmp://cdn.example/a"}]}`, "the link's video isn't at a web address"},
		{"https://example.com/v", `{"title": "x", "url": "/etc/passwd"}`, "the link's video isn't at a web address"},
		{"file:///etc/passwd", "", "a link starts with http:// or https://"},
		{"https://example.com/v", `{"title": "x", "url": "https://c/\r\nX-Evil: 1"}`, "the link's video isn't at a web address"},
		{"# a comment, to yt-dlp", "", "a link starts with http:// or https://"},
	} {
		_, ran := tools(t, map[string]string{"yt-dlp": "echo '" + c.found + "'"})
		_, err := ResolveLink(context.Background(), c.link, nil)
		if err == nil && c.want != "" || err != nil && err.Error() != c.want {
			t.Errorf("%s, at %s: %v, want %q", c.link, c.found, err, c.want)
		}
		if c.found == "" && ran()[0] != "" {
			t.Errorf("yt-dlp was asked about %s", c.link)
		}
	}
}
