//go:build linux || darwin

package real

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
)

// castAfterOn turns the TV off and on again for each of these waits, and casts so long after it says
// it's on, with a service of its own: its DLNA player may come up later (#690). It says what cast
// status said until it played and when, and why the video was sent twice if it was. A cast that wakes
// the TV, which is on, is wrong; one that doesn't play isn't the last.
func castAfterOn(waits ...time.Duration) func(context.Context, *runner, io.Writer) error {
	run := timed(func(ctx context.Context, r *runner, diagnostic io.Writer) error {
		if err := r.canPowerCycle(); err != nil {
			return err
		}
		video, err := r.clip(ctx, timingClipName, timingClipSeconds)
		if err != nil {
			return err
		}
		var failed []error
		for _, wait := range waits {
			if err := r.offAndOn(ctx); err != nil {
				return errors.Join(append(failed, err)...)
			}
			if err := r.pause(ctx, wait); err != nil {
				return errors.Join(append(failed, err)...)
			}
			name := fmt.Sprintf("cast %.0f s after the TV was on", wait.Seconds())
			said, err := r.castJustOn(ctx, video)
			err = errors.Join(err, r.castCleanup(ctx))
			word := "ok"
			if err != nil {
				word = "WRONG"
				said = append(said, r.hidden(err.Error()))
				failed = append(failed, fmt.Errorf("%s: %w", name, err))
			}
			fmt.Fprintf(diagnostic, "e2e: %s: %s: %s\n", name, word, strings.Join(said, "; "))
			if ctx.Err() != nil {
				break
			}
		}
		return errors.Join(failed...)
	})
	return func(ctx context.Context, r *runner, diagnostic io.Writer) error {
		if r.intent.run == nil {
			return skipped{fmt.Sprintf("set RIMOKON_E2E_RUN=starts_after_on to authorize turning the TV off and on %d times, with a cast after each (about 10 minutes)", len(waits))}
		}
		return run(ctx, r, diagnostic)
	}
}

// offAndOn turns the TV off, leaves it off for standbyWait, and wakes it: it says it's on then.
func (r *runner) offAndOn(ctx context.Context) error {
	if err := r.Run(ctx, "off"); err != nil {
		return err
	}
	if err := r.waitTV(ctx, 30*time.Second, "the TV to turn off", func(tv statusSnapshot) bool { return !tv.IsOn() }); err != nil {
		return err
	}
	if err := r.pause(ctx, standbyWait); err != nil {
		return err
	}
	if _, err := r.ok(ctx, "on"); err != nil {
		return err
	}
	if _, err := r.okWithin(ctx, 60*time.Second, "wait-tv", "40"); err != nil {
		return err
	}
	return r.waitTV(ctx, 40*time.Second, "the TV to come on", func(tv statusSnapshot) bool { return tv.IsOn() })
}

var sentAgain = regexp.MustCompile(`didn't take the video \((.+)\); giving it once more`)

// castJustOn casts, and gives each thing cast status said until it played, with its time.
func (r *runner) castJustOn(ctx context.Context, video string) (said []string, err error) {
	logged := r.logged()[0]
	start, last, woke := time.Now(), "", false
	defer func() {
		text, _ := os.ReadFile(r.timingLogs()[0].path) // none: it wasn't sent twice
		if len(text) >= logged {                       // else it has started again
			text = text[logged:]
		}
		if again := sentAgain.FindSubmatch(text); again != nil {
			said = append(said, "sent twice, after "+string(again[1]))
		}
	}()
	if _, err := r.okWithin(ctx, 120*time.Second, "cast", video); err != nil {
		return nil, err
	}
	for time.Since(start) < timingStarts {
		status, err := r.castStatus(ctx)
		if err != nil {
			return said, err
		}
		if now := strings.TrimSpace(status.State + " " + status.Message); now != last {
			last = now
			said = append(said, fmt.Sprintf("%s from %.1f s", now, time.Since(start).Seconds()))
		}
		woke = woke || strings.HasPrefix(status.Message, "Waking")
		switch status.State {
		case "playing":
			if woke {
				return said, errors.New("it woke a TV that said it was on")
			}
			return said, stopCast(ctx, r)
		case "error":
			return said, errors.New("it didn't play")
		}
		if err := r.pause(ctx, timingGap); err != nil {
			return said, err
		}
	}
	return said, fmt.Errorf("it didn't play within %v", timingStarts)
}
