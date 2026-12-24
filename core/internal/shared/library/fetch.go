package library

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
	"github.com/eyadsibai/rimokon/core/internal/shared/urlopen"
)

const (
	timeout  = 10 * time.Second // of each wait on a server: to connect, and for each read
	sizeMax  = 64 << 20         // the most a reply may be
	clientID = "Beam"
	version  = "1"
)

// secretHeaders and secretParams are where a library's token is: Jellyfin's and Plex's.
var (
	secretHeaders = []string{"Authorization", "X-Plex-Token", "X-Emby-Token", "X-Mediabrowser-Token", "Cookie"}
	secretParams  = map[string]bool{"apikey": true, "api_key": true, "x-plex-token": true, "x-emby-token": true,
		"x-mediabrowser-token": true}
)

// port is an address's port: "" when it has none, not ok when it isn't one.
func port(u py.URL) (string, bool) {
	host := u.Netloc[strings.LastIndexByte(u.Netloc, '@')+1:]
	if i := strings.LastIndexByte(host, ']'); i >= 0 {
		host = host[i+1:]
	}
	_, p, _ := strings.Cut(host, ":")
	if p == "" {
		return "", true
	}
	n, err := strconv.ParseUint(p, 10, 16)
	return strconv.FormatUint(n, 10), err == nil
}

// SameOrigin says whether a request to address to may carry the secrets meant for address
// from: the same host and port, and the same scheme (or http going up to https), never another.
func SameOrigin(from, to string) bool {
	a, err := py.SplitURL(from)
	b, err2 := py.SplitURL(to)
	if err != nil || err2 != nil {
		return false
	}
	pa, ok := port(a)
	pb, ok2 := port(b)
	if !ok || !ok2 {
		return false
	}
	user := func(u py.URL) string { return u.Netloc[:strings.LastIndexByte(u.Netloc, '@')+1] }
	if pa != pb { // a default port is the same server as none: https://h and https://h:443
		standard := map[string]string{"http": "80", "https": "443"}
		if pa == "" {
			pa = standard[a.Scheme]
		}
		if pb == "" {
			pb = standard[b.Scheme]
		}
	}
	return a.Hostname() != "" && a.Hostname() == b.Hostname() && pa == pb && user(a) == user(b) &&
		(a.Scheme == b.Scheme || a.Scheme == "http" && b.Scheme == "https")
}

// WithoutSecretParams is an address without a token in its query; the rest of it as it was.
func WithoutSecretParams(address string) string {
	rest, fragment := address, ""
	if i := strings.IndexByte(rest, '#'); i >= 0 {
		rest, fragment = rest[:i], rest[i:]
	}
	base, query, _ := strings.Cut(rest, "?")
	if query == "" {
		return address
	}
	var keep []string
	for _, p := range strings.Split(query, "&") {
		name, _, _ := strings.Cut(p, "=")
		if !secretParams[strings.ToLower(py.Unquote(strings.ReplaceAll(name, "+", " ")))] {
			keep = append(keep, p)
		}
	}
	if len(keep) > 0 {
		base += "?" + strings.Join(keep, "&")
	}
	return base + fragment
}

// errRedirect is why a redirect isn't followed, said of the server.
type errRedirect string

func (e errRedirect) Error() string { return string(e) }

// Client fetches from a library's server. It follows redirects as urllib did, but a token (and
// any cookie) goes on only within the server's own origin (SameOrigin): once a redirect leaves
// it, the rest of the way goes without, in the headers and in the address.
func Client(timeout time.Duration) *http.Client {
	c := urlopen.Client(timeout)
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		last := via[len(via)-1]
		code := req.Response.StatusCode
		reads := last.Method == http.MethodGet || last.Method == http.MethodHead
		switch {
		case !reads && (code == http.StatusTemporaryRedirect || code == http.StatusPermanentRedirect):
			return http.ErrUseLastResponse // as it came: a password is never sent a second time
		case req.URL.Scheme != "http" && req.URL.Scheme != "https":
			return errRedirect("redirects to an address that isn't http or https")
		case len(via) > 10:
			return errRedirect("redirects in a loop")
		}
		req.Header.Del("Referer")
		at := via[0].URL.String()
		for _, r := range append(via[1:len(via):len(via)], req) {
			next := r.URL.String()
			if !SameOrigin(at, next) {
				for _, h := range secretHeaders {
					req.Header.Del(h)
				}
				if u, err := url.Parse(WithoutSecretParams(req.URL.String())); err == nil {
					req.URL = u
				}
				break
			}
			at = next
		}
		return nil
	}
	return c
}

// fetch GETs an address, or POSTs body when there's one, and gives the reply's bytes. Its
// errors name the server, never the path, the query or the headers.
func fetch(ctx context.Context, address string, headers http.Header, body []byte, wait time.Duration) ([]byte, error) {
	u, err := py.SplitURL(address)
	if err != nil {
		return nil, fail("not a server address")
	}
	where := u.Scheme + "://" + u.Netloc[strings.LastIndexByte(u.Netloc, '@')+1:]
	method := http.MethodGet
	var r io.Reader
	if body != nil {
		method, r = http.MethodPost, bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, address, r)
	if err != nil { // its text has the whole address
		return nil, fail("can't reach %s (not an address Rimokon can ask)", where)
	}
	req.Header.Set("User-Agent", clientID+"/"+version)
	req.Header.Set("Accept", "application/json")
	for k, v := range headers {
		req.Header[k] = v
	}
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := Client(wait).Do(req)
	if err != nil {
		return nil, unreached(err, where, address, wait)
	}
	defer resp.Body.Close()
	switch code := resp.StatusCode; {
	case code == 401 || code == 403:
		return nil, &Error{Status: code, Msg: fmt.Sprintf("%s refused Rimokon's sign-in (HTTP %d); "+
			"set the library up again: rimokon library add ...", where, code)}
	case code == 404:
		return nil, &Error{Status: code, Msg: where + " has nothing at that address (HTTP 404); is the address right, " +
			"and is it that kind of server?"}
	case code < 200 || code > 299:
		return nil, &Error{Status: code, Msg: fmt.Sprintf("%s answered HTTP %d", where, code)}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, sizeMax+1))
	if err != nil {
		return nil, unreached(err, where, address, wait)
	}
	if len(data) > sizeMax {
		return nil, fail("%s sent more than %d MB", where, sizeMax>>20)
	}
	return data, nil
}

// unreached is the error for a request that got no reply, or not all of one.
func unreached(err error, where, address string, wait time.Duration) error {
	var ue *url.Error
	if errors.As(err, &ue) { // its text has the address
		err = ue.Err
	}
	var ne net.Error
	var dns *net.DNSError
	var redirect errRedirect
	switch {
	case errors.Is(err, context.Canceled):
		return err
	case errors.As(err, &redirect):
		return fail("%s %v", where, redirect)
	case strings.Contains(err.Error(), "failed to parse Location header"): // the text has that address, and a token it repeats
		return fail("%s redirects to something that isn't an address", where)
	case !errors.As(err, &dns) && (errors.As(err, &ne) && ne.Timeout() || errors.Is(err, syscall.ETIMEDOUT)):
		return fail("%s didn't answer within %gs", where, wait.Seconds())
	case errors.Is(err, io.ErrUnexpectedEOF):
		return fail("%s sent a broken reply (IncompleteRead)", where)
	case errors.Is(err, io.EOF):
		return fail("can't reach %s (%v)", where, urlopen.ErrClosed)
	case strings.Contains(err.Error(), "malformed HTTP") || strings.Contains(err.Error(), "readLoopPeekFail"): // it spoke before it was asked
		return fail("%s sent a broken reply (BadStatusLine)", where)
	}
	why, ok := py.OSError(err)
	if !ok { // a certificate's names may be in it
		why = discover.Clean(rimokonlog.HideSecrets(urlopen.Scrub(err.Error(), address)))
		return &Error{Msg: fmt.Sprintf("can't reach %s (%s)", where, why), ForLog: "can't reach the server (why is on stderr)"}
	}
	if strings.HasPrefix(why, "[Errno ") {
		_, why, _ = strings.Cut(why, "] ")
	}
	return fail("can't reach %s (%s)", where, why)
}

// unlike is the error for an answer that's JSON, but not of the shape a media server's has.
func unlike(address string) error {
	u, _ := py.SplitURL(address)
	return fail("%s://%s didn't answer like a media server (it sent something else); is the address right?", u.Scheme,
		u.Netloc[strings.LastIndexByte(u.Netloc, '@')+1:])
}

// ask is fetch for a reply in JSON: an empty object for an empty one. A byte order mark before it is
// no matter.
func ask(ctx context.Context, address string, headers http.Header, body []byte, wait time.Duration) (any, error) {
	data, err := fetch(ctx, address, headers, body, wait)
	if err != nil {
		return nil, err
	}
	if data = bytes.TrimPrefix(data, []byte("\ufeff")); len(bytes.TrimSpace(data)) == 0 {
		return py.NewObject(), nil
	}
	v, err := py.Load(data)
	if err != nil {
		u, _ := py.SplitURL(address)
		return nil, fail("%s://%s didn't answer like a media server (no JSON); is the address right?", u.Scheme,
			u.Netloc[strings.LastIndexByte(u.Netloc, '@')+1:])
	}
	return v, nil
}

// DeviceID is a stable, anonymous id for this computer, which a server lists as Beam's device.
func DeviceID() string {
	host, _ := os.Hostname()
	sum := sha256.Sum256([]byte("beam\x00" + host))
	return hex.EncodeToString(sum[:])[:32]
}
