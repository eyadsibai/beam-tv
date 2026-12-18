package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRefusalsOmitHeaders(t *testing.T) {
	_, beam := newFake(t)
	server := &Server{Beam: beam, keyNow: func() string { return "test-key-that-is-not-sent" }}
	for _, c := range []struct{ method, path, origin, absent string }{
		{"GET", "/?t=wrong", "", "Set-Cookie"},
		{"OPTIONS", "/cast", "https://example.invalid", "Access-Control-Allow-Origin"},
		{"GET", "/tvs", "https://example.invalid", "Access-Control-Allow-Origin"},
	} {
		r := httptest.NewRequest(c.method, c.path, nil)
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		w := httptest.NewRecorder()
		server.handle(w, r)
		resp := w.Result()
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s %s returned %d, want 403", c.method, c.path, resp.StatusCode)
		}
		if value, present := resp.Header[http.CanonicalHeaderKey(c.absent)]; present {
			t.Errorf("%s %s sent %s %q, want header absent", c.method, c.path, c.absent, value)
		}
	}
}
