package samsung

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/keypress"
	"github.com/eyadsibai/rimokon/core/internal/shared/term"
)

// beam remote: the remote in a terminal, as samsungtv remote was.

const remoteHelp = `remote: arrows move · Enter OK · Backspace back · h home · s source · i info
        + / - volume · m mute · space pause · p play · q quit`

// remoteKeys are what the terminal's keys send.
var remoteKeys = map[string]string{"\x1b[A": "KEY_UP", "\x1b[B": "KEY_DOWN", "\x1b[C": "KEY_RIGHT",
	"\x1b[D": "KEY_LEFT", "\r": "KEY_ENTER", "\n": "KEY_ENTER", "\x7f": "KEY_RETURN", "\x08": "KEY_RETURN",
	"h": "KEY_HOME", "s": "KEY_SOURCE", "i": "KEY_INFO", "+": "KEY_VOLUP", "=": "KEY_VOLUP",
	"-": "KEY_VOLDOWN", "m": "KEY_MUTE", " ": "KEY_PAUSE", "p": "KEY_PLAY"}

// quits are what ends the remote: q, Ctrl-C and Ctrl-D (raw mode reads them as bytes).
var quits = map[string]bool{"q": true, "\x03": true, "\x04": true}

// readKeys is term.ReadKeys (a test gives the remote a terminal whose reads fail).
var readKeys = term.ReadKeys

// Remote is beam remote (device.Remoter): its help, then the terminal in raw mode
// (keysFrom). The remote WebSocket opens at the first key, as samsungtvws connected then. The
// terminal is put back as it was, and a line ended, however it ends.
func (s *session) Remote(ctx context.Context, tty *os.File, out io.Writer) error {
	fd := tty.Fd()
	old, err := term.Get(fd)
	if err != nil {
		return device.Errorf(device.ErrCantDo, "remote needs a terminal")
	}
	fmt.Fprintln(out, remoteHelp)
	raw := *old
	term.MakeRaw(&raw)
	if err := term.Set(fd, &raw); err != nil {
		return device.Errorf(device.ErrCantDo, "remote needs a terminal")
	}
	defer func() {
		term.Set(fd, old)
		fmt.Fprintln(out)
	}()
	keys := readKeys(tty, time.Time{})
	defer keys.Stop()
	return s.keysFrom(ctx, keys, out)
}

// keysFrom sends the keys, as remoteKeys says, until a quit (nil), the
// end of input (nil), any other read that fails ("can't read the terminal"), the end of
// ctx, or a key the TV didn't take. EIO is the end of input too, as for LG's and HDMI-CEC's
// remotes: Linux says it for a terminal that went away (its window closed), before or
// instead of nothing to read (samsungtv read on and on there). A background process whose
// group is orphaned gets it as well when it reads a terminal: it has no keys coming
// either, so it ends as quietly. A key that can't go out in time is dropped, and that's said; one
// the network couldn't deliver ends the remote, with its connection.
func (s *session) keysFrom(ctx context.Context, keys *term.Keys, out io.Writer) error {
	presses := keypress.New(func(string) { fmt.Fprintf(out, "\r\n%v\r\n", keypress.ErrLate) })
	defer presses.End()
	for {
		var read term.Read
		var ok bool
		var gone <-chan struct{} // the connection's end, once there's one
		if s.ch != nil {
			gone = s.ch.done
		}
		select {
		case read, ok = <-keys.C:
		case <-gone:
			if s.ch.link.KeyLost() {
				return s.keyErr(ended(s.ch.err))
			}
			select { // it had nothing to deliver: the next key says so
			case read, ok = <-keys.C:
			case <-ctx.Done():
			}
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !ok {
			if err := keys.Err(); err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, syscall.EIO) {
				return device.Errorf(device.ErrCantDo, "can't read the terminal: "+osText(err))
			}
			return nil
		}
		for _, k := range read.Keys {
			if quits[k] {
				return nil
			}
			code, ok := remoteKeys[k]
			if !ok {
				continue
			}
			p := presses.At("key", read.At)
			err := s.press(p.In(ctx), code)
			p.Done()
			switch {
			case errors.Is(err, keypress.ErrLate) || errors.Is(err, device.ErrVolumePolicy) && p.Late():
			case errors.Is(err, device.ErrVolumePolicy):
				fmt.Fprintln(out, err)
			case err != nil:
				return err
			}
		}
	}
}
