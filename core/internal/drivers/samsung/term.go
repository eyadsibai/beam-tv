package samsung

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/shared/term"
)

// beam remote: the remote in a terminal, as samsungtv remote was.

const remoteHelp = `remote: arrows move · Enter OK · Backspace back · h home · s source · i info
        + / - volume · m mute · space pause · p play · q quit`

// remoteKeys are what a read from the terminal sends: the whole read, as samsungtv took it.
var remoteKeys = map[string]string{"\x1b[A": "KEY_UP", "\x1b[B": "KEY_DOWN", "\x1b[C": "KEY_RIGHT",
	"\x1b[D": "KEY_LEFT", "\r": "KEY_ENTER", "\n": "KEY_ENTER", "\x7f": "KEY_RETURN", "\x08": "KEY_RETURN",
	"h": "KEY_HOME", "s": "KEY_SOURCE", "i": "KEY_INFO", "+": "KEY_VOLUP", "=": "KEY_VOLUP",
	"-": "KEY_VOLDOWN", "m": "KEY_MUTE", " ": "KEY_PAUSE", "p": "KEY_PLAY"}

// quits are what ends the remote: q, Ctrl-C and Ctrl-D (raw mode reads them as bytes).
var quits = map[string]bool{"q": true, "\x03": true, "\x04": true}

// Remote is beam remote (device.Remoter): its help, then the terminal in raw mode, each
// read a key (keysFrom). The
// remote WebSocket opens at the first key, as samsungtvws connected then. The terminal is
// put back as it was, and a line ended, however it ends.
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
	in, release := term.Interruptible(tty)
	defer release()
	stop := context.AfterFunc(ctx, release)
	defer stop()
	return s.keysFrom(ctx, in)
}

// keysFrom sends a key for each read from in, as remoteKeys says, until a quit (nil), the
// end of input (nil: a closed terminal reads as that, where samsungtv read on and on), any
// other read that fails (EIO and the like: "can't read the terminal"), the end of ctx, or
// a key the TV didn't take.
func (s *session) keysFrom(ctx context.Context, in io.Reader) error {
	buf := make([]byte, 8)
	for {
		n, err := in.Read(buf)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return device.Errorf(device.ErrCantDo, "can't read the terminal: "+osText(err))
		}
		k := string(buf[:n])
		if quits[k] {
			return nil
		}
		if code, ok := remoteKeys[k]; ok {
			if err := s.press(ctx, code); err != nil {
				return err
			}
		}
	}
}
