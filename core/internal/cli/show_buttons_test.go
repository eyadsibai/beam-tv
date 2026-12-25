package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/shared/shows"
)

// Exercise the whole service/TV matrix independently of the app's
// installed state. A protocol's general launch support proves no title.
func TestShowRequestOrAppOnlyByServiceAndTV(t *testing.T) {
	cases := []struct {
		service, id string
		direct      []string
	}{
		{"Netflix", "movie:814111000001", []string{"lg", "androidtv", "roku"}},
		{"Netflix", "series:814111000001", []string{"androidtv", "roku"}},
		{"Netflix", "814111000001", []string{"androidtv"}},
		{"Disney+", "movie:8e06a8b7-d667-4e31-939d-f40a6dd78a88", []string{"roku"}},
		{"Disney+", "8e06a8b7-d667-4e31-939d-f40a6dd78a88", nil},
		{"YouTube", "dQw4w9WgXcQ", []string{"lg", "samsung", "roku", "androidtv"}},
		{"Shahid", "series-123", nil},
		{"Prime Video", "B000000001", nil},
		{"Plex", "the_film", nil},
	}
	for _, row := range cases {
		s := shows.Title{Service: row.service, ID: row.id}
		if !s.Valid() {
			t.Fatal("bad route fixture", s.Service)
		}
		for _, kind := range []string{"lg", "samsung", "roku", "androidtv"} {
			msg := whyOnlyApp(s, kind)
			if (msg == "") != slices.Contains(row.direct, kind) {
				t.Errorf("%s %s: %q", kind, s.Service, msg)
			}
			if msg != "" && (!strings.Contains(msg, s.Service) || strings.Contains(msg, row.id)) {
				t.Errorf("notice for %s: %s", kind, msg)
			}
		}
	}
}
