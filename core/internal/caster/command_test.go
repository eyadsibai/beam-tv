package caster

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

// The Go caster's help differs where it describes when the service starts and
// the accepted seek formats, offline media plan and music. An empty folder's
// message names music too. The frozen Python capture itself stays as recorded.
const (
	helpNow = "owns the TV. If no service is running, `status`, `stop`,\n" +
		"`quit`, `videos` and `thumbs` leave it that way. `status` can replace an idle service from\n" +
		"another install, including the Python caster. A command that starts\nplaying moves it"
	helpWas = "owns the TV; any command starts it, and one that\nstarts playing moves it"
)

func TestViaWarnsAboutNativeCastField(t *testing.T) {
	h := newHome(t)
	t.Setenv("HOME", h.dir)
	t.Setenv("XDG_CONFIG_HOME", h.path("config"))
	t.Setenv("XDG_STATE_HOME", h.path("state"))
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	t.Setenv("BEAM_TV", "")
	h.write("config/beam/config.toml", "[tv.living]\nkind = 'lg'\nhost = '127.0.0.1'\ncast = 'fixture-id'\n", 0o600)
	var stderr bytes.Buffer
	c := &command{stderr: &stderr}
	if got := c.via("living"); got != "dlna" {
		t.Errorf("transport = %s, want dlna", got)
	}
	if want := "cast: ignoring the cast field on living (lg): only androidtv takes it\n"; stderr.String() != want {
		t.Errorf("warning = %q, want %q", stderr.String(), want)
	}
}

// TestWordsAsThePythonCast: what cast says by itself, with no service to ask, is the Python one's
// to the letter, with the intentional help differences applied below. Its words are in testdata/python-words.json,
// one for each check below in turn, the test's folder written <dir>: they were taken from it while
// it was here.
func TestWordsAsThePythonCast(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	var said []string
	if data, err := os.ReadFile("testdata/python-words.json"); err != nil || json.Unmarshal(data, &said) != nil {
		t.Fatal("testdata/python-words.json:", err)
	}
	for _, d := range []string{"show", "empty", "odd ones"} {
		if err := os.Mkdir(h.path(d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []string{"show/e10.mkv", "show/e2.mkv", "show/.hidden.mkv", "show/notes.txt", "empty/notes.txt", "odd ones/naïve 'film' \".mp4"} {
		h.write(n, "x", 0o600)
	}
	// Videos with places, with a picture, and gone
	if err := os.MkdirAll(h.state, 0o700); err != nil {
		t.Fatal(err)
	}
	h.write("state/cast/positions.json", `{"`+h.path("a.mp4")+`": {"pos": 200, "dur": 600, "t": 1}, "`+h.path("b.mp4")+`": {"pos": 590, "dur": 600}}`, 0o600)
	h.write("videos.json", `[{"path": "`+h.path("a.mp4")+`", "name": "é", "size": 1.5}, {"path": "`+h.path("b.mp4")+`", "subs": null}, {"path": "/gone.mp4", "x": [true, {}]}]`, 0o600)
	h.write("bin/beam", "#!/bin/sh\n[ \"$*\" != 'tv host' ] || [ \"$BEAM_TV\" = attic ] || echo 192.0.2.7\n[ \"$*\" != videos ] || cat '"+h.path("videos.json")+"'\n", 0o755)
	h.write("bin/ffmpeg", "#!/bin/sh\necho \"$*\" | sed 's/tmp[^/]*jpg$/tmp.jpg/' >> '"+h.path("ffmpeg-ran")+"'\nfor out; do :; done\ncase \"$*\" in *'-ss 30'*) : > \"$out\";; *b.mp4*) ;; *) echo x > \"$out\";; esac\n", 0o755)

	a, b := h.path("a.mp4"), h.path("b.mp4")
	check := func(env []string, stdin string, args ...string) string {
		t.Helper()
		goCmd := h.command(args...)
		goCmd.Env, goCmd.Stdin, goCmd.Dir = append(slices.Clone(h.env), env...), strings.NewReader(stdin), h.dir
		got := h.says(goCmd)
		if len(said) == 0 {
			t.Fatal("testdata/python-words.json has fewer than the checks")
		}
		want := strings.NewReplacer("<dir>", h.dir, "<thumb of a.mp4>", thumbOf(t, h.path("a.mp4"), h.path("cache"))).Replace(said[0])
		said = said[1:]
		if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
			if !strings.Contains(got, helpNow) {
				t.Errorf("cast %q: the help doesn't describe when the service starts:\n%s", args, got)
			}
			want = strings.Replace(want, "  cast next |", `  cast sub-offset <+N|-N|reset>   delay (+) or advance (-) subtitles in seconds on the next
                                  load of this item, without interrupting the video now
                                  To apply now: rimokon cast stop, then rimokon cast resume.
                                  This keeps your place from 30 s in until the last minute.
  cast recent [--json]            list confirmed plays, recorded only after recent enable
  cast recent enable              start recording locally for 30 days
  cast recent disable [--purge]   stop recording and optionally erase the list
  cast recent remove ID           remove one entry
  cast recent clear               erase the list, keeping saved positions
  cast history                    where each video cast from here was stopped, or that it was
                                  watched, the last one first. Always kept, one line a video;
                                  cast recent lists every play and its TV, once it's turned on
  cast history --clear            forget all of those places
  rimokon -t =FROM move =TO       continue playback and its queue on a second TV (rimokon help move)
`+"  cast next |", 1)
			got = strings.Replace(got, helpNow, helpWas, 1)
			want = strings.Replace(want, "otherwise. Links go\nthrough yt-dlp", "otherwise.\nAn HDR video keeps its HDR where it can; with --transcode, on a Cast device or on the CPU, its\ncolours are mapped to SDR (1080p at most), which needs an ffmpeg with zscale and tonemap. Links go\nthrough yt-dlp", 1)
			want = strings.Replace(want, "\n\nFiles the TV plays", "\n\nLocal music (MP3, M4A, AAC, FLAC and other audio files) uses the same queue.\nMP3 and AAC in M4A are sent directly; other audio converts to a stereo MP3 stream.\nFolders include video and music files in natural order; subtitles are for video.\n\n`cast play --audio desktop` plays what this computer plays, live, on Linux with PipeWire or\nPulseAudio. The TV is some seconds behind. A live stream can't be jumped in, is over when its\nsource is, and leaves no place behind. Nothing is recorded to disk.\n\nVideo files the TV plays", 1)
			want = strings.Replace(want, "--no-subs skips subtitles.", "--no-subs skips subtitles;\n--from-start plays each of these from its start this time, whatever place is remembered;\n--audio plays only the sound of a video, link or radio station.", 1)
			want = strings.Replace(want, "and playing it again continues from there; a YouTube", "and playing it again continues from there, unless it was in its first 30 s or its last 5 %\n(a minute at most), or another file has taken its place; a YouTube", 1)
			want = strings.Replace(want, "or its line says cast=", "or its TV table has a cast field", 1)
			want = strings.Replace(want, "cast seek <secs|H:MM:SS|+N|-N>  jump", "cast seek <secs|M:SS|H:MM:SS|+N|-N>\n                                  jump", 1)
			want = strings.Replace(want, "\n\n  cast play <file|dir|url>...", "\n\n  rimokon cast --plan [--json] <file> [--to A,B | --all]\n                                  preview media playback decisions offline\n\n  cast play <file|dir|url>...", 1)
		}
		want = strings.Replace(want, "cast: no videos in", "cast: no videos or music in", 1)
		if got != want {
			t.Errorf("cast %q %q %q\nGo:     %s\nPython: %s", args, env, stdin, got, want)
		}
		return got
	}
	for _, args := range [][]string{{}, {"-h"}, {"--help"}, {"help", "x"}, {"dance"}, {"it's"}, {"seek"}, {"seek", "1", "2"}, {"jump"}, {"remove"}, {"move", "1"},
		{"play"}, {"add"}, {"add", "--folder"}, {"play", "--loud", a}, {"add", "--zz", "--aa"}, {"play", "gone.mp4"}, {"play", "empty"}, {"play", "empty/notes.txt", "gone"},
		{"play", "--to"}, {"play", "--to", "--all", a}, {"play", "--to", " , ", a}, {"play", "--to=", a}, {"play", "--to=living", "--all", a}, {"play", a, "--to", "nobody"},
		{"add", "--to", "living", a}, {"play", "--all", a, b}, {"play", "--all", "show"}, {"play", "--to", "desk", a}, {"play", "--to", "desk,desk,empty", a},
		{"play", "--library=x", a}, {"status"}, {"status", "--json"}, {"status", "x"}, {"quit"}, {"quit", "x"}, {"videos"}, {"thumbs"}, {"videos"}, {"thumbs"}} {
		env := []string{"TV_x="}
		if slices.Contains(args, "desk") || slices.Contains(args, "desk,desk,empty") {
			h.write("config/beam/config.toml", "tv.desk.kind = \"cec\"\ntv.empty.kind = \"samsung\"\n", 0o600)
		}
		check(env, "", args...)
		h.write("config/beam/config.toml", "tv.living.kind = \"dlna\"\ntv.living.host = \"192.0.2.7\"\ntv.kitchen.kind = \"chromecast\"\ntv.kitchen.host = \"192.0.2.8\"\n", 0o600)
	}
	for _, in := range []string{"", "\n \n", a + "\n/secret/gone.mp4\n", "\xff\n", strings.Repeat("x", 17000), strings.Repeat("x\n", 600_000), "empty\r\n", " gone \n"} {
		check(nil, in, "play", "--stdin")
		check(nil, in, "add", a, "--stdin")
	}
	check([]string{"BEAM_TV=attic"}, "", "play", a)
	check([]string{"BEAM_TV=attic"}, "", "next")
	if got := check(nil, "", "videos"); strings.Count(got, `.jpg"`) != 1 || !strings.Contains(got, `"position": 200, "duration": 600`) {
		t.Error("the videos: ", got)
	}
	data, _ := os.ReadFile(h.path("ffmpeg-ran"))
	// It made a's picture, and found none for b; then tried b once more
	if lines := strings.Split(strings.TrimSpace(string(data)), "\n"); len(lines) != 2+3*2 || lines[2] != lines[5] {
		t.Errorf("ffmpeg ran %d times:\n%s", len(lines), data)
	}
	h.write("config/beam/config.toml", "", 0o600)
	check(nil, "", "play", "--all", a)
	if h.pid() != 0 {
		t.Error("one of these started the service")
	}
}

// The library can be unavailable, as when beam cannot invoke a compatible
// core. Its successful empty answer has a different meaning to the UI.
func TestVideoListingErrors(t *testing.T) {
	const private = "Private Film Title"
	for _, tc := range []struct {
		name, listing, why string
		exit               int
		withVideo          bool
	}{
		{name: "unavailable", exit: 2, why: "rimokon videos failed"},
		{name: "with valid JSON", exit: 7, withVideo: true, why: "rimokon videos failed"},
		{name: "empty library", listing: "[]\n"},
		{name: "empty stdout"},
		{name: "invalid JSON", listing: "unexpected listing\n", why: "rimokon videos didn't give a list"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHome(t)
			listing := tc.listing
			if tc.withVideo {
				b, err := json.Marshal([]map[string]string{{"path": h.path("a.mp4"), "name": private}})
				if err != nil {
					t.Fatal(err)
				}
				listing = string(b)
			}
			h.write("listing.out", listing, 0o600)
			h.write("listing.exit", strconv.Itoa(tc.exit), 0o600)
			h.write("bin/beam", `#!/bin/sh
[ "$*" = "videos" ] || exit 99
cat "$HOME/listing.out"
echo "can't list `+private+`" >&2
exit "$(cat "$HOME/listing.exit")"
`, 0o755)
			h.write("bin/ffmpeg", `#!/bin/sh
echo ran >> "$HOME/ffmpeg-ran"
for out; do :; done
echo picture > "$out"
`, 0o755)

			for _, word := range []string{"videos", "thumbs"} {
				cmd := h.command(word)
				errFile := h.path(word + "-why")
				cmd.Env = append(slices.Clone(h.env), "BEAM_DEBUG=1", "BEAM_ERRFILE="+errFile)
				var stdout, stderr bytes.Buffer
				cmd.Stdout, cmd.Stderr = &stdout, &stderr
				code := 0
				if err := cmd.Run(); err != nil {
					var failed *exec.ExitError
					if !errors.As(err, &failed) {
						t.Fatal(err)
					}
					code = failed.ExitCode()
				}
				wantCode, wantOut, wantErr := 0, "", ""
				if tc.why != "" {
					wantCode, wantErr = 1, "cast: "+tc.why+"\n"
				} else if word == "videos" {
					wantOut = "[]\n"
				}
				if code != wantCode || stdout.String() != wantOut || stderr.String() != wantErr {
					t.Errorf("cast %s: exit %d, stdout %q, stderr %q; want %d, %q, %q", word, code, stdout.String(), stderr.String(), wantCode, wantOut, wantErr)
				}
				if tc.why != "" {
					b, err := os.ReadFile(errFile)
					if err != nil || string(b) != tc.why+"\n" {
						t.Errorf("cast %s error file: %q, %v; want %q", word, b, err, tc.why+"\n")
					}
				} else if _, err := os.Stat(errFile); !os.IsNotExist(err) {
					t.Errorf("cast %s created an error file on success: %v", word, err)
				}
			}
			log, err := os.ReadFile(h.path("state/rimokon/beam.log"))
			if err != nil || strings.Contains(string(log), private) {
				t.Errorf("listing diagnostics in beam.log: %q, %v", log, err)
			}
			if _, err := os.Stat(h.path("ffmpeg-ran")); !os.IsNotExist(err) {
				t.Errorf("thumbnail maker ran: %v", err)
			}
			if _, err := os.Stat(thumbOf(t, h.path("a.mp4"), h.path("cache"))); !os.IsNotExist(err) {
				t.Errorf("a thumbnail was saved: %v", err)
			}
			if h.pid() != 0 {
				t.Error("listing or thumbnails started the background service")
			}
		})
	}
}

func TestThumbsWithoutFFmpeg(t *testing.T) {
	h := newHome(t)
	h.write("bin/beam", "#!/bin/sh\necho called > \"$HOME/listing-ran\"\nexit 1\n", 0o755)
	cmd := h.command("thumbs")
	// Only the test's bin directory is on PATH; ffmpeg is absent.
	cmd.Env = append(slices.DeleteFunc(slices.Clone(h.env), func(e string) bool { return strings.HasPrefix(e, "PATH=") }), "PATH="+h.path("bin"))
	if got := h.says(cmd); got != "" {
		t.Errorf("cast thumbs without ffmpeg: %q", got)
	}
	if _, err := os.Stat(h.path("listing-ran")); !os.IsNotExist(err) {
		t.Errorf("looked for videos without ffmpeg: %v", err)
	}
}

// thumbOf is where the Python cast kept a video's picture: by its path, size and time.
func thumbOf(t *testing.T, path, cache string) string {
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha1.Sum([]byte(path + "\x00" + strconv.FormatInt(st.Size(), 10) + "\x00" + strconv.FormatInt(st.ModTime().UnixNano(), 10)))
	return filepath.Join(cache, "rimokon", "thumbs", hex.EncodeToString(sum[:])+".jpg")
}

// shelf is a library with one season in it.
type shelf struct{ Library }

func (shelf) Describe(_ context.Context, srcs []string, folder bool) ([]Titled, error) {
	if strings.HasSuffix(srcs[0], "9") {
		return nil, errors.New("not a library item: " + py.Repr(srcs[0]) + " (" + srcs[0] + ")")
	}
	out := []Titled{{"library:jelly:1", "One"}, {"library:jelly:2", "Two"}}
	if !folder {
		out = out[:1]
	}
	return out, nil
}

// TestWhatIsAskedOfTheService: each command line's request.
func TestWhatIsAskedOfTheService(t *testing.T) {
	h := newHome(t)
	for _, e := range h.env {
		k, v, _ := strings.Cut(e, "=")
		t.Setenv(k, v)
	}
	for _, k := range []string{"BEAM_TV", "CAST_HOST"} {
		t.Setenv(k, "")
	}
	if err := os.Mkdir(h.path("show"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"show/e10.mkv", "show/e2.mkv", "show/e1.mkv"} {
		h.write(n, "x", 0o600)
	}
	t.Chdir(h.dir)
	const to = `"host": "192.0.2.7", "tv": "living"`
	path := func(names ...string) string {
		for i, n := range names {
			names[i] = `"` + h.path(n) + `"`
		}
		return strings.Join(names, ", ")
	}
	opts := func(more string) string { return `{"transcode": false, "no_subs": false, ` + more + `}` }
	for _, c := range []struct{ line, stdin, env, args, opts string }{
		{"play a.mp4", "", "", path("a.mp4"), opts(`"start": 0, ` + to)},
		{"play --transcode --no-subs ~/a.mp4", "", "", path("a.mp4"), `{"transcode": true, "no_subs": true, "start": 0, ` + to + `}`},
		{"add show", "", "", path("show/e1.mkv", "show/e2.mkv", "show/e10.mkv"), opts(`"start": 0, ` + to)},
		{"play a.mp4 --folder show/e2.mkv", "", "", path("a.mp4", "b.mp4", "show/e1.mkv", "show/e2.mkv", "show/e10.mkv"), opts(`"start": 3, ` + to)},
		{"play a.mp4 HTTPS://x.example/v?t=1 --stdin", " http://y.example/ \nb.mp4\r\n", "",
			path("a.mp4") + `, "HTTPS://x.example/v?t=1", "http://y.example/", ` + path("b.mp4"), opts(`"start": 0, ` + to)},
		{"play library:jelly:1 --folder", "", "", `"library:jelly:1", "library:jelly:2"`,
			opts(`"start": 0, "titles": {"library:jelly:1": "One", "library:jelly:2": "Two"}, ` + to)},
		{"add 1 --library", "", "", `"library:jelly:1"`, opts(`"start": 0, "titles": {"library:jelly:1": "One"}, ` + to)},
		{"play a.mp4", "", "BEAM_TV=kitchen", path("a.mp4"), opts(`"start": 0, "host": "192.0.2.8", "tv": "kitchen", "via": "chromecast"`)},
		{"next", "", "BEAM_TV=kitchen", "", `{"host": "192.0.2.8", "tv": "kitchen", "via": "chromecast"}`},
		{"resume", "", "CAST_HOST=192.0.2.99", "", `{"host": "192.0.2.99", "tv": "living"}`},
		{"jump 2", "", "", `"2"`, `{` + to + `}`},
		{"seek +30", "", "", `"+30"`, `{}`},
		{"move 1 2", "", "", `"1", "2"`, `{}`},
		{"pause", "", "", ``, `{}`},
		{"play a.mp4 --all", "", "", path("a.mp4"), opts(`"start": 0, "group": [{"name": "living", "kind": "dlna", "host": "192.0.2.7", "via": "dlna"}, ` +
			`{"name": "kitchen", "kind": "chromecast", "host": "192.0.2.8", "via": "chromecast"}], "skipped": []`)},
		{"play a.mp4 --to kit,living,kitchen", "", "", path("a.mp4"), opts(`"start": 0, "group": [{"name": "kitchen", "kind": "chromecast", "host": "192.0.2.8", "via": "chromecast"}, ` +
			`{"name": "living", "kind": "dlna", "host": "192.0.2.7", "via": "dlna"}], "skipped": []`)},
	} {
		k, v, _ := strings.Cut(c.env, "=")
		if k != "" {
			os.Setenv(k, v)
		}
		cmd := &command{stdin: strings.NewReader(c.stdin), stderr: &bytes.Buffer{}, library: shelf{}}
		words := strings.Fields(c.line)
		for i, w := range words {
			if strings.HasPrefix(w, "~") {
				words[i] = py.ExpandUser(w)
			}
		}
		args, got, err := cmd.parse(words[0], words[1:])
		if err != nil {
			t.Errorf("%s: %v", c.line, err)
		} else if a := py.Dumps(args, true); a != "["+c.args+"]" || py.Dumps(got, true) != c.opts {
			t.Errorf("%s:\n%s %s\nnot\n[%s] %s", c.line, a, py.Dumps(got, true), c.args, c.opts)
		}
		if k != "" {
			os.Setenv(k, "")
		}
	}
	// What came on stdin is never said back
	for in, want := range map[string]string{"library:x:secret9": "not a library item: line 1 of stdin (line 1 of stdin)", "secret.mp4": "no such file: line 1 of stdin"} {
		cmd := &command{stdin: strings.NewReader(in), library: shelf{}}
		if _, _, err := cmd.parse("play", []string{"--stdin"}); err == nil || err.Error() != want {
			t.Error(err)
		}
	}
	for line, want := range map[string]string{"play --to living library:jelly:1": "a broadcast plays files and links; play a library item on one TV"} {
		cmd := &command{library: shelf{}}
		words := strings.Fields(line)
		if _, _, err := cmd.parse(words[0], words[1:]); err == nil || err.Error() != want {
			t.Error(err)
		}
	}
	if _, _, err := (&command{}).parse("play", []string{"library:jelly:1"}); err == nil || err.Error() != "this cast can't play from a media library" {
		t.Error(err)
	}
}

// TestWhereTheTVIs: what each kind of TV's address is taken from, and why there's none.
func TestWhereTheTVIs(t *testing.T) {
	h := newHome(t)
	for _, e := range h.env {
		k, v, _ := strings.Cut(e, "=")
		t.Setenv(k, v)
	}
	h.write("config/beam/config.toml", "tv.living.kind = \"dlna\"\ntv.living.host = \"192.0.2.7\"\ntv.den.kind = \"androidtv\"\ntv.den.host = \"192.0.2.9\"\ntv.nest.kind = \"chromecast\"\n", 0o600)
	const no = "can't find the address of the TV "
	for _, c := range []struct{ beam, tv, env, host, err string }{
		{"echo 192.0.2.50", "living", "", "192.0.2.50", ""},
		{"exit 1", "den", "", "192.0.2.9", ""}, // its line's: beam isn't asked
		{"exit 1", "den", "ANDROIDTV_HOST=192.0.2.60", "192.0.2.60", ""},
		{"echo 192.0.2.50", "living", "ANDROIDTV_HOST=192.0.2.60", "192.0.2.50", ""},
		{"exit 1", "den", "CAST_HOST=192.0.2.70", "192.0.2.70", ""},
		{"exit 1", "nest", "", "", no + "'nest'; is it on? (`rimokon tvs` lists them)"},
		{"echo 'beam: no beam-core' >&2; echo >&2; echo 'beam: get Go' >&2; exit 1", "living", "", "", no + "'living': no beam-core; get Go"},
		{"", "living", "", "", no + "'living': can't run rimokon (No such file or directory)"},
		{"exit 1", "", "", "", ""}, // whichever the service has
	} {
		path := h.path("bin")
		if h.write("bin/beam", "#!/bin/sh\n"+c.beam+"\n", 0o755); c.beam == "" {
			path = h.path("nothing here")
		}
		t.Setenv("PATH", path)
		for _, k := range []string{"CAST_HOST", "ANDROIDTV_HOST"} {
			t.Setenv(k, "")
		}
		t.Setenv("BEAM_TV", c.tv)
		if k, v, ok := strings.Cut(c.env, "="); ok {
			t.Setenv(k, v)
		}
		_, opts, err := (&command{stderr: &bytes.Buffer{}}).parse("next", nil)
		if err == nil && (c.err != "" || text(opts.Get("host")) != c.host) || err != nil && err.Error() != c.err {
			t.Errorf("%+v: %s, %v", c, text(opts.Get("host")), err)
		}
	}
}

func TestPrintStatus(t *testing.T) {
	for in, want := range map[string]string{
		`{}`: "nothing queued\n",
		`{"state": "stopped", "index": 1, "position": 5, "duration": 60, "message": "Stopped on the TV", "queue": [{"title": "a"}, {"title": "b"}]}`: "stopped  (Stopped on the TV)\n   1. a\n▶  2. b\n",
		`{"state": "playing", "index": 0, "position": 3725, "duration": 7200, "queue": [{"title": "a"}]}`:                                            "playing  1:02:05 / 2:00:00\n▶  1. a\n",
		`{"state": "playing", "index": 0, "position": 3, "duration": 0, "queue": [{"title": "a"}]}`:                                                  "playing\n▶  1. a\n",
		`{"state": "paused", "index": 0, "position": 3, "duration": 9, "leader": "b", "queue": [{"title": "a"}], "group": [{"name": "salón", "state": "error", "message": "no"},
		  {"name": "b", "state": "playing", "position": 61}, {"name": "c", "state": "playing", "position": 61, "mode": "tvapp"}]}`: "paused  0:03 / 0:09\n" +
			"  salón  error  (no)\n  b      playing  1:01  [leader]\n  c      playing\n▶  1. a\n",
	} {
		v, err := py.Load([]byte(in))
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		(&command{stdout: &b}).printStatus(py.AsObject(v))
		if b.String() != want {
			t.Errorf("%s:\n%s\nnot\n%s", in, b.String(), want)
		}
	}
}

// TestInBeamsLog: the line beam leaves to cast, or the reason beam reads for its own.
func TestInBeamsLog(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	log := func() string {
		data, _ := os.ReadFile(h.path("state/rimokon/beam.log"))
		os.Remove(h.path("state/rimokon/beam.log"))
		return string(data)
	}
	gone := "play"
	h.cast(gone, "/v/secret.mp4")
	if l := log(); !strings.Contains(l, " cast ERROR ") || !strings.Contains(l, "no such file") || strings.Contains(l, "secret") {
		t.Error("by itself: ", l)
	}
	h.env = append(h.env, "BEAM_LOG_CMD=cast play", "BEAM_LOG_START=1")
	h.cast(gone, "/v/secret.mp4")
	if l := log(); !strings.Contains(l, " beam ERROR ") || !strings.Contains(l, "cast play: exit 1 in ") || strings.Contains(l, "secret") || strings.Contains(l, " cast ERROR ") {
		t.Error("as beam: ", l)
	}
	h.env[len(h.env)-2] = "BEAM_LOG_CMD=cast play; rm /v/secret.mp4"
	h.cast("status")
	if l := log(); l != "" {
		t.Error("not a command of beam's: ", l)
	}
	errFile := h.path("why")
	h.env = append(h.env[:len(h.env)-2], "BEAM_ERRFILE="+errFile)
	h.cast(gone, "/v/secret.mp4")
	if l := log(); l != "" {
		t.Error("under beam: ", l)
	}
	if data, _ := os.ReadFile(errFile); !strings.HasPrefix(string(data), "no such file") || strings.Contains(string(data), "secret") {
		t.Errorf("%q", data)
	}
	// The service isn't beam's command: it keeps none of these
	h.ok("", "resync")
	if env, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(h.pid()), "environ")); err == nil && bytes.Contains(env, []byte("BEAM_ERRFILE")) {
		t.Error("the service has BEAM_ERRFILE")
	}
}
