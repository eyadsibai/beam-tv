package dlna

import (
	"net/url"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

// The service lookup uses these helpers on SSDP and XML received from the TV.
// Exercise its text and URL handling without resolving a name or fetching it.
func FuzzDLNAReply(f *testing.F) {
	f.Add("HTTP/1.1 200 OK\r\nLOCATION: http://192.0.2.10:1400/description.xml\r\nST: urn:schemas-upnp-org:service:AVTransport:1\r\n\r\n")
	f.Add(`<root><device><serviceList><service><serviceType>urn:schemas-upnp-org:service:AVTransport:1</serviceType><controlURL>/control</controlURL></service></serviceList></device></root>`)
	f.Add(`<GetMediaInfoResponse><CurrentURI>http://192.0.2.10/media?a=1&amp;b=2</CurrentURI></GetMediaInfoResponse>`)
	f.Add(`<GetPositionInfoResponse><TrackURI>http://[2001:db8::10]/media</TrackURI><TrackURI>second</TrackURI></GetPositionInfoResponse>`)
	f.Add("LOCATION: http://192.0.2.10@other.invalid/desc\r\n")
	f.Add("\xff\x00\n<service><controlURL>\n")
	f.Add("<A><CurrentURI>&") // retained from a fuzz run
	f.Add(strings.Repeat("x", replyLimit))
	f.Fuzz(func(t *testing.T, raw string) {
		if len(raw) > replyLimit {
			return
		}
		clean := py.DecodeIgnore([]byte(raw))
		addrs := map[string]bool{"192.0.2.10": true, "2001:db8::10": true}
		checkURL := func(candidate string) {
			if accepted := tvURL(candidate, addrs); accepted != "" {
				// fetch constructs a Go HTTP request. An accepted address
				// must still refer to the same allowlist if Go can parse it.
				if parsed, err := url.Parse(accepted); err == nil && (!addrs[strings.ToLower(parsed.Hostname())] || parsed.Scheme != "http" && parsed.Scheme != "https") {
					t.Fatal("description or control URL escaped its TV boundary")
				}
			}
		}
		if loc, ok := location(clean); ok {
			checkURL(loc)
		}
		for _, svc := range between(clean, "<service>", "</service>", false, true) {
			for _, ctrl := range between(svc, "<controlURL>", "</controlURL>", true, false) {
				if joined, err := py.Join("http://192.0.2.10/desc.xml", py.Strip(ctrl)); err == nil {
					checkURL(joined)
				}
			}
		}
		for _, field := range []string{"CurrentURI", "TrackURI"} {
			uri, found, valid := mediaURI(clean, field)
			if !valid && (uri != "" || found) || !found && uri != "" {
				t.Fatal("invalid or absent media identity retained")
			}
		}
	})
}
