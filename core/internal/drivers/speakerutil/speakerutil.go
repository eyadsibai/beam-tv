// Package speakerutil is what the speaker drivers (sonos, heos, musiccast) share: an HTTP
// transport that goes to the speaker and nowhere else, and speaker.py's own rules for an
// address, for text a speaker sent, and for how a failure is worded.
package speakerutil

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/shared/jsonv"
	"github.com/eyadsibai/beam-tv/core/internal/shared/textfmt"
)

// Dial is net.Dialer's DialContext.
type Dial func(ctx context.Context, network, addr string) (net.Conn, error)

// Transport sends one request on a connection of its own, to the speaker itself: never
// through a proxy, and, as it's used without an http.Client, never anywhere a redirect
// points. What the speaker sends first is kept in seen, for a reply that isn't HTTP. ctx is
// the request's: net/http dials without its deadline, and dial needs it, to leave the next
// address some time when a name's first one doesn't answer.
func Transport(ctx context.Context, dial Dial, seen *FirstLine) *http.Transport {
	end, ends := ctx.Deadline()
	return &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if ends {
				var cancel context.CancelFunc
				ctx, cancel = context.WithDeadline(ctx, end)
				defer cancel()
			}
			c, err := dial(ctx, network, addr)
			if err != nil {
				if ctx.Err() != nil { // out of time: the request's own error, whichever is seen first
					err = ctx.Err()
				}
				return nil, err
			}
			return &recordingConn{Conn: c, seen: seen}, nil
		},
		DisableKeepAlives:  true,
		DisableCompression: true,
		// http.client's limits: 64 KiB a header line, 100 headers; this is about the same
		MaxResponseHeaderBytes: 64 << 10,
	}
}

// FirstLine keeps the start of what a connection read: its first line is in there, when it's
// one Python would take. It also keeps why the connection broke, which net/http words as a
// malformed reply when it broke in the middle of a line.
type FirstLine struct {
	mu   sync.Mutex
	buf  []byte
	lost error
}

// StatusLineLimit is the longest status line Python's http.client takes (its _MAXLINE).
const StatusLineLimit = 65536

func (f *FirstLine) add(p []byte, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err != nil && err != io.EOF {
		f.lost = err
	}
	f.buf = append(f.buf, p[:min(len(p), StatusLineLimit+1-len(f.buf))]...)
}

// Lost is the last failure to read (nil: none, or the speaker just hung up).
func (f *FirstLine) Lost() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lost
}

// Line is the first line read (with its line break), as Python decodes a status line:
// ISO-8859-1, a byte a character.
func (f *FirstLine) Line() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	b := f.buf
	if i := bytes.IndexByte(b, '\n'); i >= 0 {
		b = b[:i+1]
	}
	r := make([]rune, len(b))
	for i, c := range b {
		r[i] = rune(c)
	}
	return string(r)
}

type recordingConn struct {
	net.Conn
	seen *FirstLine
}

func (c *recordingConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.seen.add(p[:n], err)
	return n, err
}

// Printable is text on one line, without control characters (a terminal's escapes among
// them), as speaker.py's _printable: for what a speaker sent, or an error quoting it, on
// its way to the terminal.
func Printable(s string) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		was := space
		if space = textfmt.IsSpace(r); space {
			r = ' '
		}
		if space && was || !unicode.IsPrint(r) {
			continue
		}
		b.WriteRune(r)
	}
	return textfmt.Strip(b.String())
}

var hostName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,252}$`)

// CheckHost is host as speaker.py's check_host gave it: an IP address in its usual form,
// or a plain host name. Anything else, which could change a URL or a command line, is an
// ErrCantDo.
func CheckHost(host string) (string, error) {
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.String(), nil
	}
	if !hostName.MatchString(host) || strings.Contains(host, "..") {
		return "", Fail(device.ErrCantDo, "not a host name or IP address: "+textfmt.Repr(host), nil)
	}
	return host, nil
}

// Fail is an error of this kind saying msg, made printable: it may quote the speaker.
func Fail(kind error, msg string, err error) error { return device.Wrap(kind, Printable(msg), err) }

var errnoPrefix = regexp.MustCompile(`^\[Errno -?\d+\] `)

// Why is an operating system's failure as Python's OSError.strerror says it ("Connection
// refused"); false for an error that isn't one.
func Why(err error) (string, bool) {
	s, ok := textfmt.OSError(err)
	return errnoPrefix.ReplaceAllString(s, ""), ok
}

// TimedOut says whether err is one Python raises as TimeoutError: a deadline, or the
// system's own ETIMEDOUT.
func TimedOut(err error) bool {
	var dns *net.DNSError
	var ne net.Error
	return !errors.As(err, &dns) && errors.As(err, &ne) && ne.Timeout()
}

// Port is the speaker's port= (def without one), any script's digits as Python reads them.
// Its error is one that isn't a port.
func Port(c device.SpeakerConfig, def int) (int, error) {
	s := c.Field("port")
	if s == "" {
		return def, nil
	}
	if n, ok := textfmt.Int(s); ok && textfmt.IsDigits(s) && n.Sign() > 0 && n.IsInt64() && n.Int64() < 65536 {
		return int(n.Int64()), nil
	}
	return 0, errors.New("not a port: " + textfmt.Repr(s))
}

// JSONObject is a reply that is one JSON object, as json.loads reads its bytes: UTF-8, with
// a byte order mark or without, and no whole number longer than Python's int() takes. nil
// when it's anything else.
func JSONObject(b []byte) *jsonv.Object {
	b = bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})
	if !utf8.Valid(b) {
		return nil
	}
	v, _ := jsonv.Load(b) // (nil when it isn't JSON)
	if hasLongInt(v) {
		return nil
	}
	return jsonv.AsObject(v)
}

func hasLongInt(v any) bool {
	switch v := v.(type) {
	case jsonv.Number:
		return !v.IsFloat() && len(strings.TrimPrefix(string(v), "-")) > textfmt.MaxIntDigits
	case []any:
		return slices.ContainsFunc(v, hasLongInt)
	case *jsonv.Object:
		return slices.ContainsFunc(v.Keys, func(k string) bool { return hasLongInt(v.Get(k)) })
	}
	return false
}
