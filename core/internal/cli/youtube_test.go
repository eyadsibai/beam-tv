package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/shared/installhint"
)

// ytDriver is a TV that plays YouTube and searches it on screen, noting what it's asked.
type ytDriver struct {
	fakeDriver
	did     *[]string
	off     bool  // AwaitOn wakes it
	playErr error // what PlayYouTube fails with
}

func (d ytDriver) PlayYouTube(ctx context.Context, link string, say func(string)) error {
	*d.did = append(*d.did, "play "+link)
	say("waiting for the TV's YouTube app")
	return d.playErr
}

func (d ytDriver) AwaitOn(ctx context.Context, say func(string)) error {
	if d.off {
		say("the TV is off: turning it on")
	}
	*d.did = append(*d.did, "await")
	return nil
}

type ytTV struct {
	bareTV
	did  *[]string
	line string
	err  error
	hang chan struct{} // set: the search waits on it, deaf to ctx (a TV that doesn't answer)
}

func (t ytTV) SearchYouTube(ctx context.Context, query string, say func(string)) (string, error) {
	*t.did = append(*t.did, "search "+query)
	if t.hang != nil {
		<-t.hang
	}
	return t.line, t.err
}

// A Cast device's link on stdin reaches the device as the video's ID, the first line's only.
func TestChromecastYouTubeFromStdin(t *testing.T) {
	stdinFrom(t, "https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=42\nhttps://youtu.be/aaaaaaaaaaa\n")
	var out, errOut bytes.Buffer
	var did []string
	c := &command{beam: &beam{stdout: &out, stderr: &errOut}, kind: "chromecast", drv: ytDriver{did: &did}}
	if code := c.youtube(context.Background(), []string{"--stdin"}); code != 0 || strings.Join(did, ",") != "play dQw4w9WgXcQ" {
		t.Errorf("exit %d, %q, did %v", code, errOut.String(), did)
	}
}

// stdinFrom makes os.Stdin a file holding data, for the test.
func stdinFrom(t *testing.T, data string) {
	t.Helper()
	f := filepath.Join(t.TempDir(), "stdin")
	if err := os.WriteFile(f, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	in, err := os.Open(f)
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = in
	t.Cleanup(func() { os.Stdin = old; in.Close() })
}

func runYT(t *testing.T, d ytDriver, f func(c *command) int) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	c := &command{beam: &beam{stdout: &out, stderr: &errOut}, drv: d}
	code = f(c)
	return code, out.String(), errOut.String()
}

func TestYoutubePlays(t *testing.T) {
	var did []string
	d := ytDriver{did: &did}
	code, out, errOut := runYT(t, d, func(c *command) int { return c.youtube(context.Background(), []string{"https://youtu.be/x"}) })
	if code != 0 || out != "waiting for the TV's YouTube app\n" || errOut != "" || did[0] != "play https://youtu.be/x" {
		t.Errorf("%d %q %q %q", code, out, errOut, did)
	}
	d.playErr = device.Errorf(device.ErrUnreachable, "the TV doesn't answer; is it on?")
	if code, _, errOut := runYT(t, d, func(c *command) int { return c.youtube(context.Background(), []string{"x"}) }); code != 1 ||
		errOut != "lgtv: the TV doesn't answer; is it on?\n" {
		t.Errorf("an error: %d %q", code, errOut)
	}
	stdinFrom(t, "  https://youtu.be/y  \nmore\n")
	did = nil
	if code, _, _ := runYT(t, ytDriver{did: &did}, func(c *command) int { return c.youtube(context.Background(), []string{"--stdin"}) }); code != 0 ||
		did[0] != "play https://youtu.be/y" {
		t.Errorf("--stdin: %d %q", code, did)
	}
	for _, args := range [][]string{nil, {"a", "b"}, {"--stdin", "a"}} {
		did = nil
		code, _, errOut := runYT(t, ytDriver{did: &did}, func(c *command) int { return c.youtube(context.Background(), args) })
		if code != 1 || errOut != "lgtv: usage: rimokon tv youtube <url|id> | --stdin\n" || did != nil {
			t.Errorf("%q: %d %q %q", args, code, errOut, did)
		}
	}
}

func TestYoutubeSearchOnTV(t *testing.T) {
	var did []string
	s := ytTV{did: &did, line: "the results are on the TV: pick one with the arrows"}
	d := ytDriver{fakeDriver: fakeDriver{s: s}, did: &did, off: true}
	code, out, errOut := runYT(t, d, func(c *command) int {
		return c.youtubeSearch(context.Background(), []string{"--on-tv", " nature", "documentary "})
	})
	if code != 0 || out != "the TV is off: turning it on\nthe results are on the TV: pick one with the arrows\n" || errOut != "" {
		t.Errorf("%d %q %q", code, out, errOut)
	}
	if strings.Join(did, "|") != "await|search nature documentary" {
		t.Errorf("did %q", did)
	}
	did = nil
	s.err = device.Wrap(device.ErrRefused, "401 insufficient permissions", nil)
	d.fakeDriver.s = s
	if code, _, errOut := runYT(t, d, func(c *command) int { return c.youtubeSearch(context.Background(), []string{"--on-tv", "x"}) }); code != 1 ||
		errOut != "lgtv: ytsearch failed: 401 insufficient permissions\n" {
		t.Errorf("refused: %d %q", code, errOut)
	}
	// Ctrl-C ends a search that waits on the TV at once, whatever it waits on
	hang := make(chan struct{})
	defer close(hang)
	var hung []string // its own: the search goroutine is still writing it when the run ends
	d.fakeDriver.s = ytTV{did: &hung, hang: hang}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	start := time.Now()
	if code, out, errOut := runYT(t, d, func(c *command) int { return c.youtubeSearch(ctx, []string{"--on-tv", "x"}) }); code != 130 ||
		out != "the TV is off: turning it on\n" || errOut != "" || time.Since(start) > 5*time.Second {
		t.Errorf("Ctrl-C: %d %q %q after %v", code, out, errOut, time.Since(start))
	}
	// a link is refused before the TV is asked anything
	did = nil
	code, _, errOut = runYT(t, d, func(c *command) int {
		return c.youtubeSearch(context.Background(), []string{"--on-tv", "https://youtu.be/dQw4w9WgXcQ?t=s3cret"})
	})
	if code != 1 || did != nil || !strings.HasPrefix(errOut, "lgtv: that's a link, not a search") || strings.Contains(errOut, "s3cret") {
		t.Errorf("a link: %d %q %q", code, errOut, did)
	}
}

func TestYoutubeSearchArguments(t *testing.T) {
	t.Setenv("LC_ALL", "C")
	usage := "rimokon: usage: rimokon youtube search [--on-tv] <query> | --stdin\n"
	for _, c := range []struct {
		args  []string
		stdin string
		code  int
		err   string
	}{
		{nil, "", 1, usage},
		{[]string{"--on-tv"}, "", 1, usage},
		{[]string{"--on-tv", " \t"}, "", 1, usage},
		{[]string{"--stdin", "x"}, "y\n", 1, usage},
		{[]string{"--on-tv", "--stdin"}, " \n", 1, usage},
		{[]string{"--on-tv", "--stdin"}, "", 1, usage},
		{[]string{"--on-tv", "--stdin"}, "\xff\n", 1, "lgtv: what came on stdin isn't UTF-8 text\n"},
		{[]string{"--stdin"}, "\xff\n", 2, "rimokon: what came on stdin isn't UTF-8 text\n"},
		{[]string{"--stdin"}, strings.Repeat("a", 20000), 2, "rimokon: the line on stdin is longer than 16 KB\n"},
		{[]string{"--on-tv", " "}, "", 1, "lgtv: nothing came on stdin\n"}, // not bash's white space in C
	} {
		stdinFrom(t, c.stdin)
		var did []string
		code, _, errOut := runYT(t, ytDriver{did: &did}, func(cmd *command) int { return cmd.youtubeSearch(context.Background(), c.args) })
		if code != c.code || errOut != c.err || did != nil {
			t.Errorf("%q %q: %d %q %q", c.args, c.stdin, code, errOut, did)
		}
	}
}

func TestBashSpace(t *testing.T) {
	for _, c := range []struct {
		locale string
		r      rune
		want   bool
	}{
		{"C", ' ', true}, {"C", '\v', true}, {"C", ' ', false}, {"en_US.UTF-8", ' ', true},
		{"C.utf8", '　', true}, {"C.UTF-8", ' ', false}, {"C.UTF-8", ' ', false}, {"C.UTF-8", 'x', false},
	} {
		t.Setenv("LC_ALL", c.locale)
		if got := bashSpace()(c.r); got != c.want {
			t.Errorf("%s %U: %v", c.locale, c.r, got)
		}
	}
	t.Setenv("LC_ALL", "")
	t.Setenv("LC_CTYPE", "")
	t.Setenv("LANG", "de_DE.UTF-8")
	if !bashSpace()(' ') {
		t.Error("LANG is the locale when LC_ALL and LC_CTYPE aren't set")
	}
}

func TestBashReadLine(t *testing.T) {
	for in, want := range map[string]string{"a\x00b \nc\n": "ab ", "no newline": "no newline", "\n": "", "": ""} {
		if got := bashReadLine(strings.NewReader(in)); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
	if got := bashReadLine(strings.NewReader(strings.Repeat("a", 1<<20))); len(got) > 16*1024+3 {
		t.Errorf("read %d bytes", len(got))
	}
}

func TestSearchListedHere(t *testing.T) {
	dir := t.TempDir()
	seen := filepath.Join(dir, "seen")
	script := "#!/bin/sh\nwhile IFS= read -r l; do printf '%s\\n' \"$l\"; done > '" + seen + "'\n" +
		`echo '{"entries": [{"id": "aaaaaaaaaaa", "title": "Rain", "duration": 60, "view_count": 3}, {"title": "no id"}]}'` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "yt-dlp"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	var did []string
	code, out, errOut := runYT(t, ytDriver{did: &did}, func(c *command) int {
		return c.youtubeSearch(context.Background(), []string{"cats", "#shorts", "it's"})
	})
	if code != 0 || errOut != "" || did != nil ||
		out != `{"id": "aaaaaaaaaaa", "title": "Rain", "channel": "", "duration": 60, "live": false, "views": 3}`+"\n" {
		t.Errorf("%d %q %q", code, out, errOut)
	}
	if b, _ := os.ReadFile(seen); string(b) != `'ytsearch15:cats #shorts it'"'"'s'`+"\n" {
		t.Errorf("yt-dlp's stdin: %q", b)
	}
	if err := os.WriteFile(filepath.Join(dir, "yt-dlp"), []byte("#!/bin/sh\necho notjson\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := runYT(t, ytDriver{did: &did}, func(c *command) int { return c.youtubeSearch(context.Background(), []string{"x"}) }); code != 2 ||
		out != "" || errOut != "rimokon: yt-dlp's answer isn't JSON\n" {
		t.Errorf("not JSON: %d %q %q", code, out, errOut)
	}
	t.Setenv("PATH", t.TempDir())
	if code, _, errOut := runYT(t, ytDriver{did: &did}, func(c *command) int { return c.youtubeSearch(context.Background(), []string{"x"}) }); code != 1 ||
		errOut != "rimokon: YouTube search needs yt-dlp ("+installhint.YTDLP.Hint()+")\n" {
		t.Errorf("no yt-dlp: %d %q", code, errOut)
	}
}

// interruptedTV has a Ctrl-C come as its search ends, and gives the result as if it hadn't.
type interruptedTV struct {
	bareTV
	t *testing.T
}

func (i interruptedTV) SearchYouTube(ctx context.Context, query string, say func(string)) (string, error) {
	signalled(i.t)
	<-ctx.Done()
	return "found", nil
}

// unreachable has one come as it fails to connect.
type unreachable struct {
	fakeDriver
	t *testing.T
}

func (u unreachable) Connect(context.Context, device.PairMode) (device.Session, error) {
	signalled(u.t)
	return nil, device.Errorf(device.ErrNoAnswer, "no answer")
}

// Ctrl-C wins when it comes together with the search's end, or the connection's failure: beam
// ends by it. (Run many times: which of two that are ready select takes is chance.)
func TestYoutubeSearchInterruptedAtTheSameTime(t *testing.T) {
	for name, drv := range map[string]device.Driver{
		"search": fakeDriver{s: interruptedTV{t: t}}, "connect": unreachable{t: t},
	} {
		for range 40 {
			var out, errOut bytes.Buffer
			c := &command{beam: &beam{stdout: &out, stderr: &errOut}, kind: "lg", drv: drv}
			if code := c.searchOnTV(context.Background(), "rain"); code != 130 || c.endBy != syscall.SIGINT || out.Len() != 0 {
				t.Fatalf("%s: exit %d, to end by %v; %q %q", name, code, c.endBy, out.String(), errOut.String())
			}
		}
	}
}

// One that came before the search: the TV isn't asked.
func TestYoutubeSearchInterruptedBeforeIt(t *testing.T) {
	var did []string
	var out, errOut bytes.Buffer
	c := &command{beam: &beam{stdout: &out, stderr: &errOut}, kind: "lg"}
	ctx, catching := untilSignal(context.Background())
	t.Cleanup(catching.stop)
	catching.ch <- os.Interrupt
	<-ctx.Done()
	code := c.searchOn(ctx, catching, ytTV{did: &did, line: "found"}, "rain")
	time.Sleep(50 * time.Millisecond) // a search would be asked behind its back
	if code != 130 || c.endBy != syscall.SIGINT || len(did) != 0 || out.Len() != 0 {
		t.Errorf("exit %d, to end by %v, asked %q, said %q", code, c.endBy, did, out.String())
	}
}
