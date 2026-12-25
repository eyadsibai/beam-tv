// Package shows recognises public title IDs offline. Neither a link nor a
// free-form launch parameter is part of a saved show.
package shows

import (
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

type Title struct {
	Service string
	ID      string // For Roku, an explicitly chosen kind can prefix the public ID.
}

var (
	number  = regexp.MustCompile(`^[0-9]{1,18}$`)
	video   = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)
	uuid    = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	shahid  = regexp.MustCompile(`^(series|show|episode|movie|clip)-[0-9]{1,18}$`)
	prime   = regexp.MustCompile(`^([A-Z0-9]{10}|[A-Z0-9]{26})$`)
	plex    = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,127}$`)
	region  = regexp.MustCompile(`^[a-z]{2}(-[a-z]{2})?$`)
	invalid = errors.New("paste a public title link from Netflix, YouTube, Shahid, Prime Video, Plex or Disney+")
)

func (s Title) Parts() (kind, id string) {
	k, v, ok := strings.Cut(s.ID, ":")
	if ok {
		return k, v
	}
	return "", s.ID
}

// Valid is also checked on manual edits. Only these literal values can
// reach a driver. An ID is never interpreted as an app name or a URL.
func (s Title) Valid() bool { return s.Mistake() == "" }

// Mistake is the field that's wrong, service or id, or "" when neither is.
func (s Title) Mistake() string {
	if !slices.Contains([]string{"Netflix", "YouTube", "Shahid", "Prime Video", "Plex", "Disney+"}, s.Service) {
		return "service"
	}
	if !s.validID() {
		return "id"
	}
	return ""
}

func (s Title) validID() bool {
	k, id := s.Parts()
	switch s.Service {
	case "Netflix":
		return number.MatchString(id) && (s.ID == id || k == "movie" || k == "series" || k == "episode")
	case "Disney+":
		return uuid.MatchString(id) && (s.ID == id || k == "movie")
	case "YouTube":
		return video.MatchString(s.ID)
	case "Shahid":
		return shahid.MatchString(s.ID)
	case "Prime Video":
		return prime.MatchString(s.ID)
	case "Plex":
		return plex.MatchString(s.ID)
	}
	return false
}

// Parse takes a paste, never looks it up, and returns only an ID. It
// deliberately has no "find a URL inside this text" or redirect step.
func Parse(line, kind string) (Title, error) {
	line = strings.TrimSpace(line) // a paste often brings one along
	if len(line) > 4096 || strings.IndexFunc(line, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) >= 0 {
		return Title{}, invalid
	}
	u, err := url.Parse(line)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil || u.Host == "" || u.Host != u.Hostname() || strings.ContainsAny(u.Path, "\\?#") {
		return Title{}, invalid
	}
	// Some slugs are Arabic. Decode their bytes, but never an escaped path
	// separator, a dot segment, or a control character.
	path := strings.TrimSuffix(strings.TrimPrefix(u.Path, "/"), "/")
	if len(path) == 0 || strings.Contains(strings.ToLower(u.EscapedPath()), "%2f") || strings.IndexFunc(path, unicode.IsControl) >= 0 {
		return Title{}, invalid
	}
	parts := strings.Split(path, "/")
	for _, w := range parts {
		if w == "" || w == "." || w == ".." {
			return Title{}, invalid
		}
	}
	var t Title
	switch strings.ToLower(u.Host) {
	case "netflix.com", "www.netflix.com":
		if len(parts) == 3 && region.MatchString(parts[0]) { // /sa-en/title/ID
			parts = parts[1:]
		}
		if len(parts) == 2 && (parts[0] == "title" || parts[0] == "watch") {
			t = Title{"Netflix", parts[1]}
		}
	case "youtu.be":
		if len(parts) == 1 {
			t = Title{"YouTube", parts[0]}
		}
	case "youtube.com", "www.youtube.com", "m.youtube.com", "music.youtube.com":
		if path == "watch" {
			query, err := url.ParseQuery(u.RawQuery)
			if err == nil && len(query["v"]) == 1 {
				t = Title{"YouTube", query.Get("v")}
			}
		} else if len(parts) == 2 && (parts[0] == "shorts" || parts[0] == "embed" || parts[0] == "live") {
			t = Title{"YouTube", parts[1]}
		}
	case "shahid.mbc.net":
		if len(parts) == 4 && (parts[0] == "ar" || parts[0] == "en" || parts[0] == "fr") && (parts[1] == "series" || parts[1] == "shows" || parts[1] == "movies") {
			t = Title{"Shahid", parts[3]}
		}
	case "primevideo.com", "www.primevideo.com", "app.primevideo.com":
		if len(parts) > 3 && (parts[0] == "region" || parts[0] == "-") { // /region/eu/detail/ID, /-/ar/detail/ID
			parts = parts[2:]
		}
		if len(parts) > 2 && strings.HasPrefix(parts[len(parts)-1], "ref=") { // where on the site it was copied
			parts = parts[:len(parts)-1]
		}
		if (len(parts) == 2 || len(parts) == 3) && parts[0] == "detail" {
			t = Title{"Prime Video", parts[len(parts)-1]}
		}
	case "watch.plex.tv":
		if len(parts) == 2 && (parts[0] == "movie" || parts[0] == "show") {
			t = Title{"Plex", parts[1]}
		}
	case "disneyplus.com", "www.disneyplus.com":
		if len(parts) == 2 && parts[0] == "video" {
			t = Title{"Disney+", parts[1]}
		}
	}
	if !t.Valid() {
		return Title{}, invalid
	}
	if kind != "" {
		t.ID = kind + ":" + t.ID
		if !t.Valid() {
			return Title{}, errors.New("use --kind movie, series or episode with Netflix, or --kind movie with Disney+")
		}
	}
	return t, nil
}
