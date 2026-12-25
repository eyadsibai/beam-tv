package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/keypress"
)

// beam's own pipe, for a TV whose driver has no Piper of its own (every kind but LG; Samsung
// has none, and says so):
// the bar's live connection, one JSON-lines protocol whatever the TV. cectv pipe's, so far:
//
//	in, a command a line:  key NAME · enter · wake
//	out, a JSON object a line:  {"power": "Active"|"Standby"} each time it changes (asked
//	at once, then every PollEvery), and {"ready": true, "keyboard": false} once, after the
//	first answer, with "info": false for a TV that doesn't act on INFO (device.InfoKeyer)
//
// What this protocol can't drive yet (text, del, move, click, scroll, seek) is skipped, as
// is any line it doesn't know. A key that can't go out in time is dropped (keypress). A command
// that fails is said on stderr ("<tool> pipe: <command>: <why>") and the pipe goes on; the
// session makes the next command reach the TV afresh. It ends when its input does
// (nil), when ctx is done, or when the TV can't say whether it's on (the first time: why;
// later, anything but ErrBusy, which is asked again later).
// A session that holds what other commands need (device.Idler: HDMI-CEC's adapter) lets
// it go whenever the pipe hasn't used it for its IdleAfter.

// lines is where a pipe's lines go, each written at once: some come from other goroutines.
type lines struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lines) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(b)
}

// wakePoll is how soon after a wake the power is asked again.
const wakePoll = 5 * time.Second

// sessionPipe runs beam's own pipe on s, which says its power through p.
func (c *command) sessionPipe(ctx context.Context, s device.Session, p device.PowerPoller, lines <-chan keypress.Line, out io.Writer) error {
	if w, ok := s.(device.SettingsWarner); ok {
		w.WarnOnInvalidConfig(c.stderr, c.voice().tool+" pipe")
	}
	emit := func(line string) { io.WriteString(out, line+"\n") }
	// idle fires once the session has gone unused for its IdleAfter (never, without Idler)
	idler, _ := s.(device.Idler)
	idle := time.NewTimer(time.Hour)
	idle.Stop()
	defer idle.Stop()
	used := func() {
		if idler != nil {
			idle.Reset(idler.IdleAfter()) // (Go 1.23's timers: no stale fire to drain)
		}
	}
	power := ""
	poll := func() error {
		defer used()
		on, err := p.PowerOn(ctx)
		if err != nil {
			return err
		}
		now := "Standby"
		if on {
			now = "Active"
		}
		if now != power {
			power = now
			emit(`{"power": "` + now + `"}`)
		}
		return nil
	}
	if err := poll(); err != nil {
		return err
	}
	if k, ok := s.(device.InfoKeyer); ok && !k.InfoKey() {
		emit(`{"ready": true, "keyboard": false, "info": false}`)
	} else {
		emit(`{"ready": true, "keyboard": false}`)
	}

	next := time.NewTimer(p.PollEvery())
	defer next.Stop()
	// do runs one line
	do := func(line keypress.Line) {
		ctx := line.In(ctx)
		defer line.Done()
		cmd, rest, _ := strings.Cut(strings.TrimSuffix(line.Text, "\n"), " ")
		var err error
		switch {
		case cmd == "key" && rest != "":
			err = s.Key(ctx, device.Key(rest))
		case cmd == "text" && rest != "":
			if t, ok := s.(device.Typer); ok {
				err = t.Type(ctx, rest, false)
			}
		case cmd == "del":
			if _, ok := s.(device.Typer); ok {
				n := 1
				if rest != "" {
					var parseErr error
					n, parseErr = strconv.Atoi(rest)
					if parseErr != nil || n < 1 || n > 1000 {
						return
					}
				}
				for range n {
					if err = s.Key(ctx, "BACKSPACE"); err != nil {
						break
					}
				}
			}
		case cmd == "enter":
			if t, ok := s.(device.Typer); ok {
				err = t.Type(ctx, "", true)
			} else {
				err = s.Key(ctx, "ENTER")
			}
		case cmd == "wake":
			if err = s.Power(ctx, true); err == nil {
				next.Reset(wakePoll) // (Go 1.23's timers: no stale fire to drain)
			}
		default:
			return
		}
		used()
		if ctx.Err() == nil {
			line.Answer(ctx, err)
		}
		if errors.Is(err, keypress.ErrLate) || errors.Is(err, device.ErrVolumePolicy) && line.Late() {
			return // dropped, and said
		}
		if err != nil && ctx.Err() == nil { // stopped (Ctrl-C): nothing to say, the pipe ends
			fmt.Fprintf(c.stderr, "%s pipe: %s: %v\n", c.voice().tool, cmd, err)
		}
	}
	for {
		if ctx.Err() != nil { // stopped: not one more line, however many have come
			return ctx.Err()
		}
		// A line that has come goes first: the poll and the idle wait are for when none
		// has (as cectv's queue was read before it looked at the time)
		select {
		case line, ok := <-lines:
			if !ok {
				return nil
			}
			do(line)
			continue
		default:
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-idle.C:
			idler.Release()
		case <-next.C:
			if err := poll(); err != nil && !errors.Is(err, device.ErrBusy) {
				return err
			}
			next.Reset(p.PollEvery())
		case line, ok := <-lines:
			if !ok {
				return nil
			}
			do(line)
		}
	}
}
