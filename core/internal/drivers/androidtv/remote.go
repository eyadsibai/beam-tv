package androidtv

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/keypress"
	"github.com/eyadsibai/rimokon/core/internal/shared/term"
)

// beam remote: the remote in a terminal.

const remoteHelp = `remote: arrows move · Enter OK · Backspace back · h home · u menu · i info · s source
        + / - volume · m mute · space play/pause · t type text · q quit`

// remoteKeys are what the terminal's keys press.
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
	presses := keypress.New(func(string) { fmt.Fprintf(out, "\r\n%v\r\n", keypress.ErrLate) })
	defer presses.End()
	began, connected := time.Now(), keypress.Opening(presses.In(ctx))
	s, err := d.open(ctx)
	connected()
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
	keys := term.ReadKeys(tty, term.Waiting(int(fd), began)) // what was typed while it connected is as old as that
	defer keys.Stop()
	err = s.keysFrom(ctx, keys, presses, out)
	return keypress.Ended(err, ctx.Err() == nil && s.r.Link().TextLost())
}

// keysFrom presses the keys, as remoteKeys says, and types a line after t, until a quit or the
// end of input (nil: EIO, a terminal that went away, is one too), ctx's end, the TV going away,
// or a key it didn't take. A key that can't go out in time is dropped, and that's said.
func (s *session) keysFrom(ctx context.Context, keys *term.Keys, presses *keypress.Presses, out io.Writer) (err error) {
	enhanced := os.Getenv("BEAM_REMOTE_KEY_EVENTS") == "1"
	if enhanced {
		restore, err := term.EnableRemoteKeyEvents(out)
		if err != nil {
			return err
		}
		defer restore()
	}

	// A tap on key-up or a start on the first repeat belongs to the original
	// press. A release never has to meet the deadline for that press.
	var read term.Read
	var down time.Time
	held := term.NewRemoteHold(func(key string) error {
		name := remoteKeys[key]
		at := down
		if name == "VOLUMEUP" || name == "VOLUMEDOWN" {
			at = read.At // each discrete volume step is a new press
		}
		p := presses.At("key", at)
		defer p.Done()
		err := s.press(p.In(ctx), name)
		if errors.Is(err, device.ErrVolumePolicy) && p.Late() {
			return keypress.ErrLate
		}
		return err
	}, func(key string) (func() error, error) {
		code, err := nativeHoldCode(device.Key(remoteKeys[key]))
		if err != nil {
			return nil, err
		}
		p := presses.At("hold", down)
		defer p.Done()
		return s.beginNativeHold(p.In(ctx), code)
	})
	defer func() {
		if releaseErr := held.Cancel(); err == nil {
			err = releaseErr
		}
	}()
	next := func() (term.RemoteKeyEvent, error) {
		for {
			if err := ctx.Err(); err != nil {
				return term.RemoteKeyEvent{}, err
			}
			if err := s.gone(); err != nil {
				return term.RemoteKeyEvent{}, err
			}
			if len(read.Keys) == 0 {
				var ok bool
				select {
				case read, ok = <-keys.C:
					if !ok {
						return term.RemoteKeyEvent{}, cmp.Or(keys.Err(), io.EOF)
					}
				case <-s.r.Done():
				case <-ctx.Done():
				case <-held.Deadline():
					if err := held.Cancel(); err != nil {
						return term.RemoteKeyEvent{}, err
					}
				}
				continue
			}
			k := read.Keys[0]
			read.Keys = read.Keys[1:]
			if !enhanced {
				return term.RemoteKeyEvent{Key: k, Phase: term.KeyLegacyTap}, nil
			}
			if event, ok := term.RemoteEvent(k); ok {
				return event, nil
			}
		}
	}
	for {
		e, err := next()
		if err != nil {
			return endOfTerminal(err)
		}
		mode := term.TapOnly
		if e.Phase == term.KeyPress || e.Phase == term.KeyLegacyTap {
			down = read.At
			switch e.Key {
			case "q", "\x03", "\x04":
				return nil
			case "t":
				if err := held.Cancel(); err != nil {
					return err
				}
				if quit, err := s.typeLine(presses.In(ctx), textKeys(next, e.Physical), out); quit || err != nil {
					return endOfTerminal(err)
				}
				continue
			}
			name, ok := remoteKeys[e.Key]
			if !ok {
				if err := held.Cancel(); err != nil {
					return err
				}
				continue
			}
			if _, err := nativeHoldCode(device.Key(name)); err == nil {
				mode = term.NativeHold
			} else if name == "VOLUMEUP" || name == "VOLUMEDOWN" {
				mode = term.RepeatHold
			}
		}
		err = held.Handle(e, mode)
		switch {
		case errors.Is(err, keypress.ErrLate): // dropped, and said
		case errors.Is(err, device.ErrVolumePolicy):
			if gone := s.gone(); gone != nil {
				return gone
			}
			fmt.Fprintf(out, "\r\n%v\r\n", err)
		case err != nil:
			return err
		}
	}
}

// textKeys preserves associated text (including composed characters), without
// typing a repeat of the shortcut that just opened the editor.
func textKeys(next func() (term.RemoteKeyEvent, error), shortcut string) func() (string, error) {
	return func() (string, error) {
		for {
			e, err := next()
			if err != nil {
				return "", err
			}
			if e.Phase == term.KeyRelease && e.Physical == shortcut {
				shortcut = ""
			}
			switch e.Phase {
			case term.KeyRelease, term.KeyFocusLost:
				continue
			case term.KeyRepeat:
				if e.Physical == shortcut {
					continue
				}
			}
			return cmp.Or(e.Text, e.Key), nil
		}
	}
}

func endOfTerminal(err error) error {
	var known *device.Error
	if err == nil || errors.Is(err, io.EOF) || errors.Is(err, syscall.EIO) {
		return nil
	}
	if errors.As(err, &known) || errors.Is(err, context.Canceled) {
		return err
	}
	return device.Errorf(device.ErrCantDo, "can't read the terminal: "+osText(err))
}

// typeLine reads a line in the raw terminal and sends it as text: Enter sends, Esc cancels,
// Ctrl-C or Ctrl-D quits the remote.
func (s *session) typeLine(ctx context.Context, next func() (string, error), out io.Writer) (quit bool, err error) {
	io.WriteString(out, "\r\ntype (Enter sends, Esc cancels): ")
	var text []rune
	for {
		k, err := next()
		switch {
		case err != nil:
			return false, keypress.Ended(err, len(text) > 0 && s.gone() != nil)
		case k == "\x03" || k == "\x04":
			return true, nil
		case k == "\x1b", k == "\r", k == "\n":
			if k != "\x1b" && len(text) > 0 {
				err = keypress.Ended(s.text(ctx, string(text)), ctx.Err() == nil)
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
