package androidtv

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/sim/atvremote"
)

// How a pipe's session ends: in the middle of something, with nothing left running.

// soon is the pipe's error, which must come well before a wait that ctx should have cut short.
func (p *piping) soon(what string) error {
	p.t.Helper()
	select {
	case err := <-p.done:
		return err
	case <-time.After(3 * time.Second):
		p.t.Fatalf("the pipe went on after %s", what)
		return nil
	}
}

// background is how many of the pipes' background goroutines run now.
func background() int {
	b := make([]byte, 1<<20)
	return strings.Count(string(b[:runtime.Stack(b, true)]), "androidtv.inBackground.func")
}

// quiet waits for the keys that were on their way, then checks that no more come.
func quiet(t *testing.T, sim *atvremote.Sim) {
	t.Helper()
	time.Sleep(150 * time.Millisecond)
	n := len(pressed(sim))
	time.Sleep(150 * time.Millisecond)
	if now := len(pressed(sim)); now != n {
		t.Errorf("%d keys came after the pipe ended", now-n)
	}
}

// Stopped while a command waits for the pad's arrows: it ends at once, not when they're out
// (which nobody presses any more).
func TestPipeStoppedWhileArrowsWait(t *testing.T) {
	sim, d := aTV(t, nil)
	ctx, cancel := context.WithCancel(bg)
	defer cancel()
	p := pipeUntil(t, ctx, d)
	p.send("move 900 0", "key bogus") // (a key that's never sent, whenever its turn comes)
	eventually(t, "an arrow", func() bool { return len(pressed(sim)) > 0 })
	cancel()
	if err := p.soon("it was stopped with arrows waiting"); !errors.Is(err, context.Canceled) {
		t.Errorf("ended with %v", err)
	}
	quiet(t, sim)
}

// Stopped in the middle of a long delete: no more of it goes out.
func TestPipeStoppedInALongDelete(t *testing.T) {
	sim, d := aTV(t, nil)
	ctx, cancel := context.WithCancel(bg)
	defer cancel()
	p := pipeUntil(t, ctx, d)
	p.send("del 1000000000")
	eventually(t, "a few deletes", func() bool { return len(pressed(sim)) > 2 })
	cancel()
	if err := p.soon("it was stopped in a long delete"); !errors.Is(err, context.Canceled) {
		t.Errorf("ended with %v", err)
	}
	quiet(t, sim)
}

// The TV goes away while text is typed: what went out isn't sent again, on this connection or
// a new one, and what comes after it isn't either.
func TestPipeLosesTheTVWhileTyping(t *testing.T) {
	sim, d := aTV(t, nil)
	p := pipeTo(t, d)
	p.send("text one")
	eventually(t, "the text", func() bool { return len(edits(sim)) == 1 })
	n := sim.State().Connections
	sim.Close()
	go p.send("text two", "enter")
	says(t, p.soon("the TV went away"), device.ErrUnreachable, "the connection to the TV closed")
	if got := edits(sim); !reflect.DeepEqual(got, []string{"one"}) || len(pressed(sim)) != 0 {
		t.Errorf("typed %q, pressed %v", got, pressed(sim))
	}
	if now := sim.State().Connections; now != n {
		t.Errorf("%d connections, %d before the TV went away", now, n)
	}
	if got := p.errs.String(); got != "" { // beam says how it ended
		t.Errorf("said %q", got)
	}
}

// However the pipe ends, its background work has ended when it returns: adb asking what
// plays, a seek, the pad's arrows. And its input isn't read on.
func TestPipeLeavesNothingRunning(t *testing.T) {
	a := withAdb(t, nil)
	for how, end := range map[string]func(*piping, context.CancelFunc, *atvremote.Sim){
		"its input ends": func(p *piping, _ context.CancelFunc, _ *atvremote.Sim) { p.in.Close() },
		"it's stopped":   func(_ *piping, cancel context.CancelFunc, _ *atvremote.Sim) { cancel() },
		"the TV goes":    func(_ *piping, _ context.CancelFunc, sim *atvremote.Sim) { sim.Close() },
	} {
		t.Run(how, func(t *testing.T) {
			sim, d := aTV(t, map[string]string{"adb": "1"})
			// what plays is asked, and not answered
			serial := d.host + ":5555"
			a.set(map[string][]adbSays{"devices": {{Out: serial + "\tdevice\n"}},
				"-s " + serial + " shell " + nowPlayingScript: {{Wait: 5 * time.Second}}})
			ctx, cancel := context.WithCancel(bg)
			defer cancel()
			before := background()
			p := pipeUntil(t, ctx, d)
			eventually(t, "the question of what plays", func() bool {
				return strings.Contains(strings.Join(a.calls(), "\n"), nowPlayingScript)
			})
			p.send("move 900 0")
			eventually(t, "an arrow", func() bool { return len(pressed(sim)) > 0 })
			if background() == before {
				t.Fatal("no background work seen to end")
			}
			end(p, cancel, sim)
			p.soon(how)
			if n := background(); n != before {
				t.Errorf("%d background goroutines left", n-before)
			}
			// the line it was waiting for is the last it reads
			taken := make(chan int, 1)
			go func() {
				n := 0
				for range 3 {
					if _, err := io.WriteString(p.in, "key UP\n"); err != nil {
						break
					}
					n++
					taken <- n
				}
			}()
			time.Sleep(100 * time.Millisecond)
			for len(taken) > 0 {
				if n := <-taken; n > 1 {
					t.Error("the pipe reads on after its end")
				}
				time.Sleep(20 * time.Millisecond)
			}
			p.in.Close()
		})
	}
}

// Stopped with the pad's arrows waiting, and commands waiting for them: none of the arrows
// goes out any more, nor what waited, on whatever the highlight has got to.
func TestPipeStoppedSendsNothingThatWaited(t *testing.T) {
	sim, d := aTV(t, nil)
	right := codes(t, "DPAD_RIGHT")[0]
	for range 12 { // each time it was chance what went out
		ctx, cancel := context.WithCancel(bg)
		p := pipeUntil(t, ctx, d)
		n := len(pressed(sim))
		p.send("move 900 0\nclick\nkey HOME\ntext x\ndel")
		eventually(t, "an arrow", func() bool { return len(pressed(sim)) > n })
		n = len(pressed(sim))
		cancel()
		p.soon("it was stopped with arrows waiting")
		time.Sleep(60 * time.Millisecond)
		if more := pressed(sim)[n:]; len(more) > 1 || len(more) == 1 && more[0] != right { // (one may be on its way)
			t.Errorf("after the stop came %v", more)
		}
		if got := p.errs.String(); got != "" {
			t.Errorf("said %q", got)
		}
	}
	if got := edits(sim); len(got) > 0 {
		t.Errorf("typed %q", got)
	}
}

// Stopped in the gap after the last arrow: what waited for it isn't sent either.
func TestArrowQueueStoppedWhileWaitedFor(t *testing.T) {
	ctx, cancel := context.WithCancel(bg)
	defer cancel()
	q := newArrowQueue()
	out := make(chan struct{})
	go q.send(ctx, func(string) { close(out) })
	q.add([]string{"UP"})
	time.AfterFunc(arrowGap/2, cancel)
	if q.wait(ctx) {
		t.Error("stopped while it waited, and it says to go on")
	}
	<-out
	if stopped := newArrowQueue(); !stopped.wait(ctx) {
		t.Error("nothing to wait for, and it says to stop") // a key made just before the stop goes out
	}
}

// limitVolume sets up sim as living, with a volume limit all day long.
func limitVolume(t *testing.T, sim *atvremote.Sim, most int) {
	t.Helper()
	if err := os.MkdirAll(config.ConfigDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	settings := fmt.Sprintf(`[tv.living]
kind="androidtv"
host=%q
[volume_limits]
timezone="UTC"
[volume_limits.tv.living]
quiet_hours=[{from="00:00",to="12:00",max=%d},{from="12:00",to="00:00",max=%[2]d}]
`, sim.Host(), most)
	if err := os.WriteFile(config.ConfigFile(), []byte(settings), 0o600); err != nil {
		t.Fatal(err)
	}
}

// With volume limits a volume key waits for the TV's level. A connection lost meanwhile is
// why the pipe, or the terminal remote, ends: the limits refused nothing (#831).
func TestLostDuringAVolumeKeyIsntTheLimits(t *testing.T) {
	for _, key := range []string{"VOLUMEUP", "MUTE"} {
		for _, how := range []string{"pipe", "remote"} {
			t.Run(key+"/"+how, func(t *testing.T) {
				sim, d := aTV(t, nil)
				limitVolume(t, sim, 20)
				set(t, sim, map[string]any{"volume": nil})
				settleWait = time.Second
				time.AfterFunc(settleWait/2, func() { sim.Close() })
				var err error
				var said string
				if how == "pipe" {
					p := pipeTo(t, d)
					p.send("key "+key, "key "+key)
					err, said = p.ends(), p.errs.String()
				} else {
					s := open(t, d)
					defer s.Close()
					var out strings.Builder
					letter := map[string]string{"VOLUMEUP": "+", "MUTE": "m"}[key]
					err = s.keysFrom(bg, iotest.OneByteReader(strings.NewReader(letter+letter+letter)), &out)
					said = out.String()
				}
				if !errors.Is(err, device.ErrUnreachable) || said != "" {
					t.Errorf("ended with %v, and said %q", err, said)
				}
			})
		}
	}
}

// A TV that's there, and only doesn't say its level, is refused the key, and the pipe goes on.
func TestPipeRefusesAVolumeKeyWithoutALevel(t *testing.T) {
	sim, d := aTV(t, nil)
	limitVolume(t, sim, 20)
	set(t, sim, map[string]any{"volume": nil})
	p := pipeTo(t, d)
	n := len(pressed(sim))
	p.send("key VOLUMEUP", "key MUTE", "key UP")
	eventually(t, "the key after them", func() bool { return len(pressed(sim)) > n })
	if got := pressed(sim)[n:]; len(got) != 1 || got[0] != codes(t, "DPAD_UP")[0] {
		t.Errorf("the TV got %v", got)
	}
	if got := strings.Count(p.errs.String(), "volume limit is 20 right now"); got != 2 {
		t.Errorf("refused %d times, want 2: %q", got, p.errs.String())
	}
}
