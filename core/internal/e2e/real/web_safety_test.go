//go:build linux || darwin

package real

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestDirectedWebClientPinsLiteralLoopbackAndRefusesRedirects(t *testing.T) {
	transport, ok := webClient.Transport.(*http.Transport)
	if !ok || transport.DialContext == nil {
		t.Error("directed web client lacks an explicit loopback dial guard")
	} else {
		for _, tc := range []struct{ network, address string }{
			{"tcp", "192.0.2.20:80"},
			{"tcp", "example.invalid:80"},
			{"tcp", "localhost:80"},
			{"tcp", "127.0.0.2:80"},
			{"unix", "127.0.0.1:80"},
			{"tcp", "127.0.0.1"},
		} {
			// Refusal must occur before a resolver or socket can be used.
			// A canceled context is a second fixture-only safeguard.
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			conn, err := transport.DialContext(ctx, tc.network, tc.address)
			if conn != nil {
				conn.Close()
			}
			if err == nil || !strings.Contains(err.Error(), "literal loopback") {
				t.Errorf("directed dial %s %s: %v, want literal loopback refusal", tc.network, tc.address, err)
			}
		}
	}

	var followed atomic.Int32
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		followed.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer destination.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, destination.URL, http.StatusFound)
	}))
	defer redirect.Close()
	resp, err := webClient.Get(redirect.URL)
	check(t, err)
	defer resp.Body.Close()
	same(t, resp.StatusCode, http.StatusFound)
	same(t, followed.Load(), int32(0))
}
