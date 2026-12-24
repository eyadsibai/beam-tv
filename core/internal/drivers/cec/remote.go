package cec

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/keypress"
	"github.com/eyadsibai/rimokon/core/internal/shared/term"
)

// beam remote over HDMI-CEC (cectv remote before it): keys from the terminal, a press
// each. The adapter is held only while keys come: it's let go after 3 s without one.

const remoteHelp = `remote: arrows move · Enter OK · Backspace back · h home · u menu · i info · s source
        + / - volume · m mute · space play/pause · q quit`

var remoteKeys = map[string]string{"\x1b[A": "UP", "\x1b[B": "DOWN", "\x1b[C": "RIGHT", "\x1b[D": "LEFT",
	"\r": "ENTER", "\n": "ENTER", "\x7f": "BACK", "\x08": "BACK", "h": "HOME", "u": "MENU",
	"i": "INFO", "s": "SOURCE", "+": "VOLUMEUP", "=": "VOLUMEUP", "-": "VOLUMEDOWN",
	"m": "MUTE", " ": "PLAYPAUSE"}

var errNoTerminal = device.Errorf(device.ErrCantDo, "remote needs a terminal")

// Remote runs the remote on tty (device.Remoter), in raw mode until it ends: on q, Ctrl-C
// or Ctrl-D (nil), when the terminal's input ends (nil), when ctx is done, or at a key that
// can't work as set up (an ErrCantDo: a bad addr= or adapter, cec-client not installed),
// which ends it with why, as cectv's did. A key that can't go out in time is dropped, and
// that's said; a key that fails for the bus, the adapter or a cec-client that won't start is
// said, lets the adapter go, and the next key tries again.
func (s *session) Remote(ctx context.Context, tty *os.File, out io.Writer) error {
	fd := int(tty.Fd())
	old, err := term.Get(uintptr(fd))
	if err != nil {
		return errNoTerminal
	}
	fmt.Fprintln(out, remoteHelp)
	raw := *old
	term.MakeRaw(&raw)
	if err := term.Set(uintptr(fd), &raw); err != nil {
		return errNoTerminal
	}
	defer s.Close()
	defer func() {
		term.Set(uintptr(fd), old)
		fmt.Fprintln(out)
	}()
	keys := term.ReadKeys(tty, time.Time{})
	defer keys.Stop()
	presses := keypress.New(func(string) { fmt.Fprintf(out, "\r\n%v\r\n", keypress.ErrLate) })
	defer presses.End()
	unused := time.NewTimer(idle)
	defer unused.Stop()
	for {
		var read term.Read
		var ok bool
		select {
		case read, ok = <-keys.C:
		case <-unused.C:
			s.Close()
			continue
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !ok {
			return nil // the terminal went away (cectv read nothing from it, for good)
		}
		for _, k := range read.Keys {
			switch k {
			case "q", "\x03", "\x04":
				return nil
			}
			name, ok := remoteKeys[k]
			if !ok {
				continue
			}
			p := presses.At("key", read.At)
			err := s.policyPress(p.In(ctx), name) // one that fails has let the adapter go
			p.Done()
			unused.Reset(idle) // (Go 1.23's timers: no stale fire to drain)
			switch {
			case ctx.Err() != nil:
				return ctx.Err()
			case err == nil, errors.Is(err, keypress.ErrLate), errors.Is(err, device.ErrVolumePolicy) && p.Late():
				continue
			case errors.Is(err, device.ErrVolumePolicy):
				// The next key can still be safe.
			case errors.Is(err, device.ErrCantDo): // set up wrong (addr=, the adapter's name, cec-client not installed): cectv's die()
				return err
			}
			fmt.Fprintf(out, "\r\n%v\r\n", err) // the bus, the adapter, cec-client not starting: the next key tries again
		}
	}
}
