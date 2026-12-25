package samsung

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/term"
)

// linksSent is what the TV was asked to open.
func (tv *fakeTV) linksSent() []string {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	return append([]string(nil), tv.links...)
}

// A link opens in the browser, a video in the YouTube app by deep link, as samsungtv's
// run_app sent them; the media keys are keys.
func TestOpenYouTubeAndMedia(t *testing.T) {
	fresh(t, living)
	tv := newFakeTV(t)
	ctx := context.Background()
	d := tv.driver()
	s := connect(t, d)
	if err := s.Open(ctx, "https://example.com/x"); err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{"play", "pause", "stop", "ff", "rew"} {
		if err := s.Media(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	if err := d.PlayYouTube(ctx, "https://youtu.be/dQw4w9WgXcQ?t=3", nil); err != nil {
		t.Fatal(err)
	}
	want := []string{"org.tizen.browser NATIVE_LAUNCH https://example.com/x", "111299001912 DEEP_LINK v=dQw4w9WgXcQ"}
	if got := tv.linksSent(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("launched %q", got)
	}
	if keys, _, _, _, _ := tv.state(); strings.Join(keys, " ") != "KEY_PLAY KEY_PAUSE KEY_STOP KEY_FF KEY_REWIND" {
		t.Errorf("keys %v", keys)
	}
}

// A link with no video says so before anything reaches the TV, and never repeats the link;
// a TV that's off is said in samsungtv's words, without the link either.
func TestYouTubeAndOpenFailures(t *testing.T) {
	fresh(t, living)
	tv := newFakeTV(t)
	ctx := context.Background()
	d := tv.driver()
	err := d.PlayYouTube(ctx, "https://example.com/secret-page", nil)
	if err == nil || err.Error() != "can't find a YouTube video id in the link" || tv.opened() != 0 {
		t.Errorf("not a video: %v, opened %d", err, tv.opened())
	}
	d.tlsPort = "1"
	for name, err := range map[string]error{
		"youtube": d.PlayYouTube(ctx, "dQw4w9WgXcQ", nil),
		"open":    connect(t, d).Open(ctx, "https://example.com/secret-page"),
	} {
		if err == nil || !strings.HasPrefix(err.Error(), "TV didn't accept it (") ||
			!strings.HasSuffix(err.Error(), "). Is it on and paired?") || strings.Contains(err.Error(), "secret") ||
			strings.Contains(err.Error(), "dQw4w9WgXcQ") || !errors.Is(err, device.ErrUnreachable) {
			t.Errorf("%s with the TV off: %v", name, err)
		}
	}
}

// keysDir lists the keys folder.
func keysDir(t *testing.T) []string {
	t.Helper()
	es, _ := os.ReadDir(config.KeysDir())
	var names []string
	for _, e := range es {
		if !strings.HasSuffix(e.Name(), ".said") { // what the TV said to a token (pair.Refused), and none
			names = append(names, e.Name())
		}
	}
	return names
}

// beam pair asks the TV even with a token it knows, saves the new token privately, and
// leaves nothing else behind.
func TestPair(t *testing.T) {
	fresh(t, living)
	tv := newFakeTV(t)
	ctx := context.Background()
	tok := filepath.Join(config.KeysDir(), "living.samsung-token")
	config.WritePrivate(tok, []byte("87654321"))
	tv.set(func() { tv.tokens["87654321"] = true })
	var out bytes.Buffer
	line, err := tv.driver().Pair(ctx, &out)
	b, _ := os.ReadFile(tok)
	st, _ := os.Stat(tok)
	if err != nil || line != "paired." || out.String() != "Accept the prompt on the TV...\n" || string(b) != "12345678" ||
		st.Mode().Perm() != 0o600 {
		t.Errorf("pair: %q %q %v, token %q", line, out.String(), err, b)
	}
	if _, _, _, prompts, _ := tv.state(); prompts != 1 {
		t.Errorf("prompts %d", prompts)
	}
	if names := keysDir(t); strings.Join(names, " ") != "living.samsung-token" {
		t.Errorf("keys %v", names)
	}
	// it saved the MAC
	if c, _ := os.ReadFile(config.ConfigFile()); !strings.Contains(string(c), "mac = '02:00:00:00:00:30'") {
		t.Errorf("config %q", c)
	}
}

// A pairing that fails leaves the old token; one the TV lets in without a token removes it.
func TestPairFailing(t *testing.T) {
	fresh(t, living)
	tv := newFakeTV(t)
	ctx := context.Background()
	tok := filepath.Join(config.KeysDir(), "living.samsung-token")
	config.WritePrivate(tok, []byte("87654321"))
	tv.set(func() { tv.deny = "ms.channel.unauthorized" })
	var out bytes.Buffer
	_, err := tv.driver().Pair(ctx, &out)
	if err == nil || err.Error() != "pairing failed: {'event': 'ms.channel.unauthorized', 'from': 'host'}" ||
		!errors.Is(err, device.ErrNotPaired) || out.String() != "Accept the prompt on the TV...\n" {
		t.Errorf("denied: %v, %q", err, out.String())
	}
	if b, _ := os.ReadFile(tok); string(b) != "87654321" || strings.Join(keysDir(t), " ") != "living.samsung-token" {
		t.Errorf("after a denial: token %q, keys %v", b, keysDir(t))
	}
	tv.set(func() { tv.deny, tv.noToken = "", true })
	if line, err := tv.driver().Pair(ctx, &out); err != nil || line != "connected (this TV didn't issue a token)." ||
		len(keysDir(t)) != 0 {
		t.Errorf("no token: %q %v, keys %v", line, err, keysDir(t))
	}
	// not a TV: said before the prompt, and the TV isn't asked
	tv.set(func() { tv.info = "text" })
	out.Reset()
	_, before, _, prompts, _ := tv.state()
	_ = before
	if _, err := tv.driver().Pair(ctx, &out); err == nil || err.Error() != "127.0.0.1 doesn't look like a Samsung TV that's on" ||
		out.Len() != 0 {
		t.Errorf("not a TV: %v, %q", err, out.String())
	}
	if _, _, _, p, _ := tv.state(); p != prompts {
		t.Errorf("not a TV: prompted")
	}
}

// beam close says Samsung can't before it asks the TV anything; the media keys and the
// other session parts beam checks for are there.
func TestPart4Interfaces(t *testing.T) {
	var s device.Session = &session{}
	var d device.Driver = &Driver{}
	if _, ok := s.(device.NoQuit); !ok {
		t.Error("no NoQuit")
	}
	for name, ok := range map[string]bool{
		"Opener": func() bool { _, ok := s.(device.Opener); return ok }(),
		"Media":  func() bool { _, ok := s.(device.MediaKeys); return ok }(),
		"Remote": func() bool { _, ok := s.(device.Remoter); return ok }(),
		"YT":     func() bool { _, ok := d.(device.YouTubePlayer); return ok }(),
		"Pairer": func() bool { _, ok := d.(device.Pairer); return ok }(),
		"PairAt": func() bool { _, ok := d.(device.AddressPairer); return ok }(),
		"Host":   func() bool { _, ok := d.(device.Locator); return ok }(),
		"Screen": func() bool { _, ok := s.(device.Blanker); return !ok }(),
		"Notify": func() bool { _, ok := s.(device.Notifier); return !ok }(),
		"Type":   func() bool { _, ok := s.(device.Typer); return !ok }(),
		"Shot":   func() bool { _, ok := s.(device.Screenshotter); return !ok }(),
		"Pipe":   func() bool { _, ok := s.(device.Piper); return !ok }(),
	} {
		if !ok {
			t.Errorf("%s: not as it should be", name)
		}
	}
}

// The end of input ends the remote (samsungtv read on and on there).
func TestKeysFromEnd(t *testing.T) {
	done := make(chan error, 1)
	go func() {
		done <- (&session{}).keysFrom(context.Background(), term.ReadKeys(strings.NewReader(""), time.Time{}), io.Discard)
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the end of input didn't end it")
	}
}

// failingReader is a terminal whose read fails.
type failingReader struct{ err error }

func (r failingReader) Read([]byte) (int, error) { return 0, r.err }

// chunks is a terminal whose reads come as given, one a read.
type chunks []string

func (c *chunks) Read(b []byte) (int, error) {
	if len(*c) == 0 {
		return 0, io.EOF
	}
	n := copy(b, (*c)[0])
	*c = (*c)[1:]
	return n, nil
}

// Each key of a read is one, in order: one it doesn't know (x) is no key, one cut in two reads is
// whole, and q ends it, whatever follows.
func TestKeysFromReads(t *testing.T) {
	fresh(t, living)
	tv := newFakeTV(t)
	s := connect(t, tv.driver())
	in := chunks{"x", "x+", "\x1b[A\x1b", "[B", "q+", "+"}
	if err := s.keysFrom(context.Background(), term.ReadKeys(&in, time.Time{}), io.Discard); err != nil {
		t.Fatal(err)
	}
	s.Close() // (what was sent has reached the TV)
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if keys, _, _, _, _ := tv.state(); len(keys) >= 3 {
			break
		}
	}
	if keys, _, _, _, _ := tv.state(); strings.Join(keys, " ") != "KEY_VOLUP KEY_UP KEY_DOWN" {
		t.Errorf("keys %v", keys)
	}
}

// A terminal that went away reads as EIO before it reads as ended: the end too, said of
// nothing. (TestRemoteTerminalGone has a real one, where it's either.)
func TestKeysFromTerminalGone(t *testing.T) {
	for _, err := range []error{syscall.EIO, &os.PathError{Op: "read", Path: "/dev/stdin", Err: syscall.EIO}} {
		if got := (&session{}).keysFrom(context.Background(), term.ReadKeys(failingReader{err}, time.Time{}), io.Discard); got != nil {
			t.Errorf("%v: got %v, want the end", err, got)
		}
	}
}

// A read that fails any other way ends the remote, saying so: exit 1.
func TestKeysFromFails(t *testing.T) {
	in := failingReader{&os.PathError{Op: "read", Path: "/dev/stdin", Err: syscall.EBADF}}
	err := (&session{}).keysFrom(context.Background(), term.ReadKeys(in, time.Time{}), io.Discard)
	want := "can't read the terminal: [Errno 9] Bad file descriptor"
	if err == nil || err.Error() != want || !errors.Is(err, device.ErrCantDo) {
		t.Errorf("got %v, want %q (ErrCantDo: exit 1)", err, want)
	}
}

// What goes to the TV is json.dumps's: its separators, the keys in samsungtvws's order,
// & < > as they are and \uXXXX past ASCII.
func TestLaunchOnTheWire(t *testing.T) {
	fresh(t, living)
	tv := newFakeTV(t)
	s := connect(t, tv.driver())
	if err := s.Open(context.Background(), "https://x.example/?a=1&b=<c>é"); err != nil {
		t.Fatal(err)
	}
	if err := s.Key(context.Background(), "up"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.installedApps(context.Background()); err != nil {
		t.Fatal(err)
	}
	s.Close()
	tv.mu.Lock()
	sent := strings.Join(tv.sent, "\n")
	tv.mu.Unlock()
	want := `{"method": "ms.channel.emit", "params": {"event": "ed.apps.launch", "to": "host", "data": ` +
		`{"action_type": "NATIVE_LAUNCH", "appId": "org.tizen.browser", "metaTag": "https://x.example/?a=1&b=<c>\u00e9"}}}` +
		"\n" + `{"method": "ms.remote.control", "params": {"Cmd": "Click", "DataOfCmd": "KEY_UP", "Option": "false", ` +
		`"TypeOfRemote": "SendRemoteKey"}}` +
		"\n" + `{"method": "ms.channel.emit", "params": {"event": "ed.installedApp.get", "to": "host"}}`
	if sent != want {
		t.Errorf("sent\n%s\nwant\n%s", sent, want)
	}
}

// A pairing ended part way (Ctrl-C) leaves the old token and no file of its own.
func TestPairEndedPartWay(t *testing.T) {
	fresh(t, living)
	tv := newFakeTV(t)
	tok := filepath.Join(config.KeysDir(), "living.samsung-token")
	config.WritePrivate(tok, []byte("87654321"))
	tv.ws.Deaf = true
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(300*time.Millisecond, cancel)
	var out bytes.Buffer
	if _, err := tv.driver().Pair(ctx, &out); err == nil {
		t.Fatal("no error")
	}
	if b, _ := os.ReadFile(tok); string(b) != "87654321" || strings.Join(keysDir(t), " ") != "living.samsung-token" {
		t.Errorf("token %q, keys %v", b, keysDir(t))
	}
}

// A denied pairing changes nothing in the config (the MAC is saved only once paired); a
// link at the token's path is replaced by the token, not followed.
func TestPairConfigAndLinks(t *testing.T) {
	fresh(t, living)
	tv := newFakeTV(t)
	ctx := context.Background()
	before, _ := os.ReadFile(config.ConfigFile())
	tv.set(func() { tv.deny = "ms.channel.unauthorized" })
	var out bytes.Buffer
	if _, err := tv.driver().Pair(ctx, &out); err == nil {
		t.Fatal("denied: no error")
	}
	if after, _ := os.ReadFile(config.ConfigFile()); string(after) != string(before) {
		t.Errorf("config after a denial: %q", after)
	}
	tv.set(func() { tv.deny = "" })
	target := filepath.Join(t.TempDir(), "elsewhere")
	os.WriteFile(target, []byte("keep"), 0o600)
	tok := filepath.Join(config.KeysDir(), "living.samsung-token")
	os.MkdirAll(config.KeysDir(), 0o700)
	if err := os.Symlink(target, tok); err != nil {
		t.Fatal(err)
	}
	if _, err := tv.driver().Pair(ctx, &out); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Lstat(tok)
	b, _ := os.ReadFile(tok)
	kept, _ := os.ReadFile(target)
	if !st.Mode().IsRegular() || string(b) != "12345678" || string(kept) != "keep" {
		t.Errorf("token %v %q, the link's target %q", st.Mode(), b, kept)
	}
}

// A TV that lets Beam in without a token, with no old token: connected, no error.
func TestPairNoTokenNoneBefore(t *testing.T) {
	fresh(t, living)
	tv := newFakeTV(t)
	tv.set(func() { tv.noToken = true })
	var out bytes.Buffer
	line, err := tv.driver().Pair(context.Background(), &out)
	if err != nil || line != "connected (this TV didn't issue a token)." || out.String() != "Accept the prompt on the TV...\n" {
		t.Errorf("%q %q %v", line, out.String(), err)
	}
	if names := keysDir(t); len(names) != 0 {
		t.Errorf("keys %v", names)
	}
}

// A TV that lets Beam in without a token: an old token that can't be removed (here a
// directory with something in it) is a failure, not a pairing that would send it on.
func TestPairOldTokenStuck(t *testing.T) {
	fresh(t, living)
	tv := newFakeTV(t)
	tok := filepath.Join(config.KeysDir(), "living.samsung-token")
	os.MkdirAll(filepath.Join(tok, "x"), 0o700)
	tv.set(func() { tv.noToken = true })
	var out bytes.Buffer
	_, err := tv.driver().Pair(context.Background(), &out)
	if err == nil || !strings.HasPrefix(err.Error(), "can't save the TV's token: ") || !errors.Is(err, device.ErrCantDo) {
		t.Errorf("got %v", err)
	}
	if st, err := os.Stat(tok); err != nil || !st.IsDir() {
		t.Errorf("the old token: %v %v", st, err)
	}
}

// A new token the driver can't read back (here a directory at the file it paired into) is
// a failure, and the old token stays.
func TestPairNewTokenUnreadable(t *testing.T) {
	fresh(t, living)
	tv := newFakeTV(t)
	tok := filepath.Join(config.KeysDir(), "living.samsung-token")
	config.WritePrivate(tok, []byte("87654321"))
	tv.set(func() {
		tv.noToken = true
		tv.onPrompt = func() {
			news, _ := filepath.Glob(filepath.Join(config.KeysDir(), "*.new"))
			for _, f := range news {
				os.Remove(f)
				os.Mkdir(f, 0o700)
			}
		}
	})
	var out bytes.Buffer
	_, err := tv.driver().Pair(context.Background(), &out)
	if err == nil || !strings.HasPrefix(err.Error(), "can't read the TV's new token: ") || !errors.Is(err, device.ErrCantDo) {
		t.Errorf("got %v", err)
	}
	if b, _ := os.ReadFile(tok); string(b) != "87654321" || strings.Join(keysDir(t), " ") != "living.samsung-token" {
		t.Errorf("token %q, keys %v", b, keysDir(t))
	}
}

// gapContext exposes the point where sendKey waits for key pacing.
type gapContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (ctx *gapContext) Done() <-chan struct{} {
	ctx.once.Do(func() { close(ctx.waiting) })
	return ctx.Context.Done()
}
func TestVolumePolicySamsungRechecksAfterKeyGap(t *testing.T) {
	fresh(t, living)
	tv := newFakeTV(t)
	s := connect(t, tv.driver())
	defer s.Close()
	if _, err := s.open(context.Background()); err != nil {
		t.Fatal(err)
	}
	s.lastKey = time.Now().Add(500 * time.Millisecond)
	inner, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ctx := &gapContext{Context: inner, waiting: make(chan struct{})}
	done := make(chan error, 1)
	go func() { _, err := s.sendKey(ctx, "Click", "KEY_VOLUP"); done <- err }()
	select {
	case <-ctx.waiting:
	case err := <-done:
		t.Fatalf("send finished without waiting for the key gap: %v", err)
	case <-inner.Done():
		t.Fatal("send did not enter the key gap")
	}
	if err := os.WriteFile(config.ConfigFile(), []byte(living+`[volume_limits]
timezone="UTC"
[volume_limits.tv.living]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, device.ErrVolumePolicy) {
		t.Fatalf("want policy refusal after gap: %v", err)
	}
	if keys, _, _, _, _ := tv.state(); len(keys) != 0 {
		t.Fatalf("sent %v", keys)
	}
}
