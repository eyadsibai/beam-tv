package dlna

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	neturl "net/url"
	"strings"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/netdial"
)

// deadlineConn gives every read and write its own timeout, as a Python socket's
// settimeout does (urllib's timeout is per operation, not for the whole request).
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

// replyLimit is the most of any reply from the TV that dlna reads (Python's REPLY_LIMIT):
// far more than a real TV sends, so a reply that never ends can't fill the memory.
const replyLimit = 256 * 1024

// transport sends one request the way urllib.request.urlopen does with this timeout: no
// proxy (a TV is on the LAN), no compression, one connection per request. It's used
// without an http.Client, so no redirect is followed (Python's _NoRedirect): every
// request goes to the TV itself, and a 3xx comes back as the reply it is, which fetch
// makes an *httpError, even when its Location doesn't parse (http.Client would fail on
// that before asking whether to follow).
func transport(timeout time.Duration) *http.Transport {
	dialer := netdial.Dialer{Timeout: timeout}
	return &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			c, err := dialer.DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			return deadlineConn{c, timeout}, nil
		},
		DisableCompression: true,
		DisableKeepAlives:  true,
	}
}

// httpError is urllib's HTTPError: the server answered, but not with 2xx.
type httpError struct {
	code   int
	reason string
	body   []byte
}

func (e *httpError) Error() string { return fmt.Sprintf("HTTP Error %d: %s", e.code, e.reason) }

// urlError is how urllib reports a failure before the reply's headers: "<urlopen error ...>".
// err is what's underneath, for errors.Is (a context's end, say); it isn't said.
type urlError struct {
	reason string
	err    error
}

func (e *urlError) Error() string { return "<urlopen error " + e.reason + ">" }

func (e *urlError) Unwrap() error { return e.err }

// reasonFor is the text Python gives the OSError behind err.
func reasonFor(err error) string {
	if s, ok := py.OSError(err); ok {
		return s
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return "Remote end closed connection without response"
	}
	var ue interface{ Unwrap() error }
	if errors.As(err, &ue) && ue.Unwrap() != nil {
		return ue.Unwrap().Error()
	}
	return err.Error()
}

// fetch does one request the way urlopen does: the body of a 2xx reply (at most limit
// bytes when limit > 0), an *httpError for any other status, an *urlError when there's
// no reply, or the bare OSError text when the body breaks off. A positive timeout is
// also the budget for the whole exchange, so a TV that trickles a reply cannot keep
// extending it. The caller's earlier deadline still wins.
func fetch(ctx context.Context, method, url string, body []byte, headers map[string]string, timeout time.Duration,
	limit int64) ([]byte, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, rd)
	if err != nil {
		return nil, err
	}
	if timeout > 0 {
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		req = req.WithContext(ctx)
	}
	req.Header["User-Agent"] = []string{"beam-core"}
	req.Header["Accept-Encoding"] = []string{"identity"}
	for k, v := range headers {
		req.Header[k] = []string{v}
	}
	resp, err := transport(timeout).RoundTrip(req)
	if err != nil {
		// wrapped as http.Client.Do wraps it, for reasonFor
		return nil, &urlError{reasonFor(&neturl.Error{Op: method, URL: url, Err: err}), err}
	}
	defer resp.Body.Close()
	var r io.Reader = resp.Body
	if limit > 0 {
		r = io.LimitReader(r, limit)
	}
	data, rerr := io.ReadAll(r)
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		reason := strings.TrimSpace(strings.TrimPrefix(resp.Status, fmt.Sprint(resp.StatusCode)))
		return nil, &httpError{resp.StatusCode, reason, data}
	}
	if rerr != nil {
		return nil, plainError{reasonFor(rerr), rerr}
	}
	return data, nil
}

// plainError says s; err, underneath, is for errors.Is.
type plainError struct {
	s   string
	err error
}

func (e plainError) Error() string { return e.s }

func (e plainError) Unwrap() error { return e.err }
