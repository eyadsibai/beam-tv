//go:build linux || darwin

package library

import (
	"crypto/sha1"
	"fmt"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func wantQuery(t *testing.T, what string, got url.Values, want map[string]string) {
	t.Helper()
	values := make(url.Values, len(want))
	for k, v := range want {
		values.Set(k, v)
	}
	wantEqual(t, what, got, values)
}

func (l *libraries) wantIDs(want []string, args ...string) {
	l.t.Helper()
	wantEqual(l.t, strings.Join(args, " "), l.ids(args...), want)
}

func TestBrowse_ARow(t *testing.T) {
	l := newLibraries(t)
	l.putOnly("jf")
	thumb := l.h.Path("cache", "beam", "thumbs", fmt.Sprintf("lib-%x.jpg", sha1.Sum([]byte("jellyfin\x00"+l.jf.URL+"\x00m1\x00tag1"))))
	stream := l.jf.URL + "/Videos/m1/stream.mkv?static=true&mediaSourceId=srcm1"
	// The full row (including its key order, spaces and nulls) is consumed by the caster and web UI.
	l.beam(l.h, "recent", "--json", "--limit", "1").Want(0, fmt.Sprintf(`[{"id": "jf:m1", "src": "library:jf:m1", "library": "jf", "server": "jellyfin", "type": "movie", "title": "Arrival", "year": 2016, "show": "", "season": null, "episode": null, "duration": 6960, "subtitles": true, "stream": %q, "thumb": %q, "added": 1714566896, "position": 600}]`+"\n", stream, thumb), "")
	wantEqual(t, "thumbnail bytes", l.read(thumb), string(jpeg))
	requests := l.jf.requests()
	if len(requests) != 2 {
		t.Fatalf("listing and picture made %d requests, want 2", len(requests))
	}
	wantEqual(t, "listing path", requests[0].Path, "/Items")
	wantQuery(t, "listing query", requests[0].Query, map[string]string{
		"Recursive": "true", "IncludeItemTypes": "Movie,Episode,Video,MusicVideo", "Fields": "MediaSources,ProductionYear,ParentId,DateCreated", "EnableImageTypes": "Primary,Thumb", "ImageTypeLimit": "1", "userId": "u1", "SortBy": "DateCreated,SortName", "SortOrder": "Descending", "IsFolder": "false", "Limit": "1",
	})
	wantEqual(t, "picture path", requests[1].Path, "/Items/m1/Images/Primary")
	wantQuery(t, "picture query", requests[1].Query, map[string]string{"maxWidth": "320", "tag": "tag1"})
}

func TestBrowse_PlexsRows(t *testing.T) {
	l := newLibraries(t)
	l.putOnly("px")
	var selected []object
	for _, row := range l.rows(l.h, "recent") {
		if row["id"] == "px:100" || row["id"] == "px:31" {
			selected = append(selected, row)
		}
	}
	if len(selected) != 2 || selected[0]["id"] != "px:31" || selected[1]["id"] != "px:100" {
		t.Fatal("Plex listing did not return the episode followed by the movie")
	}
	bear, dune := selected[0], selected[1]
	thumb, ok := dune["thumb"].(string)
	if !ok {
		t.Fatal("Plex movie thumbnail is absent")
	}
	wantEqual(t, "movie thumbnail name", filepath.Base(thumb), fmt.Sprintf("lib-%x.jpg", sha1.Sum([]byte("plex\x00"+l.px.URL+"\x00/library/metadata/100/thumb/165"))))
	wantEqual(t, "movie thumbnail bytes", l.read(thumb), string(jpeg))
	dune["thumb"] = ""
	wantEqual(t, "movie row", dune, object{"id": "px:100", "src": "library:px:100", "library": "px", "server": "plex", "type": "movie", "title": "Dune", "year": float64(2021), "show": "", "season": nil, "episode": nil, "duration": float64(9300), "subtitles": false, "stream": l.px.URL + "/library/parts/77/16/file.mkv", "thumb": "", "added": float64(1714566000), "position": float64(120)})
	for _, key := range []string{"type", "show", "season", "episode", "year", "thumb", "subtitles", "position"} {
		if _, ok := bear[key]; !ok {
			t.Errorf("episode row omitted %s", key)
		}
	}
	wantEqual(t, "episode row", []any{bear["type"], bear["show"], bear["season"], bear["episode"], bear["year"], bear["thumb"], bear["subtitles"], bear["position"]}, []any{"episode", "The Bear", float64(2), float64(1), nil, "", false, float64(0)})
	var sections []asked
	for _, a := range l.px.requests() {
		if strings.HasSuffix(a.Path, "/all") {
			sections = append(sections, a)
		}
	}
	if len(sections) != 2 {
		t.Fatalf("requested %d sections, want 2", len(sections))
	}
	for i, kind := range []string{"1", "4"} {
		wantEqual(t, "section path", sections[i].Path, fmt.Sprintf("/library/sections/%d/all", i+1))
		wantQuery(t, "section query", sections[i].Query, map[string]string{"type": kind, "sort": "addedAt:desc", "X-Plex-Container-Start": "0", "X-Plex-Container-Size": "50"})
	}
	wantQuery(t, "Plex picture query", l.px.last(t, "/photo/:/transcode").Query, map[string]string{"width": "320", "height": "180", "minSize": "1", "upscale": "1", "url": "/library/metadata/100/thumb/165"})
}

func TestBrowse_RecentIsNewestFirstAcrossLibraries(t *testing.T) {
	l := newLibraries(t)
	l.put()
	every := []string{"px:32", "px:31", "jf:m1", "px:100", "jf:e3"}
	l.wantIDs(every, "recent")
	l.wantIDs(every[:2], "recent", "--limit", "2")
	l.wantIDs([]string{"px:32", "px:31", "px:100"}, "recent", "--library", "px")
	l.px.clearRequests()
	l.wantIDs([]string{"px:32", "px:31"}, "recent", "--library", "px", "--limit", "2")
	for _, section := range []string{"/library/sections/1/all", "/library/sections/2/all"} {
		wantEqual(t, "Plex's page for --limit 2", l.px.last(t, section).Query.Get("X-Plex-Container-Size"), "2")
	}
	l.beam(l.h, "recent").Want(0, "px:32                    The Bear · S2E2 · Chapter 2  (30 min)\n"+
		"px:31                    The Bear · S2E1 · Chapter 1  (30 min)\n"+
		"jf:m1                    Arrival (2016)  (116 min)\n"+
		"px:100                   Dune (2021)  (155 min)\n"+
		"jf:e3                    Severance · S1E3 · Episode 3  (50 min)\n", "")
}

func TestBrowse_SearchJellyfin(t *testing.T) {
	l := newLibraries(t)
	l.putOnly("jf")
	l.wantIDs([]string{"jf:m1", "jf:e1", "jf:e2", "jf:e3"}, "search", "zanzibar", "two")
	var asks []asked
	for _, a := range l.jf.requests() {
		if a.Path == "/Items" {
			asks = append(asks, a)
		}
	}
	if len(asks) != 2 {
		t.Fatalf("search made %d listing requests, want 2", len(asks))
	}
	common := func() map[string]string {
		return map[string]string{"Recursive": "true", "Fields": "MediaSources,ProductionYear,ParentId,DateCreated", "EnableImageTypes": "Primary,Thumb", "ImageTypeLimit": "1", "userId": "u1", "Limit": "50"}
	}
	found := common()
	found["searchTerm"], found["IncludeItemTypes"] = "zanzibar two", "Movie,Episode,Video,MusicVideo,Series"
	wantQuery(t, "search query", asks[0].Query, found)
	show := common()
	show["ParentId"], show["IncludeItemTypes"], show["SortBy"] = "series1", "Episode", "ParentIndexNumber,IndexNumber,SortName"
	wantQuery(t, "show query", asks[1].Query, show)
	l.wantIDs([]string{"jf:m1", "jf:e1"}, "search", "--limit", "2", "zanzibar")
}

func TestBrowse_SearchLiteralHelpFlag(t *testing.T) {
	l := newLibraries(t)
	l.putOnly("jf")
	l.beam(l.h, "search", "--", "--help").WantMatch(0, `(?s).*jf:m1.*`, "")
	for _, ask := range l.jf.requests() {
		if ask.Path == "/Items" && ask.Query.Get("searchTerm") == "--help" {
			return
		}
	}
	t.Fatal("the library didn't receive the literal help flag as its search term")
}

func TestBrowse_SearchPlex(t *testing.T) {
	l := newLibraries(t)
	l.putOnly("px")
	l.wantIDs([]string{"px:100", "px:31", "px:32"}, "search", "zanzibar")
	wantQuery(t, "Plex search query", l.px.last(t, "/hubs/search").Query, map[string]string{"query": "zanzibar", "limit": "50", "includeCollections": "0"})
	wantQuery(t, "Plex show query", l.px.last(t, "/library/metadata/10/allLeaves").Query, map[string]string{"X-Plex-Container-Start": "0", "X-Plex-Container-Size": "50"})
	l.px.clearRequests()
	l.wantIDs([]string{"px:100", "px:31"}, "search", "--limit", "2", "zanzibar")
	wantEqual(t, "Plex search limit for --limit 2", l.px.last(t, "/hubs/search").Query.Get("limit"), "2")
	wantEqual(t, "Plex show page for --limit 2", l.px.last(t, "/library/metadata/10/allLeaves").Query.Get("X-Plex-Container-Size"), "2")
	l.px.say("/hubs/search", plexContainer("Hub",
		object{"type": "show", "Directory": []object{{"type": "show", "key": "/library/metadata/10/children"}}},
		object{"type": "season", "Metadata": []object{{"type": "season", "ratingKey": "20"}}},
		object{"type": "show", "Metadata": []object{{"type": "show", "ratingKey": "x", "key": "/elsewhere"}}},
	))
	l.wantIDs([]string{"px:31", "px:32", "px:33"}, "search", "zanzibar")
}

func TestBrowse_SearchOpensFiveShowsAtMost(t *testing.T) {
	l := newLibraries(t)
	l.put()
	var found, pxFound []object
	jfEpisodes := map[string][]object{}
	var jfWant, pxWant []string
	for i := range 7 {
		n := strconv.Itoa(i)
		found = append(found, object{"Id": "s" + n, "Type": "Series"})
		jfEpisodes["s"+n] = []object{episode("e"+n, i)}
		pxFound = append(pxFound, object{"ratingKey": n, "type": "show"})
		l.px.say("/library/metadata/"+n+"/allLeaves", plexContainer("Metadata", plexEpisode("5"+n, i)))
		if i < 5 {
			jfWant = append(jfWant, "jf:e"+n)
			pxWant = append(pxWant, "px:5"+n)
		}
	}
	l.jf.say("/Items", reply{body: func(a asked) any {
		if a.Query.Has("searchTerm") {
			return itemBody(a, found)
		}
		if a.Query.Has("ParentId") {
			return itemBody(a, jfEpisodes[a.Query.Get("ParentId")])
		}
		return itemBody(a, []object{movie("m1"), episode("e3", 3)})
	}})
	l.wantIDs(jfWant, "search", "zanzibar", "--library", "jf")
	l.px.say("/hubs/search", plexContainer("Hub", object{"type": "show", "Metadata": pxFound}))
	l.wantIDs(pxWant, "search", "zanzibar", "--library", "px")
}

func TestBrowse_SearchEveryLibraryInTheConfigsOrder(t *testing.T) {
	l := newLibraries(t)
	l.put()
	l.wantIDs([]string{"jf:m1", "jf:e1", "jf:e2", "jf:e3", "px:100", "px:31", "px:32"}, "search", "zanzibar")
	l.wantIDs([]string{"jf:m1", "jf:e1", "px:100", "px:31"}, "search", "zanzibar", "--limit", "2")
}

func TestBrowse_TheLimitCountsAnEpisodeOnce(t *testing.T) {
	l := newLibraries(t)
	l.putOnly("jf")
	l.jf.say("/Items", reply{body: func(a asked) any {
		if a.Query.Has("searchTerm") {
			return itemBody(a, []object{episode("e1", 1), {"Id": "series1", "Name": "Severance", "Type": "Series"}})
		}
		if a.Query.Get("ParentId") == "series1" {
			return itemBody(a, []object{episode("e1", 1), episode("e2", 2), episode("e3", 3)})
		}
		if a.Query.Has("ParentId") {
			return itemBody(a, nil)
		}
		return itemBody(a, []object{movie("m1"), episode("e3", 3)})
	}})
	l.wantIDs([]string{"jf:e1", "jf:e2"}, "search", "--limit", "2", "zanzibar")
}

func TestBrowse_RecentOfOneLibraryIsInItsServersOrder(t *testing.T) {
	l := newLibraries(t)
	l.put()
	l.jf.items(episode("e3", 3), movie("m1"))
	l.wantIDs([]string{"jf:e3", "jf:m1"}, "recent", "--library", "jf")
}

func TestBrowse_Season0AndOtherAlphabets(t *testing.T) {
	l := newLibraries(t)
	l.putOnly("jf")
	item := episode("e1", 1)
	item["SeriesName"], item["ParentIndexNumber"], item["Name"] = "Les Aventuriers d’été", 0, "映画"
	l.jf.items(item)
	l.beam(l.h, "recent", "--json").WantMatch(0, `.*Les Aventuriers d’été.*映画.*\n|.*映画.*Les Aventuriers d’été.*\n`, "")
	l.beam(l.h, "recent").Want(0, "jf:e1                    Les Aventuriers d’été · S0E1 · 映画  (50 min)\n", "")
}

func TestBrowse_TheQuery(t *testing.T) {
	l := newLibraries(t)
	l.putOnly("jf")
	l.jf.items()
	for _, c := range []struct {
		args         []string
		typed, query string
	}{
		{[]string{"a", "b  c"}, "", "a b  c"},
		{[]string{"-30-"}, "", "-30-"},
		{[]string{"--", "--json", "--limit"}, "", "--json --limit"},
		{[]string{"--", "rock & roll ü/%"}, "", "rock & roll ü/%"},
		{[]string{"--stdin"}, " dune 2 \nmore\n", "dune 2"},
	} {
		l.beam(l.h.Input(c.typed), append([]string{"search"}, c.args...)...).Want(0, "nothing found\n", "")
		wantEqual(t, "search term", l.jf.last(t, "/Items").Query.Get("searchTerm"), c.query)
	}
}

func TestBrowse_Positions(t *testing.T) {
	l := newLibraries(t)
	l.putOnly("jf")
	at := func(remembered any, seconds int) any {
		item := movie("m1")
		item["UserData"] = object{"PlaybackPositionTicks": int64(seconds) * 1e7}
		l.jf.items(item)
		l.writeJSON(l.positionsPath(), remembered)
		rows := l.rows(l.h, "recent")
		if len(rows) != 1 {
			t.Fatalf("got %d rows, want 1", len(rows))
		}
		return rows[0]["position"]
	}
	const item = "library:jf:m1"
	for _, c := range []struct {
		remembered any
		want       float64
	}{
		{object{item: object{"pos": 1234, "dur": 6960}}, 1234}, {object{item: object{"pos": 1234.5, "dur": 0}}, 1234},
		{object{item: object{"pos": 1234, "dur": 6960, "server": "jf-1"}}, 1234}, {object{item: object{"pos": 1234, "dur": 6960, "server": "another"}}, 600},
		{object{item: object{"pos": 0, "dur": 6960, "server": "jf-1", "watched": true}}, 0},
		{object{item: object{"pos": 29, "dur": 6960}}, 0}, {object{item: object{"pos": 6901, "dur": 6960}}, 0},
		{object{}, 600}, {object{item: 5}, 600}, {object{item: object{"pos": "x"}}, 600}, {[]string{item}, 600},
	} {
		wantEqual(t, fmt.Sprintf("remembered %v", c.remembered), at(c.remembered, 600), c.want)
	}
	for _, c := range []struct {
		seconds int
		want    float64
	}{{29, 0}, {30, 30}, {6899, 6899}, {6900, 0}} {
		wantEqual(t, fmt.Sprintf("server position %d", c.seconds), at(object{}, c.seconds), c.want)
	}
}

func TestBrowse_WhatsRefused(t *testing.T) {
	l := newLibraries(t)
	l.beam(l.h, "search", "x").Want(1, "", noneSetUp)
	l.beam(l.h, "recent").Want(1, "", noneSetUp)
	l.beam(l.h, "search").Want(1, "", searchUsage)
	l.put()
	for _, c := range []struct {
		args   []string
		stderr string
	}{
		{[]string{"search"}, searchUsage}, {[]string{"search", " "}, searchUsage}, {[]string{"search", "--stdin", "x"}, searchUsage},
		{[]string{"search", "--wide", "x"}, "beam: unknown option '--wide' (rimokon library --help)\n"},
		{[]string{"search", "x", "--library"}, "beam: unknown option '--library' (rimokon library --help)\n"},
		{[]string{"recent", "--stdin"}, "beam: unknown option '--stdin' (rimokon library --help)\n"},
		{[]string{"recent", "--limit", "few"}, "beam: --limit takes a number\n"},
		{[]string{"recent", "--library", "tv"}, "beam: no library called 'tv' (known: jf, px)\n"},
	} {
		l.beam(l.h.Input("y\n"), c.args...).Want(1, "", c.stderr)
	}
	l.beam(l.h.Input(""), "search", "--stdin").Want(1, "", "beam: nothing came on stdin\n")
	l.beam(l.h.Input("\xff\n"), "search", "--stdin").Want(1, "", "beam: what came on stdin isn't UTF-8 text\n")
	if len(l.jf.paths())+len(l.px.paths()) != 0 {
		t.Error("invalid arguments reached a server")
	}
}

func TestBrowse_TheLimitsLimits(t *testing.T) {
	l := newLibraries(t)
	l.putOnly("jf")
	for _, c := range [][2]string{{"0", "1"}, {"-5", "1"}, {"7", "7"}, {"5000", "200"}} {
		l.ids("recent", "--limit", c[0])
		wantEqual(t, "limit sent for "+c[0], l.jf.last(t, "/Items").Query.Get("Limit"), c[1])
	}
}

func TestBrowse_AnItemWithNextToNothing(t *testing.T) {
	l := newLibraries(t)
	l.put()
	l.jf.items(object{"Id": "b1"})
	l.px.say("/library/sections", plexContainer("Directory", object{"key": "1", "type": "movie"}))
	l.px.say("/library/sections/1/all", plexContainer("Metadata", object{"ratingKey": "7", "type": "clip"}))
	bare := object{"type": "video", "title": "", "year": nil, "show": "", "season": nil, "episode": nil, "duration": float64(0), "subtitles": false, "thumb": "", "added": float64(0), "position": float64(0)}
	rows := l.rows(l.h, "recent")
	var fields []object
	var streams []string
	for _, row := range rows {
		got := object{}
		for k := range bare {
			if value, ok := row[k]; ok {
				got[k] = value
			}
		}
		fields = append(fields, got)
		if stream, ok := row["stream"].(string); ok {
			streams = append(streams, stream)
		} else {
			t.Error("bare row omitted stream")
		}
	}
	wantEqual(t, "bare row fields", fields, []object{bare, bare})
	wantEqual(t, "bare streams", streams, []string{l.jf.URL + "/Videos/b1/stream?static=true", ""})
}
