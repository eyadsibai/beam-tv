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

// beam's own pipe, for a TV whose driver has no Piper of its own (every kind but LG and the pipeless ones):
// the bar's live connection, one JSON-lines protocol whatever the TV. cectv pipe's, so far:
//
//	in, a command a line:  key NAME · enter · wake
//	out, a JSON object a line:  {"power": "Active"|"Standby"} each time it changes (asked
//	at once, then every PollEvery), and {"ready": true, "keyboard": false} once, after the
//	first answer
//
// What this protocol can't drive yet (text, del, move, click, scroll, seek) is skipped, as
// is any line it doesn't know. A command that fails is said on stderr ("<tool> pipe:
// <command>: <why>") and the pipe goes on; the session makes the next command reach the
// TV afresh. It ends when in does (nil), when ctx is done, or when the TV can't say whether
// it's on (the first time: why; later, anything but ErrBusy, which is asked again later).

// wakePoll is how soon after a wake the power is asked again.
const wakePoll = 5 * time.Second

// sessionPipe runs beam's own pipe on s, which says its power through p.
func (c *command) sessionPipe(ctx context.Context, s device.Session, p device.PowerPoller, in io.Reader, out io.Writer) error {
	emit := func(line string) { io.WriteString(out, line+"\n") }
	power := ""
	poll := func() error {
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
	emit(`{"ready": true, "keyboard": false}`)

	in, release := term.Interruptible(in)
	defer release()
	lines, quit := make(chan string), make(chan struct{})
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
	next := time.NewTimer(p.PollEvery())
	defer next.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-next.C:
			if err := poll(); err != nil && !errors.Is(err, device.ErrBusy) {
				return err
			}
			next.Reset(p.PollEvery())
		case line, ok := <-lines:
			if !ok {
				return nil
			}
			cmd, rest, _ := strings.Cut(line, " ")
			var err error
			switch {
			case cmd == "key" && rest != "":
				err = s.Key(ctx, device.Key(rest))
			case cmd == "enter":
				err = s.Key(ctx, "ENTER")
			case cmd == "wake":
				if err = s.Power(ctx, true); err == nil {
					if !next.Stop() {
						select {
						case <-next.C:
						default:
						}
					}
					next.Reset(wakePoll)
				}
			default:
				continue
			}
			if err != nil {
				fmt.Fprintf(c.stderr, "%s pipe: %s: %v\n", c.voice().tool, cmd, err)
			}
		}
	}
}
