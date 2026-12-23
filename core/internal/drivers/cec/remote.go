package cec

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/shared/term"
	"github.com/eyadsibai/beam-tv/core/internal/shared/textfmt"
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
// which ends it with why, as cectv's did. As cectv's, it reads what comes a read at a time
// (8 bytes at most) and takes it as one key when it is one; a key that fails for the bus,
// the adapter or a cec-client that won't start is said, lets the adapter go, and the next
// key tries again.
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
	var used time.Time
	buf := make([]byte, 8)
	for {
		if s.b != nil && time.Since(used) > idle {
			s.Close()
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		ready, err := term.Readable(fd, time.Second)
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			return err
		}
		if !ready {
			continue
		}
		n, err := syscall.Read(fd, buf)
		if err == syscall.EINTR || err == syscall.EAGAIN {
			continue
		}
		if err != nil || n <= 0 {
			return nil // the terminal went away (cectv read nothing from it, for good)
		}
		k := textfmt.DecodeIgnore(buf[:n])
		switch k {
		case "q", "\x03", "\x04":
			return nil
		}
		name, ok := remoteKeys[k]
		if !ok {
			continue
		}
		used = time.Now()
		if err := s.policyPress(ctx, name); err != nil { // press has let the adapter go
			switch {
			case ctx.Err() != nil:
				return ctx.Err()
			case errors.Is(err, device.ErrVolumePolicy):
				// The next key can still be safe.
			case errors.Is(err, device.ErrCantDo): // set up wrong (addr=, the adapter's name, cec-client not installed): cectv's die()
				return err
			}
			fmt.Fprintf(out, "\r\n%v\r\n", err) // the bus, the adapter, cec-client not starting: the next key tries again
		}
	}
}
