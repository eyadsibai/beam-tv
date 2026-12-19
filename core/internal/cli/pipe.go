package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/shared/term"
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
// is any line it doesn't know. A command that fails is said on stderr ("<tool> pipe:
// <command>: <why>") and the pipe goes on; the session makes the next command reach the
// TV afresh. It ends when in does (nil), when ctx is done, or when the TV can't say whether
// it's on (the first time: why; later, anything but ErrBusy, which is asked again later).
// A session that holds what other commands need (device.Idler: HDMI-CEC's adapter) lets
// it go whenever the pipe hasn't used it for its IdleAfter.

// wakePoll is how soon after a wake the power is asked again.
const wakePoll = 5 * time.Second

// readAhead is how many lines the pipe reads ahead of what it has done.
const readAhead = 64

// sessionPipe runs beam's own pipe on s, which says its power through p.
func (c *command) sessionPipe(ctx context.Context, s device.Session, p device.PowerPoller, in io.Reader, out io.Writer) error {
	// Lines are read from the start, as they come, some ahead (as cectv's reader thread
	// queued them): one that has come is taken before a poll is due
	in, release := term.Interruptible(in)
	defer release()
	lines, quit := make(chan string, readAhead), make(chan struct{})
	defer close(quit)
	go func() {
		defer close(lines)
		r := bufio.NewReader(in)
		for {
			line, err := r.ReadString('\n')
			if line != "" {
				select {
				case lines <- strings.TrimSuffix(line, "\n"):
				case <-quit:
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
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
	do := func(line string) {
		cmd, rest, _ := strings.Cut(line, " ")
		var err error
		switch {
		case cmd == "key" && rest != "":
			err = s.Key(ctx, device.Key(rest))
		case cmd == "enter":
			err = s.Key(ctx, "ENTER")
		case cmd == "wake":
			if err = s.Power(ctx, true); err == nil {
				next.Reset(wakePoll) // (Go 1.23's timers: no stale fire to drain)
			}
		default:
			return
		}
		used()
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
