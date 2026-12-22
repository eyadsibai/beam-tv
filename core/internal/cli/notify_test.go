package cli

import (
	"errors"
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
