package caster

import (
	"bytes"
	"container/list"
	"context"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/library/dlna"
	"github.com/eyadsibai/rimokon/core/internal/shared/netdial"
	"github.com/eyadsibai/rimokon/core/internal/shared/urlopen"
	"github.com/eyadsibai/rimokon/core/internal/shared/webserve"
)

const (
	relaysKept  = 8        // links (each video and its sound is one) the relay still serves
	playlistMax = 8 << 20  // bytes of an HLS playlist the relay rewrites
	refsKept    = 20000    // a live stream's playlist names new segments for as long as it plays
	refMax      = 4096     // the longest address taken from a playlist (a hostile one could be MBs)
	refsBytes   = 16 << 20 // and all the addresses kept, together
	entriesMax  = 80000    // entries of one playlist, the same address named again included
	goesOn      = 10       // pieces of a stream fetched after one that was refused
)

// relay is a link's media as ffmpeg on this computer reads it, at
// http://127.0.0.1:PORT/relay/<key>/v. Any program here can read a command line, and a link (or
// the address yt-dlp finds for it, or its headers) may carry a token, so ffmpeg is given only
// this address; the key is random, and forgotten a few links later (relaysKept). Range requests
// pass through, so ffmpeg can seek. An HLS playlist's own addresses (variants, segments, keys)
// come back rewritten to /relay/<key>/<n>, so they go through here too.
type relay struct {
	pinned       *dlna.Resource
	key          string
	url          string
	headers      []header
	cookieOrigin *url.URL
	cookies      []http.Cookie
	homes        []*url.URL // its own hosts: where the media is, and the page the user gave
	page         *Page      // that page: what's on its host may be at home
	port         int
	log          func(level, line string)
	login        string // of the ffmpeg that reads it, for the relay as its proxy
	// Under the server's lock: the ffmpegs reading it, and whether it's to go once they've
	// ended (ForgetRelays)
	readers   int
	forgotten bool

	mu       sync.Mutex
	why      *Error // why some of its media wasn't fetched
	since    int    // the pieces that were, since then
	logged   string
	refs     map[string]*list.Element // n -> ref
	ids      map[refID]*list.Element  // its address, and whose -> the same
	order    *list.List               // the refs, the longest unnamed first
	next     int
	refBytes int
	limits   [3]int // refsKept, refsBytes and entriesMax
}

type header struct{ name, value string }

type ref struct {
	n, url string
	own    bool // named by the page's own host, which may name more of its own: fixed for the ref
}

// refID is what one ref stands for: an address that another playlist names too gets a ref of its
// own unless both are the page's own, or neither is.
type refID struct {
	url string
	own bool
}

func newRelay(key string, m Media, page *Page, port int) *relay {
	r := &relay{key: key, url: m.URL, port: port, refs: map[string]*list.Element{}, ids: map[refID]*list.Element{},
		order: list.New(), limits: [3]int{refsKept, refsBytes, entriesMax}, page: page, log: func(string, string) {}, login: secret(24)}
	r.cookieOrigin, _ = url.Parse(m.URL)
	r.cookies = m.cookies
	r.pinned = m.Resource
	hosts := []string{m.URL}
	if page != nil {
		hosts = append(hosts, page.URL)
	}
	for _, u := range hosts {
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

// lookup is the address that /relay/<key>/<name> stands for, "" for none, and whether nobody but
// the user's link and its own host had a part in it.
func (r *relay) lookup(name string) (address string, own bool) {
	n, _, _ := strings.Cut(name, ".")
	if n == "v" {
		return r.url, true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if e := r.refs[n]; e != nil {
		return e.Value.(*ref).url, e.Value.(*ref).own
	}
	return "", false
}

// refuse notes why the link's media isn't fetched, for the player to show: the first reason, but
// any other says more than errAround.
func (r *relay) refuse(why *Error) error {
	r.mu.Lock()
	first := r.why == nil || r.why == errAround && why != errAround
	if first {
		r.why = why
	}
	r.since = 0
	first = first && r.logged != why.LogMessage
	if first {
		r.logged = why.LogMessage
	}
	r.mu.Unlock()
	if first {
		r.log("WARN", why.LogMessage)
	}
	return why
}

// played is told of each piece that ffmpeg had whole. After enough of them it has gone on without
// what was refused (an advertisement, say), which isn't why it fails later.
func (r *relay) played() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.since++; r.since >= goesOn {
		r.why = nil
	}
}

func (r *relay) refused() *Error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.why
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
	return slices.ContainsFunc(r.homes, func(h *url.URL) bool { return sameHost(h, to) })
}

func sameHost(h, to *url.URL) bool {
	if h.Hostname() == "" || asciiLower(h.Hostname()) != asciiLower(to.Hostname()) {
		return false
	}
	return samePort(h, to)
}

func samePort(h, to *url.URL) bool {
	return h.Scheme == to.Scheme && portOf(h) == portOf(to) ||
		h.Scheme == "http" && portOf(h) == "80" && to.Scheme == "https" && portOf(to) == "443"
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
// itself, as each needs its own headers, and its own look at where it goes (guard).
var relayClient = func() *http.Client {
	c := urlopen.ClientBy(netdial.Dialer{Timeout: 30 * time.Second, ControlContext: guard})
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	t := c.Transport.(*http.Transport)
	t.DisableCompression = true
	t.DisableKeepAlives = true // guard is asked as a connection is made, not when one is used again
	// the proxy that fetch judged by, for the address it judged: not the proxy for an address
	// that fetch put in for a name (proxyOf is the tests' to change)
	t.Proxy = func(r *http.Request) (*url.URL, error) {
		if s, ok := r.Context().Value(stepKey{}).(*step); ok {
			return s.proxy, nil
		}
		return proxyOf(r)
	}
	return c
}()

// statusError is an answer that isn't the media.
type statusError int

func (e statusError) Error() string { return "HTTP " + strconv.Itoa(int(e)) }

var errBadUpstream = statusError(http.StatusBadGateway)

// fetched is an answer, and whether nobody but the page's own host had a part in it (own): what
// that host names may be at home too, and another's may not.
type fetched struct {
	*http.Response
	own    bool
	opened *urlopen.Conns
}

// close lets go of the answer, and waits until its connection has closed: some services allow one
// at a time.
func (f *fetched) close() {
	f.Body.Close()
	f.opened.Wait(time.Second)
}

// fetch asks for an address, following its redirects, to the web only. own is lookup's. held is
// told of each header held back from a server that then refused.
func (r *relay) fetch(ctx context.Context, method, address string, own bool, byteRange string, held func(name, host string)) (*fetched, error) {
	if r.pinned != nil {
		resp, err := r.pinned.Read(ctx, method, address, byteRange)
		if err != nil {
			return nil, err
		}
		return &fetched{resp, true, &urlopen.Conns{}}, nil
	}
	home, cookieHome, last := true, true, ""
	for range 11 {
		u, err := url.Parse(address)
		if err != nil || !IsURL(address) || u.Host == "" {
			return nil, errBadUpstream
		}
		if u.Hostname() == "" {
			return nil, r.refuse(errNoHost)
		}
		s := &step{port: r.port}
		var pin netip.AddrPort // the address the proxy is asked for, for a name
		var judged url.URL     // and the address by its name
		client := relayClient
		req, err := http.NewRequestWithContext(s.opened.In(context.WithValue(ctx, stepKey{}, s)), method, address, nil)
		if err != nil {
			return nil, errBadUpstream
		}
		if s.proxy, err = proxyOf(req); err != nil {
			return nil, errBadUpstream
		}
		named := r.page.owns(u)
		if own = own && (named || s.proxy == nil && r.page.mayBe(u)); own {
			s.home = r.page.home
		}
		if s.proxy != nil {
			if !own && looksAtHome(u.Hostname()) {
				return nil, r.refuse(errLeadsHome("an address"))
			}
			// The link's own host too, by a name anyone could have: but not one the user gave, or
			// over HTTPS, where its certificate says who's there
			name, ok := netdial.ASCII(u.Hostname())
			mine := own && (looksAtHome(u.Hostname()) || r.page.usersOwn() || u.Scheme == "https")
			if port, _ := strconv.Atoi(portOf(u)); ok && !mine {
				ans, err := leadsHome(ctx, name, port)
				if err != nil {
					if ctx.Err() != nil { // the cast's own end, not the DNS's (#419)
						return nil, ctx.Err()
					}
					// No answer at all: as for no such name, the proxy alone may know it (#434)
					if !proxyLooksUp() {
						return nil, r.refuse(errProxyDNS(u.Hostname()))
					}
					ans = lookedUp{}
				}
				if ans.home.IsValid() {
					return nil, r.refuse(r.page.whyKept(u, ans.home))
				}
				if !ans.pin.IsValid() && !proxyLooksUp() {
					return nil, r.refuse(errProxyOnly(u.Hostname(), ans.madeUp))
				}
				pin = ans.pin
			}
			if ok && name != u.Hostname() { // sent as it was judged
				req.URL.Host = strings.Replace(req.URL.Host, u.Hostname(), name, 1)
				req.Host = req.URL.Host
			}
			if pin.IsValid() { // to the address judged, by the name (#358)
				judged = *req.URL
				req.Host = req.URL.Host
				req.URL.Host = pin.String()
				client = pinnedClient(s.proxy, pin, u.Scheme, strings.TrimRight(name, "."))
			}
		}
		var kept []string
		// What was held back once stays so, wherever the redirects lead; and none leads down to HTTP
		downgraded := last == "https" && u.Scheme == "http"
		home = home && r.home(u) && !downgraded
		cookieHome = cookieHome && r.cookieOrigin != nil && sameHost(r.cookieOrigin, u) && !downgraded
		last = u.Scheme
		req.Header, kept = r.headersFor(home)
		if cookieHome {
			addLinkCookies(req, u, r.cookies, time.Now())
		}
		if byteRange != "" {
			req.Header["Range"] = []string{byteRange}
		}
		resp, err := client.Do(req)
		if resp != nil && judged.Host != "" {
			resp.Request.URL = &judged // what the answer is from, by name: its playlist's own entries go by it
		}
		if err != nil {
			if to := s.kept.Load(); to != nil {
				return nil, r.refuse(r.page.whyKept(u, *to))
			}
			if refused := (*tunnelRefused)(nil); errors.As(err, &refused) {
				return nil, r.refuse(refused.why(u.Hostname()))
			}
			return nil, errBadUpstream
		}
		own = own && (named || !s.toWeb.Load())
		got := &fetched{resp, own, &s.opened}
		switch code := resp.StatusCode; {
		case code >= 200 && code < 300:
			return got, nil
		case slices.Contains([]int{301, 302, 303, 307, 308}, code) && resp.Header.Get("Location") != "":
			got.close()
			if address, err = py.Join(address, resp.Header.Get("Location")); err != nil {
				return nil, errBadUpstream
			}
		default:
			got.close()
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

// look asks for the start of the media as ffmpeg will, to tell why it won't be fetched before a TV
// is woken for it. Any other failure is left for ffmpeg, which asks again.
func (r *relay) look(ctx context.Context) *Error {
	_, why := r.glimpse(ctx)
	return why
}

// glimpse is a look, with what the answer said of itself.
func (r *relay) glimpse(ctx context.Context) (http.Header, *Error) {
	said := glance{}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
	if err != nil {
		return nil, nil
	}
	req.Header.Set("Range", "bytes=0-")
	r.serve(said, req, "v", func(string, string) {})
	return said.Header(), r.refused()
}

// glance takes an answer's start, and no more of it.
type glance http.Header

func (g glance) Header() http.Header       { return http.Header(g) }
func (glance) WriteHeader(int)             {}
func (glance) Write(p []byte) (int, error) { return 0, errHungUp }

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
		var why *Error
		switch {
		case errors.As(err, &why):
			code = http.StatusForbidden // and not a 5xx, which says to ask again
		case !errors.As(err, &code):
			code = errBadUpstream
		}
		webserve.Error(w, req, int(code), "")
	}
	address, own := r.lookup(name)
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
	var resp *fetched
	var from string
	var body io.Reader
	var is kind
	ask := func(want string) (err error) {
		if resp, err = r.fetch(req.Context(), req.Method, address, own, want, held); err != nil {
			return err
		}
		from, body, is = resp.Request.URL.String(), resp.Body, aFile
		if req.Method != http.MethodHead {
			is, body = sniff(resp.Body)
		}
		if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "dash+xml") {
			is = aManifest
		} else if isPlaylist(resp.Header.Get("Content-Type"), from) {
			is = max(is, aPlaylist)
		} else if is == aPlaylist && resp.StatusCode == http.StatusPartialContent && want != "" && !strings.HasPrefix(want, "bytes=0-") {
			is = aFile // a piece of something, from further in: not a whole one that ignored the Range
		}
		return nil
	}
	err := ask(want)
	if err == nil && want != "" && resp.StatusCode == http.StatusPartialContent && is == aPlaylist {
		resp.close() // a playlist after all: the whole of it
		err = ask("")
	}
	if err != nil {
		fail(err)
		return
	}
	defer resp.close()
	if r.pinned != nil && is != aFile {
		fail(errBadUpstream)
		return
	}
	if is == aManifest && req.Method != http.MethodHead {
		fail(r.refuse(errDASH)) // ffmpeg would fetch what it names by itself
		return
	}
	h := w.Header()
	for _, k := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges"} {
		if v := resp.Header.Get(k); v != "" && (k == "Content-Type" || is != aPlaylist) {
			h[k] = []string{v}
		}
	}
	if h["Content-Type"] == nil {
		h["Content-Type"] = nil // none was said: Go mustn't guess one
	}
	h["Connection"] = []string{"close"}
	if is != aPlaylist || req.Method == http.MethodHead {
		if h["Content-Length"] == nil {
			h["Transfer-Encoding"] = []string{"identity"} // it ends with the connection
		}
		w.WriteHeader(resp.StatusCode)
		if req.Method == http.MethodHead {
			return
		}
		// Until ffmpeg hangs up (a seek, or the end), or the server does
		if _, err := io.Copy(w, body); err == nil {
			r.played()
		}
		return
	}
	// Too long, or cut short (ended before the length it said): never sent as if whole
	data, err := io.ReadAll(io.LimitReader(body, playlistMax+1))
	if err != nil || len(data) > playlistMax {
		h["Content-Type"] = nil
		fail(errBadUpstream)
		return
	}
	if bytes.HasPrefix(bytes.TrimLeft(data, "\xef\xbb\xbf \r\n\t"), []byte("#EXTM3U")) {
		text, err := r.rewrite(py.DecodeReplace(data), from, resp.own)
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

// rewrite is an HLS playlist with each address in it (a line, or a tag's URI=) made absolute and
// pointed at this relay; own is whether it's all the page's own host's. A first reading collects
// the addresses and checks them, and stops as soon as there are too many, however many more the
// playlist has: so one that's refused takes little memory, and leaves the relay's addresses as
// they were. The number of entries is limited too, each being a line of up to about 90 bytes in
// what ffmpeg gets.
func (r *relay) rewrite(text, base string, own bool) (string, error) {
	text = strings.TrimPrefix(text, "\ufeff") // or its first line would be an entry
	if strings.Contains(text, "\x00") {       // ffmpeg takes it for the end of a line
		return "", errBadUpstream
	}
	found := newEntries(base, r.limits)
	for line := range py.Lines(text) {
		if _, ok := eachEntry(line, func(entry string) (string, bool) { return "", found.add(entry) }); !ok {
			if found.foreign {
				return "", r.refuse(errPlaylist)
			}
			return "", errBadUpstream
		}
	}
	names := r.refsFor(found.urls, own)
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
	case strings.Contains(t, "URI="):
		tag, rest, ok := strings.Cut(line, ":")
		if !ok {
			break
		}
		var out strings.Builder
		out.WriteString(tag + ":")
		for rest != "" {
			var a attribute
			a, rest = nextAttribute(rest)
			if a.key != "URI=" {
				out.WriteString(a.text)
				continue
			}
			to, more := via(a.value)
			if !more {
				return "", false
			}
			if to == a.value {
				out.WriteString(a.text)
			} else {
				out.WriteString(a.before + `URI="` + to + `"`)
			}
		}
		return out.String(), true
	}
	return line, true
}

// attribute is one of a tag's: its text, what comes before its key there, its key with the =, and
// its value without quotes.
type attribute struct{ text, before, key, value string }

// nextAttribute reads a tag's attributes as ffmpeg does: a value may have no quotes, may lack the
// last one, and may have backslashes to drop.
func nextAttribute(s string) (a attribute, rest string) {
	const space = " \t\n\v\f\r"
	whole := s
	s = strings.TrimLeft(s, space+",")
	a.before = whole[:len(whole)-len(s)]
	eq := strings.IndexByte(s, '=')
	if eq < 0 {
		a.text = whole
		return a, ""
	}
	a.key, s = s[:eq+1], s[eq+1:]
	if !strings.HasPrefix(s, `"`) {
		end := strings.IndexAny(s, space+",")
		if end < 0 {
			end = len(s)
		}
		a.value, rest = s[:end], s[end:]
		a.text = whole[:len(whole)-len(rest)]
		return a, rest
	}
	i := 1
	var value strings.Builder
	for ; i < len(s) && s[i] != '"'; i++ {
		if s[i] == '\\' {
			if i++; i == len(s) {
				break
			}
		}
		value.WriteByte(s[i])
	}
	i = min(i+1, len(s))
	a.value, rest = value.String(), s[i:]
	a.text = whole[:len(whole)-len(rest)]
	return a, rest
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

	foreign bool // it's refused for an entry that isn't a web address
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
	if e.foreign = strings.ContainsAny(entry, ":+,") && notForFFmpeg.MatchString(py.Strip(entry)); e.foreign {
		return false
	}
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
func (r *relay) refsFor(urls []string, own bool) map[string]string {
	names := make(map[string]string, len(urls))
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, u := range urls {
		id := refID{u, own}
		e := r.ids[id]
		if e == nil {
			e = r.order.PushBack(&ref{n: strconv.Itoa(r.next), url: u, own: own})
			r.next++
			r.ids[id], r.refs[e.Value.(*ref).n] = e, e
			r.refBytes += len(u)
		} else {
			r.order.MoveToBack(e) // named again: now among the newest, kept the longest
		}
		names[u] = r.address(e.Value.(*ref).n, u)
	}
	for r.order.Len() > r.limits[0] || r.refBytes > r.limits[1] && r.order.Len() > 1 {
		old := r.order.Remove(r.order.Front()).(*ref) // the oldest: never one of these
		delete(r.refs, old.n)
		delete(r.ids, refID{old.url, old.own})
		r.refBytes -= len(old.url)
	}
	return names
}
