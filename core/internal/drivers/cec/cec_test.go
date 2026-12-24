package cec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
	"github.com/eyadsibai/beam-tv/core/internal/shared/runtime"
)

func TestParse(t *testing.T) {
	for _, c := range []struct {
		lines []string
		want  string
	}{
		{[]string{"power status: on"}, "on"},
		{[]string{"ERROR: x", "  power status: standby  "}, "standby"},
		{[]string{"power status: in transition from standby to on"}, "turning on"},
		{[]string{"power status: in transition from on to standby"}, "turning off"},
		{[]string{"power status: something new"}, "unknown"},
		{[]string{"TV power status: on"}, "unknown"}, // only at the start of a line
		{nil, "unknown"},
	} {
		if got := parsePower(c.lines); got != c.want {
			t.Errorf("parsePower(%q) = %q, want %q", c.lines, got, c.want)
		}
	}
	for _, c := range []struct {
		line string
		want audio
		ok   bool
	}{
		{"Audio Status: 14", audio{20, false}, true},
		{"Audio Status: 94", audio{20, true}, true},
		{"volume up: 1E", audio{30, false}, true},
		{"volume down:  2", audio{2, false}, true},
		{"mute: 7f", audio{}, false},
		{"Audio Status: ff", audio{}, false},          // 0x7F muted: still no audio system
		{"Audio Status: 70", audio{100, false}, true}, // 112, held to 100
		{"Audio Status: 123", audio{}, false},
		{"source activated: TV (0)", audio{}, false},
	} {
		got, ok := parseAudio([]string{c.line})
		if got != c.want || ok != c.ok {
			t.Errorf("parseAudio(%q) = %v %v, want %v %v", c.line, got, ok, c.want, c.ok)
		}
	}
	if got := parseName([]string{"x", "OSD name of device 0 is ' Bravia '"}); got != "Bravia" {
		t.Errorf("parseName: %q", got)
	}
	if got := parseName([]string{"OSD name of device 0 is"}); got != "" {
		t.Errorf("parseName, none: %q", got)
	}
	if n, ok := selfAddress("Addresses controlled by libCEC: 4*, 8"); !ok || n != 4 {
		t.Errorf("selfAddress: %d %v", n, ok)
	}
	if _, ok := selfAddress("waiting for input"); ok {
		t.Error("selfAddress of another line")
	}
}

func TestScanLines(t *testing.T) {
	for in, want := range map[string][]string{
		"a\nb\r\nc\rd":    {"a", "b", "c", "d"},
		"a\r":             {"a"},
		"\r\n\r\n":        {"", ""},
		"no end":          {"no end"},
		"x\r\ry\n":        {"x", "", "y"},
		"waiting for\r\n": {"waiting for"},
	} {
		var got []string
		data := []byte(in)
		for len(data) > 0 {
			adv, tok, _ := scanLines(data, true)
			if adv == 0 {
				break
			}
			got = append(got, string(tok))
			data = data[adv:]
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	// a \r last waits for what follows: it may be \r\n
	if adv, tok, _ := scanLines([]byte("a\r"), false); adv != 0 || tok != nil {
		t.Errorf("a \\r last, not at EOF: %d %q", adv, tok)
	}
}

func TestKeys(t *testing.T) {
	for name, want := range map[string]int{"up": 0x01, "OK": 0x00, " back ": 0x0D, "Channel_Up": 0x30, "settings": 0x0A,
		"9": 0x29, "0x2b": 0x2B, "0XFF": 0xFF, "0x0": 0, "ﬀ": 0x49, "ﬆop": 0x45, "volume_up": 0x41} {
		if got, err := keyCode(name); err != nil || got != want {
			t.Errorf("keyCode(%q) = %#x %v, want %#x", name, got, err, want)
		}
	}
	for _, name := range []string{"netflix", "0x100", "0x", "", "VOLUME UP"} {
		_, err := keyCode(name)
		if !errors.Is(err, device.ErrCantDo) || !strings.HasPrefix(err.Error(), "no HDMI-CEC key ") ||
			!strings.HasSuffix(err.Error(), ", YELLOW, 0-9)") {
			t.Errorf("keyCode(%q): %v", name, err)
		}
	}
	_, err := keyCode("nope")
	if want := "no HDMI-CEC key 'nope' (keys: BACK, BLUE, CHANNELDOWN, CHANNELUP, CONTENTS, DOWN, ENTER, EXIT, " +
		"FASTFORWARD, FF, GREEN, GUIDE, HOME, INFO, INPUT, LEFT, MENU, MUTE, MUTEOFF, MUTEON, NEXT, OK, PAGEDOWN, " +
		"PAGEUP, PAUSE, PLAY, PLAYPAUSE, POWER, PREV, PREVIOUS, PREVIOUSCHANNEL, RECORD, RED, RETURN, REW, REWIND, " +
		"RIGHT, ROOTMENU, SELECT, SETTINGS, SOURCE, STOP, UP, VOLUMEDOWN, VOLUMEUP, YELLOW, 0-9)"; err.Error() != want {
		t.Errorf("the list:\n%s\nwant\n%s", err, want)
	}
}

func TestAddress(t *testing.T) {
	for in, want := range map[string]int{"": 0, "0": 0, "5": 5, "14": 14, "0xe": 14, "0XE": 14, "0o7": 7, "0b11": 3,
		"00": 0, "1_0": 10, "+3": 3, "٣": 3, "0x_a": 10} {
		d := &Driver{addr: in}
		if got, err := d.tvAddress(); err != nil || got != want {
			t.Errorf("addr=%s: %d %v, want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"15", "20", "-1", "x", "010", "0x", "1__0", "_1", "1_", "0xg", "0b2", "e"} {
		d := &Driver{addr: in}
		_, err := d.tvAddress()
		if want := "addr=" + in + " isn't a CEC logical address (0-14; the TV is 0)"; err == nil || err.Error() != want {
			t.Errorf("addr=%s: %v", in, err)
		}
	}
}

func TestAdapter(t *testing.T) {
	d := &Driver{info: device.Info{Host: "/dev/cec0"}}
	if a, err := d.adapter(); err != nil || a != "/dev/cec0" {
		t.Errorf("the TV's: %q %v", a, err)
	}
	t.Setenv("CECTV_ADAPTER", "RPI")
	if a, err := d.adapter(); err != nil || a != "RPI" {
		t.Errorf("CECTV_ADAPTER: %q %v", a, err)
	}
	t.Setenv("CECTV_ADAPTER", "")
	if a, _ := (&Driver{}).adapter(); a != "auto" {
		t.Errorf("none: %q", a)
	}
	for _, bad := range []string{"--bootloader", "-x", "/dev/cec0;reboot", "a b", strings.Repeat("a", 65)} {
		t.Setenv("CECTV_ADAPTER", bad)
		if _, err := d.adapter(); err == nil || !strings.HasSuffix(err.Error(), " isn't an adapter cec-client knows; see: rimokon adapters") {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestWaits(t *testing.T) {
	for cap, want := range map[string][4]string{
		"":     {"20", "15", "10", "25"},
		"2":    {"2", "2", "2", "2"},
		"12":   {"12", "12", "10", "12"},
		"1.5":  {"1.5", "1.5", "1.5", "1.5"},
		"99":   {"20", "15", "10", "25"},
		"0":    {"20", "15", "10", "25"},
		"-1":   {"20", "15", "10", "25"},
		"inf":  {"20", "15", "10", "25"},
		"nan":  {"20", "15", "10", "25"},
		"x":    {"20", "15", "10", "25"},
		"15.0": {"15", "15", "10", "15"},
	} {
		t.Setenv("BEAM_TEST_CEC_WAIT", cap)
		w := waitsNow()
		got := [4]string{w.lock.String(), w.open.String(), w.command.String(), w.active.String()}
		if got != want {
			t.Errorf("BEAM_TEST_CEC_WAIT=%s: %q, want %q", cap, got, want)
		}
	}
	t.Setenv("BEAM_TEST_CEC_WAIT", "1.5")
	if w := waitsNow(); w.open.plus(w.command).String() != "3.0" || w.open.dur() != 1500*time.Millisecond {
		t.Error("1.5 + 1.5")
	}
	t.Setenv("BEAM_TEST_CEC_WAIT", "")
	if w := waitsNow(); w.open.plus(w.active).String() != "40" {
		t.Error("15 + 25")
	}
}

func driver(host string, fields ...string) *Driver {
	f := map[string]string{}
	for _, kv := range fields {
		k, v, _ := strings.Cut(kv, "=")
		f[k] = v
	}
	return New(device.Config{Name: "desk", Kind: "cec", Host: host, Fields: f}).(*Driver)
}

// lastSession is the session openSession opened last: it's closed before the next is
// opened, as only one at a time can hold the adapter.
var lastSession *session

func openSession(t *testing.T, d *Driver) *session {
	t.Helper()
	if lastSession != nil {
		lastSession.Close()
	}
	s, err := d.Connect(context.Background(), device.PairIfNeeded)
	if err != nil {
		t.Fatal(err)
	}
	lastSession = s.(*session)
	t.Cleanup(func() { s.Close() })
	return lastSession
}

// on, off and input are one command each through cec-client -s; nothing is left running.
func TestOneCommand(t *testing.T) {
	ctx := context.Background()
	log := newFakeLog(t)
	d := driver("auto", "addr=0xe")
	if msg, err := d.Wake(ctx); err != nil || msg != "asked the TV to turn on" {
		t.Errorf("Wake: %q %v", msg, err)
	}
	if msg, err := d.TurnOff(ctx); err != nil || msg != "asked the TV to go to standby" {
		t.Errorf("TurnOff: %q %v", msg, err)
	}
	if msg, err := d.ActiveSource(ctx, nil); err != nil || msg != "the TV is showing this computer" {
		t.Errorf("ActiveSource: %q %v", msg, err)
	}
	if _, err := d.ActiveSource(ctx, []string{"2"}); err == nil ||
		err.Error() != "over HDMI-CEC, input switches the TV to this computer: rimokon input" {
		t.Errorf("input 2: %v", err)
	}
	if got, want := log.sent(t), []string{"on e", "standby e", "as"}; !reflect.DeepEqual(got, want) {
		t.Errorf("sent %q, want %q", got, want)
	}
	single := []any{"-s", "-d", "1", "-t", "p", "-o", "Beam"}
	if e := log.entries(t); len(e) == 0 || !reflect.DeepEqual(e[0]["argv"], single) {
		t.Errorf("argv: %v", e)
	}
	newFakeLog(t)
	if _, err := driver("/dev/cec1").Wake(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestOneCommandFailing(t *testing.T) {
	ctx := context.Background()
	newFakeLog(t, "FAKE_OPEN=fail")
	_, err := driver("auto").Wake(ctx)
	if !errors.Is(err, device.ErrUnreachable) || !strings.HasPrefix(err.Error(), "couldn't open the detected HDMI-CEC adapter. Is it plugged in") {
		t.Errorf("auto, can't open: %v", err)
	}
	_, err = driver("/dev/ttyACM0").Wake(ctx)
	if err == nil || !strings.HasPrefix(err.Error(), "couldn't open the adapter /dev/ttyACM0. ") ||
		!strings.HasSuffix(err.Error(), "See: rimokon adapters") {
		t.Errorf("named, can't open: %v", err)
	}
	newFakeLog(t, "FAKE_HANG=on", "BEAM_TEST_CEC_WAIT=0.3")
	start := time.Now()
	_, err = driver("auto").Wake(ctx)
	if !errors.Is(err, device.ErrNoAnswer) || err.Error() != "cec-client didn't finish 'on' within 0.6s" {
		t.Errorf("hang: %v", err)
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Errorf("took %v", took)
	}
	t.Setenv("PATH", t.TempDir())
	if _, err = driver("auto").Wake(ctx); err == nil || !strings.HasPrefix(err.Error(), "cec-client isn't installed.") {
		t.Errorf("no cec-client: %v", err)
	}
}

// Another command holds the adapter: nothing runs, and it says so once it has waited.
func TestBusy(t *testing.T) {
	log := newFakeLog(t, "BEAM_TEST_CEC_WAIT=0.3")
	dir, err := runtime.Dir("cectv")
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := runtime.Lock(filepath.Join(dir, "adapter.lock"), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	d := driver("auto")
	if _, err := d.Wake(context.Background()); !errors.Is(err, device.ErrBusy) ||
		err.Error() != "the adapter is busy (another Rimokon command is using it); try again" {
		t.Errorf("Wake: %v", err)
	}
	if _, err := openSession(t, d).Status(context.Background()); !errors.Is(err, device.ErrBusy) {
		t.Errorf("Status: %v", err)
	}
	if n := len(log.entries(t)); n != 0 {
		t.Errorf("cec-client ran %d times", n)
	}
}

func TestClientCloseDrainsOutputBeforeWaiting(t *testing.T) {
	log := newFakeLog(t, "FAKE_STOP_LINES=256")
	d := driver("auto")
	// Only the fixture's grace period is shortened. The fake needs to
	// finish printing rather than fill the scanner channel and get killed.
	d.waits.stop = secs{n: 2}
	c, err := d.open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	c.close()
	if n := log.count(t, "stop_output_complete"); n != 1 {
		t.Error("the closing client was blocked by its unread output")
	}
}

// A cancelled context can still acquire an available flock before Lock
// observes cancellation. That acquired lock has to be released.
func TestCancelledAdapterAcquisitionReleasesLock(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if unlock, err := lock(ctx, waits{}); unlock != nil || !errors.Is(err, context.Canceled) {
		if unlock != nil {
			unlock()
		}
		t.Fatalf("cancelled lock acquired or wrong error: %v", err)
	}
	release, err := lock(context.Background(), waits{})
	if err != nil {
		t.Fatalf("cancelled acquisition left the adapter locked: %v", err)
	}
	release()
}

func TestStatus(t *testing.T) {
	ctx := context.Background()
	log := newFakeLog(t, "FAKE_AUDIO=94")
	st, err := openSession(t, driver("/dev/cec0", "addr=5")).Status(ctx)
	want := device.Status{Name: "Bravia (HDMI-CEC, /dev/cec0)", Power: "on",
		Volume: device.Volume{Level: 20, Known: true, Muted: true}, Answered: device.Answered{Power: true, Volume: true}}
	if err != nil || st != want {
		t.Errorf("Status: %+v %v", st, err)
	}
	if got := log.sent(t); !reflect.DeepEqual(got, []string{"pow 5", "self", "name 5", "self", "gas", "self"}) {
		t.Errorf("sent %q", got)
	}
	newFakeLog(t, "FAKE_POWER=standby")
	st, err = openSession(t, driver("auto")).Status(ctx)
	if !errors.Is(err, device.ErrOff) || st.Power != "standby" || !st.Answered.Power || st.Answered.Volume {
		t.Errorf("standby: %+v %v", st, err)
	}
	log = newFakeLog(t, "FAKE_POWER=unknown")
	st, err = openSession(t, driver("auto")).Status(ctx)
	if !errors.Is(err, device.ErrNoAnswer) || err.Error() != noAnswer || st.Answered.Power {
		t.Errorf("no answer: %+v %v", st, err)
	}
	if got := log.sent(t); !reflect.DeepEqual(got, []string{"pow 0", "self"}) {
		t.Errorf("sent %q", got)
	}
}

func TestHeldSessionStops(t *testing.T) {
	ctx := context.Background()
	log := newFakeLog(t, "FAKE_HANG=pow", "BEAM_TEST_CEC_WAIT=0.3")
	s := openSession(t, driver("auto"))
	if _, err := s.Status(ctx); !errors.Is(err, device.ErrNoAnswer) || err.Error() != "cec-client didn't answer (pow) within 0.3s" {
		t.Errorf("hang: %v", err)
	}
	s.Close()
	if n := log.count(t, "signal"); n != 1 {
		t.Errorf("stopped with SIGINT %d times", n)
	}
	for _, in := range log.sent(t) {
		if in == "q" {
			t.Error("sent q")
		}
	}
	newFakeLog(t, "FAKE_HANG=open", "BEAM_TEST_CEC_WAIT=0.3")
	if _, err := openSession(t, driver("auto")).Status(ctx); err == nil ||
		err.Error() != "cec-client didn't answer (opening the adapter) within 0.3s" {
		t.Errorf("never opens: %v", err)
	}
	newFakeLog(t, "FAKE_OPEN=fail")
	if _, err := openSession(t, driver("auto")).Status(ctx); !errors.Is(err, device.ErrUnreachable) ||
		!strings.HasPrefix(err.Error(), "couldn't open the detected HDMI-CEC adapter") {
		t.Errorf("can't open: %v", err)
	}
}

// A command that fails on the held bus lets the adapter go, so a late answer can't be read
// as the next command's: Power as press.
func TestPowerFailingLetsGo(t *testing.T) {
	ctx := context.Background()
	log := newFakeLog(t, "FAKE_HANG=on", "BEAM_TEST_CEC_WAIT=0.3")
	s := openSession(t, driver("auto"))
	if err := s.Power(ctx, true); !errors.Is(err, device.ErrNoAnswer) {
		t.Errorf("Power: %v", err)
	}
	if s.b != nil || log.count(t, "signal") != 1 {
		t.Errorf("still open (%v), stopped %d times", s.b != nil, log.count(t, "signal"))
	}
}

// Ctrl-C (ctx done) while cec-client is asked: the call gives up at once, and closing the
// session stops cec-client with SIGINT, whatever it was doing.
func TestCtxDone(t *testing.T) {
	log := newFakeLog(t, "FAKE_HANG=tx", "BEAM_TEST_CEC_WAIT=30")
	s := openSession(t, driver("auto"))
	ctx, cancel := context.WithCancel(context.Background())
	go func() { // the raw log, not log.sent: a half-written line is no failure here, and t.Fatal can't be called from here
		defer cancel()
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			if b, _ := os.ReadFile(log.path); strings.Contains(string(b), `"in":"tx `) {
				return
			}
		}
	}()
	start := time.Now()
	if err := s.Key(ctx, "up"); !errors.Is(err, context.Canceled) {
		t.Errorf("Key: %v", err)
	}
	if took := time.Since(start); took > 8*time.Second {
		t.Errorf("took %v", took)
	}
	s.Close()
	if n := log.count(t, "signal"); n != 1 {
		t.Errorf("stopped with SIGINT %d times", n)
	}
	// and one that never opens, or a -s command, gives up too
	newFakeLog(t, "FAKE_HANG=open", "BEAM_TEST_CEC_WAIT=30")
	ctx, cancel = context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, err := openSession(t, driver("auto")).Status(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("opening: %v", err)
	}
	newFakeLog(t, "FAKE_HANG=on", "BEAM_TEST_CEC_WAIT=30")
	ctx2, cancel2 := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel2()
	if _, err := driver("auto").Wake(ctx2); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Wake: %v", err)
	}
}

// A cec-client that SIGINT doesn't stop is killed once waits.stop is over: 5 s, and long
// when BEAM_TEST_CEC_WAIT is set, however short that is.
func TestDeafClient(t *testing.T) {
	for cap, want := range map[string]string{"": "5", "x": "5", "0": "5", "0.3": "60", "30": "60"} {
		t.Setenv("BEAM_TEST_CEC_WAIT", cap)
		if got := waitsNow().stop.String(); got != want {
			t.Errorf("BEAM_TEST_CEC_WAIT=%s: %s s to stop, want %s", cap, got, want)
		}
	}
	for what, use := range map[string]func(context.Context, *Driver) error{
		"tx": func(ctx context.Context, d *Driver) error {
			s, err := d.Connect(ctx, device.PairIfNeeded)
			if err != nil {
				return err
			}
			defer s.Close()
			return s.(*session).Key(ctx, "up")
		},
		"on":   func(ctx context.Context, d *Driver) error { _, err := d.Wake(ctx); return err },
		"list": func(ctx context.Context, d *Driver) error { return d.ToolCommand(ctx, "find", nil, &bytes.Buffer{}) },
	} {
		log := newFakeLog(t, "FAKE_DEAF=1", "FAKE_HANG="+what, "BEAM_TEST_CEC_WAIT=30")
		d := driver("auto")
		d.waits.stop = secs{n: 0.3}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- use(ctx, d) }()
		for end := time.Now().Add(20 * time.Second); time.Now().Before(end) && log.count(t, "argv") == 0; {
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("%s: %v", what, err)
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("%s: cec-client wasn't killed", what)
		}
		if n := log.count(t, "signal"); n != 0 {
			t.Errorf("%s: it wasn't deaf", what)
		}
	}
}

func TestVolume(t *testing.T) {
	ctx := context.Background()
	log := newFakeLog(t, "FAKE_AUDIO=14")
	s := openSession(t, driver("auto"))
	if got, err := s.SetLevel(ctx, 30); err != nil || got != 30 {
		t.Errorf("to 30: %d %v", got, err)
	}
	if got, err := s.SetLevel(ctx, 25); err != nil || got != 24 { // stops once past it
		t.Errorf("to 25: %d %v", got, err)
	}
	s.Close()
	want := []string{"gas", "self", "volup", "self", "volup", "self", "volup", "self", "volup", "self", "volup", "self",
		"gas", "self", "voldown", "self", "voldown", "self", "voldown", "self"}
	if got := log.sent(t); !reflect.DeepEqual(got, want) {
		t.Errorf("sent %q", got)
	}
	log = newFakeLog(t, "FAKE_AUDIO=14", "FAKE_STEP=0")
	if got, err := openSession(t, driver("auto")).SetLevel(ctx, 30); err != nil || got != 20 {
		t.Errorf("stuck: %d %v", got, err)
	}
	if n := len(log.sent(t)); n != 2+3*2 {
		t.Errorf("stuck: %d lines sent", n)
	}
	log = newFakeLog(t, "FAKE_AUDIO=00", "FAKE_STEP=1")
	if got, err := openSession(t, driver("auto")).SetLevel(ctx, 100); err != nil || got != 60 {
		t.Errorf("60 steps at most: %d %v", got, err)
	}
	newFakeLog(t)
	if _, err := openSession(t, driver("auto")).Volume(ctx); !errors.Is(err, device.ErrCantDo) || err.Error() != noLevel {
		t.Errorf("no audio system: %v", err)
	}
}

func TestKeysAndMute(t *testing.T) {
	ctx := context.Background()
	log := newFakeLog(t)
	s := openSession(t, driver("auto", "addr=5"))
	for _, k := range []device.Key{"up", "0x2b", "VOLUME_UP"} {
		if err := s.Key(ctx, k); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Mute(ctx, true); err != nil {
		t.Fatal(err)
	}
	s.Close()
	want := []string{"self", "tx 45:44:01", "self", "tx 45:45", "self", "tx 45:44:2B", "self", "tx 45:45", "self",
		"volup", "self", "tx 45:44:41", "self", "tx 45:45", "self",
		"gas", "self", "tx 45:44:65", "self", "tx 45:45", "self"}
	if got := log.sent(t); !reflect.DeepEqual(got, want) {
		t.Errorf("sent %q\nwant %q", got, want)
	}
	log = newFakeLog(t, "FAKE_AUDIO=14")
	s = openSession(t, driver("auto"))
	for _, step := range []func() error{
		func() error { return s.Key(ctx, "mute") },
		func() error { return s.Mute(ctx, true) }, // muted already: nothing
		func() error { return s.Mute(ctx, false) },
		func() error { return s.SetVolume(ctx, device.VolumeChange{Step: -1}) },
		func() error { return s.Media(ctx, "next") },
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	want = []string{"mute", "self", "gas", "self", "gas", "self", "mute", "self", "voldown", "self",
		"tx 40:44:4B", "self", "tx 40:45", "self"}
	if got := log.sent(t); !reflect.DeepEqual(got, want) {
		t.Errorf("sent %q\nwant %q", got, want)
	}
	// a bad key lets the adapter go: the next opens it again
	log = newFakeLog(t)
	s = openSession(t, driver("auto"))
	if err := s.Key(ctx, "up"); err != nil {
		t.Fatal(err)
	}
	if err := s.Key(ctx, "nope"); !errors.Is(err, device.ErrCantDo) {
		t.Errorf("bad key: %v", err)
	}
	if err := s.Key(ctx, "down"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if n, sig := log.count(t, "argv"), log.count(t, "signal"); n != 2 || sig != 2 {
		t.Errorf("ran %d, stopped %d", n, sig)
	}
	if err := driver("auto").CheckKeys([]device.Key{"up", "nope"}); err == nil || !strings.Contains(err.Error(), "'nope'") {
		t.Errorf("CheckKeys: %v", err)
	}
}

func TestCant(t *testing.T) {
	s := openSession(t, driver("auto"))
	ctx := context.Background()
	if _, err := s.Apps(ctx); !errors.Is(err, device.ErrUnsupported) || err.Error() != "can't list its apps" {
		t.Errorf("Apps: %v", err)
	}
	if _, err := s.Inputs(ctx); !errors.Is(err, device.ErrUnsupported) {
		t.Errorf("Inputs: %v", err)
	}
}

// audioChangedBus reports a safe AVR initially and a different state on the
// later read at the write. It records every attempted effect without hardware.
type audioChangedBus struct {
	bus
	second         audio
	present        bool
	reads, effects int
}

func (b *audioChangedBus) audio(context.Context) (audio, bool, error) {
	b.reads++
	if b.reads == 1 {
		return audio{20, true}, true, nil
	}
	return b.second, b.present, nil
}
func (b *audioChangedBus) muteToggle(context.Context) (audio, bool, error) {
	b.effects++
	return audio{20, false}, true, nil
}
func (b *audioChangedBus) tx(context.Context, string) error  { b.effects++; return nil }
func (b *audioChangedBus) self(context.Context) (int, error) { return 4, nil }
func TestVolumePolicyCECRechecksActualMuteDestination(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	if err := os.MkdirAll(config.ConfigDir(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.ConfigFile(), []byte(`[tv.den]
kind="cec"
host="auto"
[volume_limits]
timezone="UTC"
[volume_limits.tv.den]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, present := range []bool{false, true} {
		for _, raw := range []bool{false, true} {
			b := &audioChangedBus{second: audio{30, true}, present: present}
			s := &session{d: driver("auto"), b: b}
			var err error
			if raw {
				err = s.Key(context.Background(), "MUTE")
			} else {
				err = s.Mute(context.Background(), false)
			}
			if !errors.Is(err, device.ErrVolumePolicy) || b.effects != 0 {
				t.Errorf("AVR present=%t key=%t: %v, effects=%d", present, raw, err, b.effects)
			}
		}
	}
}

type quietTransitionBus struct {
	bus
	level, steps int
	enterQuiet   func()
}

func (b *quietTransitionBus) audio(context.Context) (audio, bool, error) {
	return audio{level: b.level}, true, nil
}
func (b *quietTransitionBus) volStep(_ context.Context, up bool) (audio, bool, error) {
	b.steps++
	if up {
		b.level += 2
	} else {
		b.level -= 2
	}
	if b.steps == 1 {
		b.enterQuiet()
	}
	return audio{level: b.level}, true, nil
}
func TestVolumePolicyCECStopsIncreaseWhenQuietStarts(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	if err := os.MkdirAll(config.ConfigDir(), 0700); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	settings := `[tv.den]
kind="cec"
host="auto"
[volume_limits]
timezone="UTC"
[volume_limits.tv.den]
`
	write := func(windows string) {
		if err := os.WriteFile(config.ConfigFile(), []byte(settings+windows), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(fmt.Sprintf(`quiet_hours=[{from=%q,to=%q,max=25}]`, now.Add(time.Hour).Format("15:04"), now.Add(2*time.Hour).Format("15:04")))
	b := &quietTransitionBus{level: 20, enterQuiet: func() { write(`quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]`) }}
	s := &session{d: driver("auto"), b: b}
	_, err := s.SetLevel(context.Background(), 30)
	if !errors.Is(err, device.ErrVolumePolicy) || b.steps != 1 {
		t.Fatalf("future cap: %v, steps=%d", err, b.steps)
	}
}
