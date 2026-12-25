package lg

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/ws/wstest"
)

func TestAppListRespectsTheContext(t *testing.T) {
	for _, phase := range []string{"handshake", "register", "request"} {
		t.Run(phase, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			reached, release := make(chan struct{}), make(chan struct{})
			var reachedOnce, releaseOnce sync.Once
			finish := func() { releaseOnce.Do(func() { close(release) }) }
			defer finish()
			stall := func() {
				reachedOnce.Do(func() { close(reached) })
				<-release
			}
			_, websocket := wstest.Handler(t, nil, func(c *wstest.Conn, text string) {
				var command struct{ ID, Type, URI string }
				if err := json.Unmarshal([]byte(text), &command); err != nil {
					return
				}
				switch {
				case command.Type == "register" && phase == "register":
					c.Text(`{"id":"register","type":"response","payload":{"pairingType":"PROMPT"}}`)
					stall()
					c.Text(`{"id":"register","type":"error","error":"pairing declined"}`)
				case command.Type == "register":
					c.Text(`{"id":"register","type":"registered","payload":{"client-key":"fixture-key"}}`)
				case strings.HasSuffix(command.URI, "/listLaunchPoints"):
					stall()
					c.Text(`{"id":"` + command.ID + `","type":"response","payload":{"returnValue":true,"launchPoints":[]}}`)
				}
			})
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if phase == "handshake" {
					stall()
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				websocket.ServeHTTP(w, r)
			}))
			t.Cleanup(srv.Close)
			host, port, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "https://"))
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("LGTV_HOST", host)
			d := &Driver{conf: tvConf{name: "deadline-test", host: host}, port: port, Stderr: io.Discard}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			result := make(chan error, 1)
			go func() {
				session, err := d.Connect(ctx, device.PairIfNeeded)
				if err == nil {
					defer session.Close()
					_, err = session.Apps(ctx)
				}
				result <- err
			}()
			select {
			case <-reached:
			case err := <-result:
				t.Fatalf("the TV never saw the %s: %v", phase, err)
			case <-time.After(5 * time.Second):
				t.Fatalf("the TV never saw the %s", phase)
			}
			cancel()
			select {
			case err := <-result:
				if !errors.Is(err, context.Canceled) {
					t.Errorf("cancelled %s returned %v", phase, err)
				}
			case <-time.After(3 * time.Second):
				t.Errorf("%s kept waiting for the TV after cancellation", phase)
				finish()
				<-result
			}
		})
	}
}
