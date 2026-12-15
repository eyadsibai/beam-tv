//go:build linux && (!cgo || netgo)

package caster

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// In a build without cgo, as releases are built, the C library's names (/etc/hosts, mDNS, the
// system's own resolver) come from getent: a name only it knows is judged by what it says. Through
// a proxy, one that leads home isn't fetched; one it doesn't know either is the proxy's (#325).
// CI runs this with CGO_ENABLED=0; a cgo build asks the C library itself, and never getent.
func TestAProxiedNameOnlyGetentKnows(t *testing.T) {
	named(t) // the DNS knows neither name
	dir := t.TempDir()
	log := filepath.Join(dir, "asked")
	getent := "#!/bin/sh\nfor a; do last=$a; done\necho \"$last\" >>'" + log + "'\n" +
		"case $last in nas.example) printf '192.168.1.7 STREAM nas.example\\n';; *) exit 2;; esac\n"
	if err := os.WriteFile(filepath.Join(dir, "getent"), []byte(getent), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "by proxy") }))
	defer proxy.Close()
	was := proxyOf
	proxyOf = func(*http.Request) (*url.URL, error) { return url.Parse(proxy.URL) }
	defer func() { proxyOf = was }()
	for _, c := range []struct {
		media string
		want  []string
		says  string
	}{
		{"http://nas.example/v.mp4", []string{"403"}, "leads to 192.168.1.7, on this computer or the home network"},
		{"http://gone.example/v.mp4", []string{"by proxy"}, ""},
	} {
		s, get, _ := relayServer(t, nil, Media{URL: c.media})
		if got := follow(get, s.relays[0].address("v", ".mp4")); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, %v", c.media, got, s.Refused())
		}
		if why := s.Refused(); c.says != "" && (why == nil || !strings.Contains(why.Message, c.says)) {
			t.Errorf("%s: %v", c.media, why)
		}
	}
	if asked, _ := os.ReadFile(log); !strings.Contains(string(asked), "nas.example") || !strings.Contains(string(asked), "gone.example") {
		t.Errorf("getent was asked for %q", asked)
	}
}
