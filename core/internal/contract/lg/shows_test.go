//go:build linux || darwin

package lg

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestShowMovieUsesTheLGLauncherAndOnlyTheMovieID(t *testing.T) {
	h := newTV(t)
	h.input("https://www.netflix.com/title/81411100?trackId=marker#private\n").Beam("shows", "add", "movie", "--kind", "movie").Want(0, "saved movie\n", "")
	h.Beam("-t", "living", "show", "movie").Want(0, "Asked Netflix to open it.\n", "")
	got := h.state().Launches
	if len(got) != 1 || got[0].ID != "netflix" || got[0].ContentID == "" || got[0].Params["contentId"] != got[0].ContentID || got[0].Params["contentId"] != "m=http%3A%2F%2Fapi.netflix.com%2Fcatalog%2Ftitles%2Fmovies%2F81411100&source_type=4" {
		t.Fatalf("wrong launcher payload: %+v", got)
	}
	if !strings.Contains(h.Beam("apps", "--json").Out, "movie") {
		t.Fatal("saved show missing beside favourite apps")
	}
}
func TestShowAppOnlyMakesOneLaunchAndSaysWhy(t *testing.T) {
	h := newTV(t)
	h.input("https://watch.plex.tv/movie/example\n").Beam("shows", "add", "example").Want(0, "saved example\n", "")
	h.Beam("show", "example").Want(0, "Opening Plex. It can't open a show from outside.\n", "")
	if l := h.state().Launches; len(l) != 1 || l[0].ID != "cdp-30" || len(l[0].Params) != 0 {
		t.Fatalf("expected just Plex, got %+v", l)
	}
}

func TestShowSceneChecksNamesBeforeRunningAnything(t *testing.T) {
	h := newTV(t)
	h.scene("evening", "app Netflix\nshow unknown_show\n")
	r := h.Home.Beam("evening")
	if r.Code == 0 || !strings.Contains(r.Err, "no such saved show") || len(h.state().Launches) != 0 {
		t.Fatalf("missing reference was not caught before opening Netflix: %+v", r)
	}
	h.input("https://watch.plex.tv/movie/example\n").Beam("shows", "add", "example").Want(0, "saved example\n", "")
	h.scene("family", "show example\n")
	h.Home.Beam("family").Want(0, "> beam show example\nOpening Plex. It can't open a show from outside.\n", "")
}

func TestShowUsesTheAppsStartupVolume(t *testing.T) {
	h := newTV(t)
	h.appendConfig(tvCaps + "\napp_startup={netflix=20}")
	h.sim.Set(to{"volume": 10})
	h.input("https://www.netflix.com/title/814111000001\n").Beam("shows", "add", "movie", "--kind", "movie").Want(0, "saved movie\n", "")
	h.Beam("show", "movie").Want(0, "Asked Netflix to open it.\n", "")
	h.wantVolume(20, false)
}

func TestShowButtonsContainOnlyTheSavedNameServiceAndAppFallback(t *testing.T) {
	h := newTV(t)
	h.input("https://www.netflix.com/title/814111000001?trackId=private\n").Beam("shows", "add", "family", "--kind", "movie").Want(0, "saved family\n", "")
	h.input("https://watch.plex.tv/show/never_export_this_slug\n").Beam("shows", "add", "news").Want(0, "saved news\n", "")
	for _, args := range [][]string{{"apps", "--json"}, {"status", "--json", "--remote-controls"}} {
		r := h.Beam(args...)
		var page struct {
			Shows []map[string]any `json:"shows"`
		}
		if r.Code != 0 || json.Unmarshal([]byte(r.Out), &page) != nil || !reflect.DeepEqual(page.Shows, []map[string]any{{"name": "family", "service": "Netflix", "app_only": false}, {"name": "news", "service": "Plex", "app_only": true}}) || strings.Contains(r.Out, "814111000001") || strings.Contains(r.Out, "never_export_this_slug") || strings.Contains(r.Out, "private") {
			t.Errorf("wrong show buttons for %v: %+v", args, page.Shows)
		}
	}
}
