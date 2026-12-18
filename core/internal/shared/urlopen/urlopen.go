// Package urlopen fetches over HTTP the way the Python tools did with
// urllib.request.urlopen, and says what went wrong in urllib's words ("HTTP Error 404:
// Not Found", "<urlopen error ...>"), so a port keeps their messages. A request's link may
// carry a secret (LG's developer-mode token, a lounge session), so an error never names it:
// Error and Scrub take it out.
package urlopen

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/netdial"
)

// HTTPError is urllib's HTTPError: an answer that isn't 2xx.
type HTTPError struct {
	Code   int
	Reason string
}

func (e HTTPError) Error() string { return fmt.Sprintf("HTTP Error %d: %s", e.Code, e.Reason) }

// URLError is how urllib says a request didn't get through: "<urlopen error ...>".
type URLError struct {
	Reason string
	// HeaderTimeout is no answer in time once connected: Python's bare TimeoutError from
	// getresponse(), which a long poll takes as "nothing new yet".
	HeaderTimeout bool
}

func (e URLError) Error() string { return "<urlopen error " + e.Reason + ">" }

// ErrClosed is a server that hung up without answering: http.client's RemoteDisconnected,
// which urlopen lets through as it is.
var ErrClosed = errors.New("Remote end closed connection without response")

// deadlineConn sets a deadline before each read and write: a timeout as Python's socket
// timeout is, per operation, not for the whole request.
type deadlineConn struct {
	net.Conn
	timeout time.Duration
}

func (c deadlineConn) Read(b []byte) (int, error) {
	c.Conn.SetReadDeadline(time.Now().Add(c.timeout))
	return c.Conn.Read(b)
}

func (c deadlineConn) Write(b []byte) (int, error) {
	c.Conn.SetWriteDeadline(time.Now().Add(c.timeout))
	return c.Conn.Write(b)
}

// Client is an HTTP client whose timeout is per operation, as a Python socket's is. It
// takes the proxy from the environment, as urllib does, and follows the redirects urllib
// does, except that nothing a request carries goes to another origin (redirect).
func Client(timeout time.Duration) *http.Client { return ClientBy(netdial.Dialer{Timeout: timeout}) }

// ClientBy is Client with a dialer of one's own, whose Timeout is the client's.
func ClientBy(dialer netdial.Dialer) *http.Client {
	timeout := dialer.Timeout
	return &http.Client{CheckRedirect: redirect, Transport: &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return Track(ctx, func() (net.Conn, error) {
				c, err := dialer.DialContext(ctx, network, addr)
				if err != nil {
					return nil, err
				}
				return deadlineConn{c, timeout}, nil
			})
		},
		TLSHandshakeTimeout: timeout,
		DisableKeepAlives:   true,
	}}
}

// Conns counts the connections of some requests (those whose context is from In), each from before
// it's made until it has closed. An http.Client closes one a moment after the answer's Body.
type Conns struct{ open atomic.Int32 }

type connsKey struct{}

func (c *Conns) In(ctx context.Context) context.Context { return context.WithValue(ctx, connsKey{}, c) }

// Wait waits until they have all closed, but not for ever.
func (c *Conns) Wait(most time.Duration) {
	for end := time.Now().Add(most); c.open.Load() > 0 && time.Now().Before(end); {
		time.Sleep(time.Millisecond)
	}
}

// Track is dial's connection, counted when ctx asks for that.
func Track(ctx context.Context, dial func() (net.Conn, error)) (net.Conn, error) {
	conns, _ := ctx.Value(connsKey{}).(*Conns)
	if conns == nil {
		return dial()
	}
	conns.open.Add(1)
	c, err := dial()
	if err != nil {
		conns.open.Add(-1)
		return nil, err
	}
	return &tracked{Conn: c, closed: sync.OnceFunc(func() { conns.open.Add(-1) })}, nil
}

type tracked struct {
	net.Conn
	closed func()
}

func (t *tracked) Close() error {
	defer t.closed()
	return t.Conn.Close()
}

// redirect is whether to follow a redirect to req, the requests so far being via. One that
// isn't followed is the answer itself, so StatusError makes it urllib's "HTTP Error 302:
// Found".
//
// As urllib (HTTPRedirectHandler): a GET or HEAD follows any, a POST only 301, 302 and 303
// (as a GET with no body), another method none; and no Referer, which Go would set to the
// link before, its query included.
//
// Stricter than urllib, which sent a request's headers wherever it was told to go: a
// request that carried anything of its own (a query, a body, a header that isn't one of
// the ordinary ones) is only followed within its origin. Any of them may hold a secret (a
// lounge token, Developer Mode's sessionToken), and a redirect's link may repeat it.
func redirect(req *http.Request, via []*http.Request) error {
	req.Header.Del("Referer")
	last := via[len(via)-1]
	switch req.Response.StatusCode {
	case http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		if last.Method != http.MethodGet && last.Method != http.MethodHead {
			return http.ErrUseLastResponse
		}
	default:
		if last.Method != http.MethodGet && last.Method != http.MethodHead && last.Method != http.MethodPost {
			return http.ErrUseLastResponse
		}
	}
	for _, r := range via {
		if carries(r) && origin(r.URL) != origin(req.URL) {
			return http.ErrUseLastResponse
		}
	}
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	return nil
}

// carries says whether r has anything of its caller's in it but its path.
func carries(r *http.Request) bool {
	if r.URL.RawQuery != "" || r.URL.User != nil || r.ContentLength != 0 {
		return true
	}
	for k := range r.Header {
		switch k {
		case "User-Agent", "Content-Type", "Origin":
		default:
			return true
		}
	}
	return false
}

// origin is a link's scheme, host and port.
func origin(u *url.URL) string {
	scheme, port := strings.ToLower(u.Scheme), u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[scheme]
	}
	return scheme + "://" + net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

// Error turns a request's failure into what urllib raises. Go's *url.Error names the whole
// link, so only what's inside it is said, and Scrub takes out any link left.
func Error(err error, rawURL string) error {
	var he HTTPError
	if errors.As(err, &he) {
		return he
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return ErrClosed
	}
	if s, ok := py.OSError(err); ok {
		return URLError{Reason: Scrub(s, rawURL)}
	}
	return URLError{Reason: Scrub(err.Error(), rawURL)}
}

// Scrub takes the link, and its query on its own, out of an error's text.
func Scrub(text, rawURL string) string {
	if rawURL != "" {
		text = strings.ReplaceAll(text, rawURL, "the link")
	}
	if i := strings.IndexByte(rawURL, '?'); i >= 0 && i < len(rawURL)-1 {
		text = strings.ReplaceAll(text, rawURL[i+1:], "...")
	}
	return text
}

// StatusError is the HTTPError for a response that isn't 2xx, nil for one that is.
func StatusError(resp *http.Response) error {
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	return HTTPError{resp.StatusCode, strings.TrimSpace(strings.TrimPrefix(resp.Status, fmt.Sprint(resp.StatusCode)))}
}

// isTimeout says whether err is a network timeout.
func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// Open is urllib.request.urlopen: GET, or POST data. A response that isn't 2xx is an
// HTTPError.
func Open(rawURL string, data []byte, headers map[string]string, timeout time.Duration) (*http.Response, error) {
	return open(context.Background(), rawURL, data, headers, timeout)
}

func open(ctx context.Context, rawURL string, data []byte, headers map[string]string, timeout time.Duration) (*http.Response, error) {
	method := "GET"
	var body io.Reader
	if data != nil {
		method, body = "POST", strings.NewReader(string(data))
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, body)
	if err != nil {
		return nil, Error(err, rawURL)
	}
	req.Header.Set("User-Agent", "Python-urllib/3")
	if data != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := Client(timeout).Do(req)
	if err != nil {
		var op *net.OpError
		if isTimeout(err) && !(errors.As(err, &op) && op.Op == "dial") {
			return nil, URLError{Reason: "timed out", HeaderTimeout: true}
		}
		return nil, Error(err, rawURL)
	}
	if err := StatusError(resp); err != nil {
		resp.Body.Close()
		return nil, err
	}
	return resp, nil
}

// Text is tvcommon.http: the body as text (bad UTF-8 dropped).
func Text(rawURL string, data []byte, headers map[string]string, timeout time.Duration) (string, error) {
	return TextContext(context.Background(), rawURL, data, headers, timeout)
}

// TextContext is Text with caller cancellation.
func TextContext(ctx context.Context, rawURL string, data []byte, headers map[string]string, timeout time.Duration) (string, error) {
	resp, err := open(ctx, rawURL, data, headers, timeout)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return "", errors.New("IncompleteRead") // a body cut short
		}
		if s, ok := py.OSError(err); ok {
			return "", errors.New(Scrub(s, rawURL))
		}
		return "", errors.New(Scrub(err.Error(), rawURL))
	}
	return py.DecodeIgnore(b), nil
}

// Form is a form's or a query's fields in order: key, value, key, value, ...
type Form []string

// Encode is urllib.parse.urlencode of the fields, in their order.
func (f Form) Encode() string {
	parts := make([]string, 0, len(f)/2)
	for i := 0; i+1 < len(f); i += 2 {
		parts = append(parts, url.QueryEscape(f[i])+"="+url.QueryEscape(f[i+1]))
	}
	return strings.Join(parts, "&")
}

// With is a copy of f with these fields (key, value, ...) set: a key f has keeps its
// place with the new value, a new one goes at the end.
func (f Form) With(fields ...string) Form {
	out := append(Form(nil), f...)
	for i := 0; i+1 < len(fields); i += 2 {
		found := false
		for j := 0; j+1 < len(out); j += 2 {
			if out[j] == fields[i] {
				out[j+1], found = fields[i+1], true
			}
		}
		if !found {
			out = append(out, fields[i], fields[i+1])
		}
	}
	return out
}
