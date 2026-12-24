package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	stdimage "image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/shared/image"
	"github.com/eyadsibai/beam-tv/core/internal/shared/installhint"
)

// adbDriver is a driver that does everything itself, with no session of beam's, as Android
// TV's does: it notes what it's asked.
type adbDriver struct {
	did    *[]string
	err    error
	apps   []device.App
	note   string
	shot   []byte
	play   *device.Playing
	landed time.Duration
	tty    *os.File
	check  func(context.Context) // run by CheckPeek
}

func (d *adbDriver) note1(format string, a ...any) error {
	*d.did = append(*d.did, fmt.Sprintf(format, a...))
	return d.err
}
func (d *adbDriver) Info() device.Info { return device.Info{Kind: "androidtv", Name: "den"} }
func (d *adbDriver) Connect(context.Context, device.PairMode) (device.Session, error) {
	d.note1("connect")
	return nil, device.ErrUnreachable
}
func (d *adbDriver) CloseApp(_ context.Context, words []string) (string, error) {
	return "com.x", d.note1("close %s", strings.Join(words, "|"))
}
func (d *adbDriver) ListApps(_ context.Context, installed bool) ([]device.App, string, error) {
	return append([]device.App(nil), d.apps...), d.note, d.note1("list %v", installed)
}
func (d *adbDriver) TypeText(_ context.Context, text string, enter, asKeys bool) error {
	return d.note1("type %q %v %v", text, enter, asKeys)
}
func (d *adbDriver) Shot(context.Context) (*image.Shot, error) {
	if err := d.note1("shot"); err != nil {
		return nil, err
	}
	return &image.Shot{Data: d.shot}, nil
}
func (d *adbDriver) CheckPeek(ctx context.Context) error {
	if d.check != nil {
		d.check(ctx)
	}
	return d.note1("check")
}
func (d *adbDriver) Playing(context.Context) (*device.Playing, error) { return d.play, d.err }
func (d *adbDriver) Seek(_ context.Context, to time.Duration, relative bool) (time.Duration, error) {
	return d.landed, d.note1("seek %v %v", to, relative)
}
func (d *adbDriver) Remote(_ context.Context, tty *os.File, out io.Writer) error {
	d.tty = tty
	io.WriteString(out, "remote\n")
	return d.note1("remote")
}
func (d *adbDriver) ToolCommand(_ context.Context, name string, args []string, out io.Writer) error {
	fmt.Fprintln(out, "did", name)
	return d.note1("%s %s", name, strings.Join(args, "|"))
}

func aPNG(c color.Color, w, h int) []byte {
	m := stdimage.NewNRGBA(stdimage.Rect(0, 0, w, h))
	for i := range w * h {
		m.Set(i%w, i/w, c)
	}
	var b bytes.Buffer
	png.Encode(&b, m)
	return b.Bytes()
}

func TestWhatADriverDoesWithoutASession(t *testing.T) {
	ctx := context.Background()
	no := device.Errorf(device.ErrCantDo, "no")
	apps := []device.App{{ID: "com.z", Name: "zed"}, {ID: "com.a", Name: "Ay"}, {ID: "com.é", Name: "éa"}}
	film := &device.Playing{App: "Film", Package: "a.film", Title: "Amélie", Channel: "One", State: "playing", Position: 3725 * time.Second}
	dir := t.TempDir()
	black := aPNG(color.Black, 8, 8)
	for name, c := range map[string]struct {
		run  func(*command) int
		d    adbDriver
		code int
		out  string
		err  string
		did  string
	}{
		"close":            {run: func(c *command) int { return c.closeApp(ctx, []string{"my", "app"}) }, out: "closed com.x\n", did: "close my|app"},
		"close alone":      {run: func(c *command) int { return c.closeApp(ctx, nil) }, code: 1, err: "androidtv: usage: rimokon tv close <name|package>\n"},
		"close fails":      {run: func(c *command) int { return c.closeApp(ctx, []string{"x"}) }, d: adbDriver{err: no}, code: 1, err: "androidtv: no\n", did: "close x"},
		"apps":             {run: func(c *command) int { return c.appsAll(ctx, false) }, d: adbDriver{apps: apps}, out: "Ay                       com.a\nzed                      com.z\néa                       com.é\n", did: "list false"},
		"apps known":       {run: func(c *command) int { return c.tvApps(ctx, nil) }, d: adbDriver{apps: apps[:2], note: "(known)"}, out: "zed            com.z\nAy             com.a\n", err: "(known)\n", did: "list false"},
		"apps fail":        {run: func(c *command) int { return c.tvApps(ctx, nil) }, d: adbDriver{err: no}, code: 1, err: "androidtv: no\n", did: "list false"},
		"tv apps --json":   {run: func(c *command) int { return c.tvApps(ctx, []string{"--json"}) }, d: adbDriver{apps: apps[2:]}, out: `[{"id": "com.é", "name": "éa"}]` + "\n", did: "list true"},
		"apps --all json":  {run: func(c *command) int { return c.appsAll(ctx, true) }, d: adbDriver{apps: apps[:1]}, out: "[\n  {\n    \"id\": \"com.z\",\n    \"title\": \"zed\"\n  }\n]\n", did: "list true"},
		"tv apps x":        {run: func(c *command) int { return c.tvApps(ctx, []string{"--other"}) }, code: 1, err: "androidtv: usage: rimokon tv apps [--json]\n"},
		"type":             {run: func(c *command) int { return c.typeText(ctx, []string{"--enter", "a", "b"}) }, did: `type "a b" true false`},
		"type --adb":       {run: func(c *command) int { return c.typeText(ctx, []string{"a", "--adb"}) }, did: `type "a" false true`},
		"type nothing":     {run: func(c *command) int { return c.typeText(ctx, []string{"--enter"}) }, code: 1, err: "androidtv: usage: rimokon tv type [--enter] [--adb] <text> | --stdin\n"},
		"type --stdin x":   {run: func(c *command) int { return c.typeText(ctx, []string{"--stdin", "x"}) }, code: 1, err: "androidtv: usage: rimokon tv type [--enter] [--adb] <text> | --stdin\n"},
		"type fails":       {run: func(c *command) int { return c.typeText(ctx, []string{"x"}) }, d: adbDriver{err: no}, code: 1, err: "androidtv: no\n", did: `type "x" false false`},
		"shot":             {run: func(c *command) int { return c.shot(ctx, []string{dir + "/a.jpg"}) }, d: adbDriver{shot: []byte("png")}, out: dir + "/a.jpg\n", did: "shot"},
		"shot -":           {run: func(c *command) int { return c.shot(ctx, []string{"-"}) }, d: adbDriver{shot: []byte("png")}, out: "png", did: "shot"},
		"shot black":       {run: func(c *command) int { return c.shot(ctx, []string{"-"}) }, d: adbDriver{shot: black}, out: string(black), err: "note: " + image.BlackNote + "\n", did: "shot"},
		"shot nowhere":     {run: func(c *command) int { return c.shot(ctx, []string{dir + "/no/a.png"}) }, d: adbDriver{shot: []byte("x")}, code: 1, err: "androidtv: can't save the screenshot to " + dir + "/no/a.png: No such file or directory\n", did: "shot"},
		"shot fails":       {run: func(c *command) int { return c.shot(ctx, nil) }, d: adbDriver{err: no}, code: 1, err: "androidtv: no\n", did: "shot"},
		"playing":          {run: func(c *command) int { return c.playing(ctx, nil) }, d: adbDriver{play: film}, out: "app:      Film (a.film)\ntitle:    Amélie\nchannel:  One\nstate:    playing\nposition: 1:02:05\n"},
		"playing untitled": {run: func(c *command) int { return c.playing(ctx, nil) }, d: adbDriver{play: &device.Playing{App: "F", Package: "a.f", State: "paused"}}, out: "app:      F (a.f)\ntitle:    ?\nstate:    paused\nposition: 0:00\n"},
		"playing nothing":  {run: func(c *command) int { return c.playing(ctx, nil) }, code: 1, out: "nothing is playing (or the app doesn't say)\n"},
		"playing null":     {run: func(c *command) int { return c.playing(ctx, []string{"--json"}) }, out: "null\n"},
		"playing --json":   {run: func(c *command) int { return c.playing(ctx, []string{"--json"}) }, d: adbDriver{play: film}, out: `{"app": "Film", "package": "a.film", "id": "", "title": "Amélie", "channel": "One", "state": "playing", "position": 3725, "duration": 0}` + "\n"},
		"playing fails":    {run: func(c *command) int { return c.playing(ctx, nil) }, d: adbDriver{err: no}, code: 1, err: "androidtv: no\n"},
		"seek":             {run: func(c *command) int { return c.seek(ctx, []string{"1:30"}) }, d: adbDriver{landed: 90 * time.Second}, out: "1:30\n", did: "seek 1m30s false"},
		"seek short":       {run: func(c *command) int { return c.seek(ctx, []string{"-5"}) }, d: adbDriver{landed: 90 * time.Second, err: no}, code: 1, out: "1:30\n", err: "androidtv: no\n", did: "seek -5s true"},
		"seek nowhere":     {run: func(c *command) int { return c.seek(ctx, []string{"5"}) }, d: adbDriver{landed: -1, err: no}, code: 1, err: "androidtv: no\n", did: "seek 5s false"},
		"seek alone":       {run: func(c *command) int { return c.seek(ctx, nil) }, code: 1, err: "androidtv: usage: rimokon tv seek <secs|M:SS|H:MM:SS|+N|-N>\n"},
		"seek soon":        {run: func(c *command) int { return c.seek(ctx, []string{" soon "}) }, code: 1, err: "androidtv: not a time: 'soon' (seconds, M:SS or H:MM:SS)\n"},
		"remote":           {run: func(c *command) int { return c.remote(ctx) }, out: "remote\n", did: "remote"},
		"remote fails":     {run: func(c *command) int { return c.remote(ctx) }, d: adbDriver{err: no}, code: 1, out: "remote\n", err: "androidtv: no\n", did: "remote"},
		"tool":             {run: func(c *command) int { return c.do(ctx, opToolCommand, []string{"adb", "status"}, nil) }, out: "did adb\n", did: "adb status"},
		"tool said":        {run: func(c *command) int { return c.do(ctx, opToolCommand, []string{"adb"}, nil) }, d: adbDriver{err: device.ErrSaid}, code: 1, out: "did adb\n", did: "adb "},
		"do seek":          {run: func(c *command) int { return c.do(ctx, opTVSeek, []string{"5"}, nil) }, out: "0:00\n", did: "seek 5s false"},
		"do playing":       {run: func(c *command) int { return c.do(ctx, opTVPlaying, nil, nil) }, code: 1, out: "nothing is playing (or the app doesn't say)\n"},
		"peek often":       {run: func(c *command) int { return c.peek(ctx, []string{"often"}) }, code: 1, err: "androidtv: usage: rimokon tv peek [seconds between frames]\n"},
	} {
		t.Run(name, func(t *testing.T) {
			var did []string
			var out, errOut bytes.Buffer
			d := c.d
			d.did = &did
			code := c.run(&command{beam: &beam{stdout: &out, stderr: &errOut}, kind: "androidtv", drv: &d})
			if code != c.code || out.String() != c.out || errOut.String() != c.err || strings.Join(did, ",") != c.did {
				t.Errorf("exit %d, %q, stderr %q, did %v", code, out.String(), errOut.String(), did)
			}
		})
	}
	if b, err := os.ReadFile(dir + "/a.jpg"); string(b) != "png" || err != nil {
		t.Errorf("saved %q %v", b, err)
	}
	// with no name it's a .png in the Pictures folder
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir+"/config")
	t.Setenv("XDG_PICTURES_DIR", "")
	var out bytes.Buffer
	c := &command{beam: &beam{stdout: &out, stderr: io.Discard}, kind: "androidtv", drv: &adbDriver{did: new([]string), shot: []byte("x")}}
	if code := c.shot(ctx, nil); code != 0 || !strings.HasPrefix(out.String(), dir) || filepath.Ext(strings.TrimSpace(out.String())) != ".png" {
		t.Errorf("%d %q", code, out.String())
	}
}

func TestPeekOnADriver(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	run := func(d *adbDriver) (int, string) {
		var errOut bytes.Buffer
		d.did = new([]string)
		code := (&command{beam: &beam{stdout: io.Discard, stderr: &errOut}, kind: "androidtv", drv: d}).peek(context.Background(), nil)
		return code, errOut.String()
	}
	d := &adbDriver{}
	if code, said := run(d); code != 1 || said != "androidtv: peek needs mpv to show the TV's screen ("+installhint.MPV.Hint()+")\n" || len(*d.did) != 0 {
		t.Errorf("no mpv: %d %q %v", code, said, *d.did)
	}
	os.WriteFile(filepath.Join(os.Getenv("PATH"), "mpv"), []byte("#!/bin/sh\nexit 3\n"), 0o755)
	d = &adbDriver{err: device.Errorf(device.ErrCantDo, "no adb")}
	if code, said := run(d); code != 1 || said != "androidtv: no adb\n" || !reflect.DeepEqual(*d.did, []string{"check"}) {
		t.Errorf("no adb: %d %q %v", code, said, *d.did)
	}
	// A signal while adb is asked (which then fails, killed) ends beam: nothing is said
	takeSignals(t)
	c := &command{beam: &beam{stdout: io.Discard}, kind: "androidtv", drv: &adbDriver{did: new([]string),
		err: device.Errorf(device.ErrCantDo, "adb was killed"), check: func(ctx context.Context) {
			syscall.Kill(os.Getpid(), syscall.SIGHUP)
			select {
			case <-ctx.Done():
			case <-time.After(10 * time.Second):
				t.Error("the signal didn't reach it")
			}
		}}}
	var said bytes.Buffer
	c.stderr = &said
	if code := c.peek(context.Background(), nil); code != 129 || c.endBy != syscall.SIGHUP || said.Len() != 0 {
		t.Errorf("stopped: exit %d, to end by %v; said %q", code, c.endBy, said.String())
	}
	if v := peekViewer("s", "Android TV"); v[1] != "--title=Android TV" {
		t.Errorf("%v", v)
	}
}

// Which errors end peek: the ones the next frame would get too.
func TestWhatEndsPeek(t *testing.T) {
	for kind, want := range map[error]bool{device.ErrNotPaired: true, device.ErrRefused: true, device.ErrCantDo: true,
		device.ErrNoAnswer: false, device.ErrUnreachable: false} {
		if driverPeekEnds(device.Errorf(kind, "x")) != want {
			t.Errorf("%v ends it: %v", kind, !want)
		}
	}
}

func TestParseClock(t *testing.T) {
	for s, want := range map[string]string{"90": "1m30s false", "1:30": "1m30s false", "1:02:03": "1h2m3s false", "+30": "30s true", "-30": "-30s true",
		" 5 ": "5s false", "٣": "3s false", "0:99": "1m39s false", "90:00": "1h30m0s false"} {
		if d, rel, ok := parseClock(s); !ok || fmt.Sprint(d, rel) != want {
			t.Errorf("%q: %v %v %v", s, d, rel, ok)
		}
	}
	for _, s := range []string{"", "x", "1:2:3:4", "+1:30", "-1:30", "1:", ":1", "1:100", "1.5", "--5", "+-5"} {
		if d, _, ok := parseClock(s); ok {
			t.Errorf("%q: %v", s, d)
		}
	}
	if d, _, ok := parseClock(strings.Repeat("9", 400)); !ok || d <= 0 {
		t.Errorf("a long one: %v %v", d, ok)
	}
}

func TestStatusSaysWhatPlays(t *testing.T) {
	st := device.Status{Power: "Active", App: "com.x", Playing: &device.Playing{App: "Film", State: "paused", Position: 65 * time.Second}}
	got := statusLines(st, voiceOf("androidtv"))
	if !strings.HasSuffix(got, "title:   Film\nstate:   paused\nposition: 1:05\n") {
		t.Errorf("%q", got)
	}
	st.Playing.Title, st.Playing.Channel = "T", "C"
	if got := statusLines(st, voiceOf("androidtv")); !strings.HasSuffix(got, "title:   T\nchannel: C\nstate:   paused\nposition: 1:05\n") {
		t.Errorf("%q", got)
	}
}

// promptedDriver says on what PromptTo gave it, whatever it's asked to do.
type promptedDriver struct {
	adbDriver
	to io.Writer
}

func (d *promptedDriver) PromptTo(w io.Writer) { d.to = w }
func (d *promptedDriver) say() error           { io.WriteString(d.to, "said\n"); return nil }
func (d *promptedDriver) OpenApp(context.Context, []string) error {
	return d.say()
}
func (d *promptedDriver) TypeText(context.Context, string, bool, bool) error { return d.say() }
func (d *promptedDriver) Remote(context.Context, *os.File, io.Writer) error  { return d.say() }
func (d *promptedDriver) ToolCommand(context.Context, string, []string, io.Writer) error {
	return d.say()
}

// What the TV reports meanwhile goes to stderr.
func TestADriverSaysWhatTheTVReports(t *testing.T) {
	ctx := context.Background()
	for name, run := range map[string]func(*command) int{
		"app":    func(c *command) int { return c.app(ctx, []string{"x"}) },
		"type":   func(c *command) int { return c.typeText(ctx, []string{"x"}) },
		"remote": func(c *command) int { return c.remote(ctx) },
		"tool":   func(c *command) int { return c.do(ctx, opToolCommand, []string{"adb"}, nil) },
	} {
		var errOut bytes.Buffer
		d := &promptedDriver{adbDriver: adbDriver{did: new([]string)}, to: io.Discard}
		c := &command{beam: &beam{stdout: io.Discard, stderr: &errOut}, kind: "androidtv", drv: d}
		if code := run(c); code != 0 || errOut.String() != "said\n" {
			t.Errorf("%s: %d %q", name, code, errOut.String())
		}
	}
}

// noStdout is a pipe nobody reads any more.
type noStdout struct{}

func (noStdout) Write([]byte) (int, error) { return 0, errors.New("gone") }

func TestAShotThatCantBeWritten(t *testing.T) {
	var errOut bytes.Buffer
	c := &command{beam: &beam{stdout: noStdout{}, stderr: &errOut}, kind: "androidtv", drv: &adbDriver{did: new([]string), shot: []byte("x")}}
	if code := c.shot(context.Background(), []string{"-"}); code != 1 {
		t.Errorf("to a closed stdout: %d %q", code, errOut.String())
	}
	file := filepath.Join(t.TempDir(), "file")
	os.WriteFile(file, nil, 0o600)
	t.Setenv("HOME", file) // no Pictures folder can be made in it
	t.Setenv("XDG_CONFIG_HOME", file)
	t.Setenv("XDG_PICTURES_DIR", "")
	errOut.Reset()
	if code := c.shot(context.Background(), nil); code != 1 || !strings.Contains(errOut.String(), "Not a directory") {
		t.Errorf("no folder: %d %q", code, errOut.String())
	}
}

func TestTypeFromStdin(t *testing.T) {
	for in, want := range map[string]string{"  a b \nmore\n": `type "  a b " true false`, "": ""} {
		f := filepath.Join(t.TempDir(), "in")
		os.WriteFile(f, []byte(in), 0o600)
		r, err := os.Open(f)
		if err != nil {
			t.Fatal(err)
		}
		old := os.Stdin
		os.Stdin = r
		d := &adbDriver{did: new([]string)}
		var errOut bytes.Buffer
		code := (&command{beam: &beam{stdout: io.Discard, stderr: &errOut}, kind: "androidtv", drv: d}).typeText(context.Background(), []string{"--stdin", "--enter"})
		os.Stdin = old
		r.Close()
		if got := strings.Join(*d.did, ","); got != want || (code != 0) != (want == "") || (errOut.Len() != 0) != (want == "") {
			t.Errorf("%q: %d %q %q", in, code, got, errOut.String())
		}
	}
}

// peekShots is a driver whose frames come one by one from shots; then the window closes.
type peekShots struct {
	adbDriver
	shots []func() ([]byte, error)
	n     int
	end   func()
	sent  [][]byte
	read  func(int, []byte)
}

func (d *peekShots) Shot(context.Context) (*image.Shot, error) {
	if len(d.sent) > 0 {
		d.read(len(d.sent), d.sent[len(d.sent)-1])
	}
	if d.n >= len(d.shots) {
		d.end()
		return nil, device.Errorf(device.ErrNoAnswer, "busy")
	}
	d.n++
	data, err := d.shots[d.n-1]()
	if err != nil {
		return nil, err
	}
	d.sent = append(d.sent, data)
	return &image.Shot{Data: data}, nil
}

// lockedText is text written from more than one goroutine.
type lockedText struct {
	mu sync.Mutex
	b  []byte
}

func (l *lockedText) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.b = append(l.b, p...)
	return len(p), nil
}

func (l *lockedText) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return string(l.b)
}

// Peek keeps going when a frame is missed, ends on an error every frame would get, and says
// once that the picture is black.
func TestPeekFrames(t *testing.T) {
	black, white := aPNG(color.Black, 4, 4), aPNG(color.White, 4, 4)
	frame := func(b []byte) func() ([]byte, error) { return func() ([]byte, error) { return b, nil } }
	fails := func(kind error) func() ([]byte, error) {
		return func() ([]byte, error) { return nil, device.Errorf(kind, "went wrong") }
	}
	for name, c := range map[string]struct {
		shots       []func() ([]byte, error)
		took, notes int
		said        string
	}{
		"white":           {[]func() ([]byte, error){frame(white), frame(white)}, 2, 0, ""},
		"black, once":     {[]func() ([]byte, error){frame(white), frame(black), frame(black)}, 3, 1, ""},
		"a frame missed":  {[]func() ([]byte, error){fails(device.ErrNoAnswer), frame(white)}, 2, 0, ""},
		"adb not allowed": {[]func() ([]byte, error){frame(white), fails(device.ErrRefused), frame(white)}, 2, 0, "androidtv: went wrong\n"},
	} {
		t.Run(name, func(t *testing.T) {
			mpv := newMPVStandIn(t, "read")
			t.Setenv("PATH", filepath.Dir(mpv.exe))
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			var errOut lockedText // mpv writes to it too
			verified := 0
			d := &peekShots{adbDriver: adbDriver{did: new([]string)}, shots: c.shots, end: cancel,
				read: func(n int, data []byte) {
					mpv.wantFrame(t, n, data)
					verified = n
				}}
			code := (&command{beam: &beam{stdout: io.Discard, stderr: &errOut}, kind: "androidtv", drv: d}).peek(ctx, []string{"0"})
			if verified != len(d.sent) {
				t.Errorf("verified %d of %d successful frames", verified, len(d.sent))
			}
			if d.n != c.took || strings.Count(errOut.String(), image.BlackNote) != c.notes || !strings.HasSuffix(errOut.String(), c.said) ||
				(c.said != "" && code != 1) {
				t.Errorf("exit %d after %d frames: %q", code, d.n, errOut.String())
			}
		})
	}
	mpv := newMPVStandIn(t, "read")
	t.Setenv("PATH", filepath.Dir(mpv.exe))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var errOut bytes.Buffer
	d := &adbDriver{did: new([]string)}
	code := (&command{beam: &beam{stdout: io.Discard, stderr: &errOut}, kind: "androidtv", drv: d}).peek(ctx, []string{"soon"})
	if code == 0 || !strings.Contains(errOut.String(), "usage: ") || len(*d.did) != 0 {
		t.Errorf("not a number: %d %q %v", code, errOut.String(), *d.did)
	}
}

// What a driver doesn't do is said, whichever way it's asked, never handed back: beam on too,
// for a driver that can't wake its TV and whose kind has no words for one that's off.
func TestWhatOtherDriversCantDo(t *testing.T) {
	for name, run := range map[string]func(*command) int{
		"playing": func(c *command) int { return c.playing(context.Background(), nil) },
		"seek":    func(c *command) int { return c.seek(context.Background(), []string{"5"}) },
		"on":      func(c *command) int { return c.on(context.Background()) },
	} {
		var errOut bytes.Buffer
		c := &command{beam: &beam{stdout: io.Discard, stderr: &errOut}, kind: "roku", drv: fakeDriver{}}
		if code := run(c); code == 0 || code == 127 || !strings.Contains(errOut.String(), "can't") {
			t.Errorf("%s: %d %q", name, code, errOut.String())
		}
	}
}

// beam tv ytsearch with nothing to look for: the usage in the words of the TV's kind.
func TestYtsearchUsage(t *testing.T) {
	for kind, want := range map[string]string{"androidtv": voiceOf("androidtv").usage("ytsearch"), "lg": tvYtsearchUsage} {
		var errOut bytes.Buffer
		c := &command{beam: &beam{stdout: io.Discard, stderr: &errOut}, kind: kind, drv: fakeDriver{}}
		if code := c.tvYtsearch(context.Background(), nil); code == 0 || !strings.Contains(errOut.String(), want) {
			t.Errorf("%s: %d %q", kind, code, errOut.String())
		}
	}
	if voiceOf("androidtv").usage("ytsearch") == tvYtsearchUsage {
		t.Error("the same words for both")
	}
}
