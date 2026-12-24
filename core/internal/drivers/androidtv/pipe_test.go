package androidtv

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/drivers/androidtv/remotev2"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/keypress"
)

func TestDpad(t *testing.T) {
	now := time.Unix(1000, 0)
	var p dpad
	move := func(after time.Duration, dx, dy float64, want ...string) {
		t.Helper()
		now = now.Add(after)
		if got := p.move(now, dx, dy); !reflect.DeepEqual(got, want) && len(got)+len(want) > 0 {
			t.Errorf("%v,%v: %v, want %v", dx, dy, got, want)
		}
	}
	move(0, 89, 0)
	move(dpadPause, 1, 0, "RIGHT") // the same swipe
	move(0, -89, 0)
	move(dpadPause+1, -1, 0) // another: what was left is gone
	move(0, -89, 0, "LEFT")
	p = dpad{}
	move(0, 0, 200, "DOWN", "DOWN")
	move(0, 0, -110, "UP") // (20 were left)
	p = dpad{}
	move(0, 95, 100, "DOWN") // the stronger way, and the other's travel dropped
	move(0, 89, 0)
	p = dpad{}
	move(0, 100, 100, "RIGHT") // a tie: across
	p = dpad{}
	move(0, 1e6, 0, strings.Fields(strings.Repeat("RIGHT ", dpadMost))...)
	move(0, 89, 0) // a wild flick leaves nothing
	for steps, want := range map[float64]int{0: 0, 1: 1, 3: 3, 5: 5, 99: 5} {
		if got := scrolled(steps); len(got) != want || want > 0 && got[0] != "DOWN" {
			t.Errorf("scroll %v: %v", steps, got)
		}
		if got := scrolled(-steps); len(got) != want || want > 0 && got[0] != "UP" {
			t.Errorf("scroll -%v: %v", steps, got)
		}
	}
}

func TestNumbers(t *testing.T) {
	for s, want := range map[string]string{"x": "could not convert string to float: 'x'", "": "could not convert string to float: ''",
		"nan": "cannot convert float NaN to integer", "-inf": "cannot convert float infinity to integer"} {
		if _, err := whole(s); err == nil || err.Error() != want {
			t.Errorf("%q: %v", s, err)
		}
	}
	if f, err := whole("-2.9"); f != -2 || err != nil {
		t.Errorf("%v %v", f, err)
	}
	if f, err := number("nan"); !math.IsNaN(f) || err != nil {
		t.Errorf("%v %v", f, err)
	}
}

// A text is what a pipe writes, read as it comes.
type text struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (x *text) Write(b []byte) (int, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.b.Write(b)
}

func (x *text) String() string {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.b.String()
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Errorf("never: %s", what)
			return
		}
	}
}

// A piping is a pipe running: in to write its commands to, out and errs what it says.
type piping struct {
	t         *testing.T
	in        *io.PipeWriter
	out, errs text
	s         *session
	done      chan error
}

func pipeTo(t *testing.T, d *Driver) *piping {
	t.Helper()
	return pipeUntil(t, bg, d)
}

// pipeUntil is pipeTo, ended by ctx too.
func pipeUntil(t *testing.T, ctx context.Context, d *Driver) *piping {
	t.Helper()
	p := &piping{t: t, done: make(chan error, 1)}
	d.PromptTo(&p.errs)
	p.s = open(t, d)
	r, w := io.Pipe()
	p.in = w
	lines, stop := keypress.New(func(cmd string) { t.Errorf("%s: dropped", cmd) }).Lines(r)
	go func() { p.done <- p.s.Pipe(ctx, lines, &p.out) }()
	t.Cleanup(func() { w.Close(); stop(); p.s.Close() })
	return p
}

func (p *piping) send(lines ...string) {
	for _, l := range lines {
		io.WriteString(p.in, l+"\n")
	}
}

func (p *piping) ends() error {
	p.t.Helper()
	select {
	case err := <-p.done:
		return err
	case <-time.After(10 * time.Second):
		p.t.Fatal("the pipe never ended")
		return nil
	}
}

const readyLine = `{"ready": true, "keyboard": true, "pad": "dpad", "hold_keys": ["UP", "DOWN", "LEFT", "RIGHT", "ENTER", "HOME", "BACK"]}` + "\n"

func TestPipe(t *testing.T) {
	sim, d := aTV(t, nil)
	p := pipeTo(t, d)
	hello := readyLine + `{"power": "Active"}` + "\n" + `{"app": "com.google.android.tvlauncher", "grid": ""}` + "\n"
	eventually(t, "what it says first", func() bool { return p.out.String() == hello })
	p.send("key up", "text hi", "enter", "del 2", "del", "del -3", "click", "key", "text", "nonsense", "wake", "seek 5")
	p.send("key bogus", "move 1", "move 1 2 3", "move x 1", "move 1 y", "move nan 1", "scroll", "scroll x", "del x", "del 99999999999999999999", "key h\xffome", "scroll 1")
	want := codes(t, "DPAD_UP", "ENTER", "DEL", "DEL", "DEL", "DEL", "ENTER", "HOME", "DPAD_DOWN")
	want[1], want[6] = codes(t, "DPAD_CENTER")[0], codes(t, "DPAD_CENTER")[0]
	eventually(t, "the keys", func() bool { return len(pressed(sim)) >= len(want) })
	if k := pressed(sim); !reflect.DeepEqual(k, want) {
		t.Errorf("pressed %v, want %v", k, want)
	}
	if e := edits(sim); !reflect.DeepEqual(e, []string{"hi"}) {
		t.Errorf("typed %v", e)
	}
	set(t, sim, map[string]any{"app": "com.x.é"})
	set(t, sim, map[string]any{"power": "standby"})
	eventually(t, "the changes", func() bool {
		return p.out.String() == hello+`{"app": "com.x.\u00e9", "grid": ""}`+"\n"+`{"power": "Standby"}`+"\n"
	})
	// wake: POWER once, though the TV hasn't said it's on yet
	n := len(pressed(sim))
	p.in.Write([]byte("wake\nwake\nscroll 9"))
	p.in.Close() // its last line has no end, and what's queued then is dropped
	if err := p.ends(); err != nil {
		t.Error(err)
	}
	// The keys are sent by now, but the TV may not have read them. A key after them on the same
	// connection, which is still open, comes last
	last := codes(t, "INFO")[0]
	if err := p.s.press(context.Background(), "KEYCODE_INFO"); err != nil {
		t.Error(err)
	}
	eventually(t, "the wake, then the last key", func() bool { return slices.Contains(pressed(sim)[n:], last) })
	if k := pressed(sim)[n:]; len(k) == 0 || k[0] != codes(t, "POWER")[0] || len(k) > 1 && k[1] == k[0] {
		t.Errorf("woken with %v", k)
	}
	if got := p.errs.String(); got != `androidtv pipe: key: unknown key 'bogus'
androidtv pipe: move: not enough values to unpack (expected 2, got 1)
androidtv pipe: move: too many values to unpack (expected 2)
androidtv pipe: move: could not convert string to float: 'x'
androidtv pipe: move: could not convert string to float: 'y'
androidtv pipe: scroll: could not convert string to float: ''
androidtv pipe: scroll: could not convert string to float: 'x'
androidtv pipe: del: invalid literal for int() with base 10: 'x'
androidtv pipe: del: that's too many
` {
		t.Errorf("said %s", got)
	}
}

// Arrows from the pad go out paced, from a short queue, before the click after them.
func TestPipePad(t *testing.T) {
	sim, d := aTV(t, nil)
	p := pipeTo(t, d)
	p.send("move 900 0", "click")
	eventually(t, "the click", func() bool {
		k := pressed(sim)
		return len(k) > 0 && k[len(k)-1] == codes(t, "DPAD_CENTER")[0]
	})
	keys := sim.State().Keys
	if n := len(keys) - 1; n < dpadBacklog || n > dpadBacklog+1 {
		t.Errorf("%d arrows", n)
	}
	if gap := keys[1].At - keys[0].At; gap < arrowGap.Seconds()*0.8 {
		t.Errorf("arrows %vs apart", gap)
	}
}

// A click ends the movement before it: what was left of a swipe isn't added to the next.
func TestPipeClickEndsAMove(t *testing.T) {
	sim, d := aTV(t, nil)
	p := pipeTo(t, d)
	most := fmt.Sprintf("move %g 0", dpadStep*0.7) // two of them are an arrow
	p.send(most, "click", most, "click")
	eventually(t, "the clicks", func() bool { return len(pressed(sim)) >= 2 })
	p.send("key UP") // (after anything the clicks had waiting)
	ok := codes(t, "DPAD_CENTER", "DPAD_CENTER", "DPAD_UP")
	eventually(t, "the key after them", func() bool { k := pressed(sim); return len(k) > 0 && k[len(k)-1] == ok[2] })
	if got := pressed(sim); !reflect.DeepEqual(got, ok) {
		t.Errorf("pressed %v, not %v", got, ok)
	}
}

// logged is beam's log (a new one for each aTV).
func logged() string {
	b, _ := os.ReadFile(filepath.Join(config.StateDir(), "beam.log"))
	return string(b)
}

// A move that isn't a number doesn't stall the pad.
func TestPipePadAfterNonsense(t *testing.T) {
	sim, d := aTV(t, nil)
	p := pipeTo(t, d)
	for _, bad := range []string{"move nan 0", "move inf 0"} {
		n := len(pressed(sim))
		p.send(bad, "move -200 0", "click")
		eventually(t, "arrows after "+bad, func() bool {
			k := pressed(sim)[n:]
			return len(k) > 1 && k[0] == codes(t, "DPAD_LEFT")[0] && k[len(k)-1] == codes(t, "DPAD_CENTER")[0]
		})
	}
}

func TestPipeEnds(t *testing.T) {
	// the TV goes away: said, and it ends
	sim, d := aTV(t, nil)
	p := pipeTo(t, d)
	eventually(t, "ready", func() bool { return strings.Contains(p.out.String(), "power") })
	sim.Close()
	says(t, p.ends(), device.ErrUnreachable, "the connection to the TV closed")
	if got := logged(); !strings.Contains(got, "androidtv pipe: ended by a failure after ") {
		t.Errorf("logged %q", got)
	}
	_, d = aTV(t, nil)
	p = pipeTo(t, d)
	p.in.Close()
	if err, got := p.ends(), logged(); err != nil || !strings.Contains(got, "androidtv pipe: closed after ") {
		t.Errorf("%v, logged %q", err, got)
	}
	// in the middle of a long delete too
	sim, d = aTV(t, nil)
	p = pipeTo(t, d)
	p.send("del 1000000000")
	eventually(t, "a few", func() bool { return len(pressed(sim)) > 2 })
	sim.Close()
	says(t, p.ends(), device.ErrUnreachable, "the connection to the TV closed; what you typed last wasn't sent")
	if got := p.errs.String(); got != "" { // beam says how it ended
		t.Errorf("said %q", got)
	}
	// closed while adb is still trying: nothing said about that
	a := withAdb(t, nil)
	a.set(map[string][]adbSays{"*": {{Wait: 5 * time.Second}}})
	_, d = aTV(t, map[string]string{"adb": "1"})
	p = pipeTo(t, d)
	eventually(t, "adb", func() bool { return len(a.calls()) > 0 })
	p.in.Close()
	if err := p.ends(); err != nil || p.errs.String() != "" {
		t.Errorf("%v, said %q", err, p.errs.String())
	}
	// the caller stops it
	_, d = aTV(t, nil)
	s := open(t, d)
	defer s.Close()
	ctx, cancel := context.WithCancel(bg)
	cancel()
	if err := s.Pipe(ctx, make(chan keypress.Line), io.Discard); !errors.Is(err, context.Canceled) {
		t.Errorf("stopped: %v", err)
	}
	if s.ev.on != nil || s.ev.live {
		t.Error("the pipe still listens")
	}
}

// What a TV reports as an error is said as it comes.
func TestPipeSaysErrorsAsTheyCome(t *testing.T) {
	sim, d := aTV(t, nil)
	set(t, sim, map[string]any{"refuse_text": true})
	p := pipeTo(t, d)
	p.send("text secret")
	eventually(t, "the error", func() bool { return p.errs.String() != "" })
	if got := p.errs.String(); got != "androidtv: the TV reported an error (it refused remote_ime_batch_edit)\n" {
		t.Errorf("said %q", got)
	}
}

func TestPipePlaying(t *testing.T) {
	a := withAdb(t, nil)
	playTick = 20 * time.Millisecond
	_, d := aTV(t, map[string]string{"adb": "1"})
	serial := d.host + ":5555"
	script, ff := "-s "+serial+" shell "+nowPlayingScript, "-s "+serial+" shell cmd media_session dispatch fast-forward"
	devices := []adbSays{{Out: serial + "\tdevice\n"}}
	a.set(map[string][]adbSays{"devices": devices, script: {{}, {}, film(100)}})
	p := pipeTo(t, d)
	plays := func(pos string) string {
		return `{"playing": {"app": "Film", "package": "a.film", "id": "", "title": "A Film", "channel": "", "state": "paused", "position": ` + pos + `, "duration": 0}}`
	}
	count := func(s string) func() bool { return func() bool { return strings.Count(p.out.String(), s) == 1 } }
	eventually(t, "nothing, said once", count(`{"playing": null}`))
	eventually(t, "the film", count(plays("100")))
	landed := film(130)
	landed.After = true
	// a seek: steps there, and says where it is at once
	a.set(map[string][]adbSays{"devices": devices, script: {film(100), landed}, ff: {{Jumps: true}}})
	p.send("seek 130.9", "seek x")
	eventually(t, "the seek", count(plays("130")))
	if !strings.Contains(strings.Join(a.calls(), "\n"), ff) {
		t.Errorf("adb ran %v", a.calls())
	}
	// failures: said once, at the third
	a.set(map[string][]adbSays{"*": {{Err: "error: closed", Code: 1}}})
	eventually(t, "the failure", func() bool { return strings.Contains(p.errs.String(), "what's playing: ") })
	time.Sleep(30 * playTick)
	p.send("seek 5")
	eventually(t, "the seek's failure", func() bool {
		return strings.Contains(p.errs.String(), "pipe: seek: the TV") || strings.Contains(p.errs.String(), "\nandroidtv pipe: seek: ")
	})
	p.in.Close()
	if err := p.ends(); err != nil {
		t.Error(err)
	}
	if got := p.errs.String(); strings.Count(got, "what's playing: ") != 1 || !strings.Contains(got, "seek: could not convert string to float: 'x'\n") {
		t.Errorf("said %s", got)
	}
}

func TestPipeWithNoAdbAnswer(t *testing.T) {
	withAdb(t, nil)
	sim, d := aTV(t, map[string]string{"adb": "1"})
	p := pipeTo(t, d)
	p.send("key up", "seek 5")
	eventually(t, "the key", func() bool { return len(pressed(sim)) == 1 })
	eventually(t, "why there's no playbar", func() bool {
		return p.errs.String() == "androidtv pipe: network debugging is set up but adb can't reach the TV; no playbar (see: rimokon -t living tv adb status)\n"
	})
	p.in.Close()
	if err := p.ends(); err != nil || strings.Contains(p.out.String(), "playing") {
		t.Errorf("%v, %s", err, p.out.String())
	}
}

// A film that plays counts on each second between looks.
func TestPlayWatchCountsOn(t *testing.T) {
	var out text
	w := &playWatch{p: &pipe{out: &out}, now: &device.Playing{State: "playing", Position: 10 * time.Second}, at: time.Now().Add(-2500 * time.Millisecond)}
	w.tell()
	w.tell()
	if got := out.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, `"position": 12,`) {
		t.Errorf("said %s", got)
	}
	w.now = nil
	w.tell()
	if !strings.HasSuffix(out.String(), "{\"playing\": null}\n") {
		t.Errorf("stopped: %s", out.String())
	}
}

// An error that names no request Beam knows is said without one.
func TestAnErrorWithNoName(t *testing.T) {
	_, d := aTV(t, nil)
	var said text
	d.PromptTo(&said)
	s := open(t, d)
	s.event(remotev2.Event{Kind: remotev2.EventError})
	s.event(remotev2.Event{Kind: remotev2.EventApp, App: "x"}) // (no pipe to tell)
	if said.String() != "" {                                   // a command says them as it ends
		t.Errorf("said early: %q", said.String())
	}
	s.Close()
	if said.String() != "androidtv: the TV reported an error\n" {
		t.Errorf("said %q", said.String())
	}
}

// Only what changed is said; and it's awake again before POWER may be sent once more.
func TestPipeSaysOnlyChanges(t *testing.T) {
	var out text
	p := &pipe{s: &session{d: &Driver{}}, out: &out, woke: time.Now()}
	for _, e := range []remotev2.Event{{Kind: remotev2.EventPower}, {Kind: remotev2.EventPower}, {Kind: remotev2.EventApp, App: "a"},
		{Kind: remotev2.EventApp, App: "a"}, {Kind: remotev2.EventApp}, {Kind: remotev2.EventPower, On: true}} {
		p.event(e)
	}
	if got := out.String(); got != "{\"power\": \"Standby\"}\n{\"app\": \"a\", \"grid\": \"\"}\n{\"power\": \"Active\"}\n" || !p.woke.IsZero() {
		t.Errorf("said %s, woken %v", got, p.woke)
	}
	p.say("nobody to tell %d", 1)
}

// A paused film stays where it is. One that can't be asked about is asked less often.
func TestPlayWatchPausedAndFailing(t *testing.T) {
	var out text
	w := &playWatch{p: &pipe{out: &out}, now: &device.Playing{State: "paused", Position: 10 * time.Second}, at: time.Now().Add(-2500 * time.Millisecond)}
	w.tell()
	if got := out.String(); !strings.Contains(got, `"position": 10,`) {
		t.Errorf("said %s", got)
	}
	for failures, want := range map[int]int{0: 3, 2: 3, 3: 15, 9: 15} {
		if got := pollTicks(failures); got != want {
			t.Errorf("%d failures: %d ticks", failures, got)
		}
	}
}

// watching is a playWatch on its own, over the stand-in adb.
func watching() (w *playWatch, out, errs *text) {
	out, errs = new(text), new(text)
	return &playWatch{p: &pipe{s: &session{d: &Driver{stderr: errs}}, out: out}, t: &adbTV{"127.0.0.9", 5555, adbTimeout, ""}}, out, errs
}

func TestPlayWatchAndSeeks(t *testing.T) {
	a := withAdb(t, nil)
	script, ff := sh(nowPlayingScript), sh("cmd media_session dispatch fast-forward")
	position := func(n string) string { return `"position": ` + n + `,` }

	// an answer asked for before a seek is out of date
	playTick = time.Minute
	slow := film(100)
	slow.Wait = 300 * time.Millisecond
	a.set(map[string][]adbSays{script: {slow}})
	w, out, _ := watching()
	ctx, cancel := context.WithCancel(bg)
	done := make(chan struct{})
	go func() { w.run(ctx); close(done) }()
	eventually(t, "the question", func() bool { return len(a.calls()) == 1 })
	w.p.mu.Lock()
	w.gen++
	w.now, w.at = &device.Playing{State: "paused", Position: 130 * time.Second}, time.Now()
	w.p.mu.Unlock()
	eventually(t, "an answer", func() bool { return out.String() != "" })
	if got := out.String(); !strings.Contains(got, position("130")) {
		t.Errorf("said %s", got)
	}
	cancel()
	<-done

	// answers that come are no failures, however many
	playTick = time.Millisecond
	a.set(map[string][]adbSays{script: {film(100)}})
	w, _, errs := watching()
	ctx, cancel = context.WithCancel(bg)
	done = make(chan struct{})
	go func() { w.run(ctx); close(done) }()
	eventually(t, "five answers", func() bool { return len(a.calls()) > 5 })
	cancel()
	<-done
	if errs.String() != "" {
		t.Errorf("said %s", errs.String())
	}

	// a seek says where it got to; another meanwhile is dropped
	var tasks sync.WaitGroup
	landed := film(130)
	landed.After = true
	a.set(map[string][]adbSays{script: {film(100), landed}, ff: {{Jumps: true}}})
	w, out, errs = watching()
	w.seeking = true
	w.seek(bg, &tasks, 130)
	tasks.Wait()
	if len(a.calls()) != 0 || w.gen != 0 {
		t.Errorf("two seeks at once: %v", a.calls())
	}
	w.seeking = false
	w.seek(bg, &tasks, 130)
	tasks.Wait()
	if got := out.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, position("130")) || w.gen != 2 || w.seeking || errs.String() != "" {
		t.Errorf("said %s%s, gen %d", got, errs.String(), w.gen)
	}
	// one that fails says why, and leaves what's known
	a.set(nil)
	w, out, errs = watching()
	w.seek(bg, &tasks, 130)
	tasks.Wait()
	if out.String() != "" || !strings.HasPrefix(errs.String(), "androidtv pipe: seek: ") || w.gen != 1 || w.seeking {
		t.Errorf("said %s%s, gen %d", out.String(), errs.String(), w.gen)
	}
	// nothing when the pipe is closing
	w, _, errs = watching()
	ctx, cancel = context.WithCancel(bg)
	cancel()
	w.seek(ctx, &tasks, 130)
	tasks.Wait()
	if errs.String() != "" {
		t.Errorf("said %s", errs.String())
	}
}

// A link the TV refuses after the launch was done waiting is said at the end, by its field.
func TestALinkRefusedLate(t *testing.T) {
	_, d := aTV(t, nil)
	var said text
	d.PromptTo(&said)
	s := open(t, d)
	s.event(remotev2.Event{Kind: remotev2.EventError, Refused: []string{"remote_app_link_launch_request"}})
	s.Close()
	if said.String() != "androidtv: the TV reported an error (it refused remote_app_link_launch_request)\n" {
		t.Errorf("said %q", said.String())
	}
}

// pressesTo are a terminal remote's presses, whose dropped ones are said to out.
func pressesTo(out io.Writer) *keypress.Presses {
	return keypress.New(func(string) { fmt.Fprintln(out, keypress.ErrLate) })
}
