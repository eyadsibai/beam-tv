//go:build linux || darwin

package roku

import "testing"

func TestShowUsesOnlyTheDeclaredRokuType(t *testing.T) {
	h := newTV(t)
	const movie = "8e06a8b7-d667-4e31-939d-f40a6dd78a88"
	h.set(map[string]any{"apps": []map[string]string{{"id": "12", "name": "Netflix"}, {"id": "291097", "name": "Disney Plus"}}})
	for _, tc := range []struct{ label, service, id, kind, link string }{
		{"family", "12", "81411100", "series", "https://www.netflix.com/title/81411100"},
		{"film", "291097", movie, "movie", "https://www.disneyplus.com/video/" + movie},
		{"episode", "12", "80017467", "episode", "https://www.netflix.com/watch/80017467"},
	} {
		h.Input(tc.link+"?account=marker\n").Run("rimokon", "shows", "add", tc.label, "--kind", tc.kind).Want(0, "saved "+tc.label+"\n", "")
		h.Run("rimokon", "show", tc.label).WantMatch(0, "Asked .* to open it.\n", "")
		sent := h.sim.State().Launches
		if len(sent) == 0 {
			t.Fatal("not sent")
		}
		a := sent[len(sent)-1]
		if a.ID != tc.service || len(a.Params) != 2 || a.Params.Get("mediaType") != tc.kind || a.Params.Get("contentId") != tc.id {
			t.Fatalf("unexpected launch: %v", a)
		}
	}
}

func TestShowWithoutAKindDoesNotGuessOnRoku(t *testing.T) {
	h := newTV(t)
	h.set(map[string]any{"apps": []map[string]string{{"id": "12", "name": "Netflix"}}})
	h.Input("https://www.netflix.com/title/814111000001\n").Run("rimokon", "shows", "add", "film").Want(0, "saved film\n", "")
	h.Run("rimokon", "show", "film").Want(0, "Opening Netflix. This TV can't open one show from outside.\n", "")
	if sent := h.sim.State().Launches; len(sent) != 1 || sent[0].ID != "12" || len(sent[0].Params) != 0 {
		t.Fatalf("guessing the title type: %v", sent)
	}
}
