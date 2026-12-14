package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
)

// atvTV is a Session as the androidtv driver's looks to beam.
type atvTV struct {
	bareTV
	did *[]string
	err error
}

func (s atvTV) Launch(_ context.Context, a device.App, _ device.Params) error {
	*s.did = append(*s.did, "launch "+a.ID)
	return s.err
}

func (s atvTV) Open(_ context.Context, url string) error {
	*s.did = append(*s.did, "open "+url)
	return s.err
}

func (s atvTV) Key(_ context.Context, k device.Key) error {
	*s.did = append(*s.did, "key "+string(k))
	return s.err
}

// atvDriver notes what it's asked, connecting included.
type atvDriver struct {
	s    atvTV
	pair func(ctx context.Context, address string, in io.Reader, out io.Writer) (string, error)
}

func (d atvDriver) Info() device.Info { return device.Info{Kind: "androidtv", Name: "den"} }
func (d atvDriver) Connect(context.Context, device.PairMode) (device.Session, error) {
	*d.s.did = append(*d.s.did, "connect")
	return d.s, nil
}
func (d atvDriver) OpenApp(_ context.Context, words []string) error {
	*d.s.did = append(*d.s.did, "app "+strings.Join(words, " "))
	return d.s.err
}
func (d atvDriver) PairWithCode(ctx context.Context, address string, in io.Reader, out io.Writer) (string, error) {
	return d.pair(ctx, address, in, out)
}

func androidtvOn(d atvDriver) (*command, *bytes.Buffer, *bytes.Buffer) {
	var out, errOut bytes.Buffer
	return &command{beam: &beam{stdout: &out, stderr: &errOut}, kind: "androidtv", drv: d}, &out, &errOut
}

// key, app and open check what they were given before the TV is reached; nothing is printed
// once an app opens.
func TestAndroidTVChecksFirst(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		run  func(*command) int
		fail error
		code int
		err  string
		did  string
	}{
		"key alone":     {run: func(c *command) int { return c.key(ctx, nil) }, code: 1, err: "androidtv: usage: beam tv key UP|DOWN|ENTER|BACK|HOME|... (several allowed)\n"},
		"app alone":     {run: func(c *command) int { return c.app(ctx, nil) }, code: 1, err: "androidtv: usage: beam tv app <name|package|url>   (see: beam tv apps)\n"},
		"open alone":    {run: func(c *command) int { return c.open(ctx, nil) }, code: 1, err: "androidtv: usage: beam tv open <url> | --stdin\n"},
		"bad params":    {run: func(c *command) int { return c.app(ctx, []string{"x", "--params", "1"}) }, code: 1, err: "androidtv: --params needs a JSON object, e.g. --params '{\"key\": 1}'\n"},
		"params":        {run: func(c *command) int { return c.app(ctx, []string{"none", "--params", `{"a": 1}`}) }, code: 2, err: "beam: the den (androidtv) can't open an app with --params\n"},
		"app":           {run: func(c *command) int { return c.app(ctx, []string{"a", "b"}) }, did: "app a b"},
		"a refused app": {run: func(c *command) int { return c.app(ctx, []string{"a"}) }, fail: device.Errorf(device.ErrCantDo, "no"), code: 1, err: "androidtv: no\n", did: "app a"},
		"open":          {run: func(c *command) int { return c.open(ctx, []string{"https://x"}) }, did: "connect,open https://x"},
	} {
		var did []string
		c2, out, errOut := androidtvOn(atvDriver{s: atvTV{did: &did, err: c.fail}})
		if code := c.run(c2); code != c.code || out.Len() != 0 || errOut.String() != c.err || strings.Join(did, ",") != c.did {
			t.Errorf("%s: exit %d, out %q, err %q, did %v", name, code, out.String(), errOut.String(), did)
		}
	}
}

// The link comes from stdin once, before the TV is reached (Android TV) or after.
func TestOpenFromStdinOnce(t *testing.T) {
	for _, kind := range []string{"androidtv", "samsung"} {
		stdinFrom(t, "https://one\nhttps://two\n")
		var did []string
		c, _, errOut := androidtvOn(atvDriver{s: atvTV{did: &did}})
		c.kind = kind
		if code := c.open(context.Background(), []string{"--stdin"}); code != 0 || strings.Join(did, ",") != "connect,open https://one" {
			t.Errorf("%s: exit %d, %q, did %v", kind, code, errOut.String(), did)
		}
	}
	for cmd, kinds := range map[string][2]bool{"key": {true, true}, "input": {true, false}} {
		for i, kind := range []string{"cec", "androidtv"} {
			if got := voiceOf(kind).first(cmd); got != kinds[i] {
				t.Errorf("%s %s first: %v", kind, cmd, got)
			}
		}
	}
}

func TestPairWithCode(t *testing.T) {
	ctx := context.Background()
	var endBy syscall.Signal
	run := func(args []string, f func(context.Context, string, io.Reader, io.Writer) (string, error)) (int, string, string) {
		var did []string
		c, out, errOut := androidtvOn(atvDriver{s: atvTV{did: &did}, pair: f})
		code := c.pair(ctx, args)
		endBy = c.endBy
		if len(did) != 0 {
			t.Errorf("%v: connected", args)
		}
		return code, out.String(), errOut.String()
	}
	address := "unset"
	ok := func(_ context.Context, a string, in io.Reader, out io.Writer) (string, error) {
		address = a
		io.WriteString(out, "code: ")
		return "paired.", nil
	}
	if code, out, errOut := run(nil, ok); code != 0 || address != "" || out != "code: paired.\n" || errOut != "" {
		t.Errorf("pair: %d %q %q at %q", code, out, errOut, address)
	}
	if run([]string{"127.0.0.9"}, ok); address != "127.0.0.9" {
		t.Errorf("pair <address>: at %q", address)
	}
	if code, out, errOut := run(nil, func(context.Context, string, io.Reader, io.Writer) (string, error) {
		return "", errors.New("no code given")
	}); code != 1 || out != "" || errOut != "androidtv: no code given\n" {
		t.Errorf("failing: %d %q %q", code, out, errOut)
	}
	// Ctrl-C ends it, then beam by the signal
	takeSignals(t)
	if code, out, errOut := run(nil, func(ctx context.Context, _ string, _ io.Reader, _ io.Writer) (string, error) {
		syscall.Kill(os.Getpid(), syscall.SIGINT)
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(10 * time.Second):
			return "", errors.New("Ctrl-C didn't reach it")
		}
	}); code != 130 || endBy != syscall.SIGINT || out != "" || errOut != "" {
		t.Errorf("Ctrl-C: %d, to end by signal %d, %q %q", code, endBy, out, errOut)
	}
}

// Go does everything but youtube search and devmode, and what Android TV can't do is said by
// name; beam tv <command> is Go's too.
func TestAndroidTVOpsInGo(t *testing.T) {
	for o := opStatus; o <= opYoutubeSearch; o++ {
		want := o != opDevmode && o != opYoutubeSearch && o != opNotify && o != opGridType
		if inGo("androidtv", o) != want {
			t.Errorf("op %d in Go: %v, want %v", o, !want, want)
		}
	}
	if !toolKinds["androidtv"] {
		t.Error("beam tv <command> on an Android TV isn't Go's")
	}
	v := voiceOf("androidtv")
	for _, verb := range v.verbs { // every command androidtv had is one Go does
		words := []string{verb}
		if verb == "on" || verb == "off" { // beam's own (parse)
			continue
		}
		if verb == "" {
			words = nil
		}
		o, _ := parseTool("androidtv", words)
		if o == opNone || o == opTVUnknown || !inGo("androidtv", o) {
			t.Errorf("beam tv %s: op %d isn't Go's", verb, o)
		}
		if _, _, no := v.refuses(verb); no {
			t.Errorf("beam tv %s is refused", verb)
		}
	}
	for verb, want := range map[string]string{"notify": "show a message", "screen": "turn its screen off or on",
		"gridtype": "type on an app's letter grid"} {
		if what, _, _ := v.refuses(verb); what != want {
			t.Errorf("%s: can't %q", verb, what)
		}
	}
	for _, verb := range []string{"devmode", "find", "nonsense"} {
		if _, msg, _ := v.refuses(verb); msg != "unknown command '"+verb+"'; see: beam tv --help" {
			t.Errorf("%s: %q", verb, msg)
		}
	}
}

// promptTV is a driver that says something of its own on what PromptTo gave it.
type promptTV struct {
	atvDriver
	to *io.Writer
}

func (d promptTV) PromptTo(w io.Writer) { *d.to = w }
func (d promptTV) Wake(context.Context) (string, error) {
	io.WriteString(*d.to, "said\n")
	return "on", nil
}
func (d promptTV) PlayYouTube(context.Context, string, func(string)) error {
	io.WriteString(*d.to, "said\n")
	return nil
}

// on and youtube, which a driver does with no session of beam's, say what the TV reports too.
func TestOnAndYoutubeSayWhatTheTVReports(t *testing.T) {
	for name, run := range map[string]func(*command) int{
		"on":      func(c *command) int { return c.on(context.Background()) },
		"youtube": func(c *command) int { return c.youtube(context.Background(), []string{"dQw4w9WgXcQ"}) },
	} {
		var to io.Writer = io.Discard
		c, _, errOut := androidtvOn(atvDriver{})
		c.drv = promptTV{to: &to}
		if code := run(c); code != 0 || errOut.String() != "said\n" {
			t.Errorf("%s: exit %d, %q", name, code, errOut.String())
		}
	}
}
