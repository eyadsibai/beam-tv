//go:build linux && (!cgo || netgo)

package caster

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// The release build checks the proxy destination with getent when Go's DNS has no answer.
func TestProxyDNSWithGetent(t *testing.T) {
	named(t) // the local DNS fixture has no entry for media.getent.invalid
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	getent := `#!/bin/sh
if [ "$1" = ahosts ] && [ "$2" = -- ] && [ "$3" = media.getent.invalid ]; then
    printf '127.0.0.7 STREAM media.getent.invalid\n'
    exit 0
fi
exit 2
`
	if err := os.WriteFile(filepath.Join(bin, "getent"), []byte(getent), 0o700); err != nil {
		t.Fatal(err)
	}
	var asked atomic.Bool
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Store(true)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()
	oldProxy := proxyOf
	proxyOf = func(*http.Request) (*url.URL, error) { return url.Parse(proxy.URL) }
	t.Cleanup(func() { proxyOf = oldProxy })

	s, _, _ := relayServer(t, nil, Media{URL: "http://media.getent.invalid/v"})
	why := s.relays[0].look(t.Context())
	if why == nil || !strings.Contains(why.Message, "127.0.0.7") {
		t.Errorf("expected a refusal for the address returned by getent, got %v", why)
	}
	if asked.Load() {
		t.Error("the proxy received a request for the refused media")
	}
}
