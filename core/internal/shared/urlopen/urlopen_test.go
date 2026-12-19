package urlopen

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// A server that takes the connection and doesn't answer in time is Python's bare
// TimeoutError (listen again), not a URLError.
func TestOpenHeaderTimeout(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err == nil {
			time.Sleep(2 * time.Second)
			c.Close()
		}
	}()
	_, err = Open("http://"+ln.Addr().String()+"/", nil, nil, 200*time.Millisecond)
	if ue, ok := err.(URLError); !ok || !ue.HeaderTimeout {
		t.Errorf("err = %#v", err)
	}
}

func TestScrub(t *testing.T) {
	u := "https://x.test/a?sessionToken=abc%2Fd"
	for in, want := range map[string]string{
		`Get "` + u + `": EOF`:           `Get "the link": EOF`,
		"bad query sessionToken=abc%2Fd": "bad query ...",
		"nothing to take out":            "nothing to take out",
	} {
		if got := Scrub(in, u); got != want {
			t.Errorf("Scrub(%q) = %q, want %q", in, got, want)
		}
	}
}

// An answer that isn't 2xx is urllib's HTTPError; one that is comes back as it is.
func TestTextAndHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/gone" {
			http.Error(w, "no", http.StatusNotFound)
			return
		}
		if r.Method != "POST" || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
			t.Errorf("%s %q", r.Method, r.Header.Get("Content-Type"))
		}
		r.ParseForm()
		w.Write([]byte("got " + r.PostForm.Get("a") + " \xff"))
	}))
	defer srv.Close()
	text, err := Text(srv.URL+"/", []byte(Form{"a", "x y"}.Encode()), nil, 5*time.Second)
	if err != nil || text != "got x y " {
		t.Errorf("%q %v", text, err)
	}
	_, err = Text(srv.URL+"/gone?token=secret", nil, nil, 5*time.Second)
	if err == nil || err.Error() != "HTTP Error 404: Not Found" {
		t.Errorf("%v", err)
	}
	// Refused: urllib's words, and never the link
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close()
	_, err = Text("http://"+addr+"/x?token=secret", nil, nil, 5*time.Second)
	if err == nil || !strings.HasPrefix(err.Error(), "<urlopen error ") || strings.Contains(err.Error(), "secret") {
		t.Errorf("%v", err)
	}
}

func TestForm(t *testing.T) {
	f := Form{"a", "1", "b c", "x&y", "d", ""}
	if got, want := f.Encode(), "a=1&b+c=x%26y&d="; got != want {
		t.Errorf("Encode() = %q, want %q", got, want)
	}
	g := f.With("b c", "2", "e", "3")
	if got, want := g.Encode(), "a=1&b+c=2&d=&e=3"; got != want {
		t.Errorf("With(...) = %q, want %q", got, want)
	}
	if f[3] != "x&y" {
		t.Error("With changed the form it was called on")
	}
}

// hops is a server that redirects /<code> to wherever its "to" is, and answers "ok" to
// anything else. It notes each request: its method, path and body, and any secret in it.
type hops struct {
	*httptest.Server
	mu  sync.Mutex
	to  string
	got []string
}

const secret = "s3cret"

func newHops(t *testing.T) *hops {
	h := &hops{}
	h.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		said := r.Method + " " + r.URL.Path
		if len(r.PostForm) > 0 {
			said += " body"
		}
		if r.Header.Get("X-Token") != "" || strings.Contains(r.URL.RawQuery, secret) {
			said += " secret"
		}
		if r.Header.Get("Referer") != "" {
			said += " referer"
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		h.got = append(h.got, said)
		code := map[string]int{"/301": 301, "/302": 302, "/303": 303, "/307": 307, "/308": 308}[r.URL.Path]
		if code == 0 {
			w.Write([]byte("ok"))
			return
		}
		w.Header().Set("Location", h.to)
		w.WriteHeader(code)
	}))
	t.Cleanup(h.Close)
	return h
}

func (h *hops) take() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	got := h.got
	h.got = nil
	return got
}

func (h *hops) send(to string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.to = to
}

// Redirects within an origin are urllib's: a GET follows any, a POST 301 to 303 as a GET
// without its body, and never 307 or 308 (the body would go twice). No Referer.
func TestRedirects(t *testing.T) {
	h := newHops(t)
	h.send("/end")
	for _, c := range []struct {
		data []byte
		path string
		want []string
		err  string
	}{
		{nil, "/301", []string{"GET /301", "GET /end"}, ""},
		{nil, "/307", []string{"GET /307", "GET /end"}, ""},
		{nil, "/308", []string{"GET /308", "GET /end"}, ""},
		{[]byte("a=1"), "/302", []string{"POST /302 body", "GET /end"}, ""},
		{[]byte("a=1"), "/303", []string{"POST /303 body", "GET /end"}, ""},
		{[]byte("a=1"), "/307", []string{"POST /307 body"}, "HTTP Error 307: Temporary Redirect"},
		{[]byte("a=1"), "/308", []string{"POST /308 body"}, "HTTP Error 308: Permanent Redirect"},
		{[]byte{}, "/307", []string{"POST /307"}, "HTTP Error 307: Temporary Redirect"},
	} {
		text, err := Text(h.URL+c.path, c.data, nil, 5*time.Second)
		if c.err == "" && (err != nil || text != "ok") || c.err != "" && (err == nil || err.Error() != c.err) {
			t.Errorf("%s: %q %v", c.want[0], text, err)
		}
		if got := h.take(); !slices.Equal(got, c.want) {
			t.Errorf("asked %q, want %q", got, c.want)
		}
	}
	// a token still goes along within the origin, as urllib's headers did
	if _, err := Text(h.URL+"/302?t="+secret, nil, map[string]string{"X-Token": secret}, 5*time.Second); err != nil {
		t.Error(err)
	}
	if got := h.take(); !slices.Equal(got, []string{"GET /302 secret", "GET /end secret"}) {
		t.Errorf("within the origin: %q", got)
	}
	// another method follows none (urllib's HTTPError)
	req, _ := http.NewRequest("DELETE", h.URL+"/302", nil)
	resp, err := Client(5 * time.Second).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if err := StatusError(resp); err == nil || err.Error() != "HTTP Error 302: Found" {
		t.Errorf("DELETE: %v", err)
	}
	// a loop ends
	h.send("/302")
	if _, err := Text(h.URL+"/302", nil, nil, 5*time.Second); err == nil || strings.Contains(err.Error(), h.URL) {
		t.Errorf("a loop: %v", err)
	}
}

// Nothing a request carries reaches another origin: not its headers, its query (in a
// Referer, or repeated in the redirect's link) or its body's answer.
func TestRedirectsKeepSecretsHome(t *testing.T) {
	home, away := newHops(t), newHops(t)
	for name, c := range map[string]struct {
		query string
		data  []byte
		head  map[string]string
		to    string
	}{
		"a token header":           {head: map[string]string{"X-Token": secret}, to: "/end"},
		"a query, in the Referer":  {query: "?sessionToken=" + secret, to: "/end"},
		"a query, in the new link": {query: "?sessionToken=" + secret, to: "/end?sessionToken=" + secret},
		"a body":                   {data: []byte("screen_ids=" + secret), to: "/end?screen_ids=" + secret},
	} {
		home.send(away.URL + c.to)
		_, err := Text(home.URL+"/302"+c.query, c.data, c.head, 5*time.Second)
		if err == nil || err.Error() != "HTTP Error 302: Found" {
			t.Errorf("%s: %v", name, err)
		}
		if got := away.take(); len(got) != 0 {
			t.Errorf("%s: the other origin got %q", name, got)
		}
	}
	// nor after a hop at home
	both := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/first" {
			http.Redirect(w, r, "/second", http.StatusFound)
			return
		}
		http.Redirect(w, r, away.URL+"/end", http.StatusFound)
	}))
	defer both.Close()
	if _, err := Text(both.URL+"/first?sessionToken="+secret, nil, nil, 5*time.Second); err == nil || len(away.take()) != 0 {
		t.Errorf("after a hop: %v", err)
	}
	// with nothing to carry, another origin is followed, as urllib did
	home.send(away.URL + "/end")
	if text, err := Text(home.URL+"/302", nil, map[string]string{"Origin": "https://www.youtube.com"}, 5*time.Second); err != nil || text != "ok" {
		t.Errorf("nothing carried: %q %v", text, err)
	}
	if got := away.take(); !slices.Equal(got, []string{"GET /end"}) {
		t.Errorf("nothing carried: %q", got)
	}
}

func TestOrigin(t *testing.T) {
	of := func(s string) string {
		u, err := url.Parse(s)
		if err != nil {
			t.Fatal(err)
		}
		return origin(u)
	}
	for _, s := range []string{"https://a.test:443/y?z", "HTTPS://A.test"} {
		if of(s) != of("https://a.test/x") {
			t.Errorf("%s is another origin: %s", s, of(s))
		}
	}
	for _, s := range []string{"http://a.test/x", "https://b.test/x", "https://a.test:8443/x", "https://a.test:80/"} {
		if of(s) == of("https://a.test/x") {
			t.Errorf("%s is the same origin", s)
		}
	}
}

// Conns waits for a connection to have closed, not for what told it to.
func TestConns(t *testing.T) {
	var conns Conns
	ctx := conns.In(context.Background())
	mine, theirs := net.Pipe()
	defer theirs.Close()
	c, _ := Track(ctx, func() (net.Conn, error) { return mine, nil })
	if _, err := Track(ctx, func() (net.Conn, error) { return nil, errors.New("no") }); err == nil {
		t.Error("no error")
	}
	start := time.Now()
	conns.Wait(50 * time.Millisecond)
	if time.Since(start) < 50*time.Millisecond || conns.open.Load() != 1 {
		t.Error("it didn't wait for the one that's open")
	}
	c.Close()
	c.Close()
	if conns.Wait(time.Minute); conns.open.Load() != 0 {
		t.Error(conns.open.Load(), "open")
	}
	// And a client's are counted
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.(http.Flusher).Flush() // and no end to it
		<-r.Context().Done()
	}))
	defer srv.Close()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL, nil)
	resp, err := Client(5 * time.Second).Do(req)
	if err != nil || conns.open.Load() != 1 {
		t.Fatal(err, conns.open.Load())
	}
	resp.Body.Close()
	if conns.Wait(time.Minute); conns.open.Load() != 0 {
		t.Error("the client's is open")
	}
}
