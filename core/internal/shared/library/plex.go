package library

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/places"
	"github.com/eyadsibai/rimokon/core/internal/shared/urlopen"
)

type plex struct{}

func (plex) headers(s *Server) http.Header {
	return http.Header{"X-Plex-Token": {s.token}, "X-Plex-Client-Identifier": {DeviceID()}, "X-Plex-Product": {clientID},
		"X-Plex-Version": {version}}
}

func (plex) id(m *py.Object) string { return word(m.Get("ratingKey")) }

func (plex) container(ctx context.Context, s *Server, path string, query urlopen.Form) (*py.Object, error) {
	o, err := s.object(ctx, path, query)
	if err != nil {
		return nil, err
	}
	if mc := py.AsObject(o.Get("MediaContainer")); mc != nil || len(o.Keys) == 0 {
		return mc, nil
	}
	return nil, unlike(s.URL)
}

func (p plex) metadata(ctx context.Context, s *Server, path string, query urlopen.Form) ([]*py.Object, error) {
	mc, err := p.container(ctx, s, path, query)
	if err != nil {
		return nil, err
	}
	return s.objects(mc.Get("Metadata"))
}

func (p plex) check(ctx context.Context, s *Server, _ string) (string, error) {
	mc, err := p.container(ctx, s, "/", nil)
	if err == nil { // the token must reach the libraries, not just the server
		_, err = p.container(ctx, s, "/library/sections", nil)
	}
	s.Server = idOf(mc.Get("machineIdentifier"))
	return cmp.Or(discover.Clean(text(mc.Get("friendlyName"))), "Plex"), err
}

var (
	digits      = regexp.MustCompile(`^[0-9]+$`)
	metadataKey = regexp.MustCompile(`^/library/metadata/([0-9]+)(?:/|$)`)
)

// ratingKey is a show's or a season's id: its ratingKey, or else the one in its key
// (/library/metadata/<id>/children).
func (p plex) ratingKey(m *py.Object) string {
	if id := p.id(m); digits.MatchString(id) {
		return id
	}
	if hit := metadataKey.FindStringSubmatch(text(m.Get("key"))); hit != nil {
		return hit[1]
	}
	return ""
}

func (p plex) search(ctx context.Context, s *Server, query string, limit int) ([]*py.Object, error) {
	mc, err := p.container(ctx, s, "/hubs/search", urlopen.Form{"query", query, "limit", strconv.Itoa(limit), "includeCollections", "0"})
	if err != nil {
		return nil, err
	}
	hubs, err := s.objects(mc.Get("Hub"))
	if err != nil {
		return nil, err
	}
	var out []*py.Object
	shows := 0
	for _, hub := range hubs {
		// Shows can come as Directory entries, not just Metadata
		for _, m := range append(list(hub.Get("Metadata")), list(hub.Get("Directory"))...) {
			leaves := "allLeaves"
			switch text(m.Get("type")) {
			case "movie", "episode", "clip":
				out = append(out, m)
				continue
			case "show":
			case "season":
				leaves = "children"
			default:
				continue
			}
			shows++
			if key := p.ratingKey(m); key != "" && shows <= maxShows { // its episodes, in order
				eps, err := p.metadata(ctx, s, "/library/metadata/"+key+"/"+leaves, firstOf(limit))
				if err != nil {
					return nil, err
				}
				out = append(out, eps...)
			}
		}
	}
	return out, nil
}

func firstOf(limit int) urlopen.Form {
	return urlopen.Form{"X-Plex-Container-Start", "0", "X-Plex-Container-Size", strconv.Itoa(limit)}
}

func (p plex) recent(ctx context.Context, s *Server, limit int) ([]*py.Object, error) {
	mc, err := p.container(ctx, s, "/library/sections", nil)
	if err != nil {
		return nil, err
	}
	sections, err := s.objects(mc.Get("Directory"))
	if err != nil {
		return nil, err
	}
	var out []*py.Object
	for _, sec := range sections {
		kind := map[string]string{"movie": "1", "show": "4"}[text(sec.Get("type"))] // Plex's numbers: movies, and episodes
		if kind == "" {
			continue
		}
		items, err := p.metadata(ctx, s, "/library/sections/"+py.Quote(word(sec.Get("key")))+"/all",
			append(urlopen.Form{"type", kind, "sort", "addedAt:desc"}, firstOf(limit)...))
		if err != nil {
			return nil, err
		}
		out = append(out, items...)
	}
	slices.SortStableFunc(out, func(a, b *py.Object) int { return cmp.Compare(number(b.Get("addedAt")), number(a.Get("addedAt"))) })
	return out, nil
}

func (p plex) lookup(ctx context.Context, s *Server, id string) ([]*py.Object, error) {
	items, err := p.metadata(ctx, s, "/library/metadata/"+id, nil)
	var e *Error
	if errors.As(err, &e) && e.Status == http.StatusNotFound {
		return nil, nil
	}
	return items, err
}

func (p plex) season(ctx context.Context, s *Server, m *py.Object) ([]*py.Object, error) {
	parent := word(m.Get("parentRatingKey"))
	if text(m.Get("type")) != "episode" || !isID(parent) {
		return nil, nil
	}
	eps, err := p.metadata(ctx, s, "/library/metadata/"+parent+"/children", nil)
	return from(p, eps, p.id(m)), err
}

func (p plex) row(s *Server, m *py.Object) Row {
	part := first(first(m.Get("Media")).Get("Part"))
	r := Row{kind: "video", title: text(m.Get("title")), year: orNil(m.Get("year")), duration: int(number(m.Get("duration")) / 1000),
		stoppedAt: number(m.Get("viewOffset")) / 1000, added: int64(number(m.Get("addedAt"))),
		subtitles: slices.ContainsFunc(list(part.Get("Stream")), func(st *py.Object) bool { return number(st.Get("streamType")) == 3 })}
	switch text(m.Get("type")) {
	case "movie":
		r.kind = "movie"
	case "episode":
		r.kind, r.show, r.season, r.episode = "episode", text(m.Get("grandparentTitle")), orNil(m.Get("parentIndex")), orNil(m.Get("index"))
	}
	if key := pathOf(part.Get("key")); key != "" {
		r.stream = s.URL + key
	}
	if at := text(m.Get("thumb")); at != "" {
		r.picture = "/photo/:/transcode?" + urlopen.Form{"width", strconv.Itoa(thumbWidth), "height", strconv.Itoa(thumbWidth * 9 / 16),
			"minSize", "1", "upscale", "1", "url", at}.Encode()
		r.pictureKey = at
	}
	return r
}

// subtitleFormats are the codecs of subtitles that are text, and the file each is.
var subtitleFormats = map[string]string{"srt": "srt", "subrip": "srt", "ass": "ass", "ssa": "ssa", "vtt": "vtt", "webvtt": "vtt"}

// pathOf is a file's path on the server, "" for what isn't one: put after the server's address, it
// would make it another's (http://plex:32400 and @elsewhere/x).
func pathOf(v any) string {
	if key := text(v); strings.HasPrefix(key, "/") {
		return key
	}
	return ""
}

func (p plex) play(s *Server, id string, m *py.Object) (*Playable, error) {
	media := first(m.Get("Media"))
	parts := list(media.Get("Part"))
	part := first(media.Get("Part"))
	key := pathOf(part.Get("key"))
	title := cmp.Or(discover.Clean(text(m.Get("title"))), id)
	if key == "" {
		return nil, &Error{Msg: s.Name + " has no file for " + title, ForLog: "library: the server has no file for the item"}
	}
	if len(parts) > 1 {
		return nil, &Error{Msg: fmt.Sprintf("%s is split into %d files on %s; Rimokon plays videos that are one file", title, len(parts), s.Name),
			ForLog: fmt.Sprintf("library: the item is split into %d files", len(parts))}
	}
	r := p.row(s, m)
	container := text(media.Get("container"))
	sep := "?"
	if strings.Contains(key, "?") {
		sep = "&"
	}
	out := &Playable{Title: r.Label(), Duration: r.duration, Position: places.ResumeAt(r.stoppedAt, float64(r.duration)),
		TVURL: s.URL + key + sep + "X-Plex-Token=" + py.Quote(s.token), URL: s.URL + key, Headers: p.headers(s), MIME: mimeOf(container)}
	var video *py.Object
	var subs []*py.Object
	for _, st := range list(part.Get("Stream")) {
		switch number(st.Get("streamType")) {
		case 1:
			if video == nil {
				video = st
			}
		case 3:
			if pathOf(st.Get("key")) != "" && subtitleFormats[strings.ToLower(text(st.Get("codec")))] != "" {
				subs = append(subs, st)
			}
		}
	}
	if codec := text(media.Get("videoCodec")); codec != "" {
		audio := text(media.Get("audioCodec"))
		if audio == "dca" { // Plex's name for DTS
			audio = "dts"
		}
		out.Info = infoOf(container, codec, pixFmtOf(number(video.Get("bitDepth"))), audio, media.Get("width"), media.Get("height"),
			video.Get("frameRate"))
	}
	slices.SortStableFunc(subs, func(a, b *py.Object) int { return cmp.Or(trueFirst(a, b, "selected"), trueFirst(a, b, "default")) })
	if len(subs) > 0 {
		out.Subtitles = &Subtitles{URL: s.URL + pathOf(subs[0].Get("key")), Headers: p.headers(s),
			Format: subtitleFormats[strings.ToLower(text(subs[0].Get("codec")))]}
	}
	return out, nil
}
