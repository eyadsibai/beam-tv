// Package web is beam web: a remote page for the phones and tablets on the home network. It
// serves one page (web.html) and a small JSON API; each API call runs a beam (or cast) command
// from a fixed list (actions.go), never through a shell.
//
// Only someone with the link can use it: the link carries a key (token.go), the page swaps it for
// a cookie, and any other request without the key gets 403.
//
// The browser extension (extension/ in the repo) and the bookmarklet send pages to the TV with
// POST /cast, and list the TVs with GET /tvs. The extension posts from its own origin with the
// key in the X-Rimokon-Token header (X-Beam-Token before): CORS lets only extensions read the
// answers, never with cookies, and any other site's request is refused. The bookmarklet opens /send, a page
// served here, which uses the cookie as the remote does. A link to play travels only in a JSON
// body, never in the address.
package web

import (
	"bytes"
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"os"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
)

//go:embed web.html
var page []byte

// The remote's fonts (their licence is fonts/OFL.txt), served from here so that the page
// asks no other server for them.
//
//go:embed fonts/*.woff2
var fonts embed.FS

//go:embed send.html
var sendPage []byte

const icon = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 512 512"><rect width="512" height="512" rx="125" fill="#3A1238"/>
<g transform="translate(69 69) scale(3.74) translate(-10 -13)" fill="none" stroke="#FF5A36" stroke-width="24" stroke-linecap="round">
<path d="M36 28V62"/><path d="M84 28V60C84 82 72 94 52 98"/></g></svg>`

const (
	// Name is how the server calls itself (the Server header).
	Name   = "beam-web"
	cookie = "beam_web"

	maxHead = 64 << 10 // the request line and the headers
	maxBody = 8192

	csp = "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; img-src 'self'"
)

// extensionOrigin is what may post to /cast and read /tvs from another origin: a browser
// extension (Chromium's and Firefox's), never a web page.
var extensionOrigin = regexp.MustCompile(`^(chrome-extension|moz-extension)://[A-Za-z0-9-]{1,64}$`)

// Server answers the phones, the extension and anyone else who finds it.
type Server struct {
	Beam  *Beam
	Token *Token
	demo  *demoSession

	patience time.Duration                                                // for a connection that sends nothing, or less than it said (10 s)
	keyNow   func() string                                                // the key as it is now, instead of Token's (a test's)
	connect  func(context.Context, device.Config) (device.Session, error) // to a guest's TV (a test's)

	guests guestBook

	mu     sync.Mutex
	broken map[int]time.Time // status -> when a broken request with it was last logged
}

// Serve answers on l until ctx is done. Then what it runs is ended too, and waited for.
func (s *Server) Serve(ctx context.Context, l net.Listener) error {
	if s.demo != nil && !demoListener(l) {
		return errors.New("the demo remote must listen on loopback")
	}
	if s.patience == 0 {
		s.patience = 10 * time.Second
	}
	commands, end := context.WithCancel(ctx) // for the commands, which end with it in any case
	s.Beam.ctx = commands
	s.broken = map[int]time.Time{}
	srv := &http.Server{
		Handler:                      http.HandlerFunc(s.handle),
		ReadTimeout:                  s.patience,
		MaxHeaderBytes:               maxHead,
		DisableGeneralOptionsHandler: true,                       // OPTIONS * is refused like any other
		ErrorLog:                     log.New(io.Discard, "", 0), // what matters is in Beam's log (handle)
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			return context.WithValue(ctx, connKey{}, c)
		},
	}
	srv.SetKeepAlivesEnabled(false)
	done := make(chan struct{})
	defer close(done)
	go func() {
		idle := time.NewTicker(10 * time.Second)
		defer idle.Stop()
		for {
			select {
			case <-idle.C:
				s.Beam.closeIdlePipe()
			case <-ctx.Done():
				srv.Close()
				return
			case <-done:
				return
			}
		}
	}()
	err := srv.Serve(listener{l, s})
	end()
	s.guests.close()
	s.Beam.Close()
	if ctx.Err() != nil {
		return nil
	}
	return err
}

// listener's connections see the answers net/http gives by itself, to a request too broken to
// reach handle, so that they're logged.
type listener struct {
	net.Listener
	s *Server
}

func (l listener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	tcp, ok := c.(*net.TCPConn)
	if !ok {
		return c, nil
	}
	return &conn{TCPConn: tcp, s: l.s, began: time.Now()}, nil
}

type connKey struct{}

type conn struct {
	*net.TCPConn
	s       *Server
	began   time.Time
	handled atomic.Bool // handle has the request
}

var statusLine = regexp.MustCompile(`^HTTP/1\.[01] ([45][0-9]{2}) `)

func (c *conn) Write(p []byte) (int, error) {
	if !c.handled.Load() {
		if m := statusLine.FindSubmatch(p); m != nil {
			code, _ := strconv.Atoi(string(m[1]))
			c.s.logBroken(code, c.began, c.RemoteAddr().String())
		}
	}
	return c.TCPConn.Write(p)
}

// logBroken is a line for a request too broken to have a method or a path (a scanner's, say):
// one a minute for each status.
func (s *Server) logBroken(code int, began time.Time, from string) {
	s.mu.Lock()
	last, again := s.broken[code]
	again = again && time.Since(last) < time.Minute
	if !again {
		s.broken[code] = time.Now()
	}
	s.mu.Unlock()
	if !again {
		logRequest("-", "-", code, began, from)
	}
}

// logRequest is a line in Beam's log for each request: its method, its path without the query (a
// sign-in link carries the key there), the status and the time. The page asks for the status
// every few seconds: those, and the page's files, are there only with DEBUG on.
func logRequest(method, path string, code int, began time.Time, from string) {
	level := "INFO"
	switch {
	case code >= 500 && code != 505:
		level = "ERROR"
	case code >= 400 && code != 403 && code != 404:
		level = "WARN"
	case method == "GET", path == "/api/status":
		level = "DEBUG"
	}
	if host, _, err := net.SplitHostPort(from); err == nil {
		from = host
	}
	rimokonlog.LogSafe("web", level, fmt.Sprintf("%s %s %d in %.2fs from %s", method, path, code, time.Since(began).Seconds(), from), "")
}

// request is one request, being answered.
type request struct {
	*http.Request
	s     *Server
	w     http.ResponseWriter
	path  string // as it was sent, without the query
	began time.Time
	cors  bool // the answer may be for an extension: /cast and /tvs

	theKey  string // the key as this request first read it (key)
	keyRead bool
}

type object = map[string]any

var methodRe = regexp.MustCompile(`^[A-Z]{1,10}$`)

func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	if c, ok := r.Context().Value(connKey{}).(*conn); ok {
		c.handled.Store(true)
	}
	q := &request{Request: r, s: s, w: w, path: r.URL.EscapedPath(), began: time.Now()}
	defer func() {
		p := recover()
		if p == nil {
			return
		}
		if p != http.ErrAbortHandler {
			// Not the request: its address may carry the key
			fmt.Fprintf(os.Stderr, "%s web: error: %v\n%s", naming.Command(), p, debug.Stack())
			rimokonlog.LogSafe("web", "ERROR", "error in a request", fmt.Sprint(p))
		}
		panic(http.ErrAbortHandler) // the connection ends here
	}()
	if s.demo != nil && (q.path == "/guest" || strings.HasPrefix(q.path, "/guest/")) {
		q.refuse(403, "not available in the demo")
		return
	}
	switch r.Method {
	case "GET", "POST":
		if q.path == "/guest" || strings.HasPrefix(q.path, "/guest/") {
			q.guest()
		} else if r.Method == "GET" {
			q.get()
		} else {
			q.post()
		}
	case "OPTIONS":
		q.preflight()
	default:
		q.send(501, nil, "text/plain; charset=utf-8")
	}
}

// send answers, and logs it.
func (q *request) send(code int, body []byte, ctype string, headers ...string) {
	method, path := q.Method, q.path
	if !methodRe.MatchString(method) {
		method = "-"
	}
	if !routes[path] { // only Beam's own are named: another may be a file's, or anything
		path = "(a path)"
	}
	logRequest(method, path, code, q.began, q.RemoteAddr)
	h := q.w.Header()
	h.Set("Server", Name)
	h.Set("Content-Type", ctype)
	h.Set("Content-Length", strconv.Itoa(len(body)))
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
	if q.cors {
		// An extension may read the answer; a web page may not. No Allow-Credentials: the
		// extension sends the key in a header, and the browser never adds a cookie.
		h.Set("Vary", "Origin")
		if ext := q.extension(); ext != "" {
			h.Set("Access-Control-Allow-Origin", ext)
		}
	}
	for i := 0; i < len(headers); i += 2 {
		h.Set(headers[i], headers[i+1])
	}
	http.NewResponseController(q.w).SetWriteDeadline(time.Now().Add(q.s.patience))
	q.w.WriteHeader(code)
	q.w.Write(body)
}

func (q *request) text(code int, text string) {
	q.send(code, []byte(text), "text/plain; charset=utf-8")
}

func (q *request) json(code int, v object) {
	body, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	q.send(code, body, "application/json")
}

func (q *request) refuse(code int, why string) { q.json(code, object{"ok": false, "error": why}) }

// nowHeader has this computer's clock, in ms since 1970, so that the page can say when a key was pressed
// (madeAt).
const nowHeader = "X-Rimokon-Now"

func (q *request) answer(a answer) {
	if a.ok {
		a.msg = ""
	}
	q.w.Header().Set(nowHeader, strconv.FormatInt(time.Now().UnixMilli(), 10))
	q.json(200, object{"ok": a.ok, "error": a.msg, "data": a.data})
}

func same(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

// key is the link's key for this request, read once: beam web --new-token may replace it at any
// moment, and the key a request was let in with is the only one it may give out (the manifest's
// start_url, the cookie). Read twice, one checked with the old key could hand out the new one.
func (q *request) key() string {
	if !q.keyRead {
		if q.s.keyNow != nil {
			q.theKey = q.s.keyNow()
		} else {
			q.theKey = q.s.Token.Get()
		}
		q.keyRead = true
	}
	return q.theKey
}

// sentKey is the key in the request's header: by its new name, else by the one before.
func (q *request) sentKey() string {
	if sent, ok := q.Header["X-Rimokon-Token"]; ok {
		return sent[0]
	}
	return q.Header.Get("X-Beam-Token")
}

func (q *request) cookieName() string {
	if q.s.demo != nil {
		return q.s.demo.cookie
	}
	return cookie
}

// authorized checks the header first, then the session cookie.
func (q *request) authorized() bool {
	sent := q.sentKey()
	if sent == "" {
		for _, part := range strings.Split(q.Header.Get("Cookie"), ";") {
			if k, v, _ := strings.Cut(strings.TrimSpace(part), "="); k == q.cookieName() {
				sent = v
			}
		}
	}
	return same(sent, q.key())
}

// extension is the origin of the extension that the request comes from, or "".
func (q *request) extension() string {
	if o := q.Header.Get("Origin"); extensionOrigin.MatchString(o) {
		return o
	}
	return ""
}

// ownPage says whether origin, which a browser sent, is that of the pages served here.
func (q *request) ownPage(origin string) bool { return origin == "http://"+q.Host }

// maySend says whether the request may use /cast and /tvs; if not, it's been answered.
func (q *request) maySend() bool {
	// A browser names the page that a request comes from. Only an extension or a page served
	// here (/send) may; any other site is refused, whatever it sends. A request with no Origin
	// comes from outside a browser.
	ext := q.extension()
	if o, ok := q.Header["Origin"]; ok && ext == "" && !q.ownPage(o[0]) {
		q.refuse(403, "only the Rimokon extension or this server's own pages can send")
		return false
	}
	// The link goes in the JSON body; a query would put it in logs and the history
	if q.URL.RawQuery != "" {
		q.refuse(400, "send the link in the JSON body, not in the address")
		return false
	}
	// From an extension only the header counts (it never has the cookie)
	if ext != "" && !same(q.sentKey(), q.key()) || !q.authorized() {
		q.refuse(403, "pairing rejected: the key is wrong or out of date")
		return false
	}
	return true
}

// preflight is CORS's: only for an extension, on /cast and /tvs.
func (q *request) preflight() {
	if q.s.demo != nil {
		q.send(403, nil, "text/plain; charset=utf-8")
		return
	}
	q.cors = true
	if q.path != "/cast" && q.path != "/tvs" || q.extension() == "" {
		q.cors = false
		q.send(403, nil, "text/plain; charset=utf-8", "Vary", "Origin")
		return
	}
	headers := []string{"Access-Control-Allow-Methods", "GET, POST",
		"Access-Control-Allow-Headers", "Content-Type, X-Rimokon-Token, X-Beam-Token", "Access-Control-Max-Age", "600"}
	// Chromium asks before a request reaches a private address (Private Network Access)
	if q.Header.Get("Access-Control-Request-Private-Network") == "true" {
		headers = append(headers, "Access-Control-Allow-Private-Network", "true")
	}
	q.send(204, nil, "text/plain; charset=utf-8", headers...)
}

func (q *request) get() {
	if q.s.demo != nil && (q.path == "/tvs" || q.path == "/send" || q.path == "/manifest.webmanifest") {
		q.refuse(403, "not available in the demo")
		return
	}
	switch q.path {
	case "/tvs":
		if q.cors = true; q.maySend() {
			q.answer(q.s.Beam.tvList())
		}
	case "/send":
		// The bookmarklet's page, public like the icon: it sends nothing until you click, and
		// only with the cookie that this browser got from the link
		q.send(200, sendPage, "text/html; charset=utf-8", "Content-Security-Policy", csp)
	case "/manifest.webmanifest":
		// Only a phone that's signed in gets the link in it. A home-screen app on an iPhone keeps
		// its own cookies, apart from Safari's, so it starts from the link itself
		start := "/"
		if q.authorized() {
			start = "/?t=" + q.key()
		}
		body, _ := json.Marshal(object{"name": "Rimokon", "short_name": "Rimokon", "start_url": start, "display": "standalone",
			"background_color": "#bcdccb", "theme_color": "#bcdccb",
			"icons": []object{{"src": "/icon.svg", "sizes": "any", "type": "image/svg+xml"}}})
		q.send(200, body, "application/manifest+json")
	case "/icon.svg":
		q.send(200, []byte(icon), "image/svg+xml")
	case "/":
		q.home()
	case "/fonts/latin-500", "/fonts/latin-800", "/fonts/arabic":
		font, err := fonts.ReadFile(q.path[1:] + ".woff2")
		if err != nil {
			q.text(404, "not found")
			return
		}
		q.send(200, font, "font/woff2", "Cache-Control", "max-age=604800")
	default:
		q.text(404, "not found")
	}
}

// home is the page. The key in the link is swapped for a cookie, and so is gone from the address
// bar and the history.
func (q *request) home() {
	if given := q.URL.Query().Get("t"); given != "" {
		current := q.key()
		if !same(given, current) {
			q.text(403, "That link is out of date. Run rimokon web and open the new one.")
			return
		}
		lifetime := "; Max-Age=31536000"
		if q.s.demo != nil {
			lifetime = ""
		}
		q.send(303, nil, "text/plain; charset=utf-8", "Location", "/",
			"Set-Cookie", q.cookieName()+"="+current+"; Path=/"+lifetime+"; HttpOnly; SameSite=Strict")
		return
	}
	if !q.authorized() {
		q.text(403, "Open the link that rimokon web printed (or scan its QR code).")
		return
	}
	if q.s.demo != nil {
		body := bytes.Replace(page, []byte("<body>"), []byte(`<body data-demo="1">`), 1)
		body = bytes.Replace(body, []byte(`<link rel="manifest" href="/manifest.webmanifest" crossorigin="use-credentials">`), nil, 1)
		q.send(200, body, "text/html; charset=utf-8", "Content-Security-Policy", csp+"; font-src 'self'")
		return
	}
	q.send(200, page, "text/html; charset=utf-8",
		"Content-Security-Policy", csp+" https://i.ytimg.com; manifest-src 'self'; font-src 'self'")
}

func (q *request) post() {
	if q.s.demo != nil && !demoPost(q.path) {
		q.refuse(403, "not available in the demo")
		return
	}
	action, isAPI := strings.CutPrefix(q.path, "/api/")
	switch {
	case q.path == "/cast":
		if q.cors = true; !q.maySend() {
			return
		}
	case !isAPI:
		q.text(404, "not found")
		return
	case !q.authorized():
		q.refuse(403, "not signed in")
		return
	}
	body, _, ok := q.body()
	if !ok {
		return
	}
	var a answer
	var err error
	switch {
	case q.s.demo != nil && action == "status":
		state := maps.Clone(q.s.Beam.status())
		state["demo_state"] = q.s.demo.state()
		a = answer{ok: true, data: state}
	case q.s.demo != nil && action == "demo-sample":
		if len(body) != 0 {
			err = badRequest("the demo sample takes no arguments")
			break
		}
		q.s.Beam.forgetStatus()
		a, err = ran(q.s.Beam.run([]string{"cast", "play", "sample.mp4"}, usual, ""))
	case q.s.demo != nil && action == "cast" && word(body, "cmd") == "resync":
		err = badRequest("broadcast controls aren't available in the demo")
	case q.path == "/cast":
		a, err = q.s.Beam.send(body)
	case action == "log":
		// An error in the page (signed in only): made private, then cut short
		if msg, _ := body["message"].(string); py.Strip(msg) != "" {
			rimokonlog.Log("web-page", "WARN", head(rimokonlog.Redact(pageError(msg)), 300))
		}
		a = answer{ok: true}
	case actions[action] == nil:
		err = badRequest("unknown action " + py.Repr(action))
	default:
		a, err = actions[action](q.s.Beam, body)
	}
	if err != nil {
		q.refuse(400, err.Error())
		return
	}
	q.answer(a)
}

// body is the JSON object in the request, and its bytes; if it has none, that's been answered. It must say
// it's JSON, so that another site's form can't post here.
func (q *request) body() (object, []byte, bool) {
	ctype, _, _ := strings.Cut(q.Header.Get("Content-Type"), ";")
	if strings.TrimSpace(ctype) != "application/json" {
		q.refuse(415, "send JSON")
		return nil, nil, false
	}
	data, err := io.ReadAll(io.LimitReader(q.Body, maxBody+1))
	if err != nil { // less than it said, then nothing
		panic(http.ErrAbortHandler)
	}
	if len(data) > maxBody {
		q.refuse(413, "too large")
		return nil, nil, false
	}
	body, ok := parseBody(data)
	if !ok {
		q.refuse(400, "bad JSON")
	}
	return body, data, ok
}

// parseBody is a request's JSON object; no body is an empty one.
func parseBody(data []byte) (object, bool) {
	if len(data) == 0 {
		return object{}, true
	}
	v, ok := parse(data)
	body, isObject := v.(object)
	return body, ok && isObject
}

// parse is the one JSON value in data, its numbers as they're written.
func parse(data []byte) (v any, ok bool) {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if !utf8.Valid(data) || d.Decode(&v) != nil {
		return nil, false
	}
	_, err := d.Token()
	return v, err == io.EOF
}

func head(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

var closes = map[rune]rune{'\'': '\'', '"': '"', '“': '”', '‘': '’', '«': '»'}

// pageError is an error from the page, before it's redacted: a quote left open (the page cuts what
// it sends short, which may cut off the closing one) runs to the end, so it's left out whole, as a
// quoted text is. A quote after a letter or a digit ("isn't") opens nothing.
func pageError(msg string) string {
	r := []rune(msg)
	word := false
	for i := 0; i < len(r); i++ {
		if end := closes[r[i]]; end != 0 && !word {
			n := 1
			for i+n < len(r) && r[i+n] != end {
				n++
			}
			if i+n == len(r) {
				return string(r[:i+1]) + "…"
			}
			i += n
		}
		word = r[i] >= 'a' && r[i] <= 'z' || r[i] >= 'A' && r[i] <= 'Z' || r[i] >= '0' && r[i] <= '9'
	}
	return msg
}
