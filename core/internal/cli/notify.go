package cli

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/eyadsibai/beam-tv/core/internal/device"
)

const notifyMaxRunes = 160

func notifyForm(words []string) ([]string, bool) {
	if len(words) > 0 && words[0] == "tv" {
		words = words[1:]
	}
	if len(words) > 0 && words[0] == "notify" {
		return words[1:], true
	}
	return nil, false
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
	if !utf8.ValidString(msg) || strings.TrimSpace(msg) == "" || strings.ContainsFunc(msg, forbiddenNotificationRune) {
		return "", errNotifyText
	}
	if utf8.RuneCountInString(msg) > notifyMaxRunes {
		return "", errNotifyLong
	}
	return msg, nil
}

// Joiners, direction marks and Unicode spaces belong in ordinary text. The
// line separators and bidi embeddings, overrides and isolates do not belong
// in an agent-supplied single-line message.
func forbiddenNotificationRune(r rune) bool {
	return unicode.IsControl(r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) ||
		r >= '\u202a' && r <= '\u202e' || r >= '\u2066' && r <= '\u2069'
}

// notify validates private text before any device connection. The optional
// driver capability owns the on-screen check and the non-pairing connection.
func (c *command) notify(ctx context.Context, args []string) int {
	n, ok := c.drv.(device.Notifier)
	if !ok {
		return c.cantDo("show a message")
	}
	msg, err := notificationText(args, os.Stdin)
	if err != nil {
		if errors.Is(err, errNotifyUsage) {
			return c.usage(c.voice().usage("notify"))
		}
		return c.usage(err.Error())
	}
	if notificationFromStdin(args) {
		err = n.NotifyDirect(ctx, msg)
	} else {
		err = n.Notify(ctx, msg)
	}
	if err != nil {
		c.logErr = "notification failed"
		return c.gone("notify", err)
	}
	return 0
}
