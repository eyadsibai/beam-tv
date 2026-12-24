package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/shared/image"
	"github.com/eyadsibai/beam-tv/core/internal/shared/installhint"
)

// fakeDriver connects to its session, whatever the mode, noting the mode.
type fakeDriver struct {
	s     device.Session
	modes *[]device.PairMode
}

func (d fakeDriver) Info() device.Info { return device.Info{Kind: "fake", Name: "den"} }
func (d fakeDriver) Connect(ctx context.Context, mode device.PairMode) (device.Session, error) {
	if d.modes != nil {
		*d.modes = append(*d.modes, mode)
	}
	return d.s, nil
}

// bareTV is a Session with none of the optional features.
type bareTV struct{ device.Session }

func (bareTV) Close() error { return nil }

// screenTV has them all: it notes what it was asked to do.
type screenTV struct {
	bareTV
	keyboard bool
	shot     *image.Shot
	shotErr  error
	did      []string
}

func (t *screenTV) Open(ctx context.Context, url string) error {
	t.did = append(t.did, "open "+url)
	return nil
}
func (t *screenTV) KeyboardOpen(ctx context.Context) (bool, error) { return t.keyboard, nil }
func (t *screenTV) Type(ctx context.Context, text string, enter bool) error {
	t.did = append(t.did, fmt.Sprintf("type %q %v", text, enter))
	return nil
}
func (t *screenTV) GridType(ctx context.Context, text string, replace bool) error {
	t.did = append(t.did, fmt.Sprintf("gridtype %q %v", text, replace))
	return nil
}
func (t *screenTV) Media(ctx context.Context, action string) error {
	if action == "ff" {
		return device.Wrap(device.ErrRefused, "404 no such service", nil)
	}
	t.did = append(t.did, action)
	return nil
}
func (t *screenTV) Shot(ctx context.Context) (*image.Shot, error) { return t.shot, t.shotErr }

func runOn(t *testing.T, s device.Session, f func(c *command) int) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	c := &command{beam: &beam{stdout: &out, stderr: &errOut}, drv: fakeDriver{s: s}}
	code = f(c)
	return code, out.String(), errOut.String()
}

func TestTypeWarnsWithoutTheKeyboardAndTypesAnyway(t *testing.T) {
	tv := &screenTV{}
	code, out, errOut := runOn(t, tv, func(c *command) int { return c.typeText(context.Background(), []string{"hello", "world"}) })
	if code != 0 || out != "" || errOut != "lgtv: warning: "+noKeyboard("rimokon tv")+"\n" {
		t.Errorf("exit %d, %q, %q", code, out, errOut)
	}
	tv.keyboard = true
	if code, _, errOut := runOn(t, tv, func(c *command) int { return c.typeText(context.Background(), []string{"--enter"}) }); code != 0 || errOut != "" {
		t.Errorf("--enter alone: exit %d, %q", code, errOut)
	}
	if want := []string{`type "hello world" false`, `type "" true`}; strings.Join(tv.did, "|") != strings.Join(want, "|") {
		t.Errorf("typed %q", tv.did)
	}
	usage := "lgtv: usage: rimokon tv type [--enter] <text> | --stdin   (with the TV's keyboard open)\n"
	for _, args := range [][]string{nil, {"--stdin", "x"}} {
		if code, _, errOut := runOn(t, tv, func(c *command) int { return c.typeText(context.Background(), args) }); code != 1 || errOut != usage {
			t.Errorf("%q: exit %d, %q", args, code, errOut)
		}
	}
}

func TestOpenGridtypeAndMedia(t *testing.T) {
	tv := &screenTV{}
	bg := context.Background()
	for _, f := range []func(c *command) int{
		func(c *command) int { return c.open(bg, []string{"https://example.com/x?a=1"}) },
		func(c *command) int { return c.gridType(bg, []string{"--replace", "dune", "two"}) },
		func(c *command) int { return c.gridType(bg, []string{"x"}) },
		func(c *command) int { return c.gridType(bg, []string{"--", "--help", "--replace"}) },
		func(c *command) int { return c.media(bg, "pause") },
	} {
		if code, out, errOut := runOn(t, tv, f); code != 0 || out != "" || errOut != "" {
			t.Errorf("exit %d, %q, %q", code, out, errOut)
		}
	}
	want := []string{"open https://example.com/x?a=1", `gridtype "dune two" true`, `gridtype "x" false`, `gridtype "--help --replace" false`, "pause"}
	if strings.Join(tv.did, "|") != strings.Join(want, "|") {
		t.Errorf("did %q", tv.did)
	}
	for _, c := range []struct {
		f   func(c *command) int
		err string
	}{
		{func(c *command) int { return c.open(bg, nil) }, "lgtv: usage: rimokon tv open <url> | --stdin\n"},
		{func(c *command) int { return c.open(bg, []string{"a", "b"}) }, "lgtv: usage: rimokon tv open <url> | --stdin\n"},
		{func(c *command) int { return c.gridType(bg, nil) },
			"lgtv: usage: rimokon tv gridtype [--replace] <text>   (Plex, Prime Video or Shahid, search open)\n"},
		{func(c *command) int { return c.media(bg, "ff") }, "lgtv: ff failed: 404 no such service\n"},
	} {
		if code, _, errOut := runOn(t, tv, c.f); code != 1 || errOut != c.err {
			t.Errorf("exit %d, %q, want %q", code, errOut, c.err)
		}
	}
}

// A TV without the feature says so, as every driver will: exit 2.
func TestWhatATVCantDo(t *testing.T) {
	bg := context.Background()
	for _, c := range []struct {
		f    func(c *command) int
		what string
	}{
		{func(c *command) int { return c.open(bg, []string{"https://example.com"}) }, "open a link"},
		{func(c *command) int { return c.typeText(bg, []string{"hi"}) }, "type"},
		{func(c *command) int { return c.gridType(bg, []string{"hi"}) }, "type on an app's letter grid"},
		{func(c *command) int { return c.shot(bg, nil) }, "take a screenshot"},
		{func(c *command) int { return c.peek(bg, nil) }, "take a screenshot"},
		{func(c *command) int { return c.media(bg, "play") }, "play"},
		{func(c *command) int { return c.devmodeOn(bg, c.drv, nil) }, "renew a developer mode"},
	} {
		if code, _, errOut := runOn(t, bareTV{}, c.f); code != 2 || errOut != "rimokon: the den (fake) can't "+c.what+"\n" {
			t.Errorf("exit %d, %q", code, errOut)
		}
	}
}

func TestShot(t *testing.T) {
	home := sandbox(t, "")
	pictures := filepath.Join(home, "pics")
	t.Setenv("XDG_PICTURES_DIR", pictures)
	t.Chdir(home)
	black := image.FromRGB(2, 2, make([]byte, 12))
	black.Data = []byte{0xff, 0xd8, 0xff, 0xe0, 'j', 'p', 'g'} // the TV's own JPEG, kept for a .jpg
	tv := &screenTV{shot: black}
	bg := context.Background()
	note := "note: " + image.BlackNote + "\n"

	code, out, errOut := runOn(t, tv, func(c *command) int { return c.shot(bg, nil) })
	if code != 0 || errOut != note || !regexp.MustCompile(`^`+regexp.QuoteMeta(pictures)+`/tv-\d{8}-\d{6}\.png\n$`).MatchString(out) {
		t.Fatalf("exit %d, %q, %q", code, out, errOut)
	}
	if data, err := os.ReadFile(strings.TrimSpace(out)); err != nil || !bytes.HasPrefix(data, []byte("\x89PNG")) {
		t.Errorf("the default file: %v %q", err, data[:min(8, len(data))])
	}
	if code, _, errOut := runOn(t, tv, func(c *command) int { return c.shot(bg, []string{"./a//tv.JPG"}) }); code != 1 ||
		errOut != note+"lgtv: [Errno 2] No such file or directory: 'a/tv.JPG'\n" {
		t.Errorf("a .jpg in a folder that isn't there: exit %d, %q", code, errOut)
	}
	os.Mkdir("a", 0o755)
	if code, out, _ := runOn(t, tv, func(c *command) int { return c.shot(bg, []string{"./a//tv.JPG"}) }); code != 0 || out != "a/tv.JPG\n" {
		t.Errorf("a .jpg: exit %d, %q", code, out)
	}
	if data, _ := os.ReadFile("a/tv.JPG"); !bytes.Equal(data, black.Data) {
		t.Errorf("a .jpg isn't the TV's own picture: %q", data)
	}
	if code, out, _ := runOn(t, tv, func(c *command) int { return c.shot(bg, []string{"-"}) }); code != 0 || !strings.HasPrefix(out, "\x89PNG") {
		t.Errorf("to stdout: exit %d, %q", code, out[:min(8, len(out))])
	}
	if code, _, errOut := runOn(t, tv, func(c *command) int { return c.shot(bg, []string{"tv.gif"}) }); code != 1 || errOut != "lgtv: rimokon tv shot saves a .png or a .jpg\n" {
		t.Errorf("a .gif: exit %d, %q", code, errOut)
	}
	tv.shotErr = device.Wrap(device.ErrNoAnswer, "the TV didn't answer", nil)
	if code, _, errOut := runOn(t, tv, func(c *command) int { return c.shot(bg, []string{"x.png"}) }); code != 1 || errOut != "lgtv: shot failed: the TV didn't answer\n" {
		t.Errorf("no answer: exit %d, %q", code, errOut)
	}
}

// peek's interval: at least 0.3 s as Python has it, and a huge or infinite one held to a
// million seconds rather than overflowing into a negative wait that asks the TV nonstop.
func TestPeekEvery(t *testing.T) {
	for _, c := range []struct {
		secs float64
		want time.Duration
	}{
		{0, 300 * time.Millisecond}, {-5, 300 * time.Millisecond}, {math.NaN(), 300 * time.Millisecond},
		{2.5, 2500 * time.Millisecond}, {1e10, 1e6 * time.Second}, {math.Inf(1), 1e6 * time.Second},
	} {
		if got := peekEvery(c.secs); got != c.want {
			t.Errorf("peekEvery(%v) = %v, want %v", c.secs, got, c.want)
		}
	}
}

func TestPeekUsage(t *testing.T) {
	sandbox(t, "")
	t.Setenv("PATH", t.TempDir()) // no mpv
	bg := context.Background()
	tv := &screenTV{}
	if code, _, errOut := runOn(t, tv, func(c *command) int { return c.peek(bg, []string{"soon"}) }); code != 1 || errOut != "lgtv: usage: rimokon tv peek [seconds between frames]\n" {
		t.Errorf("exit %d, %q", code, errOut)
	}
	if code, _, errOut := runOn(t, tv, func(c *command) int { return c.peek(bg, nil) }); code != 1 || errOut != "lgtv: peek needs mpv to show the TV's screen ("+installhint.MPV.Hint()+")\n" {
		t.Errorf("exit %d, %q", code, errOut)
	}
}

func TestPairAsksAgain(t *testing.T) {
	var modes []device.PairMode
	var out bytes.Buffer
	c := &command{beam: &beam{stdout: &out, stderr: &bytes.Buffer{}}, drv: fakeDriver{s: bareTV{}, modes: &modes}}
	if code := c.pair(context.Background(), nil); code != 0 || out.String() != "paired.\n" || len(modes) != 1 || modes[0] != device.PairAgain {
		t.Errorf("exit %d, %q, modes %v", code, out.String(), modes)
	}
}

// beam devmode renew with no TV named renews every LG TV with a token saved; named, or
// with another subcommand, only that one. LG's server is a stand-in here.
func TestDevmodeRenewsEveryLGTV(t *testing.T) {
	home := sandbox(t, "default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '127.0.0.8'\n[tv.box]\nkind = 'samsung'\nhost = '127.0.0.9'\n[tv.den]\nkind = 'lg'\nhost = '127.0.0.7'\n[tv.attic]\nkind = 'lg'\nhost = '127.0.0.6'\n")
	keys := filepath.Join(home, "config", "beam", "keys")
	os.MkdirAll(keys, 0o700)
	for name, tok := range map[string]string{"living": "livingToken1", "den": "denToken123", "box": "boxToken123", "attic": ""} {
		os.WriteFile(filepath.Join(keys, name+".lg-devmode-token"), []byte(tok), 0o600)
	}
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, filepath.Base(r.URL.Path)+" "+r.URL.Query().Get("sessionToken"))
		mu.Unlock()
		if r.URL.Query().Get("sessionToken") == "denToken123" {
			fmt.Fprint(w, `{"result": "fail", "errorMsg": "Invalid session token"}`)
			return
		}
		fmt.Fprint(w, `{"result": "success", "errorMsg": "512:00:00"}`)
	}))
	defer srv.Close()
	t.Setenv("LGTV_DEVMODE_URL", srv.URL)
	t.Setenv("LGTV_DEVMODE_TOKEN", "")

	// beam exports the settings and the TV picked, as the bash beam does for what it runs:
	// put back after the test, and BEAM_TV cleared before each run, as a new process has it
	for _, k := range []string{"BEAM_TV_living", "BEAM_TV_box", "BEAM_TV_den", "BEAM_TV_attic", "BEAM_TV_KIND", "BEAM_TV_HOST"} {
		t.Setenv(k, "")
	}
	runBeam := func(args ...string) (int, string, string) {
		os.Setenv("BEAM_TV", "")
		var out, errOut bytes.Buffer
		b := &beam{stdout: &out, stderr: &errOut}
		return b.run(context.Background(), args), out.String(), errOut.String()
	}
	code, out, errOut := runBeam("devmode", "renew")
	if code != 1 || out != "Developer Mode session renewed (512:00:00 remaining)\n" ||
		errOut != "lgtv: LG refused the Developer Mode token (Invalid session token)\n" {
		t.Errorf("renew: exit %d, %q, %q", code, out, errOut)
	}
	want := "ResetDevModeSession.dev livingToken1|CheckDevModeSession.dev livingToken1|ResetDevModeSession.dev denToken123"
	if got := strings.Join(seen, "|"); got != want {
		t.Errorf("asked %s", got)
	}
	seen = nil
	if code, out, errOut := runBeam("living", "devmode", "status"); code != 0 || out != "Developer Mode session: 512:00:00 remaining\n" || errOut != "" {
		t.Errorf("status: exit %d, %q, %q", code, out, errOut)
	}
	if code, _, _ := runBeam("-t", "living", "devmode", "renew"); code != 0 {
		t.Errorf("renew, the TV named: exit %d", code)
	}
	if got := strings.Join(seen, "|"); got != "CheckDevModeSession.dev livingToken1|ResetDevModeSession.dev livingToken1|CheckDevModeSession.dev livingToken1" {
		t.Errorf("asked %s", got)
	}
	// none with a token: the current TV's says so
	for _, name := range []string{"living", "den"} {
		os.Remove(filepath.Join(keys, name+".lg-devmode-token"))
	}
	if code, _, errOut := runBeam("devmode", "renew"); code != 1 || !strings.HasPrefix(errOut, "lgtv: no Developer Mode token saved") {
		t.Errorf("no token: exit %d, %q", code, errOut)
	}
	if code, out, errOut := runBeam("devmode", "renew", "--quiet"); code != 0 || out != "" || errOut != "" {
		t.Errorf("no token, quiet: exit %d, %q, %q", code, out, errOut)
	}
	if code, _, errOut := runBeam("devmode", "frob"); code != 1 ||
		errOut != "lgtv: usage: rimokon tv devmode [renew [--quiet] | status | fetch | set <token> | gui | install moonlight]\n" {
		t.Errorf("frob: exit %d, %q", code, errOut)
	}
	if _, err := os.Stat(filepath.Join(home, "config", "beam", "keys", "box.lg-devmode-token")); errors.Is(err, os.ErrNotExist) {
		t.Error("the samsung TV's file went")
	}
}

// A scene's line devmode renew, the scene told no TV, renews every LG TV's session, though the
// current TV, which the line is run for, is a Samsung: as beam devmode renew on its own.
func TestSceneDevmodeRenewWithAnotherKindCurrent(t *testing.T) {
	home := sandbox(t, "default = 'box'\n[tv.box]\nkind = 'samsung'\nhost = '127.0.0.9'\n[tv.living]\nkind = 'lg'\nhost = '127.0.0.8'\n")
	keys := filepath.Join(home, "config", "beam", "keys")
	if err := os.MkdirAll(keys, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(keys, "living.lg-devmode-token"), []byte("livingToken1"), 0o600); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, filepath.Base(r.URL.Path)+" "+r.URL.Query().Get("sessionToken"))
		mu.Unlock()
		fmt.Fprint(w, `{"result": "success", "errorMsg": "512:00:00"}`)
	}))
	defer srv.Close()
	t.Setenv("LGTV_DEVMODE_URL", srv.URL)
	t.Setenv("LGTV_DEVMODE_TOKEN", "")
	for _, k := range []string{"BEAM_TV_box", "BEAM_TV_living", "BEAM_TV_KIND", "BEAM_TV_HOST"} {
		t.Setenv(k, "")
	}
	// What sceneLine gives the line: BEAM_TV, the scene's TV, and BEAM_SCENE_TV, none
	t.Setenv("BEAM_TV", "box")
	var out, errOut bytes.Buffer
	b := &beam{stdout: &out, stderr: &errOut, inScene: true}
	if code := b.run(context.Background(), []string{"devmode", "renew"}); code != 0 ||
		out.String() != "Developer Mode session renewed (512:00:00 remaining)\n" || errOut.String() != "" {
		t.Errorf("exit %d, %q, %q", code, out.String(), errOut.String())
	}
	if got := strings.Join(seen, "|"); got != "ResetDevModeSession.dev livingToken1|CheckDevModeSession.dev livingToken1" {
		t.Errorf("asked %s", got)
	}
}

// countedScreen reports each capture before the corresponding socket write.
type countedScreen struct {
	*screenTV
	calls atomic.Int64
}

func (s *countedScreen) Shot(ctx context.Context) (*image.Shot, error) {
	s.calls.Add(1)
	return s.screenTV.Shot(ctx)
}

// An mpv that stops reading its socket can't hold beam up: once stopped, peek returns
// even with a frame's write blocked on the full socket.
func TestPeekStopsWithMpvNotReading(t *testing.T) {
	mpv := newMPVStandIn(t, "block")
	ctx, cancel := context.WithCancel(context.Background())
	tv := &countedScreen{screenTV: &screenTV{shot: &image.Shot{Data: bytes.Repeat([]byte{1}, 64), W: 1, H: 1, RGB: []byte{9, 9, 9}}}}
	// io.Discard: mpv's output and beam's are written from two goroutines
	c := &command{beam: &beam{stdout: io.Discard, stderr: io.Discard}, drv: fakeDriver{s: tv}}
	done := make(chan struct{})
	var code int
	var peekErr error
	go func() {
		code, peekErr = c.peekIn(ctx, peeker{tv, "LG TV", "jpg", image.LooksBlack, func(error) bool { return true }}, mpv.exe, 0)
		close(done)
	}()
	defer func() {
		cancel()
		select {
		case <-done:
			return
		default:
			// Even a planted cancellation bug releases the private subprocess.
			if err := os.WriteFile(mpv.stop, nil, 0o600); err != nil {
				t.Error(err)
			}
		}
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("peek did not return after the stand-in was released")
		}
	}()

	mpv.waitReady(t)
	// Wait for captures to stop while the connected stand-in isn't reading.
	// The zero interval means a capture count that settles indicates the
	// writer has been held up by the socket, not a scheduled frame delay.
	deadline := time.Now().Add(10 * time.Second)
	last, quiet := tv.calls.Load(), time.Now()
	for {
		select {
		case <-done:
			t.Fatal("peek ended before it was cancelled")
		default:
		}
		if calls := tv.calls.Load(); calls != last {
			last, quiet = calls, time.Now()
		}
		if last > 0 && time.Since(quiet) >= 300*time.Millisecond {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("peek never reached a blocked write")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
		if code != 0 || peekErr != nil {
			t.Errorf("cancelled peek: exit %d, %v", code, peekErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("peek is still blocked writing to mpv after it was stopped")
	}
}

// A stop wins over the time being up, even when both are ready: no capture after mpv
// has gone.
func TestWaitUnless(t *testing.T) {
	open, closed := make(chan struct{}), make(chan struct{})
	close(closed)
	for i := 0; i < 1000; i++ {
		if waitUnless(0, open, closed, open) || waitUnless(0, open, open, closed) || waitUnless(0, closed, open, open) {
			t.Fatal("waitUnless said go on with a stop closed")
		}
	}
	if !waitUnless(time.Millisecond, open, open, nil) {
		t.Error("waitUnless stopped with nothing closed")
	}
	start := time.Now()
	go func() { time.Sleep(20 * time.Millisecond); close(open) }()
	if waitUnless(time.Minute, open, nil, nil) || time.Since(start) > 10*time.Second {
		t.Error("waitUnless didn't stop when a stop closed")
	}
}

// xdg-user-dir leaving a child holding its stdout can't hold beam shot up.
func TestRunOutputBounded(t *testing.T) {
	dir := t.TempDir()
	write := func(script string) {
		if err := os.WriteFile(filepath.Join(dir, "helper"), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// sleep by its full path, found before PATH changes: a Nix build has no /usr/bin/sleep,
	// and a helper whose sleep can't start holds nothing open
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("no sleep to hold stdout open with")
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	for _, c := range []struct {
		script, out string
		ok          bool
	}{
		{"echo /pics\n", "/pics\n", true},
		{"echo /pics; exit 3\n", "/pics\n", true},       // a nonzero exit keeps its output, as run(check=False)
		{"echo /pics; " + sleep + " 30 &\n", "", false}, // exits, its child holds stdout
		{"echo /pics; " + sleep + " 30 & " + sleep + " 30\n", "", false},
	} {
		write(c.script)
		start := time.Now()
		out, ok := runOutput(time.Second, "helper")
		if out != c.out || ok != c.ok || time.Since(start) > 5*time.Second {
			t.Errorf("%q: %q %v after %v", c.script, out, ok, time.Since(start))
		}
	}
}
