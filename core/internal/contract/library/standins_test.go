//go:build linux || darwin

package library

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// A Jellyfin server and a Plex server on 127.0.0.1, as tests/contract/library_stub.py has them:
// the parts of each one's HTTP API that Beam uses, in the shapes they answer in. Each keeps what
// it was asked. The token a request carries is checked as the real ones do: without it, 401.
// (#351 moves the rest of that suite here.)

const (
	token    = "tok-3f9a1c0d5e7b4a2f"
	user     = "alice"
	password = "pw-correct-horse"
)

var jpeg = []byte("\xff\xd8\xff\xe0 a picture")

// asked is one request.
type asked struct {
	Method, Path string
	Query        url.Values
	Header       http.Header
	Body         []byte
}

type object = map[string]any

// server answers each request with answer's status and JSON (or bytes, as they are).
type server struct {
	URL          string
	mu           sync.Mutex
	asked        []asked
	answer       func(a asked) (int, any)
	beforeAnswer func(a asked)
	beforeReply  func(a asked)
}

func newServer(t *testing.T, answer func(a asked) (int, any)) *server {
	s := &server{answer: answer}
	ts := httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(ts.Close)
	s.URL = ts.URL
	return s
}

func (s *server) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	a := asked{Method: r.Method, Path: r.URL.Path, Query: r.URL.Query(), Header: r.Header.Clone(), Body: body}
	s.mu.Lock()
	s.asked = append(s.asked, a)
	beforeAnswer := s.beforeAnswer
	beforeReply := s.beforeReply
	s.mu.Unlock()
	if beforeAnswer != nil {
		beforeAnswer(a)
	}
	status, obj := s.answer(a)
	if beforeReply != nil {
		beforeReply(a)
	}
	data, ok := obj.([]byte)
	if !ok {
		data, _ = json.Marshal(obj)
	}
	kind := "application/json"
	if bytes.Equal(data, jpeg) {
		kind = "image/jpeg"
	} else if bytes.HasPrefix(data, []byte("<?xml")) {
		kind = "application/xml"
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(status)
	w.Write(data)
}

// paths are the paths asked for, in order.
func (s *server) paths() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, a := range s.asked {
		out = append(out, a.Path)
	}
	return out
}

func limit(items []object, n string) []object {
	if i, err := strconv.Atoi(n); err == nil && i < len(items) {
		return items[:i]
	}
	return items
}

func movie(id string) object {
	return object{"Id": id, "Name": "Arrival", "Type": "Movie", "ProductionYear": 2016, "RunTimeTicks": int64(6960) * 1e7,
		"DateCreated": "2024-05-01T12:34:56.1234567Z", "ImageTags": object{"Primary": "tag1"},
		"UserData": object{"PlaybackPositionTicks": int64(600) * 1e7},
		"MediaSources": []object{{"Id": "src" + id, "Container": "mkv", "MediaStreams": []object{
			{"Type": "Video", "Codec": "h264", "Index": 0},
			{"Type": "Audio", "Codec": "aac", "Index": 1},
			{"Type": "Subtitle", "Codec": "subrip", "Index": 2, "IsTextSubtitleStream": true}}}}}
}

func episode(id string, n int) object {
	return object{"Id": id, "Name": "Episode " + strconv.Itoa(n), "Type": "Episode", "SeriesName": "Severance",
		"ParentIndexNumber": 1, "IndexNumber": n, "SeasonId": "season1", "RunTimeTicks": int64(3000) * 1e7,
		"ImageTags": object{}, "MediaSources": []object{{"Id": "src" + id, "Container": "mp4", "MediaStreams": []object{}}}}
}

// jellyfin signs alice in. Its libraries: recent, and what any search finds (the movie, the
// show, and one of its episodes by its own name too); the show's episodes by its id.
func jellyfin(t *testing.T) *server {
	content := jellyfinContent()
	return newServer(t, func(a asked) (int, any) {
		if a.Path == "/Users/AuthenticateByName" {
			if !jellyfinPassword(a) {
				return 401, object{}
			}
			return 200, object{"AccessToken": token, "User": object{"Id": "u1", "Name": "Alice"}}
		}
		if !strings.Contains(a.Header.Get("Authorization"), `Token="`+token+`"`) {
			return 401, object{}
		}
		return content(a)
	})
}

func jellyfinPassword(a asked) bool {
	var who object
	return a.Method == http.MethodPost && json.Unmarshal(a.Body, &who) == nil &&
		who["Username"] == user && who["Pw"] == password && len(who) == 2
}

func jellyfinContent() func(asked) (int, any) {
	recent := []object{movie("m1"), episode("e3", 3)}
	found := []object{movie("m1"), {"Id": "series1", "Name": "Severance", "Type": "Series"}, episode("e2", 2)}
	episodes := map[string][]object{"series1": {episode("e1", 1), episode("e2", 2), episode("e3", 3)}}
	return func(a asked) (int, any) {
		switch {
		case a.Path == "/System/Info":
			return 200, object{"ServerName": "Home", "Id": "jf-1"}
		case a.Path == "/Users":
			return 200, []object{{"Name": "Bob", "Id": "u2"}, {"Name": "Alice", "Id": "u1"}}
		case a.Path == "/Sessions/Logout" && a.Method == http.MethodPost:
			return 204, []byte{}
		case a.Path == "/Items":
			items := recent
			if a.Query.Has("searchTerm") {
				items = found
			} else if a.Query.Has("ParentId") {
				items = episodes[a.Query.Get("ParentId")]
			}
			return 200, object{"Items": limit(items, cmpOr(a.Query.Get("Limit"), "100"))}
		case strings.HasPrefix(a.Path, "/Items/") && strings.HasSuffix(a.Path, "/Images/Primary"):
			return 200, jpeg
		}
		return 404, object{}
	}
}

func plexMovie(part object) object {
	p := object{"key": "/library/parts/77/16/file.mkv"}
	for k, v := range part {
		p[k] = v
	}
	return object{"ratingKey": "100", "type": "movie", "title": "Dune", "year": 2021, "duration": 9300000,
		"viewOffset": 120000, "thumb": "/library/metadata/100/thumb/165", "addedAt": 1714566000,
		"Media": []object{{"container": "mkv", "Part": []object{p}}}}
}

func plexEpisode(key string, n int) object {
	return object{"ratingKey": key, "type": "episode", "title": "Chapter " + strconv.Itoa(n), "grandparentTitle": "The Bear",
		"parentIndex": 2, "index": n, "parentRatingKey": "20", "duration": 1800000, "addedAt": 1714570000 + n,
		"Media": []object{{"container": "avi", "Part": []object{{"key": "/library/parts/" + key + "/1/file.avi"}}}}}
}

// plex answers XML to a request that doesn't ask for JSON.
func plex(t *testing.T) *server {
	sections := []object{{"key": "1", "type": "movie"}, {"key": "2", "type": "show"}, {"key": "3", "type": "artist"}}
	hubs := []object{{"type": "movie", "Metadata": []object{plexMovie(nil)}},
		{"type": "show", "Metadata": []object{{"ratingKey": "10", "type": "show", "title": "The Bear"}}},
		{"type": "artist", "Metadata": []object{{"ratingKey": "9", "type": "artist", "title": "Bear"}}}}
	metadata := map[string][]object{
		"/library/sections/1/all": {plexMovie(nil)},
		"/library/sections/2/all": {plexEpisode("32", 2), plexEpisode("31", 1)},
		// An item by itself has its file's streams; a listing hasn't
		"/library/metadata/100":          {plexMovie(object{"Stream": []object{{"streamType": 3, "codec": "srt"}}})},
		"/library/metadata/10/allLeaves": {plexEpisode("31", 1), plexEpisode("32", 2)},
		"/library/metadata/20/children":  {plexEpisode("32", 2), plexEpisode("33", 3)},
	}
	return newServer(t, func(a asked) (int, any) {
		if a.Header.Get("X-Plex-Token") != token {
			return 401, []byte("<html>Unauthorized</html>")
		}
		if a.Path == "/photo/:/transcode" {
			return 200, jpeg
		}
		var what object
		switch items, ok := metadata[a.Path]; {
		case a.Path == "/":
			what = object{"friendlyName": "Plexy", "machineIdentifier": "px-1"}
		case a.Path == "/library/sections":
			what = object{"Directory": sections}
		case a.Path == "/hubs/search":
			what = object{"Hub": hubs}
		case ok:
			what = object{"Metadata": limit(items, cmpOr(a.Query.Get("X-Plex-Container-Size"), "100"))}
		default:
			return 404, object{}
		}
		if !strings.Contains(a.Header.Get("Accept"), "application/json") {
			return 200, []byte("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<MediaContainer size=\"1\"></MediaContainer>\n")
		}
		return 200, object{"MediaContainer": what}
	})
}

func cmpOr(s, or string) string {
	if s == "" {
		return or
	}
	return s
}
