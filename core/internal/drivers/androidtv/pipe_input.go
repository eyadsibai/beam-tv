package androidtv

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/drivers/androidtv/remotev2"
	"github.com/eyadsibai/rimokon/core/internal/shared/keypress"
	"github.com/eyadsibai/rimokon/core/internal/shared/textfmt"
)

// The pipe's commands, done one after another.

// pipeInput is the pipe's commands loop, and what only that loop's goroutine uses.
type pipeInput struct {
	p       *pipe
	tasks   *sync.WaitGroup // the pipe's background work, which a seek joins
	arrows  *arrowQueue
	pad     dpad
	started chan *playWatch // has what plays once adb reached the TV
	watch   *playWatch      // taken from started by the first seek after that
	typing  bool            // the last line types, and failed
	held    remotev2.KeyCode
	release func() error
	expires <-chan time.Time
}

func (in *pipeInput) letGo() error {
	end := in.release
	in.held, in.release, in.expires = 0, nil, nil
	if end != nil {
		return end()
	}
	return nil
}

// run does the commands until they end (nil), ctx does, or the TV goes away.
func (in *pipeInput) run(ctx context.Context, lines <-chan keypress.Line) (err error) {
	defer func() {
		if releaseErr := in.letGo(); err == nil {
			err = releaseErr
		}
	}()
	s := in.p.s
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.r.Done():
			return s.lost(s.r.Err())
		case <-in.expires:
			if err := in.letGo(); err != nil {
				return err
			}
		case line, ok := <-lines:
			if !ok {
				return nil
			}
			cmd, rest, _ := strings.Cut(strings.TrimRight(textfmt.DecodeIgnore([]byte(line.Text)), "\n"), " ")
			err := in.do(line.In(ctx), cmd, rest)
			in.typing = line.Typed() && err != nil
			line.Done()
			in.answer(line.In(ctx), line, err)
			if errors.Is(err, keypress.ErrLate) || errors.Is(err, device.ErrVolumePolicy) && line.Late() {
				continue // dropped, and said
			}
			if gone := s.gone(); gone != nil && errors.Is(err, device.ErrVolumePolicy) {
				return gone
			}
			if err != nil { // one bad line mustn't end the session
				if errors.Is(err, device.ErrUnreachable) {
					return err
				}
				if ctx.Err() != nil {
					return ctx.Err() // stopped meanwhile: not one more line, and nothing to say
				}
				in.p.say("%s: %v", cmd, err)
			}
		}
	}
}

// answer says what became of a line, if it's numbered.
func (in *pipeInput) answer(ctx context.Context, line keypress.Line, err error) {
	if ctx.Err() != nil {
		return // the pipe's end says it
	}
	if errors.Is(err, device.ErrUnreachable) || err != nil && in.p.s.gone() != nil {
		err = keypress.ErrLost
	}
	line.Answer(ctx, err, in.p.s.r.Link())
}

// do does one command. The pad's movement and scrolling only queue arrows; anything else
// comes after the (few) arrows queued.
func (in *pipeInput) do(ctx context.Context, cmd, rest string) error {
	// A delayed key-up must never let go of a different key. All other
	// input ends a hold before waiting on the arrows or issuing a command.
	if cmd == "release" {
		if code, ok := keyCode(rest); ok && in.held == code {
			return in.letGo()
		}
		return nil
	}
	if err := in.letGo(); err != nil {
		return err
	}
	switch cmd {
	case "move":
		return in.move(ctx, rest)
	case "scroll":
		n, err := whole(rest)
		if err != nil {
			return err
		}
		return in.add(ctx, scrolled(n))
	}
	if !in.arrows.wait(ctx) {
		return ctx.Err()
	}
	s := in.p.s
	switch cmd {
	case "hold":
		code, err := nativeHoldCode(device.Key(rest))
		if err != nil {
			return err
		}
		end, err := s.beginNativeHold(ctx, code)
		if err != nil {
			return err
		}
		in.held, in.release, in.expires = code, end, time.After(30*time.Second)
	case "key":
		if rest != "" {
			return s.press(ctx, rest)
		}
	case "text":
		if rest != "" {
			return s.text(ctx, rest)
		}
	case "enter":
		return s.press(ctx, "ENTER")
	case "del":
		return in.del(ctx, rest)
	case "wake":
		if in.p.wakes() {
			return s.send(remotev2.KeyPower)
		}
	case "click":
		in.pad.x, in.pad.y = 0, 0
		return s.press(ctx, "ENTER")
	case "seek":
		return in.seek(ctx, rest)
	}
	return nil
}

// move queues the arrows for "DX DY" of movement on the pad.
func (in *pipeInput) move(ctx context.Context, rest string) error {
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
		return in.add(ctx, in.pad.move(time.Now(), dx, dy))
	}
	return nil
}

// add queues the arrows a line makes, unless it waited too long.
func (in *pipeInput) add(ctx context.Context, arrows []string) error {
	if err := keypress.Go(ctx); err != nil {
		return err
	}
	in.arrows.add(arrows)
	return nil
}

// del presses DEL n times (once for none, or for less than one).
func (in *pipeInput) del(ctx context.Context, rest string) error {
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
		if err := in.p.s.press(ctx, "DEL"); err != nil {
			return err
		}
	}
	return nil
}

// wakes says whether a wake is to press POWER now, and notes that it does: not when the TV
// is on, nor while an earlier wake may still be on its way.
func (p *pipe) wakes() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.s.r.State().On || !p.woke.IsZero() && time.Since(p.woke) < wakeGuard {
		return false
	}
	p.woke = time.Now()
	return true
}

// seek moves what plays to SECS; nothing, with no playbar to move.
func (in *pipeInput) seek(ctx context.Context, rest string) error {
	if in.watch == nil {
		select {
		case in.watch = <-in.started:
		default:
			return nil
		}
	}
	n, err := whole(rest)
	if err != nil {
		return err
	}
	in.watch.seek(ctx, in.tasks, int(min(max(0, n), 1e9)))
	return nil
}

func number(s string) (float64, error) {
	f, ok := textfmt.ParseFloat(s)
	if !ok {
		return 0, fmt.Errorf("could not convert string to float: %s", textfmt.Repr(s))
	}
	if strings.EqualFold(strings.TrimLeft(textfmt.Strip(s), "+-"), "nan") { // (ParseFloat gives -Inf)
		return math.NaN(), nil
	}
	return f, nil
}

// whole is int(float(s)), as a float.
func whole(s string) (float64, error) {
	f, err := number(s)
	switch {
	case err != nil:
		return 0, err
	case math.IsNaN(f):
		return 0, errors.New("cannot convert float NaN to integer")
	case math.IsInf(f, 0):
		return 0, errors.New("cannot convert float infinity to integer")
	}
	return math.Trunc(f), nil
}
