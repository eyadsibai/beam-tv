package caster

import (
	"bytes"
	"container/list"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/urlopen"
	"github.com/eyadsibai/beam-tv/core/internal/shared/webserve"
)

const (
	relaysKept  = 8        // links (each video and its sound is one) the relay still serves
	playlistMax = 8 << 20  // bytes of an HLS playlist the relay rewrites
	refsKept    = 20000    // a live stream's playlist names new segments for as long as it plays
	refMax      = 4096     // the longest address taken from a playlist (a hostile one could be MBs)
	refsBytes   = 16 << 20 // and all the addresses kept, together
	entriesMax  = 80000    // entries of one playlist, the same address named again included
)

// relay is a link's media as ffmpeg on this computer reads it, at
// http://127.0.0.1:PORT/relay/<key>/v. Any program here can read a command line, and a link (or
// the address yt-dlp finds for it, or its headers) may carry a token, so ffmpeg is given only
// this address; the key is random, and forgotten a few links later (relaysKept). Range requests
// pass through, so ffmpeg can seek. An HLS playlist's own addresses (variants, segments, keys)
// come back rewritten to /relay/<key>/<n>, so they go through here too.
type relay struct {
	key     string
	url     string
	headers []header
	homes   []*url.URL // its own hosts: where the media is, and the page the user gave
	port    int

	mu       sync.Mutex
	refs     map[string]*list.Element // n -> ref
	ids      map[string]*list.Element // its address -> the same
	order    *list.List               // the refs, the longest unnamed first
	next     int
	refBytes int
	limits   [3]int // refsKept, refsBytes and entriesMax
}

type header struct{ name, value string }

type ref struct{ n, url string }

func newRelay(key string, m Media, page string, port int) *relay {
	r := &relay{key: key, url: m.URL, port: port, refs: map[string]*list.Element{}, ids: map[string]*list.Element{},
		order: list.New(), limits: [3]int{refsKept, refsBytes, entriesMax}}
	for _, u := range []string{m.URL, page} {
		if home, err := url.Parse(u); err == nil && IsURL(u) {
			r.homes = append(r.homes, home)
		}
	}
	if m.Headers != nil {
		for _, k := range m.Headers.Keys {
			r.headers = append(r.headers, header{k, py.Str(m.Headers.Vals[k])})
		}
	}
	return r
}

// address is where ffmpeg reads what stands for n.
func (r *relay) address(n, url string) string {
	return "http://127.0.0.1:" + strconv.Itoa(r.port) + "/relay/" + r.key + "/" + n + mediaExt(url)
}

var mediaExtRe = regexp.MustCompile(`^\.[A-Za-z0-9]{1,8}$`)

// mediaExt is an address's extension (.m3u8, .ts, ...): ffmpeg goes by it to read HLS at all.
func mediaExt(url string) string {
	u, err := py.SplitURL(url)
	if err != nil {
		return ""
	}
	_, ext := py.Splitext(u.Path)
	if !mediaExtRe.MatchString(ext) {
		return ""
	}
	return ext
}

// lookup is the address that /relay/<key>/<name> stands for, or "".
func (r *relay) lookup(name string) string {
	n, _, _ := strings.Cut(name, ".")
	if n == "v" {
		return r.url
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if e := r.refs[n]; e != nil {
		return e.Value.(*ref).url
	}
	return ""
}

// everywhere says whether a link's header goes to every server: what a media server may need,
// and what says nothing of who asks. (The relay's own Range and Accept-Encoding go too.)
func everywhere(name string) bool {
	switch n := strings.ToLower(name); n {
	case "user-agent", "referer", "origin", "range":
		return true
	default:
		return strings.HasPrefix(n, "accept")
	}
}

// home says whether an address is on one of the stream's own hosts, where its other headers may
// go: exactly that host, the port too. The one other place is the same host's HTTPS when that
// was HTTP, both on their usual ports: the same computer, on a safer line. Never its HTTP when
// that was HTTPS. Names are the same only when they're written in the same ASCII letters, small
// or not (Go also takes ſ for s).
func (r *relay) home(to *url.URL) bool {
	return slices.ContainsFunc(r.homes, func(h *url.URL) bool {
		if h.Hostname() == "" || asciiLower(h.Hostname()) != asciiLower(to.Hostname()) {
			return false
		}
		return h.Scheme == to.Scheme && portOf(h) == portOf(to) ||
			h.Scheme == "http" && portOf(h) == "80" && to.Scheme == "https" && portOf(to) == "443"
	})
}

func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

func portOf(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
}

// headersFor are the link's headers for a server, its own (home) or another, and the names of
// those held back from it.
func (r *relay) headersFor(home bool) (http.Header, []string) {
	out, held := http.Header{}, []string(nil)
	for _, h := range r.headers {
		switch name := strings.ToLower(h.name); {
		case name == "accept-encoding", name == "host", name == "content-length", name == "connection", name == "transfer-encoding":
			// the relay's own business
		case name == "referer", name == "origin":
			out[http.CanonicalHeaderKey(h.name)] = []string{withoutLogin(h.value)}
		case everywhere(name), home:
			out[http.CanonicalHeaderKey(h.name)] = []string{h.value}
		default:
			held = append(held, h.name)
		}
	}
	if out["User-Agent"] == nil {
		out["User-Agent"] = []string{"Python-urllib/3"} // as cast's was, rather than Go's
	}
	// Never a compressed answer: nothing here decodes it, and neither the playlist's rewriting
	// nor ffmpeg (told nothing of it) could read it
	out["Accept-Encoding"] = []string{"identity"}
	return out, held
}

// withoutLogin is an address without the name and password in it, as a browser's Referer is.
func withoutLogin(address string) string {
	scheme, rest, ok := strings.Cut(address, "://")
	if !ok {
		return address
	}
	end := strings.IndexAny(rest, "/?#")
	if end < 0 {
		end = len(rest)
	}
	return scheme + "://" + rest[strings.LastIndexByte(rest[:end], '@')+1:]
}

// A media library's token in an address: Jellyfin's (both spellings) and Plex's.
var tokenParams = []string{"apikey", "api_key", "x-plex-token", "x-emby-token", "x-mediabrowser-token"}

// withoutTokens is an address without a library's token in its query; the rest as it was.
func withoutTokens(address string) string {
	rest, fragment, _ := strings.Cut(address, "#")
	path, query, ok := strings.Cut(rest, "?")
	if !ok {
		return address
	}
	kept := slices.DeleteFunc(strings.Split(query, "&"), func(p string) bool {
		name, _, _ := strings.Cut(p, "=")
		return slices.Contains(tokenParams, strings.ToLower(py.Unquote(strings.ReplaceAll(name, "+", " "))))
	})
	if len(kept) > 0 {
		path += "?" + strings.Join(kept, "&")
	}
	if fragment != "" {
		path += "#" + fragment
	}
	return path
}

// relayClient fetches for the relay, 30 s at most for each step; the relay follows redirects
// itself, as each needs its own headers.
var relayClient = func() *http.Client {
	c := urlopen.Client(30 * time.Second)
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	c.Transport.(*http.Transport).DisableCompression = true
	return c
}()

// statusError is an answer that isn't the media.
type statusError int

func (e statusError) Error() string { return "HTTP " + strconv.Itoa(int(e)) }

var errBadUpstream = statusError(http.StatusBadGateway)

// fetch asks for an address, following its redirects, to the web only. held is told of each
// header held back from a server that then refused.
func (r *relay) fetch(ctx context.Context, method, address, byteRange string, held func(name, host string)) (*http.Response, error) {
	home, last := true, ""
	for range 11 {
		u, err := url.Parse(address)
		if err != nil || !IsURL(address) || u.Host == "" {
			return nil, errBadUpstream
		}
		req, err := http.NewRequestWithContext(ctx, method, address, nil)
		if err != nil {
			return nil, errBadUpstream
		}
		var kept []string
		// What was held back once stays so, wherever the redirects lead; and none leads down to HTTP
		home = home && r.home(u) && !(last == "https" && u.Scheme == "http")
		last = u.Scheme
		req.Header, kept = r.headersFor(home)
		if byteRange != "" {
			req.Header["Range"] = []string{byteRange}
		}
		resp, err := relayClient.Do(req)
		if err != nil {
			return nil, errBadUpstream
		}
		switch code := resp.StatusCode; {
		case code >= 200 && code < 300:
			return resp, nil
		case slices.Contains([]int{301, 302, 303, 307, 308}, code) && resp.Header.Get("Location") != "":
			resp.Body.Close()
			if address, err = py.Join(address, resp.Header.Get("Location")); err != nil {
				return nil, errBadUpstream
			}
		default:
			resp.Body.Close()
			if code == 401 || code == 403 {
				for _, name := range kept {
					held(name, u.Host)
				}
			}
			if code >= 400 && code < 600 {
				return nil, statusError(code)
			}
			return nil, errBadUpstream
		}
	}
	return nil, errBadUpstream // round and round
}

func isPlaylist(contentType, address string) bool {
	if strings.Contains(strings.ToLower(contentType), "mpegurl") {
		return true
	}
	u, err := py.SplitURL(address)
	path := strings.ToLower(u.Path)
	return err == nil && (strings.HasSuffix(path, ".m3u8") || strings.HasSuffix(path, ".m3u"))
}

// serve answers ffmpeg's request for what `name` stands for.
func (r *relay) serve(w http.ResponseWriter, req *http.Request, name string, held func(name, host string)) {
	fail := func(err error) {
		var code statusError
		if !errors.As(err, &code) {
			code = errBadUpstream
		}
		webserve.Error(w, req, int(code), "")
	}
	address := r.lookup(name)
	if address == "" {
		webserve.Error(w, req, 404, "")
		return
	}
	if u, err := url.Parse(address); err == nil && !r.home(u) {
		address = withoutTokens(address) // what a playlist names is its server's choice
	}
	// A playlist is rewritten whole, so a part of one is never asked for
	want := req.Header.Get("Range")
	if isPlaylist("", address) {
		want = ""
	}
	resp, err := r.fetch(req.Context(), req.Method, address, want, held)
	if err == nil && want != "" && resp.StatusCode == http.StatusPartialContent &&
		isPlaylist(resp.Header.Get("Content-Type"), resp.Request.URL.String()) {
		resp.Body.Close() // a playlist after all (by its type): the whole of it
		resp, err = r.fetch(req.Context(), req.Method, address, "", held)
	}
	if err != nil {
		fail(err)
		return
	}
	defer resp.Body.Close()
	from := resp.Request.URL.String()
	h := w.Header()
	playlist := isPlaylist(resp.Header.Get("Content-Type"), from)
	for _, k := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges"} {
		if v := resp.Header.Get(k); v != "" && (k == "Content-Type" || !playlist) {
			h[k] = []string{v}
		}
	}
	if h["Content-Type"] == nil {
		h["Content-Type"] = nil // none was said: Go mustn't guess one
	}
	h["Connection"] = []string{"close"}
	if !playlist || req.Method == http.MethodHead {
		if h["Content-Length"] == nil {
			h["Transfer-Encoding"] = []string{"identity"} // it ends with the connection
		}
		w.WriteHeader(resp.StatusCode)
		if req.Method == http.MethodHead {
			return
		}
		io.Copy(w, resp.Body) // until ffmpeg hangs up (a seek, or the end), or the server does
		return
	}
	// Too long, or cut short (ended before the length it said): never sent as if whole
	data, err := io.ReadAll(io.LimitReader(resp.Body, playlistMax+1))
	if err != nil || len(data) > playlistMax {
		h["Content-Type"] = nil
		fail(errBadUpstream)
		return
	}
	if bytes.HasPrefix(bytes.TrimLeft(data, "\xef\xbb\xbf \r\n\t"), []byte("#EXTM3U")) {
		text, err := r.rewrite(py.DecodeReplace(data), from)
		if err != nil {
			fail(err)
			return
		}
		data = []byte(text)
	}
	h["Content-Length"] = []string{strconv.Itoa(len(data))}
	w.WriteHeader(http.StatusOK)
	w.Write(data)
}

// rewrite is an HLS playlist with each address in it (a line, or a tag's URI="...") made
// absolute and pointed at this relay. A first reading collects the addresses and checks them, and
// stops as soon as there are too many, however many more the playlist has: so one that's refused
// takes little memory, and leaves the relay's addresses as they were. The number of entries is
// limited too, each being a line of up to about 90 bytes in what ffmpeg gets.
func (r *relay) rewrite(text, base string) (string, error) {
	text = strings.TrimPrefix(text, "\ufeff") // or its first line would be an entry
	found := newEntries(base, r.limits)
	for line := range py.Lines(text) {
		if _, ok := eachEntry(line, func(entry string) (string, bool) { return "", found.add(entry) }); !ok {
			return "", errBadUpstream
		}
	}
	names := r.refsFor(found.urls)
	var out strings.Builder
	for line := range py.Lines(text) {
		line, _ = eachEntry(line, func(entry string) (string, bool) {
			if u := found.at[entry]; u != "" {
				return names[u], true
			}
			return entry, true // data:, skd: ... stay as they are
		})
		out.WriteString(line)
		out.WriteByte('\n')
	}
	return out.String(), nil
}

// eachEntry is a playlist's line with its addresses replaced by via's answers, until via says no
// more.
func eachEntry(line string, via func(entry string) (string, bool)) (string, bool) {
	switch t := py.Strip(line); {
	case t == "":
	case !strings.HasPrefix(t, "#"):
		return via(t)
	case strings.Contains(t, `URI="`):
		var out strings.Builder
		for {
			before, rest, ok := strings.Cut(line, `URI="`)
			entry, after, closed := strings.Cut(rest, `"`)
			if !ok || !closed {
				break
			}
			to, more := via(entry)
			if !more {
				return "", false
			}
			out.WriteString(before + `URI="` + to + `"`)
			line = after
		}
		return out.String() + line, true
	}
	return line, true
}

// entries are a playlist's addresses, as far as it has been read.
type entries struct {
	base   string
	limits [3]int
	at     map[string]string // each entry's absolute address, "" for one that's left as it is
	urls   []string          // those addresses, each once
	has    map[string]string // each of them, to itself: "a" and "./a" keep one long address, not two
	named  int               // entries, the same ones again included
	size   int
}

func newEntries(base string, limits [3]int) *entries {
	return &entries{base: base, limits: limits, at: map[string]string{}, has: map[string]string{}}
}

// add takes an entry in, or says that the playlist is to be refused.
func (e *entries) add(entry string) bool {
	if e.named++; e.named > e.limits[2] {
		return false
	}
	if len(entry) > 4*refMax { // joining it would take many times its size
		return false
	}
	if _, ok := e.at[entry]; ok {
		return true
	}
	e.at[entry] = ""
	u, err := py.Join(e.base, py.Strip(entry))
	switch {
	case err != nil: // a malformed address ("http://[x"): left for ffmpeg to fail on
		return true
	case len(u) > refMax: // refused whole: not kept (memory), and not left for ffmpeg to fetch without the relay
		return false
	case !IsURL(u):
		return true
	}
	if same, ok := e.has[u]; ok {
		e.at[entry] = same
		return true
	}
	e.at[entry], e.has[u] = u, u
	e.urls = append(e.urls, u)
	e.size += len(u)
	return len(e.urls) <= e.limits[0] && e.size <= e.limits[1]
}

// refsFor are the relay's addresses for a playlist's, which are no more than the relay keeps:
// all of them are kept until newer ones push them out.
func (r *relay) refsFor(urls []string) map[string]string {
	names := make(map[string]string, len(urls))
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, u := range urls {
		e := r.ids[u]
		if e == nil {
			e = r.order.PushBack(&ref{strconv.Itoa(r.next), u})
			r.next++
			r.ids[u], r.refs[e.Value.(*ref).n] = e, e
			r.refBytes += len(u)
		} else {
			r.order.MoveToBack(e) // named again: now among the newest, kept the longest
		}
		names[u] = r.address(e.Value.(*ref).n, u)
	}
	for r.order.Len() > r.limits[0] || r.refBytes > r.limits[1] && r.order.Len() > 1 {
		old := r.order.Remove(r.order.Front()).(*ref) // the oldest: never one of these
		delete(r.refs, old.n)
		delete(r.ids, old.url)
		r.refBytes -= len(old.url)
	}
	return names
}
