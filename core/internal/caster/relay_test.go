package caster

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

// web is the servers a link's media comes from, by address, with what each was asked.
type web struct {
	pages map[string]func(r *http.Request) *http.Response
	asked []*http.Request
	at    map[string]string // where each name is; nil for servers whose address is nobody's concern
}

func (w *web) RoundTrip(r *http.Request) (*http.Response, error) {
	if w.at != nil { // as a connection of the relay's asks
		ip := w.at[r.URL.Hostname()]
		if ip == "" {
			ip = r.URL.Hostname()
		}
		if err := guard(r.Context(), "tcp", net.JoinHostPort(ip, portOf(r.URL)), nil); err != nil {
			return nil, err
		}
	}
	w.asked = append(w.asked, r)
	page := w.pages[r.URL.String()]
	if page == nil {
		return nil, fmt.Errorf("no server at %s", r.URL)
	}
	resp := page(r)
	resp.Request = r
	return resp, nil
}

func answer(code int, body string, headers ...string) func(*http.Request) *http.Response {
	return func(*http.Request) *http.Response {
		h := http.Header{}
		for i := 0; i < len(headers); i += 2 {
			h.Set(headers[i], headers[i+1])
		}
		return &http.Response{StatusCode: code, Header: h, Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body))}
	}
}

func onWeb(t *testing.T, pages map[string]func(*http.Request) *http.Response) *web {
	t.Helper()
	w, was := &web{pages: pages}, relayClient
	relayClient = &http.Client{Transport: w, CheckRedirect: was.CheckRedirect}
	t.Cleanup(func() { relayClient = was })
	return w
}

// relaying is a server with one link's media, and what ffmpeg gets from it at a path.
func relaying(t *testing.T, m Media, page string) (path string, get func(method, path string, headers ...string) *httptest.ResponseRecorder, lines func() string) {
	t.Helper()
	s, get, lines := relayServer(t, pageFor(m, page), m)
	u, _ := url.Parse(s.relays[0].address("v", m.URL))
	return u.Path, get, lines
}

func relayServer(t *testing.T, page *Page, media ...Media) (s *Server, get func(method, path string, headers ...string) *httptest.ResponseRecorder, lines func() string) {
	t.Helper()
	return relayServerWithPorts(t, func() int { return freePort(t) }, page, media...)
}

func relayServerWithPorts(t *testing.T, nextPort func() int, page *Page, media ...Media) (s *Server, get func(method, path string, headers ...string) *httptest.ResponseRecorder, lines func() string) {
	t.Helper()
	var logged []string
	err := openRelayFixture(nil, nextPort, func(port int) error {
		s = &Server{Port: port, Log: func(level, line string) { logged = append(logged, level+" "+line) }}
		if _, err := s.Relay(media, page); err != nil {
			s.ForgetRelays()
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.ForgetRelays)
	here := "http://127.0.0.1:" + strconv.Itoa(s.Port)
	get = func(method, path string, headers ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, strings.TrimPrefix(path, here), nil)
		r.Host, r.RemoteAddr = strings.TrimPrefix(here, "http://"), "127.0.0.1:5"
		for i := 0; i < len(headers); i += 2 {
			r.Header.Set(headers[i], headers[i+1])
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	return s, get, func() string { return strings.Join(logged, "\n") }
}

func TestRelayFixtureRetriesLostPort(t *testing.T) {
	for _, tc := range []struct {
		name string
		look bool
	}{{"direct bind", false}, {"wildcard preflight", true}} {
		t.Run(tc.name, func(t *testing.T) {
			look(t, tc.look)
			// A different listener took the first candidate between selection and the
			// actual relay bind. Hold it throughout the fixture to force that failure.
			other, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { other.Close() })
			taken := other.Addr().(*net.TCPAddr).Port
			var relayListener net.Listener
			if !t.Run("relay", func(t *testing.T) {
				m := Media{URL: "https://m.example/v.mp4"}
				onWeb(t, map[string]func(*http.Request) *http.Response{m.URL: answer(200, "the film")})
				calls, candidate := 0, 0
				s, get, log := relayServerWithPorts(t, func() int {
					calls++
					if calls == 1 {
						return taken
					}
					candidate = freePort(t)
					return candidate
				}, nil, m)
				if calls < 2 || s.Port != candidate || len(s.relays) != 1 {
					t.Fatalf("opened relay on port %d after %d choices, with %d relays", s.Port, calls, len(s.relays))
				}
				door := s.doors["127.0.0.1"]
				if door == nil || !listens(door.listener.Addr().String()) {
					t.Fatal("the retry did not open a listener")
				}
				relayListener = door.listener
				got := get("GET", s.relays[0].address("v", m.URL))
				if got.Code != 200 || got.Body.String() != "the film" || log() != "" {
					t.Fatalf("relayed %d %q, log %q", got.Code, got.Body.String(), log())
				}
			}) {
				return
			}
			if !listens(other.Addr().String()) {
				t.Fatal("the candidate's owner lost its listener")
			}
			// The child fixture's cleanup closed its actual listener. Check that
			// listener's identity instead of racing to bind a newly freed port.
			if err := relayListener.Close(); !errors.Is(err, net.ErrClosed) {
				t.Fatalf("relay fixture left its listener open: %v", err)
			}
		})
	}
}

// pageFor is the page a test names, or its media's own address: visited when there's a server.
func pageFor(m Media, page string) *Page {
	if page != "" {
		return &Page{URL: page}
	}
	if strings.HasPrefix(m.URL, "http://127.0.0.1:") {
		return visit(context.Background(), m.URL)
	}
	return nil
}

func headers(kv ...string) *py.Object {
	o := py.NewObject()
	for i := 0; i < len(kv); i += 2 {
		o.Set(kv[i], kv[i+1])
	}
	return o
}

// Where a link's own headers may go: the exact hosts of the media and of the page.
func TestWhereALinksHeadersGo(t *testing.T) {
	for _, c := range []struct {
		media, page, to string
		want            bool
	}{
		{"https://media.example/a", "https://page.example/w", "https://media.example/b?x=1", true},
		{"https://media.example/a", "https://page.example/w", "https://page.example/key", true},
		{"https://media.example/a", "https://page.example/w", "https://cdn.example/b", false},
		{"https://media.example/a", "https://page.example/w", "https://media.example:443/b", true},
		{"https://media.example/a", "https://page.example/w", "https://media.example:8443/b", false},
		{"https://media.example:8443/a", "https://media.example:8443/w", "https://media.example/b", false},
		// a name that only looks the same
		{"https://media.example/a", "https://page.example/w", "https://MEDIA.Example/b", true},
		{"https://media.example/a", "https://page.example/w", "https://media.example./b", false},
		{"https://nas/a", "https://nas/w", "https://na\u017f/b", false}, // a long s, which Go folds into s
		{"https://\u00c9t\u00e9.example/a", "https://x/w", "https://\u00c9T\u00e9.example/b", true},
		{"https://media.example/a", "https://page.example/w", "https://eu.media.example/b", false},
		{"https://eu.media.example/a", "https://eu.media.example/w", "https://media.example/b", false},
		{"https://media.example/a", "https://page.example/w", "https://media.example.evil.example/b", false},
		{"https://media.example/a", "https://page.example/w", "https://media.example@evil.example/b", false},
		{"https://media.example/a", "https://page.example/w", "https://evil.example/media.example", false},
		{"https://media.example/a", "https://page.example/w", "https://user:pw@media.example/b", true},
		// up from HTTP to the same host's HTTPS, on their usual ports only
		{"http://nas.example/a", "http://nas.example/w", "https://nas.example/b", true},
		{"http://nas.example:80/a", "http://nas.example/w", "https://nas.example:443/b", true},
		{"http://nas.example/a", "http://nas.example/w", "https://www.nas.example/b", false},
		{"http://nas.example/a", "http://nas.example/w", "https://nas.example:8443/b", false},
		{"http://nas.example:8096/a", "http://nas.example:8096/w", "https://nas.example/b", false},
		{"http://nas.example:8096/a", "http://nas.example:8096/w", "https://nas.example:8096/b", false},
		{"http://nas.example:8096/a", "http://nas.example:8096/w", "http://nas.example:8096/b", true},
		// never down from HTTPS: neither the media's nor the page's
		{"https://nas.example/a", "https://nas.example/w", "http://nas.example/b", false},
		{"https://nas.example/a", "https://nas.example/w", "http://nas.example:443/b", false},
		{"https://nas.example:8443/a", "https://nas.example:8443/w", "http://nas.example:8443/b", false},
		{"https://nas.example/a", "https://nas.example/w", "http://nas.example:80/b", false},
		{"https://media.example/a", "http://media.example/w", "http://media.example/b", true}, // the page's own
		// each host by its own address: yt-dlp gave the headers for this one
		{"http://media.example/a", "https://page.example/w", "http://media.example/a", true},
		{"http://media.example/a", "https://page.example/w", "http://page.example/a", false},
		{"https://media.example/a", "http://page.example/w", "http://page.example/b", true},
		{"https://media.example/a", "http://page.example/w", "http://media.example/b", false},
		{"http://[2001:db8::1]:80/a", "http://[2001:db8::1]/w", "http://[2001:DB8::1]/b", true},
	} {
		to, err := url.Parse(c.to)
		if err != nil {
			t.Fatal(err)
		}
		if got := newRelay("k", Media{URL: c.media}, &Page{URL: c.page}, 1).home(to); got != c.want {
			t.Errorf("media %s, page %s: to %s: %v, want %v", c.media, c.page, c.to, got, c.want)
		}
	}
}

// The same rule where it counts: on the wire, for a redirect from each kind of host to each, a
// playlist's entries, a playlist within one, and a key.
func TestWhatEachServerIsSent(t *testing.T) {
	const media, page, third = "https://media.example", "https://page.example", "https://cdn.example"
	link := headers("User-Agent", "UA", "Referer", page+"/w?id=1", "Origin", page, "Accept-Language", "en", "Cookie", "c=SECRET", "X-Key", "SECRET")
	check := func(t *testing.T, r *http.Request, own bool) {
		t.Helper()
		for k, v := range map[string]string{"User-Agent": "UA", "Referer": page + "/w?id=1", "Origin": page, "Accept-Language": "en", "Accept-Encoding": "identity"} {
			if r.Header.Get(k) != v {
				t.Errorf("%s was sent %s %q, want %q", r.URL, k, r.Header.Get(k), v)
			}
		}
		if got := r.Header.Get("Cookie") == "c=SECRET" && r.Header.Get("X-Key") == "SECRET"; got != own || !own && strings.Contains(fmt.Sprint(r.Header), "SECRET") {
			t.Errorf("%s was sent %v", r.URL, r.Header)
		}
	}
	hosts := []string{media, page, third, "http://media.example", media + ":8443"}
	for _, a := range hosts {
		for _, b := range hosts {
			w := onWeb(t, map[string]func(*http.Request) *http.Response{
				media + "/v.mp4": answer(302, "", "Location", a+"/1?token=T"),
				a + "/1?token=T": answer(307, "", "Location", b+"/2?sig=S"),
				b + "/2?sig=S":   answer(200, "video", "Content-Type", "video/mp4"),
			})
			path, get, _ := relaying(t, Media{URL: media + "/v.mp4", Headers: link}, page+"/w?id=1")
			if got := get("GET", path); got.Code != 200 || got.Body.String() != "video" {
				t.Fatalf("by %s and %s: %d %s", a, b, got.Code, got.Body)
			}
			if len(w.asked) != 3 {
				t.Fatalf("%d requests", len(w.asked))
			}
			own := func(host string) bool { return host == media || host == page }
			check(t, w.asked[0], true)
			check(t, w.asked[1], own(a))
			check(t, w.asked[2], own(a) && own(b)) // not even back home, once they were held back
		}
	}
	for _, host := range hosts {
		w := onWeb(t, map[string]func(*http.Request) *http.Response{
			media + "/all.m3u8": answer(200, "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1\n"+host+"/one.m3u8\n"),
			host + "/one.m3u8":  answer(200, "#EXTM3U\n#EXT-X-KEY:METHOD=AES-128,URI=\""+host+"/key\"\nseg.ts\n"+media+"/seg2.ts\n"),
			host + "/key":       answer(200, "k"),
			host + "/seg.ts":    answer(200, "s"),
			media + "/seg2.ts":  answer(200, "s2"),
		})
		path, get, _ := relaying(t, Media{URL: media + "/all.m3u8", Headers: link}, page)
		lines := strings.Split(get("GET", path).Body.String(), "\n")
		lines = strings.Split(get("GET", lines[2]).Body.String(), "\n")
		_, key, _ := strings.Cut(strings.TrimSuffix(lines[1], `"`), `URI="`)
		var got []string
		for _, at := range []string{key, lines[2], lines[3]} {
			got = append(got, get("GET", at).Body.String())
		}
		if !slices.Equal(got, []string{"k", "s", "s2"}) {
			t.Errorf("%s: %q", host, got)
		}
		if len(w.asked) != 5 {
			t.Errorf("%s: %d requests", host, len(w.asked))
		}
		for _, r := range w.asked { // each by itself: an entry isn't a redirect
			check(t, r, r.URL.Scheme == "https" && (r.URL.Host == "media.example" || r.URL.Host == "page.example"))
		}
	}
}

// Port 80 up to 443 and back down; a page on HTTPS with its media on HTTP; and a link whose
// picture and sound are on two hosts, each with headers of its own.
func TestWhoseHeadersGoWhere(t *testing.T) {
	seen := func(w *web) (out []string) {
		for _, r := range w.asked {
			out = append(out, r.URL.Scheme+"://"+r.URL.Host+" "+r.Header.Get("Cookie"))
		}
		return out
	}
	expect := func(name string, w *web, want ...string) {
		t.Helper()
		if got := seen(w); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	w := onWeb(t, map[string]func(*http.Request) *http.Response{
		"http://nas.example/v":      answer(301, "", "Location", "https://NAS.example/v"),
		"https://NAS.example/v":     answer(302, "", "Location", "https://nas.example:443/w"),
		"https://nas.example:443/w": answer(302, "", "Location", "http://nas.example/x"),
		"http://nas.example/x":      answer(200, "video"),
	})
	path, get, _ := relaying(t, Media{URL: "http://nas.example/v", Headers: headers("cookie", "T")}, "")
	get("GET", path)
	expect("up, and down to where it began", w, "http://nas.example T", "https://NAS.example T", "https://nas.example:443 T", "http://nas.example ")

	w = onWeb(t, map[string]func(*http.Request) *http.Response{
		"https://nas.example/v": answer(302, "", "Location", "http://nas.example/v"),
		"http://nas.example/v":  answer(302, "", "Location", "https://nas.example/w"),
		"https://nas.example/w": answer(200, "video"),
	})
	path, get, _ = relaying(t, Media{URL: "https://nas.example/v", Headers: headers("Cookie", "T")}, "https://nas.example/")
	get("GET", path)
	expect("down, and up again", w, "https://nas.example T", "http://nas.example ", "https://nas.example ")

	w = onWeb(t, map[string]func(*http.Request) *http.Response{
		"http://media.example/v": answer(302, "", "Location", "http://page.example/v"),
		"http://page.example/v":  answer(200, "video"),
	})
	path, get, _ = relaying(t, Media{URL: "http://media.example/v", Headers: headers("Cookie", "T")}, "https://page.example/")
	get("GET", path)
	expect("an HTTPS page with HTTP media", w, "http://media.example T", "http://page.example ")

	w = onWeb(t, map[string]func(*http.Request) *http.Response{
		"https://pic.example/v": answer(302, "", "Location", "https://snd.example/x"), "https://snd.example/x": answer(200, "v"),
		"https://snd.example/a": answer(302, "", "Location", "https://pic.example/x"), "https://pic.example/x": answer(200, "a"),
	})
	s := &Server{Port: freePort(t)}
	defer s.ForgetRelays()
	at, err := s.Relay([]Media{{URL: "https://pic.example/v", Headers: headers("Cookie", "PIC")}, {URL: "https://snd.example/a", Headers: headers("Cookie", "SND")}}, &Page{URL: "https://page.example/"})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range at {
		u, _ := url.Parse(a)
		r := httptest.NewRequest("GET", u.Path, nil)
		r.Host, r.RemoteAddr = u.Host, "127.0.0.1:5"
		s.ServeHTTP(httptest.NewRecorder(), r)
	}
	expect("a picture and its sound", w, "https://pic.example PIC", "https://snd.example ", "https://snd.example SND", "https://pic.example ")
}

// A playlist may name any address: one on another host goes without a library's token, whoever
// put it there. The library's own keep it, and so does a redirect, which is its server's choice.
func TestATokenInAPlaylistsAddress(t *testing.T) {
	const nas, cdn = "http://nas.example:8096", "https://cdn.example"
	w := onWeb(t, map[string]func(*http.Request) *http.Response{
		nas + "/v.m3u8?api_key=T":    answer(200, "#EXTM3U\n1.ts?api_key=T\n"+cdn+"/2.ts?a=1&Api%5FKey=T&b=%20&X-Plex-Token=T&c#f\n"+cdn+"/3.ts?ApiKey=T\n"+cdn+"/4.ts?sig=api_key\n"+nas+"/5.ts\n"),
		nas + "/1.ts?api_key=T":      answer(200, "1"),
		cdn + "/2.ts?a=1&b=%20&c#f":  answer(200, "2"),
		cdn + "/3.ts":                answer(200, "3"),
		cdn + "/4.ts?sig=api_key":    answer(200, "4"),
		nas + "/5.ts":                answer(302, "", "Location", cdn+"/5.ts?api_key=THEIRS"),
		cdn + "/5.ts?api_key=THEIRS": answer(200, "5"),
	})
	path, get, _ := relaying(t, Media{URL: nas + "/v.m3u8?api_key=T", Headers: headers("X-Emby-Token", "T")}, "")
	for i, at := range strings.Split(strings.TrimSpace(get("GET", path).Body.String()), "\n")[1:] {
		if got := get("GET", at); got.Body.String() != strconv.Itoa(i+1) {
			t.Errorf("%d: %d %s", i+1, got.Code, got.Body)
		}
	}
	for _, r := range w.asked {
		if got, want := r.Header.Get("X-Emby-Token") == "T", r.URL.Host == "nas.example:8096"; got != want {
			t.Errorf("%s: the token in a header: %v", r.URL, got)
		}
	}
}

// A header with a line break in it could be read as two: nothing is asked.
func TestAHeaderWithALineBreak(t *testing.T) {
	asked := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked = true }))
	defer srv.Close()
	for _, h := range []*py.Object{headers("Referer", "x\r\nX-Evil: 1"), headers("X-A", "x\ny"), headers("X-A\r\nX-Evil", "1"), headers("", "1")} {
		path, get, _ := relaying(t, Media{URL: srv.URL + "/v.mp4", Headers: h}, "")
		if got := get("GET", path); got.Code != 502 || asked {
			t.Errorf("%q: %d, asked: %v", h.Vals, got.Code, asked)
		}
	}
}

// ffmpeg's Range goes, not yt-dlp's; and never an encoding the relay can't read.
func TestTheRelaysOwnHeaders(t *testing.T) {
	const at = "https://m.example/v.mp4"
	w := onWeb(t, map[string]func(*http.Request) *http.Response{at: answer(200, "video")})
	path, get, _ := relaying(t, Media{URL: at, Headers: headers("range", "bytes=0-9", "accept-encoding", "gzip, br", "Host", "evil.example", "Content-Length", "5", "Transfer-Encoding", "chunked")}, "")
	get("GET", path)
	get("GET", path, "Range", "bytes=5-", "Cookie", "a page's", "User-Agent", "Lavf")
	for i, want := range []http.Header{
		{"Accept-Encoding": {"identity"}, "User-Agent": {"Python-urllib/3"}, "Range": {"bytes=0-9"}},
		{"Accept-Encoding": {"identity"}, "User-Agent": {"Python-urllib/3"}, "Range": {"bytes=5-"}},
	} {
		if got := w.asked[i]; fmt.Sprint(got.Header) != fmt.Sprint(want) || got.Host != "m.example" {
			t.Errorf("%s was sent %v, want %v", got.Host, got.Header, want)
		}
	}
}

// A server that refuses a request some header was held back from: its name in the log, at
// DEBUG, and never what it holds.
func TestAHeaderHeldBackIsLoggedByName(t *testing.T) {
	for _, code := range []int{401, 403, 404} {
		onWeb(t, map[string]func(*http.Request) *http.Response{
			"https://media.example/v.mp4":          answer(302, "", "Location", "https://cdn.example/v.mp4?sig=SECRET"),
			"https://cdn.example/v.mp4?sig=SECRET": answer(code, "no"),
		})
		path, get, log := relaying(t, Media{URL: "https://media.example/v.mp4", Headers: headers("X-Key", "SECRET", "Referer", "https://x.example/")}, "https://page.example/")
		if got := get("GET", path); got.Code != code {
			t.Errorf("%d, want %d", got.Code, code)
		}
		want := "DEBUG the link's header X-Key wasn't sent to cdn.example, which refused the request"
		if code == 404 {
			want = ""
		}
		if log() != want {
			t.Errorf("after a %d: %q, want %q", code, log(), want)
		}
	}
}

func TestTheRelaysDoor(t *testing.T) {
	onWeb(t, map[string]func(*http.Request) *http.Response{"https://m.example/v.mp4": answer(200, "video", "Access-Control-Allow-Origin", "*")})
	s := &Server{Port: freePort(t)}
	at, err := s.Relay([]Media{{URL: "https://m.example/v.mp4"}}, &Page{URL: "https://m.example/w"})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(at[0])
	ask := func(host, from, path string) *httptest.ResponseRecorder {
		r, w := httptest.NewRequest("GET", path, nil), httptest.NewRecorder()
		r.Host, r.RemoteAddr = host, from+":5"
		r.Header.Set("Origin", "https://evil.example")
		s.ServeHTTP(w, r)
		return w
	}
	got := ask(u.Host, "127.0.0.1", u.Path)
	if got.Code != 200 || got.Body.String() != "video" {
		t.Fatalf("ffmpeg's own request: %d %s", got.Code, got.Body)
	}
	for k := range got.Header() {
		if strings.HasPrefix(strings.ToLower(k), "access-control") {
			t.Errorf("%s: let in a page from another site", k)
		}
	}
	// Any other name for this computer: a page's own, that it has pointed at 127.0.0.1
	_, port, _ := strings.Cut(u.Host, ":")
	for _, host := range []string{"evil.example:" + port, "localhost:" + port, "127.0.0.1", "127.0.0.1:1", ""} {
		if got := ask(host, "127.0.0.1", u.Path); got.Code != 403 {
			t.Errorf("Host %q: %d, want 403", host, got.Code)
		}
	}
	// Nobody else, not even a TV that's being cast to
	s.tvs = map[string]int{"192.0.2.7": 1}
	for _, from := range []string{"192.0.2.7", "192.0.2.8"} {
		if got := ask(u.Host, from, u.Path); got.Code != 403 {
			t.Errorf("from %s: %d, want 403", from, got.Code)
		}
	}
	for _, path := range []string{"/relay/", "/relay/x/v.mp4", u.Path + "/x", strings.Replace(u.Path, "/v.", "/0.", 1), u.Path[:len(u.Path)-len("/v.mp4")]} {
		if got := ask(u.Host, "127.0.0.1", path); got.Code != 404 {
			t.Errorf("%s: %d, want 404", path, got.Code)
		}
	}
	if !listens(u.Host) {
		t.Error("ffmpeg can't connect")
	}
	s.ForgetRelays()
	s.ForgetRelays()
	if got := ask(u.Host, "127.0.0.1", u.Path); got.Code != 404 {
		t.Errorf("once forgotten: %d, want 404", got.Code)
	}
	if listens(u.Host) {
		t.Error("the door is still open after the last link")
	}
}

func TestTheRelayForgetsTheOldestLinks(t *testing.T) {
	s := &Server{Port: freePort(t)}
	defer s.ForgetRelays()
	for i := range relaysKept + 2 {
		if _, err := s.Relay([]Media{{URL: "https://m.example/" + strconv.Itoa(i)}}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.relays) != relaysKept || s.relays[0].url != "https://m.example/2" {
		t.Errorf("%d links kept, from %s", len(s.relays), s.relays[0].url)
	}
}

// What comes back through the relay, for each kind of answer.
func TestWhatTheRelayAnswers(t *testing.T) {
	const at = "https://m.example/v.mp4"
	hls := "#EXTM3U\nseg.ts\n"
	for _, c := range []struct {
		name              string
		url               string
		method, byteRange string
		page              func(*http.Request) *http.Response
		code              int
		length, kind      string // Content-Length and Content-Type
		askedRange        []string
	}{
		{"a part", at, "GET", "bytes=1-2", answer(206, "id", "Content-Type", "video/mp4", "Content-Length", "2", "Content-Range", "bytes 1-2/5"), 206, "2", "video/mp4", []string{"bytes=1-2"}},
		{"only the headers", at, "HEAD", "", answer(200, "", "Content-Type", "video/mp4", "Content-Length", "5"), 200, "5", "video/mp4", []string{""}},
		{"a playlist by its name, whole", "https://m.example/v.M3U8", "GET", "bytes=0-", answer(200, hls, "Content-Length", "15"), 200, "-", "", []string{""}},
		{"a playlist by its type, asked for again whole", at, "GET", "bytes=0-", answer(206, hls, "Content-Type", "application/x-mpegURL", "Content-Range", "bytes 0-14/15"), 200, "-", "application/x-mpegURL", []string{"bytes=0-", ""}},
		{"a playlist by its type, whole at once", at, "GET", "bytes=0-", answer(200, hls, "Content-Type", "application/x-mpegURL"), 200, "-", "application/x-mpegURL", []string{"bytes=0-"}},
		{"a playlist's headers, without a length that would be wrong", at, "HEAD", "", answer(200, "", "Content-Type", "audio/mpegurl", "Content-Length", "15"), 200, "", "audio/mpegurl", []string{""}},
		{"called a playlist, and isn't", "https://m.example/v.m3u8", "GET", "", answer(200, "<html>"), 200, "6", "", []string{""}},
		{"a playlist that's too long", "https://m.example/v.m3u8", "GET", "", answer(200, "#EXTM3U\n"+strings.Repeat("#", playlistMax)), 502, "-", "text/html;charset=utf-8", []string{""}},
		{"a playlist naming too long an address", "https://m.example/v.m3u8", "GET", "", answer(200, "#EXTM3U\nok.ts\n"+strings.Repeat("a", refMax)+"\n"), 502, "-", "text/html;charset=utf-8", []string{""}},
		{"gone", at, "GET", "", answer(410, "x"), 410, "-", "text/html;charset=utf-8", []string{""}},
		{"not an answer to pass on", at, "GET", "", answer(304, ""), 502, "-", "text/html;charset=utf-8", []string{""}},
		{"a redirect off the web", at, "GET", "", answer(302, "", "Location", "ftp://m.example/v"), 502, "-", "text/html;charset=utf-8", []string{""}},
		{"a redirect to a file", at, "GET", "", answer(302, "", "Location", "file:///etc/passwd"), 502, "-", "text/html;charset=utf-8", []string{""}},
		{"a redirect to nowhere", at, "GET", "", answer(302, ""), 502, "-", "text/html;charset=utf-8", []string{""}},
		{"round and round", at, "GET", "", answer(302, "", "Location", at), 502, "-", "text/html;charset=utf-8", slices.Repeat([]string{""}, 11)},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := onWeb(t, map[string]func(*http.Request) *http.Response{c.url: c.page})
			path, get, _ := relaying(t, Media{URL: c.url}, "")
			var h []string
			if c.byteRange != "" {
				h = []string{"Range", c.byteRange}
			}
			got := get(c.method, path, h...)
			length := got.Header().Get("Content-Length")
			if c.length == "-" {
				if length != strconv.Itoa(got.Body.Len()) {
					t.Errorf("Content-Length %s for %d bytes", length, got.Body.Len())
				}
			} else if length != c.length {
				t.Errorf("Content-Length %q, want %q", length, c.length)
			}
			if got.Code != c.code || got.Header().Get("Content-Type") != c.kind {
				t.Errorf("%d %q, want %d %q", got.Code, got.Header().Get("Content-Type"), c.code, c.kind)
			}
			var asked []string
			for _, r := range w.asked {
				if r.Method != c.method {
					t.Errorf("asked by %s", r.Method)
				}
				asked = append(asked, r.Header.Get("Range"))
			}
			if !slices.Equal(asked, c.askedRange) {
				t.Errorf("asked for the ranges %q, want %q", asked, c.askedRange)
			}
		})
	}
}

// A playlist at an address that doesn't say so, asked for from further in by a Range the server
// ignores: what comes is the whole of it, and it's rewritten as any other. A part from further in
// isn't (TestWhatTheRelayAnswers' "a part").
func TestAWholePlaylistForAPart(t *testing.T) {
	const at = "https://m.example/live"
	for _, c := range []struct {
		page      func(*http.Request) *http.Response
		code      int
		rewritten bool
	}{
		{answer(200, "#EXTM3U\nseg.ts\n"), 200, true},
		{answer(206, "#EXTM3U\nseg.ts\n", "Content-Range", "bytes 5-19/40"), 206, false},
	} {
		onWeb(t, map[string]func(*http.Request) *http.Response{at: c.page})
		path, get, _ := relaying(t, Media{URL: at}, "")
		got := get("GET", path, "Range", "bytes=5-")
		if got.Code != c.code || strings.Contains(got.Body.String(), "/relay/") != c.rewritten {
			t.Errorf("%d: %d %q", c.code, got.Code, got.Body.String())
		}
	}
}

// A server that can't be reached, or hangs up in the middle of a playlist: never half of one.
func TestAServerThatFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		io.WriteString(w, "#EXTM3U\nseg.ts\n")
	}))
	defer srv.Close()
	path, get, _ := relaying(t, Media{URL: srv.URL + "/v.m3u8"}, "")
	if got := get("GET", path); got.Code != 502 {
		t.Errorf("cut short: %d %s", got.Code, got.Body)
	}
	srv.Close()
	if got := get("GET", path); got.Code != 502 {
		t.Errorf("not there: %d", got.Code)
	}
}

// What the server didn't say, the relay doesn't make up: ffmpeg looks for itself.
func TestNoTypeIsMadeUp(t *testing.T) {
	onWeb(t, map[string]func(*http.Request) *http.Response{"https://m.example/v": answer(200, "<html>", "Content-Length", "6")})
	s := &Server{Port: freePort(t)}
	defer s.ForgetRelays()
	at, err := s.Relay([]Media{{URL: "https://m.example/v"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(at[0])
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if b, _ := io.ReadAll(resp.Body); string(b) != "<html>" || resp.Header["Content-Type"] != nil {
		t.Errorf("%s %v", b, resp.Header)
	}
}

func TestAPlaylistRewritten(t *testing.T) {
	r := newRelay("KEY", Media{URL: "https://m.example/a/v.m3u8"}, nil, 5)
	got, err := r.rewrite("\ufeff#EXTM3U\r\n#EXT-X-MAP:URI=\"init.mp4?t=1\",BYTERANGE=\"1@0\"\n\n  seg.ts  \n#EXT-X-KEY:URI=\"skd://k\"\n#x:URI=\"\"\n#y URI=\"open\nseg.ts\ndata:,x\nhttp://[x\n//other.example/b.toolongextension", "https://m.example/b/v.m3u8", false)
	const to = "http://127.0.0.1:5/relay/KEY/"
	want := "#EXTM3U\n#EXT-X-MAP:URI=\"" + to + "0.mp4\",BYTERANGE=\"1@0\"\n\n" + to + "1.ts\n#EXT-X-KEY:URI=\"skd://k\"\n#x:URI=\"" +
		to + "2.m3u8\"\n#y URI=\"open\n" + to + "1.ts\ndata:,x\nhttp://[x\n" + to + "3\n"
	if err != nil || got != want {
		t.Errorf("%v\n%s\nwant\n%s", err, got, want)
	}
	for n, url := range map[string]string{"v.m3u8": "https://m.example/a/v.m3u8", "0.mp4": "https://m.example/b/init.mp4?t=1", "1": "https://m.example/b/seg.ts",
		"3": "https://other.example/b.toolongextension", "9": ""} {
		if got, _ := r.lookup(n); got != url {
			t.Errorf("%s is %q, want %q", n, got, url)
		}
	}
}

// Two playlists name the same address, one the page's own and one not: each gets an address of
// its own on the relay, with what its playlist could vouch for, and neither changes the other's,
// in either order.
func TestTheSameAddressFromTwoPlaylists(t *testing.T) {
	const seg = "https://m.example/seg.ts"
	for _, ownFirst := range []bool{true, false} {
		r := newRelay("KEY", Media{URL: "https://m.example/v.m3u8"}, nil, 5)
		named := map[bool]string{}
		for _, own := range []bool{ownFirst, !ownFirst} {
			got, err := r.rewrite("#EXTM3U\n"+seg+"\n", "https://m.example/v.m3u8", own)
			if err != nil {
				t.Fatal(err)
			}
			named[own] = strings.TrimSuffix(strings.TrimPrefix(strings.SplitN(got, "\n", 3)[1], "http://127.0.0.1:5/relay/KEY/"), ".ts")
		}
		if named[true] == named[false] {
			t.Errorf("own first %v: one address for both, %s", ownFirst, named[true])
		}
		for _, own := range []bool{true, false} {
			if u, mine := r.lookup(named[own]); u != seg || mine != own {
				t.Errorf("own first %v: the %v playlist's %s is %s, own %v", ownFirst, own, named[own], u, mine)
			}
		}
		// named again by each: the same addresses, as they were
		for _, own := range []bool{false, true} {
			got, _ := r.rewrite("#EXTM3U\n"+seg+"\n", "https://m.example/v.m3u8", own)
			if !strings.Contains(got, "/KEY/"+named[own]+".ts") {
				t.Errorf("own first %v: named again by the %v one: %s", ownFirst, own, got)
			}
		}
		if _, mine := r.lookup(named[false]); mine {
			t.Errorf("own first %v: the other playlist's address came to be the page's own", ownFirst)
		}
	}
}

func TestTheRelayKeepsOnlySoManyAddresses(t *testing.T) {
	r := newRelay("KEY", Media{URL: "https://m.example/v.m3u8"}, nil, 5)
	r.limits = [3]int{3, 100, 8}
	kept := func() (out []string) {
		for e := r.order.Front(); e != nil; e = e.Next() {
			out = append(out, strings.TrimPrefix(e.Value.(*ref).url, "https://m.example/"))
		}
		if len(r.refs) != len(out) || len(r.ids) != len(out) {
			t.Errorf("%d and %d kept beside %d", len(r.refs), len(r.ids), len(out))
		}
		return out
	}
	for _, c := range []struct {
		names string
		ok    bool
		want  string
	}{
		{"a b c", true, "a b c"},
		{"a d", true, "c a d"}, // a is named again: b was the longest unnamed
		{"w x y z", false, "c a d"},
		{"x x x x", true, "a d x"},
		{strings.Repeat("l", 40) + " " + strings.Repeat("m", 40), false, "a d x"}, // too many bytes
		{"x" + strings.Repeat(" x", 8), false, "a d x"},                           // too many entries, if all the same
		{strings.Repeat("l", 60), true, "x " + strings.Repeat("l", 60)},           // room made for them
	} {
		_, err := r.rewrite(strings.ReplaceAll(c.names, " ", "\n"), "https://m.example/v", false)
		if got := strings.Join(kept(), " "); got != c.want || (err == nil) != c.ok {
			t.Errorf("after %s: %s (%v), want %s", c.names, got, err, c.want)
		}
	}
}

// A playlist can be small and stand for a great deal: many entries on a long address.
func TestAPlaylistThatStandsForTooMuch(t *testing.T) {
	long := "https://evil.example/" + strings.Repeat("x", 3000) + "/"
	for name, c := range map[string]struct {
		body string
		ok   bool
	}{
		"the same entry over and over":   {strings.Repeat("a\n", playlistMax/3), false},
		"a tag with entry after entry":   {"#X:" + strings.Repeat(`URI="",`, playlistMax/8), false},
		"another one each time":          {manyLines(1_000_000), false},
		"one entry as long as it can be": {strings.Repeat("/", playlistMax-100), false},
		"one in a tag":                   {`#X:URI="` + strings.Repeat("../", playlistMax/4) + `"`, false},
		"nothing but line breaks":        {strings.Repeat("\n", playlistMax/2), true},
		"a long film":                    {manyLines(5000), true},
	} {
		onWeb(t, map[string]func(*http.Request) *http.Response{long + "v.m3u8": answer(200, "#EXTM3U\n"+c.body)})
		path, get, _ := relaying(t, Media{URL: long + "v.m3u8"}, "")
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		w := get("GET", path)
		runtime.ReadMemStats(&after)
		// Everything that was ever asked for, whether it was given back meanwhile or not
		if used := (after.TotalAlloc - before.TotalAlloc) >> 20; (w.Code == 200) != c.ok || !c.ok && w.Code != 502 || used > 250 {
			t.Errorf("%s: %d, %d MiB", name, w.Code, used)
		}
	}
}

func manyLines(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "%d\n", i)
	}
	return b.String()
}

// One address written in many ways is kept once.
func TestOneAddressWrittenInManyWays(t *testing.T) {
	e := newEntries("https://m.example/v.m3u8", [3]int{1, 100, 10})
	for _, entry := range []string{"a", "./a", "x/../a", "/a"} {
		if !e.add(entry) {
			t.Error(entry, "is refused")
		}
	}
	if len(e.urls) != 1 || len(e.at) != 4 {
		t.Fatal(e.urls, e.at)
	}
	for entry, u := range e.at {
		if unsafe.StringData(u) != unsafe.StringData(e.urls[0]) {
			t.Errorf("%s has a copy of its own", entry)
		}
	}
}

// A name and password in a link go to its server, as a browser sends them, and no further.
func TestANameAndPasswordInALink(t *testing.T) {
	var asked []string
	note := func(body string) func(*http.Request) *http.Response {
		return func(r *http.Request) *http.Response {
			asked = append(asked, r.URL.Host+" "+r.Header.Get("Authorization"))
			return answer(200, body)(r)
		}
	}
	const own = "https://me:secret@m.example/v.m3u8"
	onWeb(t, map[string]func(*http.Request) *http.Response{
		own:                                note("#EXTM3U\na.ts\nhttps://other.example/b.ts\n"),
		"https://me:secret@m.example/a.ts": note("a"),
		"https://other.example/b.ts":       note("b"),
	})
	path, get, _ := relaying(t, Media{URL: own}, "")
	for _, line := range strings.Fields(get("GET", path).Body.String())[1:] {
		u, _ := url.Parse(line)
		if w := get("GET", u.Path); w.Code != 200 {
			t.Errorf("%s: %d", line, w.Code)
		}
	}
	if got := strings.Join(asked, "|"); got != "m.example Basic bWU6c2VjcmV0|m.example Basic bWU6c2VjcmV0|other.example " {
		t.Error(got)
	}
}

// yt-dlp gives the page as the Referer, the login in it included.
func TestNoLoginInARefererOrOrigin(t *testing.T) {
	for value, want := range map[string]string{
		"https://me:secret@nas/page?at=me@x#a@b": "https://nas/page?at=me@x#a@b",
		"https://me@nas":                         "https://nas",
		"https://me:s@cret@nas:8096?q":           "https://nas:8096?q",
		"https://nas/@me":                        "https://nas/@me",
		"null":                                   "null",
	} {
		onWeb(t, map[string]func(*http.Request) *http.Response{"https://nas/v.mp4": answer(200, "v")})
		w := relayClient.Transport.(*web)
		path, get, _ := relaying(t, Media{URL: "https://nas/v.mp4", Headers: headers("Referer", value, "origin", value)}, "")
		get("GET", path)
		if len(w.asked) != 1 || w.asked[0].Header.Get("Referer") != want || w.asked[0].Header.Get("Origin") != want {
			t.Errorf("%s: %v", value, w.asked)
		}
	}
}

// ffmpeg hangs up (a seek, or the end): the request to the server ends too.
func TestTheRequestEndsWithFFmpegs(t *testing.T) {
	ended := make(chan bool, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(make([]byte, 64<<10)) // more than the relay holds before it sends any
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			ended <- true
		case <-time.After(20 * time.Second):
			ended <- false
		}
	}))
	defer srv.Close()
	s := &Server{Port: freePort(t)}
	defer s.ForgetRelays()
	at, err := s.Relay([]Media{{URL: srv.URL + "/v.mp4"}}, visit(context.Background(), srv.URL))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(at[0])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(resp.Body, make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if !<-ended {
		t.Error("it goes on")
	}
}
