package dlna

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestPlayerMediaURI(t *testing.T) {
	for _, tc := range []struct {
		name, media, track string
		want               string
		actions            []string
	}{
		{"primary XML entity", "<CurrentURI>http://fixture/clip?a=1&amp;b=2</CurrentURI>", "", "http://fixture/clip?a=1&b=2", []string{"GetMediaInfo"}},
		{"missing primary", "<NrTracks>1</NrTracks>", "<TrackURI>http://fixture/track</TrackURI>", "http://fixture/track", []string{"GetMediaInfo", "GetPositionInfo"}},
		{"unsupported primary", "NOT_IMPLEMENTED", "<TrackURI>http://fixture/track</TrackURI>", "http://fixture/track", []string{"GetMediaInfo", "GetPositionInfo"}},
		{"cleared URI", "<CurrentURI></CurrentURI>", "<TrackURI>http://fixture/old</TrackURI>", "", []string{"GetMediaInfo"}},
		{"malformed XML", "<CurrentURI>http://fixture/bad", "<TrackURI>http://fixture/old</TrackURI>", "", []string{"GetMediaInfo"}},
		{"ambiguous URI", "<CurrentURI>http://fixture/one</CurrentURI><CurrentURI>http://fixture/two</CurrentURI>", "<TrackURI>http://fixture/old</TrackURI>", "", []string{"GetMediaInfo"}},
		{"no identity", "", "", "", []string{"GetMediaInfo", "GetPositionInfo"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var actions []string
			var mu sync.Mutex
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, action, _ := strings.Cut(r.Header.Get("SOAPAction"), "#")
				action = strings.Trim(action, "\"")
				mu.Lock()
				actions = append(actions, action)
				mu.Unlock()
				if action == "GetMediaInfo" && tc.media == "NOT_IMPLEMENTED" {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				reply := tc.media
				if action == "GetPositionInfo" {
					reply = tc.track
				}
				w.Write([]byte("<Envelope><Body>" + reply + "</Body></Envelope>"))
			}))
			defer server.Close()
			p := &Player{ctrl: server.URL}
			got, err := p.MediaURI(context.Background())
			if got != tc.want || (err != nil) != (tc.want == "") {
				t.Errorf("URI %q, %v; want %q", got, err, tc.want)
			}
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(actions, tc.actions) {
				t.Errorf("actions %v, want %v", actions, tc.actions)
			}
		})
	}
}
