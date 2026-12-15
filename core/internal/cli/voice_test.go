package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

// LG's voice is lgtv's, word for word, but for hints and usage lines, which name beam tv:
// the contract suite holds the rest to it.
func TestVoiceLG(t *testing.T) {
	for _, kind := range []string{"", "lg"} {
		v := voiceOf(kind)
		for cmd, want := range map[string]string{
			"vol":      "usage: beam tv vol [N|up|down]",
			"app":      "usage: beam tv app <name|id> [--params JSON]",
			"close":    "usage: beam tv close [--home] <name|id>",
			"key":      "usage: beam tv key UP|DOWN|LEFT|RIGHT|ENTER|BACK|HOME|EXIT|MENU|INFO|VOLUMEUP|... (several allowed)",
			"notify":   "usage: beam tv notify <message>",
			"open":     "usage: beam tv open <url> | --stdin",
			"type":     "usage: beam tv type [--enter] <text> | --stdin   (with the TV's keyboard open)",
			"gridtype": "usage: beam tv gridtype [--replace] <text>   (Plex, Prime Video or Shahid, search open)",
			"peek":     "usage: beam tv peek [seconds between frames]",
			"youtube":  "usage: beam tv youtube <url|id> | --stdin",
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

// Samsung's voice is samsungtv's, but for the command its usage lines name (beam tv), and a failure is the driver's
// sentence alone.
func TestVoiceSamsung(t *testing.T) {
	v := voiceOf("samsung")
	for cmd, want := range map[string]string{
		"vol":     "usage: beam tv vol [N|up|down]",
		"key":     "usage: beam tv key UP|DOWN|ENTER|RETURN|HOME|... (several allowed)",
		"input":   "usage: beam tv input [N]   (N = HDMI number)",
		"open":    "usage: beam tv open <url> | --stdin",
		"youtube": "usage: beam tv youtube <url|id> | --stdin",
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

// HDMI-CEC's voice is cectv's, naming beam tv: its usage lines, the verbs it refused by name, and its
// volume line.
func TestVoiceCEC(t *testing.T) {
	v := voiceOf("cec")
	for cmd, want := range map[string]string{
		"vol": "usage: beam tv vol [N|up|down]",
		"key": "usage: beam tv key UP|DOWN|LEFT|RIGHT|ENTER|BACK|HOME|... (several allowed)",
	} {
		if got := v.usage(cmd); got != want {
			t.Errorf("usage(%s) = %q, want %q", cmd, got, want)
		}
	}
	if !v.argsFirst || !v.levelOnly || v.failedAs {
		t.Errorf("cectv checked arguments first, printed vol's level alone and worded failures whole: %+v", v)
	}
	// What HDMI-CEC can't do is beam's "can't" (design #102, Q3); what cectv didn't know,
	// its own words
	for verb, want := range map[string][2]string{
		"app":      {"open apps", ""},
		"apps":     {"list its apps", ""},
		"ytsearch": {"show a YouTube search on its screen", ""},
		"gridtype": {"type on an app's letter grid", ""},
		"pair":     {"pair", ""},
		"close":    {"close apps", ""},
		"dance":    {"", "unknown command 'dance'; see: beam tv --help"},
		"it's":     {"", `unknown command "it's"; see: beam tv --help`},
	} {
		if what, msg, ok := v.refuses(verb); !ok || what != want[0] || msg != want[1] {
			t.Errorf("refuses(%q) = %q %q %v, want %q", verb, what, msg, ok, want)
		}
	}
	for _, verb := range []string{"status", "on", "off", "input", "hdmi", "vol", "volume", "mute", "unmute", "key",
		"play", "next", "prev", "find", "host", "remote", "pipe", "", "--help"} {
		if what, msg, ok := v.refuses(verb); ok {
			t.Errorf("refuses(%q): %q %q", verb, what, msg)
		}
	}
	if !strings.HasPrefix(v.help, "beam tv — the TV this computer is plugged into") ||
		!strings.Contains(v.help, "`beam adapters`") || strings.Contains(v.help, "cectv") {
		t.Errorf("help: %q", v.help)
	}
	// lgtv took whatever beam passed it
	if what, msg, ok := voiceOf("lg").refuses("dance"); ok {
		t.Errorf("lg refuses: %q %q", what, msg)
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
	if got, want := statusLines(st, v), "tv:      TV (HDMI-CEC, auto)\npower:   on\nvolume:  30\n"; got != want {
		t.Errorf("statusLines = %q, want %q", got, want)
	}
}

func TestStatusLinesName(t *testing.T) {
	st := device.Status{Name: "Living Room QN55", Power: "on", Answered: device.Answered{Power: true}}
	if got, want := statusLines(st, voiceOf("samsung")), "tv:      Living Room QN55\npower:   on\n"; got != want {
		t.Errorf("statusLines = %q, want %q", got, want)
	}
	st.Name = ""
	if got, want := statusLines(st, voiceOf("samsung")), "power:   on\n"; got != want {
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
	if code := c.app(context.Background(), []string{" ", ""}); code != 1 || errOut.String() != "samsungtv: no app named; see: beam tv apps\n" {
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

// volTV keeps a volume, and notes each change.
type volTV struct {
	bareTV
	level   int
	changes *[]device.VolumeChange
}

func (v *volTV) Volume(ctx context.Context) (device.Volume, error) {
	return device.Volume{Level: v.level, Known: true}, nil
}

func (v *volTV) SetVolume(ctx context.Context, ch device.VolumeChange) error {
	*v.changes = append(*v.changes, ch)
	if ch.Step != 0 {
		v.level += 5 * ch.Step
	} else {
		v.level = ch.To
	}
	return nil
}

func (v *volTV) Power(ctx context.Context, on bool) error { return nil }

// Google Cast's voice is chromecast.py's, behind the bash beam's function for it: the level
// alone, after a change too; only N, up and down; its own bad-level line, exit 2.
func TestVoiceChromecastVolume(t *testing.T) {
	var changes []device.VolumeChange
	tv := &volTV{level: 30, changes: &changes}
	for _, c := range []struct {
		args     []string
		code     int
		out, err string
		level    int
		nchanges int
	}{
		{nil, 0, "30\n", "", 30, 0},
		{[]string{"45"}, 0, "45\n", "", 45, 1},
		{[]string{"150"}, 0, "100\n", "", 100, 2},
		{[]string{"up"}, 0, "105\n", "", 105, 3}, // the driver holds a step to 100
		{[]string{"down"}, 0, "100\n", "", 100, 4},
		{[]string{"+"}, 2, "", "chromecast: the volume is a number from 0 to 100, up or down\n", 100, 4},
		{[]string{"-5"}, 2, "", "chromecast: the volume is a number from 0 to 100, up or down\n", 100, 4},
		{[]string{"loud"}, 2, "", "chromecast: the volume is a number from 0 to 100, up or down\n", 100, 4},
	} {
		var out, errOut bytes.Buffer
		c2 := &command{beam: &beam{stdout: &out, stderr: &errOut}, kind: "chromecast", drv: fakeDriver{s: tv}}
		code := c2.vol(context.Background(), c.args)
		if code != c.code || out.String() != c.out || errOut.String() != c.err || tv.level != c.level || len(changes) != c.nchanges {
			t.Errorf("vol %q: exit %d, out %q, err %q, level %d, %d changes", c.args, code, out.String(), errOut.String(),
				tv.level, len(changes))
		}
	}
	st := device.Status{Volume: device.Volume{Level: 45, Known: true, Muted: true}, Answered: device.Answered{Volume: true}}
	if got := statusLines(st, voiceOf("chromecast")); got != "volume:  45 (muted)\n" {
		t.Errorf("status line %q", got)
	}
	st.Volume.Muted = false
	if got := statusLines(st, voiceOf("chromecast")); got != "volume:  45\n" {
		t.Errorf("status line %q", got)
	}
	if got := statusLines(st, voiceOf("lg")); got != "volume:  45 \n" {
		t.Errorf("lg's status line %q", got)
	}
}

// unreachableDriver connects to nothing.
type unreachableDriver struct{ fakeDriver }

func (unreachableDriver) Info() device.Info {
	return device.Info{Kind: "chromecast", Name: "kitchen", Host: "10.0.0.3"}
}

func (unreachableDriver) Connect(ctx context.Context, mode device.PairMode) (device.Session, error) {
	return nil, device.Errorf(device.ErrUnreachable, "can't reach the Cast device at 10.0.0.3")
}

// beam on with no Waker: the TV answering is on; one that doesn't gets the bash beam's
// line after the tool's.
func TestOnWithoutWaker(t *testing.T) {
	var out, errOut bytes.Buffer
	c := &command{beam: &beam{stdout: &out, stderr: &errOut}, kind: "chromecast",
		drv: fakeDriver{s: &volTV{changes: new([]device.VolumeChange)}}}
	if code := c.on(context.Background()); code != 0 || out.Len() != 0 || errOut.Len() != 0 {
		t.Errorf("on: exit %d, out %q, err %q", code, out.String(), errOut.String())
	}
	c.drv = unreachableDriver{}
	if code := c.on(context.Background()); code != 1 || out.Len() != 0 || errOut.String() !=
		"chromecast: can't reach the Cast device at 10.0.0.3\nbeam: the Chromecast at 10.0.0.3 doesn't answer; is its TV on?\n" {
		t.Errorf("on, unreachable: exit %d, out %q, err %q", code, out.String(), errOut.String())
	}
}

// beam youtube in Google Cast's voice: one argument (the bash function's check), then the
// link checked before connecting, its faults exit 2.
func TestVoiceChromecastYoutubeArguments(t *testing.T) {
	for _, c := range []struct {
		args []string
		code int
		err  string
	}{
		{nil, 1, "beam: usage: beam tv youtube <url|id>\n"},
		{[]string{"a", "b"}, 1, "beam: usage: beam tv youtube <url|id>\n"},
		{[]string{"notalink"}, 2, "chromecast: can't find a YouTube video id in the link\n"},
		{[]string{"https://www.youtube.com/playlist?list=PLx"}, 2,
			"chromecast: that YouTube link is a playlist with no video picked: open a video in it and copy that link\n"},
	} {
		var out, errOut bytes.Buffer
		c2 := &command{beam: &beam{stdout: &out, stderr: &errOut}, kind: "chromecast", drv: refusingDriver{}}
		if code := c2.youtube(context.Background(), c.args); code != c.code || errOut.String() != c.err || out.Len() != 0 {
			t.Errorf("youtube %q: exit %d, out %q, err %q", c.args, code, out.String(), errOut.String())
		}
	}
}

// beam tv <command> on a Google Cast device: beam's own words, but its status is the device's
// alone, youtube takes any arguments, casting is the bash beam's, and the rest is what the
// kind's voice says doesn't work.
func TestParseToolChromecast(t *testing.T) {
	for _, c := range []struct {
		words []string
		op    op
		rest  []string
	}{
		{[]string{"vol", "20"}, opVol, []string{"20"}},
		{[]string{"play", "x"}, opMedia, []string{"play", "x"}},
		{[]string{"youtube", "search", "x"}, opYoutube, []string{"search", "x"}},
		{[]string{"key", "up"}, opKey, []string{"up"}},
		{[]string{"on"}, opOn, []string{}},
		{[]string{"status"}, opTVStatus, []string{}}, // no sleep line
		{[]string{"host"}, opTVHost, []string{}},
		{[]string{"cast", "pause"}, opNone, nil},
		{[]string{"apps", "--all"}, opTVUnknown, []string{"apps", "--all"}},
		{[]string{"devmode"}, opTVUnknown, []string{"devmode"}},
		{[]string{"tv", "vol"}, opTVUnknown, []string{"tv", "vol"}},
		{[]string{"bogus"}, opTVUnknown, []string{"bogus"}},
		{[]string{}, opTVUnknown, []string{""}}, // beam tv alone
	} {
		o, rest := parseTool("chromecast", c.words)
		if o != c.op || o != opNone && !slices.Equal(rest, c.rest) {
			t.Errorf("parseTool(chromecast, %q) = %v %q, want %v %q", c.words, o, rest, c.op, c.rest)
		}
	}
	for o, want := range map[op]bool{opStatus: true, opVol: true, opKey: true, opYoutube: true, opDevmode: false,
		opYoutubeSearch: true} {
		if inGo("chromecast", o) != want {
			t.Errorf("inGo(chromecast, %v) = %v", o, !want)
		}
	}
}

// apps --all on a kind that can't list its apps: the bash beam said so without connecting.
func TestNoAppListDoesntConnect(t *testing.T) {
	var out, errOut bytes.Buffer
	c := &command{beam: &beam{stdout: &out, stderr: &errOut}, kind: "chromecast", drv: unreachableDriver{}}
	if code := c.appsAll(context.Background(), false); code != 2 || out.Len() != 0 ||
		errOut.String() != "beam: the kitchen (chromecast) can't list its apps\n" {
		t.Errorf("exit %d, out %q, err %q", code, out.String(), errOut.String())
	}
}

// beam tv <command> on an HDMI-CEC TV is cectv's command: its status, hdmi, next, prev,
// find, host and help too; what Go doesn't do for that kind goes to bash.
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
		{[]string{"find"}, opToolCommand},
		{[]string{"host"}, opToolCommand},
		{[]string{}, opToolHelp},
		{[]string{"--help"}, opToolHelp},
		{[]string{"help"}, opToolHelp},
		{[]string{"remote"}, opRemote},
		{[]string{"pipe"}, opPipe},
	} {
		if got, _ := parseTool("cec", c.words); got != c.want {
			t.Errorf("parseTool(%q) = %v, want %v", c.words, got, c.want)
		}
	}
	for o, want := range map[op]bool{opStatus: true, opToolStatus: true, opKey: true, opMedia: true, opAppsAll: true,
		opPipe: true, opRemote: true, opToolHelp: true, opToolCommand: true, opDevmode: false, opYoutubeSearch: false,
		opApp: false} {
		if inGo("cec", o) != want {
			t.Errorf("inGo(cec, %v) = %v", o, !want)
		}
		if !inGo("lg", o) {
			t.Errorf("inGo(lg, %v)", o)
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

// samsungTV is a Session as the samsung driver's looks to beam: no input list but a
// source menu, no app list but Beam's known apps, its volume and status through DLNA.
type samsungTV struct {
	bareTV
	did    *[]string
	status device.Status
	err    error
}

func (s samsungTV) Status(ctx context.Context) (device.Status, error) { return s.status, s.err }
func (s samsungTV) Volume(ctx context.Context) (device.Volume, error) {
	return device.Volume{Level: 15, Known: true}, s.err
}
func (s samsungTV) Inputs(ctx context.Context) ([]device.Input, error) {
	return nil, device.Unsupported("list its inputs")
}
func (s samsungTV) SetInput(ctx context.Context, in device.Input) error {
	*s.did = append(*s.did, "input "+in.ID)
	return nil
}
func (s samsungTV) InputMenu(ctx context.Context) error {
	*s.did = append(*s.did, "menu")
	return nil
}
func (s samsungTV) Apps(ctx context.Context) ([]device.App, error) {
	return nil, device.Unsupported("list its apps")
}
func (s samsungTV) FallbackApps() []device.App {
	return []device.App{{ID: "3201907018807", Name: "Netflix"}}
}

func samsungOn(s device.Session) (*command, *bytes.Buffer, *bytes.Buffer) {
	var out, errOut bytes.Buffer
	return &command{beam: &beam{stdout: &out, stderr: &errOut}, kind: "samsung", drv: fakeDriver{s: s}}, &out, &errOut
}

// beam input on a TV that can't list its inputs: its menu, HDMI by number, else the usage.
func TestInputUnlisted(t *testing.T) {
	var did []string
	ctx := context.Background()
	for _, c := range []struct {
		args      []string
		code      int
		err, done string
	}{
		{nil, 0, "", "menu"},
		{[]string{"3"}, 0, "", "input HDMI_3"},
		{[]string{"hdmi2"}, 1, "samsungtv: usage: beam tv input [N]   (N = HDMI number)\n", ""},
	} {
		did = nil
		c2, out, errOut := samsungOn(samsungTV{did: &did})
		if code := c2.input(ctx, c.args); code != c.code || out.Len() != 0 || errOut.String() != c.err ||
			strings.Join(did, ",") != c.done {
			t.Errorf("input %q: exit %d, out %q, err %q, did %v", c.args, code, out.String(), errOut.String(), did)
		}
	}
	// without a menu, input alone says the TV can't list its inputs
	c, _, errOut := samsungOn(noInputsTV{})
	if code := c.input(ctx, nil); code != 2 || errOut.String() != "beam: the den (fake) can't list its inputs\n" {
		t.Errorf("no menu: exit %d, %q", code, errOut.String())
	}
}

// beam app alone lists Beam's known apps when the TV won't list its own; apps --all doesn't.
func TestAppListsTheFallback(t *testing.T) {
	var did []string
	c, out, errOut := samsungOn(samsungTV{did: &did})
	if code := c.app(context.Background(), nil); code != 0 || out.String() != "Netflix                      3201907018807\n" {
		t.Errorf("app: exit %d, %q %q", code, out.String(), errOut.String())
	}
	out.Reset()
	if code := c.appsAll(context.Background(), false); code != 2 || out.Len() != 0 ||
		errOut.String() != "beam: the den (fake) can't list its apps\n" {
		t.Errorf("apps --all: exit %d, %q %q", code, out.String(), errOut.String())
	}
}

// Samsung's volume reads as dlna printed it; a dlna failure is said in dlna's voice; a TV
// in standby is its two lines, and nothing on stderr.
func TestSamsungVolumeAndStatus(t *testing.T) {
	var did []string
	ctx := context.Background()
	c, out, errOut := samsungOn(samsungTV{did: &did})
	if code := c.vol(ctx, nil); code != 0 || out.String() != "15\n" {
		t.Errorf("vol: exit %d, %q", code, out.String())
	}
	c, out, errOut = samsungOn(samsungTV{did: &did, err: &device.ToolError{Tool: "dlna", Err: errors.New("no answer")}})
	if code := c.vol(ctx, nil); code != 1 || out.Len() != 0 || errOut.String() != "dlna: no answer\n" {
		t.Errorf("vol failing: exit %d, %q %q", code, out.String(), errOut.String())
	}
	on := device.Status{Name: "TV Q60", Power: "on", Volume: device.Volume{Level: 15, Known: true},
		Answered: device.Answered{Power: true, Volume: true}}
	c, out, errOut = samsungOn(samsungTV{did: &did, status: on})
	if _, ok := c.tvStatus(ctx, out, errOut); !ok || out.String() != "tv:      TV Q60\npower:   on\nvolume: 15\n" {
		t.Errorf("status: %q", out.String())
	}
	standby := device.Status{Name: "TV Q60", Power: "standby", Answered: device.Answered{Power: true}}
	c, out, errOut = samsungOn(samsungTV{did: &did, status: standby, err: device.Errorf(device.ErrOff, "off")})
	if _, ok := c.tvStatus(ctx, out, errOut); ok || out.String() != "tv:      TV Q60\npower:   standby\n" || errOut.Len() != 0 {
		t.Errorf("standby: %v %q %q", ok, out.String(), errOut.String())
	}
}

// Go does Samsung's commands but devmode and youtube search, which go back to bash.
func TestSamsungOpsInGo(t *testing.T) {
	for o := opStatus; o <= opYoutubeSearch; o++ {
		want := o != opDevmode && o != opYoutubeSearch
		if inGo("samsung", o) != want {
			t.Errorf("samsung op %d in Go: %v, want %v", o, !want, want)
		}
		if !inGo("lg", o) {
			t.Errorf("lg op %d not in Go", o)
		}
	}
}

// noInputsTV can't list its inputs, and has no menu of them.
type noInputsTV struct{ bareTV }

func (noInputsTV) Inputs(ctx context.Context) ([]device.Input, error) {
	return nil, device.Unsupported("list its inputs")
}

// A Samsung TV whose REST answers and whose DLNA doesn't: its name and power, no volume
// line, and dlna's error on stderr.
func TestSamsungStatusWithoutDLNA(t *testing.T) {
	var did []string
	st := device.Status{Name: "TV Q60", Power: "on", Answered: device.Answered{Power: true}}
	c, out, errOut := samsungOn(samsungTV{did: &did, status: st,
		err: &device.ToolError{Tool: "dlna", Err: errors.New("no answer")}})
	if _, ok := c.tvStatus(context.Background(), out, errOut); ok || out.String() != "tv:      TV Q60\npower:   on\n" ||
		errOut.String() != "dlna: no answer\n" {
		t.Errorf("status: %v %q %q", ok, out.String(), errOut.String())
	}
}

// app --params on a TV that takes none is refused before the app is looked up.
type noParamsTV struct {
	samsungTV
}

func (noParamsTV) NoLaunchParams() {}
func (s noParamsTV) Resolve(ctx context.Context, words []string) (device.App, error) {
	*s.did = append(*s.did, "resolve")
	return device.App{ID: "x", Name: "X"}, nil
}
func (s noParamsTV) Launch(ctx context.Context, a device.App, p device.Params) error {
	*s.did = append(*s.did, "launch")
	return nil
}

func TestAppParamsRefusedFirst(t *testing.T) {
	var did []string
	c, out, errOut := samsungOn(noParamsTV{samsungTV{did: &did}})
	if code := c.app(context.Background(), []string{"netflix", "--params", `{"a": 1}`}); code != 2 || out.Len() != 0 ||
		errOut.String() != "beam: the den (fake) can't open an app with --params\n" || len(did) != 0 {
		t.Errorf("exit %d, %q %q, did %v", code, out.String(), errOut.String(), did)
	}
	if code := c.app(context.Background(), []string{"netflix"}); code != 0 || strings.Join(did, ",") != "resolve,launch" {
		t.Errorf("without: exit %d, did %v", code, did)
	}
}

// pacedTV spaces its keys itself (device.KeyPacer), as Samsung's does.
type pacedTV struct{ samsungTV }

func (pacedTV) PacesKeys() {}
func (s pacedTV) Key(ctx context.Context, k device.Key) error {
	*s.did = append(*s.did, string(k))
	return nil
}

// beam key adds no wait for a session that paces its own keys (samsungtv waited nothing
// after the last key); for the others it waits 150 ms after each, as lgtv did.
func TestKeyWaits(t *testing.T) {
	var did []string
	c, _, _ := samsungOn(pacedTV{samsungTV{did: &did}})
	start := time.Now()
	if code := c.key(context.Background(), []string{"up"}); code != 0 || time.Since(start) > 100*time.Millisecond {
		t.Errorf("paced: exit %d, took %v", code, time.Since(start))
	}
	c, _, _ = samsungOn(keysTV{did: &did})
	start = time.Now()
	if code := c.key(context.Background(), []string{"up"}); code != 0 || time.Since(start) < 150*time.Millisecond {
		t.Errorf("unpaced: exit %d, took %v", code, time.Since(start))
	}
}

// keysTV takes keys and paces nothing.
type keysTV struct {
	bareTV
	did *[]string
}

func (s keysTV) Key(ctx context.Context, k device.Key) error {
	*s.did = append(*s.did, string(k))
	return nil
}

// cantTV is a Samsung-like session: no notify, typing, grid, screenshots or pipe, and no
// closing apps (NoQuit).
type cantTV struct{ bareTV }

func (cantTV) NoQuit() {}

// What the TV can't do is said first, whatever the command was given: no usage line, and
// nothing asked of the TV.
func TestCantDoComesFirst(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name string
		run  func(c *command) int
		what string
	}{
		{"close", func(c *command) int { return c.closeApp(ctx, nil) }, "close an app"},
		{"close x", func(c *command) int { return c.closeApp(ctx, []string{"x"}) }, "close an app"},
		{"notify", func(c *command) int { return c.notify(ctx, nil) }, "show a message"},
		{"type", func(c *command) int { return c.typeText(ctx, nil) }, "type"},
		{"gridtype", func(c *command) int { return c.gridType(ctx, nil) }, "type on an app's letter grid"},
		{"shot x.txt", func(c *command) int { return c.shot(ctx, []string{"x.txt"}) }, "take a screenshot"},
		{"tv screen", func(c *command) int { return c.screen(ctx, nil) }, "turn its screen off or on"},
		{"peek abc", func(c *command) int { return c.peek(ctx, []string{"abc"}) }, "take a screenshot"},
	} {
		cmd, out, errOut := samsungOn(cantTV{})
		if code := c.run(cmd); code != 2 || out.Len() != 0 || errOut.String() != "beam: the den (fake) can't "+c.what+"\n" {
			t.Errorf("%s: exit %d, %q %q", c.name, code, out.String(), errOut.String())
		}
	}
}

// pairingDriver pairs its own way (device.Pairer): until ctx ends, then failing as the
// Samsung driver does when cut off (a pairing error, not ctx's), saying it was cleaned
// up. With succeed, it pairs even so (the signal came once the TV had paired).
type pairingDriver struct {
	fakeDriver
	started, cleaned chan struct{}
	succeed          bool
}

func (d pairingDriver) Pair(ctx context.Context, out io.Writer) (string, error) {
	close(d.started)
	fmt.Fprintln(out, "Accept the prompt on the TV...")
	<-ctx.Done()
	close(d.cleaned)
	if d.succeed {
		return "paired.", nil
	}
	return "", device.Errorf(device.ErrNoAnswer, "pairing failed: Connection timed out")
}

// Ctrl-C during beam pair ends the pairing (its clean-up runs) and beam by the signal; one
// that comes after the TV paired doesn't undo it (exit 0).
func TestPairInterrupted(t *testing.T) {
	takeSignals(t)
	for _, succeed := range []bool{false, true} {
		var out, errOut bytes.Buffer
		d := pairingDriver{fakeDriver{s: bareTV{}}, make(chan struct{}), make(chan struct{}), succeed}
		c := &command{beam: &beam{stdout: &out, stderr: &errOut}, kind: "samsung", drv: d}
		done := make(chan int, 1)
		go func() { done <- c.pair(context.Background(), nil) }()
		select {
		case <-d.started:
		case <-time.After(5 * time.Second):
			t.Fatal("the pairing didn't start")
		}
		syscall.Kill(os.Getpid(), syscall.SIGINT)
		want, wantOut := 130, "Accept the prompt on the TV...\n"
		if succeed {
			want, wantOut = 0, wantOut+"paired.\n"
		}
		select {
		case code := <-done:
			if code != want || errOut.Len() != 0 || out.String() != wantOut {
				t.Errorf("succeed %v: exit %d, %q %q", succeed, code, out.String(), errOut.String())
			}
			if (c.endBy == syscall.SIGINT) == succeed {
				t.Errorf("succeed %v: to end by signal %d", succeed, c.endBy)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Ctrl-C didn't end it")
		}
		select {
		case <-d.cleaned:
		default:
			t.Error("the pairing wasn't ended")
		}
	}
}

// beam tv <command> on a Samsung TV: samsungtv's commands, and beam's own that it can't do
// (which say so). An LG TV's alone, and any other word, samsungtv didn't know; find is bash's.
func TestSamsungToolCommands(t *testing.T) {
	for _, c := range []struct {
		words string
		want  op
		rest  string
	}{
		{"", opTVHelp, ""}, {"-h", opTVHelp, ""}, {"--help", opTVHelp, ""}, {"help", opTVHelp, ""},
		{"status", opTVStatus, ""}, {"vol 5", opVol, "5"}, {"volume up", opVol, "up"}, {"mute", opMute, ""},
		{"unmute", opUnmute, ""}, {"input 2", opInput, "2"}, {"hdmi 2", opInput, "2"}, {"apps --json", opTVApps, "--json"},
		{"app x", opApp, "x"}, {"open u", opOpen, "u"}, {"youtube search x", opYoutube, "search x"}, {"yt v", opYoutube, "v"},
		{"key up", opKey, "up"}, {"remote", opRemote, ""}, {"cast f", opTVCast, "f"}, {"notify hi", opNotify, "hi"},
		{"screen off", opTVScreen, "off"}, {"play", opMedia, "play"}, {"rew", opMedia, "rew"}, {"pair", opPair, ""},
		{"pair 127.0.0.9", opPair, "127.0.0.9"}, {"host", opTVHost, ""}, {"pipe", opPipe, ""}, {"shot", opShot, ""},
		{"close x", opClose, "x"}, {"type x", opType, "x"}, {"gridtype x", opGridType, "x"}, {"peek", opPeek, ""},
		{"find", opNone, ""},
		{"foreground", opTVUnknown, "foreground"}, {"ytsearch x", opTVUnknown, "ytsearch x"},
		{"devmode renew", opTVUnknown, "devmode renew"}, {"tv on", opTVUnknown, "tv on"}, {"sonos", opTVUnknown, "sonos"},
	} {
		o, rest := parseTool("samsung", strings.Fields(c.words))
		if o != c.want || strings.Join(rest, " ") != c.rest {
			t.Errorf("tv %s: op %d %q, want %d %q", c.words, o, rest, c.want, c.rest)
		}
		if o != opNone && !inGo("samsung", o) {
			t.Errorf("tv %s: op %d isn't in goKinds", c.words, o)
		}
	}
}

// beam tv apps on a TV that may not list its apps: the ones Beam knows IDs for instead,
// and as JSON which of the two it was.
func TestSamsungTVApps(t *testing.T) {
	var did []string
	for _, c := range []struct {
		s    device.Session
		args []string
		out  string
	}{
		{samsungTV{did: &did}, nil, "Netflix                      3201907018807\n"},
		{samsungTV{did: &did}, []string{"--json"}, `{"listed": false, "apps": [{"id": "3201907018807", "name": "Netflix"}]}` + "\n"},
		{listingTV{samsungTV{did: &did}}, []string{"--json"}, `{"listed": true, "apps": [{"id": "x", "name": "X"}]}` + "\n"},
	} {
		cmd, out, errOut := samsungOn(c.s)
		if code := cmd.tvApps(context.Background(), c.args); code != 0 || out.String() != c.out || errOut.Len() != 0 {
			t.Errorf("%q: exit %d, %q %q", c.args, code, out.String(), errOut.String())
		}
	}
}

// listingTV is a Samsung that lists its apps.
type listingTV struct{ samsungTV }

func (listingTV) Apps(ctx context.Context) ([]device.App, error) {
	return []device.App{{ID: "x", Name: "X"}}, nil
}

// pairAtDriver pairs at an address too (device.AddressPairer).
type pairAtDriver struct{ pairingDriver }

func (d pairAtDriver) PairAt(ctx context.Context, addr string, out io.Writer) (string, error) {
	return "paired " + addr, nil
}

// beam pair <address> pairs the TV there; a driver that can't refuses the address,
// and never pairs with its own TV instead.
func TestPairWithAnAddress(t *testing.T) {
	var out, errOut bytes.Buffer
	d := pairingDriver{fakeDriver: fakeDriver{s: bareTV{}}}
	c := &command{beam: &beam{stdout: &out, stderr: &errOut}, kind: "samsung", drv: pairAtDriver{d}}
	if code := c.pair(context.Background(), []string{"127.0.0.9"}); code != 0 || out.String() != "paired 127.0.0.9\n" {
		t.Errorf("exit %d, %q %q", code, out.String(), errOut.String())
	}
	c = &command{beam: &beam{stdout: &out, stderr: &errOut, half: true}, kind: "samsung", tv: "living", drv: d}
	if code := c.pair(context.Background(), []string{"127.0.0.9"}); code != 2 || errOut.String() != "beam: beam pair takes no address for the living ("+d.Info().Kind+
		"); to set up the TV at an address: beam setup <ip>\n" || out.Len() != len("paired 127.0.0.9\n") {
		t.Errorf("not an AddressPairer: exit %d, %q", code, errOut.String())
	}
	// the address of another TV that's set up: how to pair that one
	sandbox(t, "BEAM_TV=living\nBEAM_TV_living=\"samsung 127.0.0.8\"\nBEAM_TV_bedroom=\"androidtv 127.0.0.9\"\n")
	s, err := config.Settings()
	if err != nil {
		t.Fatal(err)
	}
	for addr, want := range map[string]string{"127.0.0.9": "the TV at 127.0.0.9 is the bedroom: beam -t bedroom pair\n",
		"127.0.0.8": "to set up the TV at an address: beam setup <ip>\n"} {
		errOut.Reset()
		c = &command{beam: &beam{stdout: &out, stderr: &errOut, settings: s}, kind: "samsung", tv: "living", drv: d}
		if code := c.pair(context.Background(), []string{addr}); code != 2 || !strings.HasSuffix(errOut.String(), "; "+want) {
			t.Errorf("%s: exit %d, %q", addr, code, errOut.String())
		}
	}
}

// What isn't the HDMI-CEC tool's own command isn't refused as one, though its first word is
// one the TV can't do: beam youtube search (listed on the computer; on the TV's screen, an LG
// TV's alone) and beam apps (the favourites) are beam's own. beam launch is no beam command,
// whatever the TV: Go says so.
func TestCECNotTheToolsCommands(t *testing.T) {
	sandbox(t, "BEAM_TV=desk\nBEAM_TV_desk=\"cec auto\"\n")
	script := filepath.Join(t.TempDir(), "beam")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	var launchOut, launchErr bytes.Buffer
	b := &beam{argv: []string{"launch", "x"}, script: script, stdout: &launchOut, stderr: &launchErr}
	if code := b.run(context.Background(), b.argv); code != 1 || launchOut.String() != "" ||
		launchErr.String() != "beam: unknown command or scene 'launch' (beam --help, beam scenes)\n" {
		t.Errorf("beam launch x: exit %d, said %q %q", code, launchOut.String(), launchErr.String())
	}
	for _, c := range []struct {
		args      []string
		code      int
		out, errs string
	}{
		{[]string{"youtube", "search", "--on-tv", "x"}, 2, "", "beam: YouTube search on the TV isn't supported for cec TVs " +
			"(LG only); without --on-tv it lists the results here\n"},
		{[]string{"desk", "apps"}, 0, "favourites (BEAM_APPS) on desk (cec)\n" +
			"  --  Netflix          HDMI-CEC can't open apps\n  --  YouTube          HDMI-CEC can't open apps\n" +
			"  --  Prime Video      HDMI-CEC can't open apps\n  --  Plex             HDMI-CEC can't open apps\n", ""},
	} {
		got := handedOver(t)
		var out, errOut bytes.Buffer
		b := &beam{argv: c.args, script: script, stdout: &out, stderr: &errOut}
		if code := b.run(context.Background(), c.args); code != c.code || len(*got) != 0 || out.String() != c.out ||
			errOut.String() != c.errs {
			t.Errorf("%q: exit %d, handed over %q, said %q %q", c.args, code, *got, out.String(), errOut.String())
		}
	}
}

// A kind whose voice has no help, or whose driver has no commands of its own, hands beam
// tv and beam tv find back to the bash beam.
func TestToolCommandsWithoutATool(t *testing.T) {
	script := filepath.Join(t.TempDir(), "beam")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for o, rest := range map[op][]string{opToolHelp: nil, opToolCommand: {"find"}} {
		got := handedOver(t)
		var out bytes.Buffer
		c := &command{beam: &beam{argv: []string{"tv"}, script: script, stdout: &out, stderr: &bytes.Buffer{}},
			kind: "lg", drv: fakeDriver{s: bareTV{}}}
		if code := c.do(context.Background(), o, rest, nil); code != 127 || len(*got) != 2 || out.Len() != 0 {
			t.Errorf("op %d: exit %d, handed over %q, said %q", o, code, *got, out.String())
		}
	}
}

// statusDriver gives its TV less time when it's only asked for its status (device.StatusConnector).
type statusDriver struct{ fakeDriver }

func (statusDriver) ConnectForStatus(context.Context) (device.Session, error) {
	return nil, device.Errorf(device.ErrUnreachable, "asked for status")
}

// Only status connects that way.
func TestStatusConnectsItsOwnWay(t *testing.T) {
	var errOut bytes.Buffer
	c := &command{beam: &beam{stdout: io.Discard, stderr: &errOut}, kind: "androidtv", tv: "den", drv: statusDriver{fakeDriver{s: bareTV{}}}}
	if _, ok := c.tvStatus(context.Background(), io.Discard, &errOut); ok || !strings.Contains(errOut.String(), "asked for status") {
		t.Errorf("status: %q", errOut.String())
	}
	if s, code := c.connect(context.Background(), &errOut); code != 0 || s == nil {
		t.Errorf("connect: %d", code)
	}
}
