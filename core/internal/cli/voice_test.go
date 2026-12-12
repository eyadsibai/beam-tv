package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/device"
)

// LG's voice is lgtv's, word for word: the contract suite holds the rest to it.
func TestVoiceLG(t *testing.T) {
	for _, kind := range []string{"", "lg"} {
		v := voiceOf(kind)
		for cmd, want := range map[string]string{
			"vol":      "usage: lgtv vol [N|up|down]",
			"app":      "usage: lgtv app <name|id> [--params JSON]",
			"close":    "usage: lgtv close [--home] <name|id>",
			"key":      "usage: lgtv key UP|DOWN|LEFT|RIGHT|ENTER|BACK|HOME|EXIT|MENU|INFO|VOLUMEUP|... (several allowed)",
			"notify":   "usage: lgtv notify <message>",
			"open":     "usage: lgtv open <url> | --stdin",
			"type":     "usage: lgtv type [--enter] <text> | --stdin   (with the TV's keyboard open)",
			"gridtype": "usage: lgtv gridtype [--replace] <text>   (Plex, Prime Video or Shahid, search open)",
			"peek":     "usage: lgtv peek [seconds between frames]",
			"youtube":  "usage: lgtv youtube <url|id> | --stdin",
		} {
			if got := v.usage(cmd); got != want {
				t.Errorf("%q usage(%s) = %q, want %q", kind, cmd, got, want)
			}
		}
		var b bytes.Buffer
		v.failed(&b, "off", errors.New("timed out"))
		v.say(&b, "warning: x")
		if want := "lgtv: off failed: timed out\nlgtv: warning: x\n"; b.String() != want {
			t.Errorf("%q said %q, want %q", kind, b.String(), want)
		}
	}
}

// Samsung's voice is samsungtv's: its own usage lines, and a failure is the driver's
// sentence alone.
func TestVoiceSamsung(t *testing.T) {
	v := voiceOf("samsung")
	for cmd, want := range map[string]string{
		"vol":     "usage: samsungtv vol [N|up|down]",
		"key":     "usage: samsungtv key UP|DOWN|ENTER|RETURN|HOME|... (several allowed)",
		"input":   "usage: samsungtv input [N]   (N = HDMI number)",
		"open":    "usage: samsungtv open <url> | --stdin",
		"youtube": "usage: samsungtv youtube <url|id> | --stdin",
	} {
		if got := v.usage(cmd); got != want {
			t.Errorf("usage(%s) = %q, want %q", cmd, got, want)
		}
	}
	var b bytes.Buffer
	v.failed(&b, "key", errors.New("TV at 10.0.0.9 didn't take the key press (x). Is it on and paired?"))
	if want := "samsungtv: TV at 10.0.0.9 didn't take the key press (x). Is it on and paired?\n"; b.String() != want {
		t.Errorf("said %q, want %q", b.String(), want)
	}
	// a kind with no tool of its own speaks as beam
	if got := voiceOf("roku").usage("vol"); got != "usage: beam vol [N|up|down]" {
		t.Errorf("roku: %q", got)
	}
}

// HDMI-CEC's voice is cectv's: its usage lines, the verbs it refused by name, and its
// volume line.
func TestVoiceCEC(t *testing.T) {
	v := voiceOf("cec")
	for cmd, want := range map[string]string{
		"vol": "usage: cectv vol [N|up|down]",
		"key": "usage: cectv key UP|DOWN|LEFT|RIGHT|ENTER|BACK|HOME|... (several allowed)",
	} {
		if got := v.usage(cmd); got != want {
			t.Errorf("usage(%s) = %q, want %q", cmd, got, want)
		}
	}
	if !v.argsFirst || !v.levelOnly || v.failedAs {
		t.Errorf("cectv checked arguments first, printed vol's level alone and worded failures whole: %+v", v)
	}
	for verb, want := range map[string]string{
		"app":      "app isn't available over HDMI-CEC (no apps, casting or typing)",
		"ytsearch": "ytsearch isn't available over HDMI-CEC (no apps, casting or typing)",
		"gridtype": "gridtype isn't available over HDMI-CEC (no apps, casting or typing)",
		"pair":     "unknown command 'pair'; see: cectv --help",
		"close":    "unknown command 'close'; see: cectv --help",
		"it's":     `unknown command "it's"; see: cectv --help`,
	} {
		if got, ok := v.refuses(verb); !ok || got != want {
			t.Errorf("refuses(%q) = %q %v, want %q", verb, got, ok, want)
		}
	}
	for _, verb := range []string{"status", "on", "off", "input", "hdmi", "vol", "volume", "mute", "unmute", "key",
		"play", "next", "prev", "find", "host", "remote", "pipe", "", "--help"} {
		if msg, ok := v.refuses(verb); ok {
			t.Errorf("refuses(%q): %q", verb, msg)
		}
	}
	// lgtv took whatever beam passed it
	if msg, ok := voiceOf("lg").refuses("dance"); ok {
		t.Errorf("lg refuses: %q", msg)
	}
	for _, c := range []struct {
		kind string
		vol  device.Volume
		want string
	}{
		{"cec", device.Volume{Level: 20, Known: true}, "volume:  20"},
		{"cec", device.Volume{Level: 20, Known: true, Muted: true}, "volume:  20 (muted)"},
		{"lg", device.Volume{Level: 20, Known: true}, "volume:  20 "},
		{"lg", device.Volume{Level: 20, Known: true, Muted: true}, "volume:  20 (muted)"},
		{"lg", device.Volume{}, "volume:  ? "},
	} {
		if got := voiceOf(c.kind).volumeLine(c.vol); got != c.want {
			t.Errorf("%s volumeLine(%+v) = %q, want %q", c.kind, c.vol, got, c.want)
		}
	}
	st := device.Status{Name: "TV (HDMI-CEC, auto)", Power: "on", Volume: device.Volume{Level: 30, Known: true},
		Answered: device.Answered{Power: true, Volume: true}}
	if got, want := statusLines(v, st), "tv:      TV (HDMI-CEC, auto)\npower:   on\nvolume:  30\n"; got != want {
		t.Errorf("statusLines = %q, want %q", got, want)
	}
}

func TestStatusLinesName(t *testing.T) {
	st := device.Status{Name: "Living Room QN55", Power: "on", Answered: device.Answered{Power: true}}
	if got, want := statusLines(voiceOf("samsung"), st), "tv:      Living Room QN55\npower:   on\n"; got != want {
		t.Errorf("statusLines = %q, want %q", got, want)
	}
	st.Name = ""
	if got, want := statusLines(voiceOf("samsung"), st), "power:   on\n"; got != want {
		t.Errorf("no name: %q, want %q", got, want)
	}
}

// powerOffDriver turns its TV off without a session.
type powerOffDriver struct {
	fakeDriver
	msg string
	err error
}

func (d powerOffDriver) TurnOff(ctx context.Context) (string, error) { return d.msg, d.err }

func TestOffWithPowerOff(t *testing.T) {
	var out, errOut bytes.Buffer
	c := &command{beam: &beam{stdout: &out, stderr: &errOut}, kind: "samsung",
		drv: powerOffDriver{fakeDriver: fakeDriver{s: bareTV{}}, msg: "already off"}}
	if code := c.off(context.Background()); code != 0 || out.String() != "already off\n" || errOut.Len() != 0 {
		t.Errorf("off: exit %d, out %q, err %q", code, out.String(), errOut.String())
	}
	out.Reset()
	c.drv = powerOffDriver{fakeDriver: fakeDriver{s: bareTV{}},
		err: errors.New("the TV at h sent an answer that isn't a device description, so the power key wasn't sent")}
	if code := c.off(context.Background()); code != 1 || out.Len() != 0 ||
		errOut.String() != "samsungtv: the TV at h sent an answer that isn't a device description, so the power key wasn't sent\n" {
		t.Errorf("off failing: exit %d, out %q, err %q", code, out.String(), errOut.String())
	}
}

// resolverTV finds apps its own way.
type resolverTV struct {
	bareTV
	launched *[]device.App
	err      error
}

func (r resolverTV) Resolve(ctx context.Context, words []string) (device.App, error) {
	if r.err != nil {
		return device.App{}, r.err
	}
	return device.App{ID: "3201907018807", Name: "Netflix"}, nil
}

func (r resolverTV) Launch(ctx context.Context, a device.App, p device.Params) error {
	*r.launched = append(*r.launched, a)
	return nil
}

func (resolverTV) Apps(ctx context.Context) ([]device.App, error) {
	panic("Apps asked: the resolver finds the app")
}

func TestAppWithResolver(t *testing.T) {
	var out, errOut bytes.Buffer
	var launched []device.App
	c := &command{beam: &beam{stdout: &out, stderr: &errOut}, kind: "samsung",
		drv: fakeDriver{s: resolverTV{launched: &launched}}}
	if code := c.app(context.Background(), []string{"netf"}); code != 0 || out.String() != "launched Netflix\n" ||
		len(launched) != 1 || launched[0].ID != "3201907018807" {
		t.Errorf("app: exit %d, out %q, err %q, launched %v", code, out.String(), errOut.String(), launched)
	}
	out.Reset()
	c.drv = fakeDriver{s: resolverTV{launched: &launched,
		err: device.Errorf(device.ErrCantDo, "the TV doesn't have Nope")}}
	if code := c.app(context.Background(), []string{"Nope"}); code != 1 || errOut.String() != "samsungtv: the TV doesn't have Nope\n" {
		t.Errorf("app not found: exit %d, err %q", code, errOut.String())
	}
}

// appsTV lists no apps: its kind can't.
type appsTV struct{ bareTV }

func (appsTV) Apps(ctx context.Context) ([]device.App, error) {
	return nil, device.Unsupported("list its apps")
}

// The one rule: ErrUnsupported is beam's exit-2 line for every kind, wherever it comes
// from; ErrCantDo (can't now) is the kind's voice, exit 1.
func TestUnsupportedAndCantDo(t *testing.T) {
	for _, kind := range []string{"lg", "samsung"} {
		var out, errOut bytes.Buffer
		c := &command{beam: &beam{stdout: &out, stderr: &errOut}, kind: kind, drv: fakeDriver{s: appsTV{}}}
		for _, asJSON := range []bool{false, true} {
			errOut.Reset()
			if code := c.appsAll(context.Background(), asJSON); code != 2 || out.Len() != 0 ||
				errOut.String() != "beam: the den (fake) can't list its apps\n" {
				t.Errorf("%s apps --all (json %v): exit %d, out %q, err %q", kind, asJSON, code, out.String(), errOut.String())
			}
		}
		errOut.Reset()
		if code := c.failed("off", device.Unsupported("turn off")); code != 2 || errOut.String() != "beam: the den (fake) can't turn off\n" {
			t.Errorf("%s failed(unsupported): exit %d, %q", kind, code, errOut.String())
		}
		errOut.Reset()
		code := c.say(device.Errorf(device.ErrCantDo, "no MAC address saved yet"))
		want := map[string]string{"lg": "lgtv: no MAC address saved yet\n", "samsung": "samsungtv: no MAC address saved yet\n"}[kind]
		if code != 1 || errOut.String() != want {
			t.Errorf("%s say(cant do): exit %d, %q, want %q", kind, code, errOut.String(), want)
		}
	}
	// a Connect that says the kind can't: the same line, exit 2
	var errOut bytes.Buffer
	c := &command{beam: &beam{stdout: io.Discard, stderr: &errOut}, kind: "samsung", drv: refusingDriver{}}
	if code := c.key(context.Background(), []string{"UP"}); code != 2 || errOut.String() != "beam: the den (fake) can't connect\n" {
		t.Errorf("connect unsupported: exit %d, %q", code, errOut.String())
	}
}

type refusingDriver struct{ fakeDriver }

func (refusingDriver) Connect(ctx context.Context, mode device.PairMode) (device.Session, error) {
	return nil, device.Unsupported("connect")
}

// promptingOff turns off without a session, and notes where its prompts go.
type promptingOff struct {
	powerOffDriver
	to *io.Writer
}

func (p promptingOff) PromptTo(w io.Writer) { *p.to = w }

func TestOffPromptsToStderr(t *testing.T) {
	var out, errOut bytes.Buffer
	var to io.Writer
	c := &command{beam: &beam{stdout: &out, stderr: &errOut}, kind: "samsung",
		drv: promptingOff{powerOffDriver: powerOffDriver{fakeDriver: fakeDriver{s: bareTV{}}, msg: "already off"}, to: &to}}
	if code := c.off(context.Background()); code != 0 || to != io.Writer(&errOut) {
		t.Errorf("off: exit %d, prompts to %v", code, to)
	}
}

// A blank name with an AppResolver is "no app named", as without one; the resolver isn't asked.
func TestAppBlankWithResolver(t *testing.T) {
	var errOut bytes.Buffer
	var launched []device.App
	c := &command{beam: &beam{stdout: io.Discard, stderr: &errOut}, kind: "samsung",
		drv: fakeDriver{s: resolverTV{launched: &launched, err: errors.New("asked")}}}
	if code := c.app(context.Background(), []string{" ", ""}); code != 1 || errOut.String() != "samsungtv: no app named; see: samsungtv apps\n" {
		t.Errorf("blank app: exit %d, %q", code, errOut.String())
	}
}

// A wrapped Unsupported still says its own thing, not the wrapper's words.
func TestUnsupportedWrapped(t *testing.T) {
	var errOut bytes.Buffer
	c := &command{beam: &beam{stdout: io.Discard, stderr: &errOut}, kind: "samsung", drv: fakeDriver{s: bareTV{}}}
	for _, err := range []error{
		fmt.Errorf("listing: %w", device.Unsupported("list its inputs")),
		device.Wrap(device.ErrRefused, "the TV said no", device.Unsupported("list its inputs")),
		fmt.Errorf("outer: %w", device.Wrap(device.ErrNoAnswer, "", fmt.Errorf("inner: %w", device.Unsupported("list its inputs")))),
	} {
		errOut.Reset()
		if code := c.say(err); code != 2 || errOut.String() != "beam: the den (fake) can't list its inputs\n" {
			t.Errorf("%v: exit %d, %q", err, code, errOut.String())
		}
	}
}

// beam tv <command> on an HDMI-CEC TV is cectv's command: its status, hdmi, next and prev
// too; what Go doesn't do for that kind yet goes to bash.
func TestParseTool(t *testing.T) {
	for _, c := range []struct {
		words []string
		want  op
	}{
		{[]string{"status"}, opToolStatus},
		{[]string{"hdmi"}, opInput},
		{[]string{"next"}, opMedia},
		{[]string{"prev"}, opMedia},
		{[]string{"vol", "up"}, opVol},
		{[]string{"key", "up"}, opKey},
		{[]string{"on"}, opOn},
		{[]string{"apps", "--all"}, opNone},
		{[]string{"youtube", "search", "x"}, opNone},
		{[]string{"devmode"}, opNone},
		{[]string{"find"}, opNone},
		{[]string{"host"}, opNone},
	} {
		if got, _ := parseTool(c.words); got != c.want {
			t.Errorf("parseTool(%q) = %v, want %v", c.words, got, c.want)
		}
	}
	for o, want := range map[op]bool{opStatus: true, opToolStatus: true, opKey: true, opMedia: true, opAppsAll: true,
		opPipe: false, opRemote: false, opDevmode: false, opYoutubeSearch: false, opApp: false} {
		if takes("cec", o) != want {
			t.Errorf("takes(cec, %v) = %v", o, !want)
		}
		if !takes("lg", o) {
			t.Errorf("takes(lg, %v)", o)
		}
	}
	if reachesTool(opAppsAll) || reachesTool(opStatusJSON) || !reachesTool(opApp) || !reachesTool(opPair) {
		t.Error("reachesTool")
	}
}

// offTV says its power and that it's off.
type offTV struct{ bareTV }

func (offTV) Status(ctx context.Context) (device.Status, error) {
	return device.Status{Power: "standby", Answered: device.Answered{Power: true}},
		&device.Error{Kind: device.ErrOff, Msg: "the TV is standby"}
}

// A TV that said its power and isn't on: the power line says it all, and it isn't
// reachable (cectv status exited 1).
func TestStatusOff(t *testing.T) {
	var out, errOut bytes.Buffer
	c := &command{beam: &beam{stdout: &out, stderr: &errOut}, kind: "cec", drv: fakeDriver{s: offTV{}}}
	if _, ok := c.tvStatus(context.Background(), &out, &errOut); ok || out.String() != "power:   standby\n" || errOut.Len() != 0 {
		t.Errorf("ok %v, out %q, err %q", ok, out.String(), errOut.String())
	}
}
