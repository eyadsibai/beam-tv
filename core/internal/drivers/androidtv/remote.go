package androidtv

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"unicode"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/term"
	"github.com/eyadsibai/rimokon/core/internal/shared/textfmt"
)

// beam remote: the remote in a terminal.

const remoteHelp = `remote: arrows move · Enter OK · Backspace back · h home · u menu · i info · s source
        + / - volume · m mute · space play/pause · t type text · q quit`

// remoteKeys are what a read from the terminal presses: the whole read.
var remoteKeys = map[string]string{"\x1b[A": "UP", "\x1b[B": "DOWN", "\x1b[C": "RIGHT", "\x1b[D": "LEFT",
	"\r": "ENTER", "\n": "ENTER", "\x7f": "BACK", "\x08": "BACK", "h": "HOME", "u": "MENU",
	"i": "INFO", "s": "SOURCE", "+": "VOLUMEUP", "=": "VOLUMEUP", "-": "VOLUMEDOWN",
	"m": "MUTE", " ": "PLAYPAUSE"}

// Remote is beam remote (device.Remoter, on the Driver): its help, the connection, then the
// terminal in raw mode until q, Ctrl-C or Ctrl-D, or the TV goes away. The terminal is put
// back as it was, and a line ended, however it ends.
func (d *Driver) Remote(ctx context.Context, tty *os.File, out io.Writer) error {
	fd := tty.Fd()
	old, err := term.Get(fd)
	if err != nil {
		return device.Errorf(device.ErrCantDo, "remote needs a terminal")
	}
	fmt.Fprintln(out, remoteHelp)
	s, err := d.open(ctx)
	if err != nil {
		return err
	}
	defer s.Close()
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
	defer context.AfterFunc(ctx, release)()
	gone := make(chan struct{})
	defer close(gone)
	go func() { // a TV that goes away ends a read that waits
		select {
		case <-s.r.Done():
			release()
		case <-gone:
		}
	}()
	err = s.keysFrom(ctx, in, out)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	select {
	case <-s.r.Done():
		if err != nil {
			return s.lost(s.r.Err())
		}
	default:
	}
	return err
}

// keysFrom presses a key for each read from in, as remoteKeys says, and types a line after
// t, until a quit or the end of input (nil: EIO, a terminal that went away, is one too) or a
// key the TV didn't take.
func (s *session) keysFrom(ctx context.Context, in io.Reader, out io.Writer) error {
	read := terminalReads(in)
	for {
		k, err := read()
		if err != nil || k == "q" || k == "\x03" || k == "\x04" {
			return endOfTerminal(err)
		}
		if k == "t" {
			if quit, err := s.typeLine(read, out); quit || err != nil {
				return endOfTerminal(err)
			}
		} else if name, ok := remoteKeys[k]; ok {
			if err := s.press(ctx, name); err != nil {
				if errors.Is(err, device.ErrVolumePolicy) {
					if gone := s.gone(); gone != nil {
						return gone
					}
					fmt.Fprintf(out, "\r\n%v\r\n", err)
					continue
				}
				return err
			}
		}
	}
}

// terminalReads reads a terminal a few bytes at a time, as a person types.
func terminalReads(in io.Reader) func() (string, error) {
	buf := make([]byte, 8)
	return func() (string, error) {
		n, err := in.Read(buf)
		if err != nil {
			return "", err
		}
		return textfmt.DecodeIgnore(buf[:n]), nil
	}
}

func endOfTerminal(err error) error {
	var known *device.Error
	if err == nil || errors.Is(err, io.EOF) || errors.Is(err, syscall.EIO) {
		return nil
	}
	if errors.As(err, &known) {
		return err
	}
	return device.Errorf(device.ErrCantDo, "can't read the terminal: "+osText(err))
}

// typeLine reads a line in the raw terminal and sends it as text: Enter sends, Esc cancels,
// Ctrl-C or Ctrl-D quits the remote.
func (s *session) typeLine(read func() (string, error), out io.Writer) (quit bool, err error) {
	io.WriteString(out, "\r\ntype (Enter sends, Esc cancels): ")
	var text []rune
	for {
		k, err := read()
		switch {
		case err != nil:
			return false, err
		case k == "\x03" || k == "\x04":
			return true, nil
		case k == "\x1b", k == "\r", k == "\n":
			if k != "\x1b" && len(text) > 0 {
				err = s.text(string(text))
			}
			io.WriteString(out, "\r\n")
			return false, err
		case k == "\x7f" || k == "\x08":
			if len(text) > 0 {
				text = text[:len(text)-1]
				io.WriteString(out, "\b \b")
			}
		case !strings.ContainsFunc(k, func(r rune) bool { return !unicode.IsPrint(r) }):
			text = append(text, []rune(k)...)
			io.WriteString(out, k)
		}
	}
}
