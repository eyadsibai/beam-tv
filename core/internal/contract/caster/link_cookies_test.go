//go:build linux || darwin

package caster

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

func TestMediaLinkCookieStaysInRelay(t *testing.T) {
	f := newMediaLinks(t)
	const cookie = "fixture-cookie-private-value"
	const raw = "unscoped-fixture-cookie"
	site, err := url.Parse(f.web.URL)
	must(t, err)
	link := f.oneLink("/media.mp4", object{
		"cookies":      "session=" + cookie + "; Domain=" + site.Hostname() + "; Path=/",
		"http_headers": object{"Cookie": "legacy=" + raw},
		// A site's title can itself contain the authentication value.
		"title": "A song " + cookie + " " + raw,
	})
	code, _, bytes := f.relay(link, "GET")
	mediaEqual(t, code, 200)
	mediaEqual(t, bytes, mediaWebBody)
	requests := f.web.requests()
	if len(requests) != 1 || requests[0].headers.Get("Cookie") != "session="+cookie {
		t.Fatal("the only upstream request didn't carry its scoped cookie")
	}
	state, err := json.Marshal(f.status())
	must(t, err)
	saved := f.saved("queue.json")
	if saved == nil {
		t.Fatal("no persisted queue to inspect")
	}
	queue, err := json.Marshal(saved)
	must(t, err)
	for _, output := range []string{string(state), string(queue), f.beamText(), strings.Join(f.conversions()[0], " ")} {
		if strings.Contains(output, cookie) || strings.Contains(output, raw) {
			t.Fatal("private cookies escaped into cast state, log or argv")
		}
	}
	for _, run := range f.toolRuns("yt-dlp") {
		if args := strings.Join(mediaArgs(t, run), " "); strings.Contains(args, cookie) || strings.Contains(args, raw) {
			t.Fatal("private cookies escaped into extractor argv")
		}
	}
}
