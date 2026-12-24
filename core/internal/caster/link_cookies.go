package caster

import (
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

// yt-dlp serializes the cookies for a selected format as consecutive
// name=value; Domain=...; Path=...; Secure; Expires=<epoch>; Version=...
// groups. A raw Cookie header has no scope and cannot be used for this.
func linkHeaders(headers *py.Object) *py.Object {
	if headers == nil {
		return nil
	}
	out := py.NewObject()
	for _, name := range headers.Keys {
		if !strings.EqualFold(name, "Cookie") && !strings.EqualFold(name, "Cookie2") {
			out.Set(name, headers.Get(name))
		}
	}
	if !py.Truthy(out) {
		return nil
	}
	return out
}

// Split at attribute separators, never at a semicolon within a quoted value.
// Reject control characters, ambiguous quoting and excessive input as a whole.
func cookieFields(raw string) []string {
	if len(raw) > 64<<10 {
		return nil
	}
	var fields []string
	start := 0
	quoted, escaped := false, false
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if ch < 0x20 || ch == 0x7f {
			return nil
		}
		switch {
		case escaped:
			escaped = false
		case quoted && ch == '\\':
			escaped = true
		case ch == '"':
			quoted = !quoted
		case ch == ';' && !quoted:
			fields = append(fields, strings.TrimLeft(raw[start:i], " "))
			start = i + 1
		}
	}
	if quoted || escaped {
		return nil
	}
	return append(fields, strings.TrimLeft(raw[start:], " "))
}

func cookieDomain(domain, host string) bool {
	domain = asciiLower(strings.TrimPrefix(domain, "."))
	host = asciiLower(host)
	if domain == "" {
		return false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return host == domain
	}
	return host == domain || strings.HasSuffix(host, "."+domain)
}

func cookieDefaultPath(u *url.URL) string {
	path := u.EscapedPath()
	i := strings.LastIndexByte(path, '/')
	if i <= 0 {
		return "/"
	}
	return path[:i]
}

func cookiePath(path, request string) bool {
	if request == "" {
		request = "/"
	}
	return request == path || strings.HasPrefix(request, path) &&
		(strings.HasSuffix(path, "/") || request[len(path)] == '/')
}

func cookieAttribute(name string) bool {
	switch name {
	case "domain", "path", "secure", "expires", "version", "httponly", "max-age", "samesite", "comment", "commenturl", "port", "discard", "partitioned", "priority":
		return true
	}
	return false
}

// yt-dlp uses SimpleCookie's quoted encoding, not HTTP wire quoting.
// A backslash escapes one character or three octal digits in 000..377.
// Reject embedded separators and controls after decoding as well as before.
func extractorCookie(field string) (*http.Cookie, bool) {
	name, value, ok := strings.Cut(field, "=")
	if !ok || !strings.HasPrefix(value, `"`) {
		c, err := http.ParseSetCookie(field)
		return c, err == nil
	}
	c, err := http.ParseSetCookie(name + "=")
	if err != nil || len(value) < 2 || value[len(value)-1] != '"' {
		return nil, false
	}
	var decoded strings.Builder
	for s := value[1 : len(value)-1]; len(s) > 0; {
		if s[0] == '"' {
			return nil, false
		}
		if s[0] == '\\' {
			s = s[1:]
			if len(s) == 0 {
				return nil, false
			}
			if len(s) >= 3 && s[0] >= '0' && s[0] <= '3' {
				if b, err := strconv.ParseUint(s[:3], 8, 8); err == nil {
					// The site supplied octets, which need not form valid UTF-8.
					decoded.WriteByte(byte(b))
					s = s[3:]
					continue
				}
			}
		}
		decoded.WriteByte(s[0])
		s = s[1:]
	}
	c.Value = decoded.String()
	for i := 0; i < len(c.Value); i++ {
		if b := c.Value[i]; b < 0x20 || b == 0x7f || b == ';' {
			return nil, false
		}
	}
	return c, true
}

// Cookies are private to the media format that supplied them. Unscoped or
// malformed groups are dropped. A missing Path gets the RFC default for that
// media URL. Only the original media host (with relay's same-port/upgrade
// rule) can ever receive these cookies, even when Domain is broader.
type extractedCookies struct {
	scoped        []http.Cookie
	values        []string
	unknownValues bool
}

func linkCookies(raw any, media string) extractedCookies {
	var result extractedCookies
	if raw == nil {
		return result
	}
	data, ok := raw.(string)
	if !ok {
		result.unknownValues = true
		return result
	}
	fields := cookieFields(data)
	if fields == nil {
		result.unknownValues = true
		return result
	}
	u, _ := url.Parse(media)
	var current *http.Cookie
	var invalid bool
	seen := map[string]bool{}
	commit := func() {
		if current == nil || invalid || u == nil || !cookieDomain(current.Domain, u.Hostname()) {
			return
		}
		if !seen["path"] {
			current.Path = cookieDefaultPath(u)
		}
		// Validate name and scope separately. Cookie.Valid rejects a
		// literal quote or backslash even after safe extractor decoding.
		scope := *current
		scope.Value = ""
		if !strings.HasPrefix(current.Path, "/") || scope.Valid() != nil {
			return
		}
		current.Raw = ""
		result.scoped = append(result.scoped, *current)
	}
	for _, field := range fields {
		if field == "" {
			continue
		}
		name, value, hasValue := strings.Cut(field, "=")
		name = asciiLower(strings.TrimSpace(name))
		if !cookieAttribute(name) {
			if !hasValue {
				// A bare token cannot start a new cookie. Treat an
				// unknown flag as a malformed restriction on this one.
				invalid = true
				result.unknownValues = true
				continue
			}
			commit()
			current, ok = extractorCookie(field)
			invalid = !ok
			if invalid {
				result.unknownValues = true
			} else if current.Value != "" {
				result.values = append(result.values, current.Value)
				if strings.HasPrefix(value, `"`) && credentialLength(current.Value) {
					// A title can repeat the escaped form instead of the decoded one.
					result.values = append(result.values, value[1:len(value)-1])
				}
			}
			seen = map[string]bool{}
			continue
		}
		if current == nil || invalid {
			// A reserved name can itself be a cookie name in yt-dlp's
			// output. Without an unambiguous group its value is unknown.
			result.unknownValues = true
			continue
		}
		if seen[name] {
			invalid = true
			result.unknownValues = true
			continue
		}
		seen[name] = true
		switch name {
		case "domain":
			current.Domain = value
			invalid = !hasValue || value == ""
		case "path":
			current.Path = value
			invalid = !hasValue || !strings.HasPrefix(value, "/")
		case "secure":
			current.Secure = true
			invalid = hasValue
		case "expires":
			seconds, err := strconv.ParseInt(value, 10, 64)
			invalid = !hasValue || err != nil || seconds <= 0 || seconds > 253402300799 // through year 9999
			if !invalid {
				current.Expires = time.Unix(seconds, 0)
			}
		case "version":
			// yt-dlp uses this for the old Netscape/RFC cookies. It
			// changes neither the cookie's scope nor its value.
			invalid = !hasValue || value != "0" && value != "1"
		default:
			// yt-dlp doesn't emit these attributes. Refusing the
			// group is safer than silently dropping a restriction.
			invalid = true
		}
		if invalid {
			result.unknownValues = true
		}
	}
	commit()
	return result
}

// Raw Cookie headers from older extractors are discarded as request headers,
// but their values are still private if the extractor echoes them in a title.
func headerCookieValues(headers *py.Object) extractedCookies {
	var result extractedCookies
	if headers == nil {
		return result
	}
	for _, name := range headers.Keys {
		if !strings.EqualFold(name, "Cookie") && !strings.EqualFold(name, "Cookie2") {
			continue
		}
		raw, ok := headers.Get(name).(string)
		if !ok || len(raw) > 64<<10 {
			result.unknownValues = true
			continue
		}
		if strings.TrimSpace(raw) == "" {
			continue
		}
		cookies, err := http.ParseCookie(raw)
		if err != nil {
			result.unknownValues = true
			continue
		}
		for _, c := range cookies {
			if c.Value != "" {
				result.values = append(result.values, c.Value)
			}
		}
	}
	return result
}

// metadataCookieValues gathers secrets only for redaction. Walk every
// metadata object, including rejected formats and nested requested downloads.
// Never use its values for outgoing requests; scope comes only from the
// selected format in linkOf.
func metadataCookieValues(metadata *py.Object) extractedCookies {
	var result extractedCookies
	add := func(c extractedCookies) {
		result.values = append(result.values, c.values...)
		result.unknownValues = result.unknownValues || c.unknownValues
	}
	pending := []any{metadata}
	for len(pending) > 0 {
		last := len(pending) - 1
		node := pending[last]
		pending = pending[:last]
		switch obj := node.(type) {
		case *py.Object:
			if obj == nil {
				continue
			}
			add(linkCookies(obj.Get("cookies"), ""))
			if raw := obj.Get("http_headers"); raw != nil {
				headers := py.AsObject(raw)
				if headers == nil {
					result.unknownValues = true
				} else {
					add(headerCookieValues(headers))
				}
			}
			for _, key := range obj.Keys {
				if key != "cookies" && key != "http_headers" {
					pending = append(pending, obj.Get(key))
				}
			}
		case []any:
			pending = append(pending, obj...)
		}
	}
	return result
}

// URL-like text in titles can contain a mix of lowercase and uppercase
// percent escapes, or unrelated literal percent signs. Decode valid escape
// pairs individually for the privacy check rather than rejecting all of it.
func decodeTitleEscapes(title string) string {
	var out strings.Builder
	for i := 0; i < len(title); i++ {
		if title[i] == '%' && i+2 < len(title) {
			if b, err := strconv.ParseUint(title[i+1:i+3], 16, 8); err == nil {
				out.WriteByte(byte(b))
				i += 2
				continue
			}
		}
		out.WriteByte(title[i])
	}
	return out.String()
}

// Short preferences like lang=en can be ordinary title text. Count characters,
// not bytes, so a few non-ASCII letters don't blank the title either.
func credentialLength(value string) bool {
	return utf8.RuneCountInString(value) >= 8
}

func hideCookieValues(title string, values []string) string {
	if len(values) == 0 {
		return title
	}
	// Check encoded values before replacing any shorter raw cookie. An
	// overlapping short value could otherwise obscure a longer encoded
	// credential and leave a fragment visible.
	for _, decoded := range []string{decodeTitleEscapes(title), decodeTitleEscapes(strings.ReplaceAll(title, "+", " "))} {
		if decoded != title {
			for _, value := range values {
				if credentialLength(value) && strings.Contains(decoded, value) {
					return "link"
				}
			}
		}
	}
	// Long values first, so a shorter cookie cannot leave a fragment of
	// a longer one visible. A single replacement pass avoids recursion.
	seen := map[string]bool{}
	var forms []string
	for _, value := range values {
		if !credentialLength(value) {
			continue
		}
		for _, form := range []string{value, url.QueryEscape(value), url.PathEscape(value)} {
			if !seen[form] {
				seen[form] = true
				forms = append(forms, form)
			}
		}
	}
	sort.SliceStable(forms, func(i, j int) bool { return len(forms[i]) > len(forms[j]) })
	var pairs []string
	for _, form := range forms {
		pairs = append(pairs, form, "…")
	}
	return strings.NewReplacer(pairs...).Replace(title)
}

// addLinkCookies is called just before each outgoing request, after every
// redirect and for each HLS entry. The media origin is checked by the relay.
// Use the logical URL here, even when its connection was pinned to an IP.
func addLinkCookies(req *http.Request, to *url.URL, cookies []http.Cookie, now time.Time) {
	var header strings.Builder
	for i := range cookies {
		c := &cookies[i]
		if cookieDomain(c.Domain, to.Hostname()) && cookiePath(c.Path, to.EscapedPath()) &&
			(!c.Secure || to.Scheme == "https") && (c.Expires.IsZero() || now.Before(c.Expires)) {
			// AddCookie would quote spaces and commas a second time.
			if header.Len() > 0 {
				header.WriteString("; ")
			}
			header.WriteString(c.Name)
			header.WriteByte('=')
			header.WriteString(c.Value)
		}
	}
	if header.Len() > 0 {
		req.Header.Set("Cookie", header.String())
	}
}
