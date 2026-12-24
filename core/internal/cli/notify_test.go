package cli

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

type interruptedNotification struct{}

func (interruptedNotification) Read(p []byte) (int, error) {
	return copy(p, "private unfinished text"), errors.New("synthetic read failure")
}

func TestNotificationReadFailureDiscardsPartialMessage(t *testing.T) {
	msg, err := notificationText([]string{"--stdin"}, interruptedNotification{})
	if msg != "" || err == nil || err.Error() != "can't read notification from stdin" {
		t.Fatal("failed notification input came back as a message or unsafe error")
	}
}

func TestNotificationStdinUnicode(t *testing.T) {
	for _, message := range []string{
		"العربية\u200f مرحبا",
		"می\u200cتوانم",
		"👩\u200d👩\u200d👧\u200d👦",
		"hello\u00a0world",
		"left\u200e right",
		"space\u2003here",
	} {
		if got, err := notificationText([]string{"--stdin"}, strings.NewReader(message+"\n")); err != nil || got != message {
			t.Errorf("valid Unicode message %q changed or refused: %q, %v", message, got, err)
		}
	}
	for _, invalid := range []rune{'\x00', '\x1b', '\u0085', '\u2028', '\u2029', '\u202a', '\u202b', '\u202c', '\u202d', '\u202e', '\u2066', '\u2067', '\u2068', '\u2069'} {
		if _, err := notificationText([]string{"--stdin"}, strings.NewReader("x"+string(invalid)+"y")); !errors.Is(err, errNotifyText) {
			t.Errorf("accepted forbidden U+%04X: %v", invalid, err)
		}
	}
}

func TestNotificationArgvKeepsLegacyText(t *testing.T) {
	for _, message := range []string{"line one\nline two", strings.Repeat("界", 161), "👩\u200d👧", "می\u200cتوانم"} {
		if got, err := notificationText([]string{message}, strings.NewReader("")); err != nil || got != message {
			t.Errorf("argv notification changed or refused: %v", err)
		}
	}
}

func TestNotShownExitCode(t *testing.T) {
	gone := device.Errorf(device.ErrUnreachable, "gone")
	for _, tc := range []struct {
		name, tv string
		err      error
		code     int
	}{
		{"off", "living", device.Errorf(device.ErrOff, "off"), 3},
		{"not reachable", "living", gone, 3},
		{"not found, with a TV set up", "living", device.Wrap(device.ErrUnreachable, "no TV", device.ErrNoTV), 3},
		{"no TV set up", "", device.Wrap(device.ErrUnreachable, "no TV", device.ErrNoTV), 1},
		{"lost after it was sent", "living", device.Wrap(device.ErrNoAnswer, "no answer", gone), 1},
		{"refused", "living", device.Errorf(device.ErrRefused, "refused"), 1},
		{"not paired", "living", device.Errorf(device.ErrNotPaired, "not paired"), 1},
		{"stopped", "living", device.Wrap(device.ErrUnreachable, "gone", context.Canceled), 130},
	} {
		c := &command{beam: &beam{stdout: io.Discard, stderr: io.Discard}, kind: "lg", tv: tc.tv}
		if code := c.notShown("notify", tc.err); code != tc.code {
			t.Errorf("%s: exit %d, want %d", tc.name, code, tc.code)
		}
	}
}
