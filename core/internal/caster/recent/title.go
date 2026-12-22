package recent

import (
	"net/url"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/eyadsibai/beam-tv/core/internal/shared/discover"
)

func validSource(src Source) bool {
	if src.Ref == "" || len(src.Ref) > maxRecordBytes || len(src.Title) > maxRecordBytes ||
		len(src.LibraryServer) > maxRecordBytes || !utf8.ValidString(src.Ref) ||
		!utf8.ValidString(src.LibraryServer) || strings.ContainsRune(src.Ref, 0) {
		return false
	}
	switch src.Kind {
	case "file":
		return filepath.IsAbs(src.Ref) && src.LibraryServer == ""
	case "url":
		u, err := url.Parse(src.Ref)
		return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && src.LibraryServer == ""
	case "library":
		rest, hasPrefix := strings.CutPrefix(src.Ref, "library:")
		name, id, hasID := strings.Cut(rest, ":")
		return hasPrefix && hasID && name != "" && id != "" &&
			!strings.Contains(id, ":") && src.LibraryServer != ""
	default:
		return false
	}
}

// displayTitle never derives an online video's title from its address. Even
// the path may carry a credential. A supplied metadata title is retained only
// if it is printable display text and doesn't echo any private source parts.
// A file's base name is sufficient; the directory is deliberately excluded.
func displayTitle(src Source) string {
	fallback := "Online video"
	title := discover.Clean(src.Title)
	switch src.Kind {
	case "file":
		fallback = "Local video"
		title = discover.Clean(filepath.Base(src.Ref))
	case "url":
		if echoesURL(title, src.Ref) {
			return fallback
		}
	case "library":
		fallback = "Library video"
		if echoesURL(title, src.LibraryServer) || echoes(title, src.LibraryServer) {
			return fallback
		}
		for _, part := range strings.Split(strings.TrimPrefix(src.Ref, "library:"), ":") {
			if echoes(title, part) {
				return fallback
			}
		}
	}
	// Avoid rendering a URL, private path, or a credential field embedded in
	// metadata from an untrusted service. Ordinary title punctuation is fine.
	if title == "" || strings.ContainsAny(title, "/\\@?=#") {
		return fallback
	}
	lower := strings.ToLower(title)
	for _, word := range []string{"password:", "passwd:", "token:", "secret:", "credential:", "authorization:", "apikey:", "api_key:", "cookie:", "bearer "} {
		if strings.Contains(lower, word) {
			return fallback
		}
	}
	runes := []rune(title)
	if len(runes) > 240 {
		return string(runes[:239]) + "…"
	}
	return title
}

func echoes(title, private string) bool {
	// A private reference can contain non-ASCII text or controls; compare its
	// display form as well as its original form.
	clean := discover.Clean(private)
	return clean != "" && strings.Contains(strings.ToLower(title), strings.ToLower(clean))
}

func echoesURL(title, raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return echoes(title, raw)
	}
	if echoes(title, raw) || echoes(title, u.Hostname()) || echoes(title, u.RawQuery) || echoes(title, u.Fragment) {
		return true
	}
	if u.User != nil {
		password, _ := u.User.Password()
		if echoes(title, u.User.Username()) || echoes(title, password) || echoes(title, u.User.String()) {
			return true
		}
	}
	for _, rawPath := range []string{u.Path, u.EscapedPath()} {
		for _, part := range strings.Split(rawPath, "/") {
			if echoes(title, part) {
				return true
			}
		}
	}
	return echoesQuery(title, u.RawQuery) || echoesQuery(title, u.Fragment)
}

func echoesQuery(title, query string) bool {
	values, err := url.ParseQuery(query)
	// A malformed query may still carry credentials, even when net/url cannot
	// recover its individual fields. In that case use the generic title.
	if err != nil {
		return true
	}
	for _, vs := range values {
		for _, value := range vs {
			if echoes(title, value) || echoes(title, url.QueryEscape(value)) {
				return true
			}
		}
	}
	return false
}
