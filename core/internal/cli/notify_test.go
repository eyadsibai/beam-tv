package cli

import (
	"errors"
	"strings"
	"testing"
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
