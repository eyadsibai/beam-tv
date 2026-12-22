package sonos

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTrackEventRequiresPrivateCallbackIdentity(t *testing.T) {
	peer := net.ParseIP("127.0.0.1")
	path := "/private"
	for _, tc := range []struct {
		name, remote, target, method, nt, nts, seq, sid string
		want                                            int
	}{
		{"valid", "127.0.0.1:1", path, "NOTIFY", "upnp:event", "upnp:propchange", "0", "uuid:fixture", http.StatusBadRequest},
		{"peer", "127.0.0.2:1", path, "NOTIFY", "upnp:event", "upnp:propchange", "0", "uuid:fixture", http.StatusPreconditionFailed},
		{"path", "127.0.0.1:1", "/wrong", "NOTIFY", "upnp:event", "upnp:propchange", "0", "uuid:fixture", http.StatusPreconditionFailed},
		{"method", "127.0.0.1:1", path, "POST", "upnp:event", "upnp:propchange", "0", "uuid:fixture", http.StatusPreconditionFailed},
		{"nt", "127.0.0.1:1", path, "NOTIFY", "invalid", "upnp:propchange", "0", "uuid:fixture", http.StatusPreconditionFailed},
		{"nts", "127.0.0.1:1", path, "NOTIFY", "upnp:event", "invalid", "0", "uuid:fixture", http.StatusPreconditionFailed},
		{"sequence", "127.0.0.1:1", path, "NOTIFY", "upnp:event", "upnp:propchange", "1", "uuid:fixture", http.StatusPreconditionFailed},
		{"sid", "127.0.0.1:1", path, "NOTIFY", "upnp:event", "upnp:propchange", "0", "invalid", http.StatusPreconditionFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.target, strings.NewReader("malformed XML"))
			req.RemoteAddr = tc.remote
			req.Header.Set("NT", tc.nt)
			req.Header.Set("NTS", tc.nts)
			req.Header.Set("SEQ", tc.seq)
			req.Header.Set("SID", tc.sid)
			rec := httptest.NewRecorder()
			events := make(chan trackEvent, 1)
			receiveTrackEvent(rec, req, peer, path, events)
			if rec.Code != tc.want || len(events) != 0 {
				t.Fatalf("callback status = %d and %d events, want %d and none", rec.Code, len(events), tc.want)
			}
		})
	}
}
