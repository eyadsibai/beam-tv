package roku

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/term"
)

const remoteHelp = "remote: arrows move · Enter OK · Backspace back · h home · i info\n        + / - volume · m mute · space play/pause · q quit"

var remoteKeys = map[byte]string{'\r': "Select", '\n': "Select", '\x7f': "Back", '\x08': "Back", 'h': "Home", 'i': "Info", '+': "VolumeUp", '=': "VolumeUp", '-': "VolumeDown", 'm': "VolumeMute", ' ': "Play"}
var arrows = map[byte]string{'A': "Up", 'B': "Down", 'C': "Right", 'D': "Left"}

func (d *Driver) Remote(ctx context.Context, tty *os.File, out io.Writer) error {
	fd := tty.Fd()
	old, err := term.Get(fd)
	if err != nil {
		return device.Errorf(device.ErrCantDo, "remote needs a terminal")
	}
	opened, err := d.Connect(ctx, device.PairNever)
	if err != nil {
		return err
	}
	defer opened.Close()
	s := opened.(*session)
	fmt.Fprintln(out, remoteHelp)
	raw := *old
	term.MakeRaw(&raw)
	if err := term.Set(fd, &raw); err != nil {
		return device.Errorf(device.ErrCantDo, "remote needs a terminal")
	}
	defer func() { term.Set(fd, old); fmt.Fprintln(out) }()
	in, release := term.Interruptible(tty)
	defer release()
	defer context.AfterFunc(ctx, release)()
	r := bufio.NewReader(in)
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		ch, err := r.ReadByte()
		if err != nil {
			return terminalError(ctx, err)
		}
		if ch == 'q' || ch == 3 || ch == 4 {
			return nil
		}
		key := remoteKeys[ch]
		if ch == '\x1b' {
			lead, err := r.ReadByte()
			if err != nil {
				return terminalError(ctx, err)
			}
			if lead != '[' {
				_ = r.UnreadByte()
				continue
			}
			// Consume an entire CSI so a modifier or escape sequence never
			// becomes an unintentional control key. Plain arrows have one byte.
			first, err := r.ReadByte()
			if err != nil {
				return terminalError(ctx, err)
			}
			if first >= 0x40 && first <= 0x7e {
				key = arrows[first]
			} else {
				for {
					b, err := r.ReadByte()
					if err != nil {
						return terminalError(ctx, err)
					}
					if b >= 0x40 && b <= 0x7e {
						break
					}
				}
			}
		}
		if key != "" {
			if err := s.press(ctx, "keypress", key); errors.Is(err, device.ErrVolumePolicy) {
				fmt.Fprintf(out, "\r\n%v\r\n", err) // the next key can still be safe
			} else if err != nil {
				return err
			}
		}
	}
}

func terminalError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, io.EOF) || errors.Is(err, syscall.EIO) {
		return nil
	}
	return device.Errorf(device.ErrCantDo, "can't read the terminal")
}
