package mqtt

import (
	"context"
	"errors"
	"maps"
	"os"
	"slices"
	"testing"
	"time"
)

type loopSession struct {
	*localBus
	messages chan Message
	closed   bool
}

func (s *loopSession) Lost() <-chan struct{}    { return nil }
func (s *loopSession) Close()                   { s.closed = true }
func (s *loopSession) Messages() <-chan Message { return s.messages }

type loopBroker struct {
	*localBus
	prior    string
	called   int
	d        *fixture
	sessions []*loopSession
}

func (b *loopBroker) Connect(ctx context.Context, p Profile, will Will) (Session, error) {
	if will.Topic == "" || will.Payload != "offline" || !will.Retained {
		return nil, errors.New("missing offline will")
	}
	b.called++
	b.retained[will.Topic] = "offline"
	session := &loopSession{b.localBus, make(chan Message, 2), false}
	b.sessions = append(b.sessions, session)
	return session, nil
}

type changingSession struct {
	*loopSession
	owner *loopBroker
}

func (b *changingSession) Subscribe(ctx context.Context, n []string) error {
	b.loopSession.Subscribe(ctx, n)
	var key string
	for _, s := range n {
		if len(s) > len("/power/set") && s[len(s)-len("/power/set"):] == "/power/set" {
			key = s
		}
	}
	if b.owner.called == 1 {
		b.owner.prior = key
		b.messages <- Message{Topic: key, Payload: "ON", At: time.Now()}
	} else {
		b.messages <- Message{Topic: b.owner.prior, Payload: "ON", At: time.Now()}
		b.messages <- Message{Topic: key, Payload: "OFF", At: time.Now()}
	}
	close(b.messages)
	return nil
}
func TestSessionHasWillAndReconnectDoesNotReplay(t *testing.T) {
	x, b, d, _, _ := setup(t)
	broker := &loopBroker{localBus: b, d: d}
	for i := 1; i <= 2; i++ {
		sess, err := broker.Connect(t.Context(), Profile{}, x.Will())
		if err != nil {
			t.Fatal(err)
		}
		if err := x.Serve(t.Context(), &changingSession{sess.(*loopSession), broker}, time.Minute); !errors.Is(err, ErrLink) {
			t.Fatal("clean session did not stop on disconnect", err)
		}
		if d.executed != i || !broker.sessions[i-1].closed || b.retained[x.Availability] != "offline" {
			t.Fatal("disconnected session remained actionable", d.executed)
		}
	}
}

func TestManifestRemovalCannotClearForeignRetainedTopics(t *testing.T) {
	x, b, _, _, path := setup(t)
	if err := x.Start(t.Context(), b); err != nil {
		t.Fatal(err)
	}
	saved := maps.Clone(b.retained)
	for _, bad := range []string{"homeassistant/switch/other/config", root + "/+/private", root + "/" + x.manifest.Installation + "/#", birth} {
		corrupt := x.manifest
		corrupt.Topics = append(slices.Clone(corrupt.Topics), bad)
		if err := put(path, corrupt); err != nil {
			t.Fatal(err)
		}
		if err := Withdraw(t.Context(), b, path, x.manifest.Broker); err == nil || !maps.Equal(saved, b.retained) {
			t.Fatal("cleared foreign topic", bad)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

func TestMQTTLocalExceptionDoesNotAcceptURLSmuggling(t *testing.T) {
	sandbox(t)
	// A TLS switch in a configuration map can never disable verification.
	for _, ep := range []string{"mqtts://host.example:9999#", "mqtts://host.example:0", "mqtts://user@host.example:9999", "mqtts://host.example:9999/path", "mqtts://host.example:9999?", "mqtt://127.0.0.1.example:1883"} {
		path := t.TempDir() + "/broker"
		body := `{"broker":"` + ep + `","username":"owner","password":"password","export":[]}`
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Read(path); err == nil {
			t.Fatal("accepted unsafe broker")
		}
	}
}
