package dlna

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// What Why says of a command that went wrong can go in a log: no address, and none of the TV's own
// words, which may hold a link.
func TestWhyHasNoAddress(t *testing.T) {
	answer := http.HandlerFunc(nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { answer(w, r) }))
	defer srv.Close()
	fault := func(body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500); io.WriteString(w, body) }
	}
	why := func(wait time.Duration) string {
		return Why((&Player{srv.URL}).Play(context.Background(), wait))
	}
	for _, tc := range []struct{ name, body, want string }{
		{"a fault", "<UPnPError><errorCode>701</errorCode><errorDescription>http://192.0.2.7/file/secret</errorDescription></UPnPError>", "HTTP 500, UPnP error 701"},
		{"a page", "no http://192.0.2.7/file/secret", "HTTP 500"},
		{"an odd code", "<errorCode>http://192.0.2.7</errorCode>", "HTTP 500"},
	} {
		if answer = fault(tc.body); why(5*time.Second) != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, why(5*time.Second), tc.want)
		}
	}
	held := make(chan struct{})
	answer = func(http.ResponseWriter, *http.Request) { <-held }
	if got := why(100 * time.Millisecond); got != "no answer" {
		t.Errorf("held: %q", got)
	}
	close(held)
	answer = func(w http.ResponseWriter, _ *http.Request) { panic(http.ErrAbortHandler) }
	if got := why(5 * time.Second); got != "the TV hung up" {
		t.Errorf("hung up: %q", got)
	}
	host := strings.TrimPrefix(srv.URL, "http://")
	srv.Close()
	if got := why(5 * time.Second); !strings.Contains(strings.ToLower(got), "refused") || strings.Contains(got, host) || strings.Contains(got, "127.0.0.1") {
		t.Errorf("gone: %q", got)
	}
}
