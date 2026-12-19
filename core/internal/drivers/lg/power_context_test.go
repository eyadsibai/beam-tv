package lg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/ws"
	"github.com/eyadsibai/beam-tv/core/internal/shared/ws/wstest"
)

func TestPowerPreCanceledMakesNoDeviceRequest(t *testing.T) {
	t.Setenv("LGTV_HOST", "127.0.0.1")
	t.Setenv("BEAM_TEST_NO_WOL", "1") // prepare the packet without sending it
	peer := wstest.New(t, func(c *wstest.Conn, raw string) {
		var req struct{ ID string }
		json.Unmarshal([]byte(raw), &req)
		c.Text(fmt.Sprintf(`{"type":"response","id":%q,"payload":{"returnValue":true}}`, req.ID))
	})
	sock, err := ws.Dial(t.Context(), peer.WSURL())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sock.Abort)
	tv := &TV{
		conf: tvConf{host: "127.0.0.1", mac: "02:00:00:00:00:01"},
		ws:   sock, pending: make(map[string]chan message),
		events: make(chan message, 8), done: make(chan struct{}),
	}
	go tv.read()
	s := &session{tv: tv}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, on := range []bool{true, false} {
		if err := s.Power(ctx, on); !errors.Is(err, context.Canceled) {
			t.Errorf("Power(%t) returned %v, want cancellation before WOL or SSAP", on, err)
		}
	}
	if got := peer.Messages(); len(got) != 0 {
		t.Errorf("cancelled power sent SSAP requests: %q", got)
	}
}

func TestWakePreCanceledDoesNotProbeOrFallback(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("LGTV_HOST", "127.0.0.1")
	t.Setenv("BEAM_TEST_NO_WOL", "1")
	probed := make(chan struct{}, 1)
	peer, handler := wstest.Handler(t, func(_ *wstest.Conn, _ *http.Request) {
		probed <- struct{}{}
	}, nil)
	peer.Server = httptest.NewTLSServer(handler)
	t.Cleanup(peer.Server.Close)
	host, port, err := net.SplitHostPort(strings.TrimPrefix(peer.URL, "https://"))
	if err != nil {
		t.Fatal(err)
	}
	conf := tvConf{name: "wake-pre-cancel", host: host, mac: "02:00:00:00:00:01"}
	freshKey(t, conf, time.Now())
	d := &Driver{conf: conf, port: port}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if msg, err := d.Wake(ctx); msg != "" || !errors.Is(err, context.Canceled) {
		t.Errorf("pre-cancelled Wake returned %q, %v", msg, err)
	}
	select {
	case <-probed:
		t.Error("pre-cancelled wake opened a connection to the TV")
	case <-time.After(200 * time.Millisecond):
	}
}

func TestWakeCancellationDuringScreenProbeDoesNotFallback(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("LGTV_HOST", "127.0.0.1")
	t.Setenv("BEAM_TEST_NO_WOL", "1")
	reached := make(chan struct{}, 1)
	peer := wstest.NewTLS(t, func(c *wstest.Conn, raw string) {
		var req struct{ ID, Type, URI string }
		json.Unmarshal([]byte(raw), &req)
		if req.Type == "register" {
			c.Text(`{"id":"register","type":"registered","payload":{"client-key":"k"}}`)
		} else if strings.HasSuffix(req.URI, "/getPowerState") {
			reached <- struct{}{} // leave the request unanswered until cancellation
		}
	})
	host, port, err := net.SplitHostPort(strings.TrimPrefix(peer.URL, "https://"))
	if err != nil {
		t.Fatal(err)
	}
	conf := tvConf{name: "wake-cancel-probe", host: host, mac: "02:00:00:00:00:01"}
	freshKey(t, conf, time.Now())
	d := &Driver{conf: conf, port: port}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type result struct {
		msg string
		err error
	}
	done := make(chan result, 1)
	go func() {
		msg, err := d.Wake(ctx)
		done <- result{msg, err}
	}()
	select {
	case <-reached:
	case <-time.After(5 * time.Second):
		t.Fatal("wake never reached the screen power probe")
	}
	cancel()
	select {
	case got := <-done:
		if got.msg != "" || !errors.Is(got.err, context.Canceled) {
			t.Errorf("wake during cancellation returned %q, %v", got.msg, got.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("wake didn't return after cancellation")
	}
	if got := peer.Messages(); len(got) != 2 {
		t.Errorf("cancelled screen probe sent additional requests: %d", len(got))
	}
}

func TestSessionGridTypePreCanceledDoesNotQuery(t *testing.T) {
	peer := wstest.New(t, func(c *wstest.Conn, raw string) {
		var req struct{ ID string }
		json.Unmarshal([]byte(raw), &req)
		c.Text(fmt.Sprintf(`{"type":"response","id":%q,"payload":{"returnValue":true,"appId":"netflix"}}`, req.ID))
	})
	sock, err := ws.Dial(t.Context(), peer.WSURL())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sock.Abort)
	tv := &TV{ws: sock, pending: make(map[string]chan message), events: make(chan message, 8), done: make(chan struct{})}
	go tv.read()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := (&session{tv: tv}).GridType(ctx, "a", false); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled public GridType returned %v", err)
	}
	if got := peer.Messages(); len(got) != 0 {
		t.Errorf("cancelled GridType queried the foreground: %q", got)
	}
}
