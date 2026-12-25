package dlna

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestPresentationStateRejectsMixedReceiverSnapshots(t *testing.T) {
	for _, tc := range []struct{ name, state1, state2, uri1, uri2 string }{
		{"foreign starts after idle", "STOPPED", "PLAYING", "http://fixture/page", "http://fixture/page"},
		{"foreign replaces a paused page", "PAUSED_PLAYBACK", "PAUSED_PLAYBACK", "http://fixture/page", "http://fixture/foreign"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var states, uris atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, action, _ := strings.Cut(r.Header.Get("SOAPAction"), "#")
				var field, value string
				switch strings.Trim(action, "\"") {
				case "GetTransportInfo":
					field, value = "CurrentTransportState", tc.state1
					if states.Add(1) > 1 {
						value = tc.state2
					}
				case "GetMediaInfo":
					field, value = "CurrentURI", tc.uri1
					if uris.Add(1) > 1 {
						value = tc.uri2
					}
				default:
					t.Error("unexpected SOAP action")
					w.WriteHeader(500)
					return
				}
				w.Write([]byte("<Envelope><Body><" + field + ">" + value + "</" + field + "></Body></Envelope>"))
			}))
			defer server.Close()
			p := &Player{ctrl: server.URL}
			if _, _, err := p.PresentationState(context.Background()); err == nil {
				t.Fatal("mixed receiver state and identity accepted")
			}
		})
	}
}
