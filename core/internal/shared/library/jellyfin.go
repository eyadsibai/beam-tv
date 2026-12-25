package library

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/places"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
	"github.com/eyadsibai/rimokon/core/internal/shared/urlopen"
)

type jellyfin struct{}

const (
	jellyfinTypes = "Movie,Episode,Video,MusicVideo"
	episodeOrder  = "ParentIndexNumber,IndexNumber,SortName"
	thumbWidth    = 320
)

func jellyfinAuth(token, deviceID string) http.Header {
	if deviceID == "" {
		deviceID = DeviceID()
	}
	who := fmt.Sprintf(`MediaBrowser Client="%s", Device="%s", DeviceId="%s", Version="%s"`, clientID, clientID, deviceID, version)
	if token != "" {
		who += fmt.Sprintf(`, Token="%s"`, token)
	}
	return http.Header{"Authorization": {who}}
}

// SignIn authenticates a Jellyfin user's name and password. Each password sign-in has its
// own device ID: Jellyfin revokes the previous token for a user on the same device, even
// when the server is known by another address. The returned server keeps this identity.
func (l Library) SignIn(ctx context.Context, user, password string) (*Server, error) {
	var random [16]byte
	rand.Read(random[:])
	deviceID := hex.EncodeToString(random[:])
	rimokonlog.NoteSecret(password)
	body := py.Dumps(py.NewObject().Set("Username", user).Set("Pw", password), true)
	v, err := ask(ctx, l.URL+"/Users/AuthenticateByName", jellyfinAuth("", deviceID), []byte(body), timeout)
	if err != nil {
		return nil, err
	}
	r := py.AsObject(v)
	if r == nil {
		return nil, unlike(l.URL)
	}
	token := text(r.Get("AccessToken"))
	if token == "" {
		return nil, fail("the server didn't hand out a token")
	}
	l.User = idOf(py.AsObject(r.Get("User")).Get("Id"))
	s := l.With(token)
	s.deviceID = deviceID
	return s, nil
}

// SignOut ends the session a password sign-in made.
func (s *Server) SignOut(ctx context.Context) error {
	_, err := ask(ctx, s.URL+"/Sessions/Logout", s.api.headers(s), []byte{}, 5*time.Second)
	return err
}

// SignOutIfUnusedHeld ends a password session only when no saved library still uses its
// token. A server may reissue a token or be reached at multiple addresses. Unknown
// settings or tokens leave the session alone. The caller holds LockMutation.
func (s *Server) SignOutIfUnusedHeld(ctx context.Context) error {
	snapshot, err := config.ReadDispatchSettings()
	if err != nil {
		return fail("couldn't check the current library settings")
	}
	for _, l := range fromSettings(snapshot.Values) {
		if l.Kind != s.Kind {
			continue
		}
		record, err := tokenForCleanup(l.Name)
		if err != nil {
			return err
		}
		token, _ := l.savedCredentials(record)
		if token == s.token {
			return nil
		}
	}
	return s.SignOut(ctx)
}

func (jellyfin) headers(s *Server) http.Header { return jellyfinAuth(s.token, s.deviceID) }

func (jellyfin) id(it *py.Object) string { return word(it.Get("Id")) }

func (jellyfin) check(ctx context.Context, s *Server, user string) (string, error) {
	info, err := s.object(ctx, "/System/Info", nil)
	if err != nil {
		return "", err
	}
	if user != "" {
		v, err := s.get(ctx, "/Users", nil)
		if err != nil {
			return "", err
		}
		users, err := s.objects(v)
		if err != nil {
			return "", err
		}
		for _, u := range users {
			if s.User == "" && py.Lower(text(u.Get("Name"))) == py.Lower(user) {
				s.User = idOf(u.Get("Id"))
			}
		}
		if s.User == "" {
			return "", &Error{Msg: "no user called " + py.Repr(user) + " on that server", ForLog: "no such user on that server"}
		}
	}
	s.Server = idOf(info.Get("Id"))
	return cmp.Or(discover.Clean(text(info.Get("ServerName"))), "Jellyfin"), nil
}

// itemsAt is the list a reply to /Items has.
func (jellyfin) itemsAt(ctx context.Context, s *Server, query urlopen.Form) ([]*py.Object, error) {
	o, err := s.object(ctx, "/Items", query)
	if err != nil {
		return nil, err
	}
	return s.objects(o.Get("Items"))
}

// items asks for a list, with these fields (key, value, ...) besides or instead of the usual.
func (j jellyfin) items(ctx context.Context, s *Server, fields ...string) ([]*py.Object, error) {
	q := urlopen.Form{"Recursive", "true", "IncludeItemTypes", jellyfinTypes,
		"Fields", "MediaSources,ProductionYear,ParentId,DateCreated",
		"EnableImageTypes", "Primary,Thumb", "ImageTypeLimit", "1"}
	if s.User != "" {
		q = append(q, "userId", s.User)
	}
	return j.itemsAt(ctx, s, q.With(fields...))
}

func (j jellyfin) search(ctx context.Context, s *Server, query string, limit int) ([]*py.Object, error) {
	hits, err := j.items(ctx, s, "searchTerm", query, "Limit", strconv.Itoa(limit), "IncludeItemTypes", jellyfinTypes+",Series")
	var out []*py.Object
	shows := 0
	for _, it := range hits {
		if text(it.Get("Type")) != "Series" {
			out = append(out, it)
			continue
		}
		if shows++; shows > maxShows || err != nil {
			continue
		}
		var eps []*py.Object
		eps, err = j.items(ctx, s, "ParentId", j.id(it), "IncludeItemTypes", "Episode", "SortBy", episodeOrder,
			"Limit", strconv.Itoa(limit))
		out = append(out, eps...)
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (j jellyfin) recent(ctx context.Context, s *Server, limit int) ([]*py.Object, error) {
	return j.items(ctx, s, "SortBy", "DateCreated,SortName", "SortOrder", "Descending", "IsFolder", "false",
		"Limit", strconv.Itoa(limit))
}

func (j jellyfin) lookup(ctx context.Context, s *Server, id string) ([]*py.Object, error) {
	q := urlopen.Form{"Fields", "MediaSources,ProductionYear,ParentId,DateCreated",
		"EnableImageTypes", "Primary,Thumb", "ImageTypeLimit", "1"}
	if s.User != "" {
		q = append(q, "userId", s.User)
	}
	return j.itemsAt(ctx, s, append(q, "Ids", id))
}

func (j jellyfin) season(ctx context.Context, s *Server, it *py.Object) ([]*py.Object, error) {
	parent := text(it.Get("SeasonId"))
	if parent == "" && text(it.Get("Type")) == "Episode" {
		parent = text(it.Get("ParentId"))
	}
	if parent == "" {
		return nil, nil
	}
	eps, err := j.items(ctx, s, "ParentId", parent, "IncludeItemTypes", "Episode", "SortBy", episodeOrder)
	return from(j, eps, j.id(it)), err
}

var fileEnding = regexp.MustCompile(`^[a-z0-9]{2,8}$`)

// file is the path of an item's file, and what the server says of it.
func (j jellyfin) file(it *py.Object) (path, container string, src *py.Object) {
	src = first(it.Get("MediaSources"))
	container = text(src.Get("Container"))
	name, _, _ := strings.Cut(cmp.Or(container, text(it.Get("Container"))), ",")
	if path = "/Videos/" + j.id(it) + "/stream"; fileEnding.MatchString(name) {
		path += "." + name
	}
	q := urlopen.Form{"static", "true"}
	if id := text(src.Get("Id")); id != "" {
		q = append(q, "mediaSourceId", id)
	}
	return path + "?" + q.Encode(), container, src
}

func (j jellyfin) row(s *Server, it *py.Object) Row {
	path, _, src := j.file(it)
	streams := list(src.Get("MediaStreams"))
	if len(streams) == 0 {
		streams = list(it.Get("MediaStreams"))
	}
	r := Row{kind: "video", title: text(it.Get("Name")), year: orNil(it.Get("ProductionYear")), stream: s.URL + path,
		duration:  int(number(it.Get("RunTimeTicks")) / 1e7),
		stoppedAt: number(py.AsObject(it.Get("UserData")).Get("PlaybackPositionTicks")) / 1e7,
		added:     unixTime(text(it.Get("DateCreated"))),
		subtitles: slices.ContainsFunc(streams, func(st *py.Object) bool {
			return text(st.Get("Type")) == "Subtitle" && (!st.Has("IsTextSubtitleStream") || py.Truthy(st.Get("IsTextSubtitleStream")))
		})}
	switch text(it.Get("Type")) {
	case "Movie":
		r.kind = "movie"
	case "Episode":
		r.kind, r.show, r.season, r.episode = "episode", text(it.Get("SeriesName")), orNil(it.Get("ParentIndexNumber")), orNil(it.Get("IndexNumber"))
	}
	if tag := text(py.AsObject(it.Get("ImageTags")).Get("Primary")); tag != "" {
		r.picture = fmt.Sprintf("/Items/%s/Images/Primary?maxWidth=%d&tag=%s", j.id(it), thumbWidth, py.Quote(tag))
		r.pictureKey = j.id(it) + "\x00" + tag
	}
	return r
}

func (j jellyfin) play(s *Server, _ string, it *py.Object) (*Playable, error) {
	path, container, src := j.file(it)
	r := j.row(s, it)
	token := py.Quote(s.token)
	p := &Playable{Title: r.Label(), Duration: r.duration, Position: places.ResumeAt(r.stoppedAt, float64(r.duration)),
		// ApiKey is today's name; api_key is what servers before 10.9 read (and later ones with legacy auth on)
		TVURL: s.URL + path + "&ApiKey=" + token + "&api_key=" + token,
		URL:   s.URL + path, Headers: j.headers(s), MIME: mimeOf(container)}
	var video, audio *py.Object
	var subs []*py.Object
	for _, st := range list(src.Get("MediaStreams")) {
		switch text(st.Get("Type")) {
		case "Video":
			if video == nil {
				video = st
			}
		case "Audio":
			if audio == nil || !py.Truthy(audio.Get("IsDefault")) && py.Truthy(st.Get("IsDefault")) {
				audio = st
			}
		case "Subtitle":
			if py.Truthy(st.Get("IsTextSubtitleStream")) {
				subs = append(subs, st)
			}
		}
	}
	if video != nil {
		pixFmt := text(video.Get("PixelFormat"))
		if pixFmt == "" {
			pixFmt = pixFmtOf(number(video.Get("BitDepth")))
		}
		fps := video.Get("AverageFrameRate")
		if !py.Truthy(fps) {
			fps = video.Get("RealFrameRate")
		}
		p.Info = infoOf(container, text(video.Get("Codec")), pixFmt, text(audio.Get("Codec")), video.Get("Width"), video.Get("Height"), fps)
	}
	slices.SortStableFunc(subs, func(a, b *py.Object) int { // a file of its own first, then the default one
		return cmp.Or(trueFirst(a, b, "IsExternal"), trueFirst(a, b, "IsDefault"), cmp.Compare(number(a.Get("Index")), number(b.Get("Index"))))
	})
	if id := text(src.Get("Id")); len(subs) > 0 && id != "" {
		p.Subtitles = &Subtitles{Headers: j.headers(s), Format: "srt", // Jellyfin converts any text subtitles on the way out
			URL: fmt.Sprintf("%s/Videos/%s/%s/Subtitles/%s/0/Stream.srt", s.URL, j.id(it), py.Quote(id), py.Quote(word(subs[0].Get("Index"))))}
	}
	return p, nil
}

func pixFmtOf(bits float64) string {
	if bits > 8 {
		return "yuv420p10le"
	}
	return "yuv420p"
}

// trueFirst orders a before b when only a has this set.
func trueFirst(a, b *py.Object, key string) int {
	x, y := py.Truthy(a.Get(key)), py.Truthy(b.Get(key))
	switch {
	case x == y:
		return 0
	case x:
		return -1
	}
	return 1
}
