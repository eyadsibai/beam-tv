package androidtv

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/drivers/androidtv/remotev2"
	"github.com/eyadsibai/rimokon/core/internal/shared/jsonv"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
	"github.com/eyadsibai/rimokon/core/internal/shared/term"
	"github.com/eyadsibai/rimokon/core/internal/shared/textfmt"
)

// beam pipe: one connection driven from stdin, for the bar's remote. Commands in, one a
// line:
//
//	key NAME · text STR · enter · del [N] · wake · move DX DY · click · scroll N · seek SECS
//
// and JSON lines out: {"ready": true, "keyboard": true, "pad": "dpad"} first, then
// {"power": ...} and {"app": ..., "grid": ""} as they change, and with network debugging
// {"playing": {...}|null}, each second something plays.

// wakeGuard is how long a wake counts as on its way: POWER toggles, and the TV says it's on
// only a while later, so a second wake before that would put it back to sleep.
const wakeGuard = 10 * time.Second

// pipe is one run of beam pipe.
type pipe struct {
	s    *session
	mu   sync.Mutex // out, and what follows
	out  io.Writer
	said struct{ power, app string }
	woke time.Time // when POWER was last sent to wake the TV
}

// emit writes a JSON line, with p.mu held.
func (p *pipe) emit(o *jsonv.Object) { io.WriteString(p.out, jsonv.Dumps(o, true)+"\n") }

func (p *pipe) power(on bool) {
	now := "Standby"
	if on {
		now = "Active"
		p.woke = time.Time{}
	}
	if now != p.said.power {
		p.said.power = now
		p.emit(jsonv.NewObject().Set("power", now))
	}
}

func (p *pipe) app(app string) {
	if app != "" && app != p.said.app {
		p.said.app = app
		p.emit(jsonv.NewObject().Set("app", app).Set("grid", ""))
	}
}

// event is the TV saying something changed (the connection's reader goroutine).
func (p *pipe) event(e remotev2.Event) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if e.Kind == remotev2.EventPower {
		p.power(e.On)
	} else {
		p.app(e.App)
	}
}

// say is a line on stderr: what went wrong, the pipe going on.
func (p *pipe) say(format string, a ...any) {
	if w := p.s.d.stderr; w != nil {
		fmt.Fprintf(w, "androidtv pipe: "+format+"\n", a...)
	}
}

// Pipe runs the pipe (device.Piper).
func (s *session) Pipe(ctx context.Context, in io.Reader, out io.Writer) (err error) {
	s.audioSettings.WarnOnInvalidConfig(s.d.stderr, "androidtv pipe")
	start := time.Now()
	rimokonlog.LogSafe("beam-core", "INFO", "androidtv pipe: opened for the TV", "")
	defer func() {
		how := "closed"
		if err != nil {
			how = "ended by a failure"
		}
		rimokonlog.LogSafe("beam-core", "INFO", fmt.Sprintf("androidtv pipe: %s after %.0fs", how, time.Since(start).Seconds()), "")
	}()
	in, release := term.Interruptible(in)
	defer release()
	ctx, cancel := context.WithCancel(ctx)
	var tasks sync.WaitGroup
	defer tasks.Wait()
	defer cancel()

	p := &pipe{s: s, out: out}
	// The TV may say something while these go out: it waits its turn (p.mu)
	p.mu.Lock()
	s.ev.mu.Lock()
	s.ev.on, s.ev.live = p.event, true
	s.ev.mu.Unlock()
	st := s.r.State()
	p.emit(jsonv.NewObject().Set("ready", true).Set("keyboard", true).Set("pad", "dpad"))
	p.power(st.On)
	p.app(st.App)
	p.mu.Unlock()
	defer func() {
		s.ev.mu.Lock()
		s.ev.on, s.ev.live = nil, false
		s.ev.mu.Unlock()
	}()

	// What plays, in the background: an adb that can't reach the TV takes seconds to give
	// up, and keys mustn't wait for that
	var watch *playWatch
	started := make(chan *playWatch, 1)
	if s.d.adb() {
		inBackground(&tasks, func() {
			t, err := s.d.adbDevice(ctx, "what's playing", adbTimeout)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				p.say("network debugging is set up but adb can't reach the TV; no playbar (see: " + s.d.beam("tv adb status") + ")")
				return
			}
			w := &playWatch{p: p, t: t}
			started <- w
			w.run(ctx)
		})
	}

	// Arrows from the touchpad go out paced, from a short queue; what doesn't fit is
	// dropped, so a long swipe can't build up seconds of arrows ahead of the next click
	arrows := make(chan string, dpadBacklog)
	var waiting atomic.Int32 // the arrows queued, and the one going out
	inBackground(&tasks, func() {
		for {
			select {
			case <-ctx.Done():
				return
			case k := <-arrows:
				s.press(ctx, k) // one that fails ends the connection, and so the pipe (s.r.Done)
				sleep(ctx, arrowGap)
				waiting.Add(-1)
			}
		}
	})
	queue := func(keys []string) {
		for _, k := range keys {
			waiting.Add(1)
			select {
			case arrows <- k:
			default:
				waiting.Add(-1)
				return
			}
		}
	}

	lines, quit := make(chan string), make(chan struct{})
	defer close(quit)
	go func() {
		defer close(lines)
		r := bufio.NewReader(in)
		for {
			line, err := r.ReadBytes('\n')
			if len(line) > 0 {
				select {
				case lines <- strings.TrimRight(textfmt.DecodeIgnore(line), "\n"):
				case <-quit:
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()

	var pad dpad
	do := func(line string) error {
		cmd, rest, _ := strings.Cut(line, " ")
		switch cmd {
		case "move":
			f := textfmt.Fields(rest)
			if len(f) < 2 {
				return fmt.Errorf("not enough values to unpack (expected 2, got %d)", len(f))
			}
			if len(f) > 2 {
				return errors.New("too many values to unpack (expected 2)")
			}
			dx, err := number(f[0])
			if err != nil {
				return err
			}
			dy, err := number(f[1])
			if err != nil {
				return err
			}
			if d := dx + dy; !math.IsNaN(d) && !math.IsInf(d, 0) { // "nan" would stall the pad
				queue(pad.move(time.Now(), dx, dy))
			}
			return nil
		case "scroll":
			n, err := whole(rest)
			if err == nil {
				queue(scrolled(n))
			}
			return err
		}
		for waiting.Load() > 0 && ctx.Err() == nil { // anything else comes after the (few) arrows queued
			sleep(ctx, arrowGap/8)
		}
		switch cmd {
		case "key":
			if rest != "" {
				return s.press(ctx, rest)
			}
		case "text":
			if rest != "" {
				return s.text(rest)
			}
		case "enter":
			return s.press(ctx, "ENTER")
		case "del":
			n := int64(1)
			if rest != "" {
				v, ok := textfmt.Int(rest)
				if !ok {
					return fmt.Errorf("invalid literal for int() with base 10: %s", textfmt.Repr(rest))
				}
				if !v.IsInt64() {
					return errors.New("that's too many")
				}
				n = max(1, v.Int64())
			}
			for ; n > 0 && ctx.Err() == nil; n-- {
				if err := s.press(ctx, "DEL"); err != nil {
					return err
				}
			}
		case "wake":
			p.mu.Lock()
			wake := !s.r.State().On && (p.woke.IsZero() || time.Since(p.woke) >= wakeGuard)
			if wake {
				p.woke = time.Now()
			}
			p.mu.Unlock()
			if wake {
				return s.send(remotev2.KeyPower)
			}
		case "click":
			pad.x, pad.y = 0, 0
			return s.press(ctx, "ENTER")
		case "seek":
			if watch == nil {
				select {
				case watch = <-started:
				default:
					return nil
				}
			}
			n, err := whole(rest)
			if err != nil {
				return err
			}
			watch.seek(ctx, &tasks, int(min(max(0, n), 1e9)))
		}
		return nil
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.r.Done():
			return s.lost(s.r.Err())
		case line, ok := <-lines:
			if !ok {
				return nil
			}
			if err := do(line); err != nil { // one bad line mustn't end the session
				if errors.Is(err, device.ErrUnreachable) {
					return err
				}
				cmd, _, _ := strings.Cut(line, " ")
				p.say("%s: %v", cmd, err)
			}
		}
	}
}

func inBackground(tasks *sync.WaitGroup, f func()) {
	tasks.Add(1)
	go func() {
		defer tasks.Done()
		f()
	}()
}
