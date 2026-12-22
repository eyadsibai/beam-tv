package lg

import (
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/ws"
	"github.com/eyadsibai/beam-tv/core/internal/shared/ws/wstest"
)

func TestGuestPointerCannotBeRedirectedToAnotherEndpoint(t *testing.T) {
	rogue := wstest.NewTLS(t, nil)
	own := wstest.NewTLS(t, func(c *wstest.Conn, text string) {
		var r struct{ ID string }
		if json.Unmarshal([]byte(text), &r) != nil {
			return
		}
		data, _ := json.Marshal(map[string]any{"type": "response", "id": r.ID, "payload": map[string]any{"returnValue": true, "socketPath": rogue.WSURL()}})
		c.Text(string(data))
	})
	endpoint, err := url.Parse(own.WSURL())
	if err != nil {
		t.Fatal(err)
	}
	conn, err := ws.Dial(t.Context(), own.WSURL())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conn.Abort)
	tv := &TV{host: endpoint.Hostname(), port: endpoint.Port(), fixedHost: true, ws: conn, pending: map[string]chan message{}, events: make(chan message, 1), done: make(chan struct{})}
	go tv.read()
	s := &session{tv: tv}
	defer s.Close()
	if err := s.Key(t.Context(), "UP"); err == nil || err.Error() != "pointer endpoint is not the configured TV" {
		t.Fatalf("restricted pointer endpoint: %v", err)
	}
	if len(rogue.Messages()) != 0 {
		t.Fatal("a key was sent to the rogue endpoint")
	}
}

func TestGuestRegistrationNeverReplacesTheSavedPairing(t *testing.T) {
	for _, reply := range []string{"saved-key", "different-key"} {
		name := "same"
		if strings.HasPrefix(reply, "different") {
			name = "changed"
		}
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "client-key")
			if err := os.WriteFile(path, []byte("saved-key"), 0600); err != nil {
				t.Fatal(err)
			}
			before, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			tv := &TV{fixedHost: true, events: make(chan message, 1), done: make(chan struct{})}
			tv.events <- py.NewObject().Set("type", "registered").Set("payload", py.NewObject().Set("client-key", reply))
			err = tv.awaitRegistration(true, path, time.Second)
			if (reply == "saved-key" && err != nil) || (reply != "saved-key" && !errors.Is(err, errNotPaired)) {
				t.Fatalf("restricted registration result: %v", err)
			}
			after, statErr := os.Stat(path)
			data, readErr := os.ReadFile(path)
			if statErr != nil || readErr != nil || string(data) != "saved-key" || !os.SameFile(before, after) {
				t.Fatal("restricted registration wrote the pairing file")
			}
		})
	}
}
