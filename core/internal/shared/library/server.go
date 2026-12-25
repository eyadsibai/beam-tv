package library

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/library/dlna"
	"github.com/eyadsibai/rimokon/core/internal/shared/places"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
	"github.com/eyadsibai/rimokon/core/internal/shared/urlopen"
)

const maxShows = 5 // shows a search opens up into their episodes

// Server is a library's server, signed in to.
type Server struct {
	Library
	token    string
	deviceID string // the identity of this Jellyfin password session, or "" for the machine's
	api      api
}

// api is what differs between Jellyfin and Plex. A reply without the object or the list it should
// have is an error (unlike). An item's fields are taken as they come: one that's missing, or of
// another type than it should be, is as good as empty.
type api interface {
	headers(s *Server) http.Header
	check(ctx context.Context, s *Server, user string) (name string, err error)
	search(ctx context.Context, s *Server, query string, limit int) ([]*py.Object, error)
	recent(ctx context.Context, s *Server, limit int) ([]*py.Object, error)
	lookup(ctx context.Context, s *Server, id string) ([]*py.Object, error)
	season(ctx context.Context, s *Server, item *py.Object) ([]*py.Object, error) // nil: it's in none
	id(item *py.Object) string
	row(s *Server, item *py.Object) Row
	play(s *Server, id string, item *py.Object) (*Playable, error)
}

var apis = map[string]api{"jellyfin": jellyfin{}, "plex": plex{}}

// Open is the library's server, with the token saved for it.
func (l Library) Open() (*Server, error) {
	if l.Kind == DLNAKind {
		return nil, fail("DLNA uses a ContentDirectory, without a token")
	}
	s := l.withSavedToken(readToken(l.Name))
	if s == nil {
		return nil, &Error{Msg: fmt.Sprintf("no token for the library %s; add it again: rimokon library add %s %s", l.Name, l.Kind, l.URL),
			ForLog: "no token for the library"}
	}
	return s, nil
}

// PasswordSession returns a session Beam can sign out, if any. A password session's
// ownership, token and device ID come from one record, so replacing its file meanwhile
// cannot turn a user-provided API key into a token Beam thinks it owns.
func (l Library) PasswordSession() (*Server, error) {
	record := readToken(l.Name)
	if l.Kind != "jellyfin" || record.Get("session") != true {
		return nil, nil
	}
	s := l.withSavedToken(record)
	if s == nil {
		return nil, fail("its token is for another address")
	}
	return s, nil
}

func (l Library) withSavedToken(record *py.Object) *Server {
	token, deviceID := l.savedCredentials(record)
	if token == "" {
		return nil
	}
	s := l.With(token)
	s.deviceID = deviceID
	return s
}

// With is the library's server with this token.
func (l Library) With(token string) *Server {
	rimokonlog.NoteSecret(token)
	return &Server{Library: l, token: token, api: apis[l.Kind]}
}

// Check asks the server whether the token is good, for what it calls itself. It sets the
// server's id, and the id of user when one is named (for an API key).
func (s *Server) Check(ctx context.Context, user string) (name string, err error) {
	return s.api.check(ctx, s, user)
}

// Search is the movies and episodes that match, a matching show's episodes among them.
func (s *Server) Search(ctx context.Context, query string, limit int) ([]Row, error) {
	items, err := s.api.search(ctx, s, query, limit)
	return s.rows(items, limit), err
}

// Recent is what was added last, the newest first.
func (s *Server) Recent(ctx context.Context, limit int) ([]Row, error) {
	items, err := s.api.recent(ctx, s, limit)
	return s.rows(items, limit), err
}

// rows are the first limit items, each once: an episode can come both by name and with its show.
func (s *Server) rows(items []*py.Object, limit int) []Row {
	var rows []Row
	seen := map[string]bool{}
	all, _ := places.Default().Places() // (none when they can't be read)
	for _, it := range items {
		if id := s.api.id(it); isID(id) && len(rows) < limit && !seen[id] {
			seen[id] = true
			rows = append(rows, s.row(it, all))
		}
	}
	return rows
}

func (s *Server) row(it *py.Object, all map[string]places.Place) Row {
	r := s.api.row(s, it)
	r.id, r.library, r.server = s.api.id(it), s.Name, s.Kind
	r.src = s.Src(r.id)
	at, ok := s.remembered(all, r.src)
	if !ok {
		at = places.ResumeAt(r.stoppedAt, float64(r.duration))
	}
	r.position = at
	return r
}

// lookup is the item called id.
func (s *Server) lookup(ctx context.Context, id string) (*py.Object, error) {
	hits, err := s.api.lookup(ctx, s, id)
	if err != nil {
		return nil, err
	}
	if len(hits) == 0 {
		return nil, &Error{Msg: s.Name + " has no item " + id, ForLog: "the library has no such item"}
	}
	if !isID(s.api.id(hits[0])) {
		return nil, unlike(s.URL)
	}
	return hits[0], nil
}

// get asks the server for path, with the query's fields in order.
func (s *Server) get(ctx context.Context, path string, query urlopen.Form) (any, error) {
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	return ask(ctx, s.URL+path, s.api.headers(s), nil, timeout)
}

// object is get for a reply that's an object.
func (s *Server) object(ctx context.Context, path string, query urlopen.Form) (*py.Object, error) {
	v, err := s.get(ctx, path, query)
	if err != nil {
		return nil, err
	}
	o := py.AsObject(v)
	if o == nil {
		return nil, unlike(s.URL)
	}
	return o, nil
}

// objects is a reply's list of objects: none when v is missing, an error when it's anything else.
func (s *Server) objects(v any) ([]*py.Object, error) {
	all, ok := v.([]any)
	out := list(v)
	if v != nil && !ok || len(out) != len(all) {
		return nil, unlike(s.URL)
	}
	return out, nil
}

// ---------- rows ----------

// Row is a video as a list shows it.
type Row struct {
	id, src, library, server string
	kind, title, show        string
	year, season, episode    any // as the server gave them: a number, or nil
	duration                 int
	subtitles                bool
	stream                   string  // its file's address, without the token
	stoppedAt                float64 // where the server says it was stopped, in seconds
	position                 any     // where to go on, 0 for the start
	added                    int64
	thumb                    string // its picture's file here, "" for none
	picture                  string // the picture's path on the server
	pictureKey               string // what it's kept under
}

// ID is the item's short name, <library>:<id>, and Src its whole one.
func (r Row) Container() bool { return r.kind == "container" }

// ID is the qualified identifier used by library browse.
func (r Row) ID() string   { return r.library + ":" + r.id }
func (r Row) Src() string  { return r.src }
func (r Row) Added() int64 { return r.added }

// Seconds is how long it is, 0 when that isn't known.
func (r Row) Seconds() int { return r.duration }

// Object is the row for --json, which the bar's window and beam web read.
func (r Row) Object() *py.Object {
	return py.NewObject().Set("id", r.ID()).Set("src", r.src).Set("library", r.library).Set("server", r.server).
		Set("type", r.kind).Set("title", r.title).Set("year", r.year).Set("show", r.show).Set("season", r.season).
		Set("episode", r.episode).Set("duration", r.duration).Set("subtitles", r.subtitles).Set("stream", r.stream).
		Set("thumb", r.thumb).Set("added", int(r.added)).Set("position", r.position)
}

// Label is how an item reads in a queue: "Show · S1E2 · Title", or "Title (2021)". It's safe to
// print, whatever the server calls it.
func (r Row) Label() string { return discover.Clean(r.label()) }

func (r Row) label() string {
	if r.kind == "episode" && r.show != "" {
		parts := []string{r.show}
		if r.season != nil && r.episode != nil {
			parts = append(parts, "S"+py.Str(r.season)+"E"+py.Str(r.episode))
		}
		if r.title != "" {
			parts = append(parts, r.title)
		}
		return strings.Join(parts, " · ")
	}
	if py.Truthy(r.year) {
		return r.title + " (" + py.Str(r.year) + ")"
	}
	return r.title
}

// ---------- a reply's fields ----------

func text(v any) string {
	s, _ := v.(string)
	return s
}

// number is a JSON number, or one in a string; 0 for anything else, and for one no length, size or
// date can be.
func number(v any) (f float64) {
	switch t := v.(type) {
	case py.Number:
		f = t.Float()
	case string:
		f, _ = py.ParseFloat(t)
	}
	if !(math.Abs(f) < 1e18) { // not a number, too
		return 0
	}
	return f
}

// orNil is a JSON number as it came, nil for anything else.
func orNil(v any) any {
	if n, ok := v.(py.Number); ok {
		return n
	}
	return nil
}

// idOf is an id a server gives itself or a user, "" for what can't be one: it goes into the
// library's line in the config, where a space or a line's end would start something else.
func idOf(v any) string {
	if id := word(v); serverID.MatchString(id) {
		return id
	}
	return ""
}

var serverID = regexp.MustCompile(`^[0-9A-Za-z._:-]{1,128}$`)

// word is a short value, a text or a number, as text.
func word(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case py.Number:
		return t.String()
	}
	return ""
}

// list is the objects of a JSON array.
func list(v any) []*py.Object {
	items, _ := v.([]any)
	var out []*py.Object
	for _, x := range items {
		if o := py.AsObject(x); o != nil {
			out = append(out, o)
		}
	}
	return out
}

// first is the first object of a JSON array, nil for none.
func first(v any) *py.Object {
	if l := list(v); len(l) > 0 {
		return l[0]
	}
	return nil
}

// from is the items from the one called id on, nil when it isn't among them.
func from(a api, items []*py.Object, id string) []*py.Object {
	if i := slices.IndexFunc(items, func(o *py.Object) bool { return a.id(o) == id }); i >= 0 {
		return items[i:]
	}
	return nil
}

// ---------- playing one ----------

// Stream is a picture or a sound track, as ffprobe would say it.
type Stream struct {
	Index         int
	Type, Codec   string // video or audio; the codec by ffprobe's name
	PixFmt        string
	Width, Height int     // 0 when unknown
	FPS           float64 // 0 when unknown
}

// Info is what the server says of a file, in ffprobe's words.
type Info struct {
	Format  string
	Streams []Stream
}

// Subtitles is a subtitle file on the server.
type Subtitles struct {
	Resource *dlna.Resource // only for a media server with an approved origin and pinned address
	URL      string
	Headers  http.Header
	Format   string // srt, vtt, ass or ssa
}

// Playable is all the caster needs to play an item. TVURL and Headers hold the token: they go to
// the TV and ffmpeg only, never to the screen, a log or the saved queue.
type Playable struct {
	Resource  *dlna.Resource // only for a media server with an approved origin and pinned address
	Title     string
	Duration  int // seconds
	Position  int // where the server says to go on, 0 for the start
	TVURL     string
	URL       string // the file's address without the token, for one who sends Headers
	Headers   http.Header
	MIME      string
	Info      *Info // nil when the server says nothing of the picture
	Subtitles *Subtitles
}

// A Playable or its subtitles printed by mistake shows no token.
func (Playable) String() string                { return "a library's video" }
func (Playable) GoString() string              { return "a library's video" }
func (Subtitles) String() string               { return "a library's subtitles" }
func (Subtitles) GoString() string             { return "a library's subtitles" }
func (Playable) MarshalJSON() ([]byte, error)  { return json.Marshal("a library's video") }
func (Subtitles) MarshalJSON() ([]byte, error) { return json.Marshal("a library's subtitles") }
func (Server) String() string                  { return "a library's server" }
func (Server) GoString() string                { return "a library's server" }

func infoOf(container, video, pixFmt, audio string, width, height, fps any) *Info {
	i := &Info{Format: formatName(container), Streams: []Stream{{Type: "video", Codec: strings.ToLower(video), PixFmt: pixFmt,
		Width: int(number(width)), Height: int(number(height)), FPS: number(fps)}}}
	if audio != "" {
		i.Streams = append(i.Streams, Stream{Index: 1, Type: "audio", Codec: strings.ToLower(audio)})
	}
	return i
}

func firstName(container string) string {
	c, _, _ := strings.Cut(container, ",")
	return strings.ToLower(c)
}

func mimeOf(container string) string {
	switch firstName(container) {
	case "mkv", "matroska":
		return "video/x-matroska"
	case "webm":
		return "video/webm"
	case "mov":
		return "video/quicktime"
	case "ts", "mpegts":
		return "video/mp2t"
	case "avi":
		return "video/x-msvideo"
	}
	return "video/mp4"
}

// formatName is a server's name for a container as ffprobe names it.
func formatName(container string) string {
	switch c := firstName(container); c {
	case "mkv", "matroska", "webm":
		return "matroska,webm"
	case "mp4", "m4v", "mov":
		return "mov,mp4,m4a"
	case "ts", "mpegts", "m2ts":
		return "mpegts"
	default:
		return c
	}
}

// unixTime is Jellyfin's "2024-05-01T12:34:56.1234567Z", 0 for what isn't one.
func unixTime(s string) int64 {
	if len(s) > 19 {
		s = s[:19]
	}
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02T15:04", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.Unix()
		}
	}
	return 0
}
