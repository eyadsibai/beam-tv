package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/textfmt"
)

const notifyMaxRunes = textfmt.NotificationMaxRunes

func notifyForm(words []string) ([]string, bool) {
	if len(words) > 0 && words[0] == "tv" {
		words = words[1:]
	}
	if len(words) > 0 && words[0] == "notify" {
		return words[1:], true
	}
	return nil, false
}

// wakeOption takes --wake out of a message's words: one before "--" is the option.
func wakeOption(args []string) (rest []string, wake bool) {
	before, _ := splitAtDelimiter(args)
	at := slices.Index(before, "--wake")
	if at < 0 {
		return args, false
	}
	return slices.Delete(slices.Clone(args), at, at+1), true
}

const wakeNote = "--wake may turn the TV on"

// wakeFirst turns the TV on for a message, when it's off.
func (c *command) wakeFirst(ctx context.Context, direct bool) error {
	w, ok := c.drv.(device.MessageWaker)
	if !ok {
		return device.Unsupported("turn on for a message")
	}
	return w.WakeForMessage(ctx, direct, func(msg string) { fmt.Fprintln(c.stdout, msg) })
}

func notificationFromStdin(args []string) bool {
	before, _ := splitAtDelimiter(args)
	return slices.Contains(before, "--stdin")
}

var (
	errNotifyUsage = errors.New("notification usage")
	errNotifyText  = errors.New("notification must be one non-blank line of printable UTF-8 text")
	errNotifyLong  = errors.New("notification must be at most 160 characters")
)

func notificationText(args []string, stdin io.Reader) (string, error) {
	if !notificationFromStdin(args) {
		// Keep the existing argument-message form. The restrictions on a
		// private agent-supplied line apply only to the stdin form.
		before, literal := splitAtDelimiter(args)
		args = append(slices.Clone(before), literal...)
		if len(args) == 0 {
			return "", errNotifyUsage
		}
		return strings.Join(args, " "), nil
	}
	if len(args) != 1 {
		return "", errNotifyUsage
	}
	// Four bytes per rune, up to one line ending and one extra byte. Read
	// only through the first newline, even while a writer keeps stdin open.
	// Refuse any extra input already buffered with that line.
	const maxBytes = notifyMaxRunes * utf8.UTFMax
	reader := bufio.NewReaderSize(stdin, maxBytes+3)
	data, err := reader.ReadSlice('\n')
	if errors.Is(err, bufio.ErrBufferFull) {
		return "", errNotifyLong
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return "", errors.New("can't read notification from stdin")
	}
	if reader.Buffered() != 0 {
		return "", errNotifyText
	}
	msg := string(data)
	if strings.HasSuffix(msg, "\n") {
		msg = strings.TrimSuffix(strings.TrimSuffix(msg, "\n"), "\r")
	}
	if len(msg) > maxBytes {
		return "", errNotifyLong
	}
	if !textfmt.IsNotificationLine(msg) {
		return "", errNotifyText
	}
	if utf8.RuneCountInString(msg) > notifyMaxRunes {
		return "", errNotifyLong
	}
	return msg, nil
}

// notify validates private text before any device connection. The optional
// driver capability owns the on-screen check and the non-pairing connection.
func (c *command) notify(ctx context.Context, args []string) int {
	n, ok := c.drv.(device.Notifier)
	if !ok {
		return c.cantDo("show a message")
	}
	args, wake := wakeOption(args)
	msg, err := notificationText(args, os.Stdin)
	if err != nil {
		if errors.Is(err, errNotifyUsage) {
			return c.usage(c.voice().usage("notify"))
		}
		return c.usage(err.Error())
	}
	direct := notificationFromStdin(args)
	if wake {
		err = c.wakeFirst(ctx, direct)
	}
	if err == nil && direct {
		err = n.NotifyDirect(ctx, msg)
	} else if err == nil {
		err = n.Notify(ctx, msg)
	}
	if err != nil {
		c.logErr = "notification failed"
		return c.notShown("notify", err)
	}
	return 0
}

// notShown is the exit code of a message that failed: 3 when the TV is off or can't be reached,
// so a script can tell that from anything else. The error's own kind says so, not one under it: a
// connection lost after the message was sent may have shown it.
func (c *command) notShown(name string, err error) int {
	code := c.gone(name, err)
	var e *device.Error
	if code != 1 || !errors.As(err, &e) || errors.Is(err, device.ErrNoTV) && c.tv == "" {
		return code
	}
	if e.Kind == device.ErrOff || e.Kind == device.ErrUnreachable {
		return 3
	}
	return code
}
