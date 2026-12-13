package sonos

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptrace"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/netdial"
)

// A Sonos's two services beam uses: their control path's name, and their URN.
type service struct{ name, urn string }

var (
	renderingControl = service{"RenderingControl", "urn:schemas-upnp-org:service:RenderingControl:1"}
	avTransport      = service{"AVTransport", "urn:schemas-upnp-org:service:AVTransport:1"}
)

// callTimeout is each action's time, from connecting to the reply's end, as sonos.py's
// (a var for tests).
var callTimeout = 5 * time.Second

const (
	replyLimit = 64 * 1024 // the most of a reply read: a real one is a few hundred bytes
	faultLimit = 4096      // the most of a refusal read, for its UPnP error code
)

// arg is one of an action's arguments, in the order sent.
type arg struct{ name, value string }

// escaper is xml.sax.saxutils.escape's: &, < and >, as sonos.py escapes an argument.
var escaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// envelope is the SOAP request for action, byte for byte as sonos.py builds it.
func envelope(svc service, action string, args []arg) []byte {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" ` +
		`s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body>`)
	fmt.Fprintf(&b, `<u:%s xmlns:u="%s">`, action, svc.urn)
	for _, a := range args {
		fmt.Fprintf(&b, "<%s>%s</%s>", a.name, escaper.Replace(a.value), a.name)
	}
	fmt.Fprintf(&b, "</u:%s></s:Body></s:Envelope>", action)
	return []byte(b.String())
}

// dial connects to the speaker (a var, so tests can hold it to loopback).
var dial = netdial.Dialer{}.DialContext

// transport sends one action on a connection of its own, to the speaker itself: never
// through a proxy (a speaker is on the LAN; sonos.py's urllib took HTTP_PROXY, this
// doesn't), and never anywhere a redirect points, as it's used without an http.Client: a
// 3xx is a refusal like any other status that isn't 2xx. What the speaker sends first is
// kept in seen, for a reply that isn't HTTP: Python's words for one are its first line.
func transport(seen *firstLine) *http.Transport {
	return &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			c, err := dial(ctx, network, addr)
			if err != nil {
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

// firstLine keeps the start of what a connection read, up to its first line's end.
type firstLine struct {
	mu  sync.Mutex
	buf []byte
}

const statusLineLimit = 65536 // http.client's _MAXLINE

func (f *firstLine) add(p []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if bytes.IndexByte(f.buf, '\n') >= 0 || len(f.buf) > statusLineLimit {
		return
	}
	f.buf = append(f.buf, p[:min(len(p), statusLineLimit+1-len(f.buf))]...)
}

// line is the first line read (with its line break), as Python decodes a status line:
// ISO-8859-1, a byte a character.
func (f *firstLine) line() string {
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
	seen *firstLine
}

func (c *recordingConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.seen.add(p[:n])
	return n, err
}

// faultCode is a UPnP fault's error code. \p{Nd} is Python's \d, which sonos.py's pattern
// uses: any script's digits.
var faultCode = regexp.MustCompile(`<errorCode>(\p{Nd}+)</errorCode>`)

// call does one UPnP action on the speaker, and returns the reply's body as text (the
// first 64 KiB of it, as sonos.py reads it). Its errors are *device.Error values saying
// what sonos.py says: ErrNoAnswer for no reply, ErrRefused for a status that isn't 2xx.
func (s *Speaker) call(ctx context.Context, svc service, action string, args []arg) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	url := fmt.Sprintf("http://%s:%d/MediaRenderer/%s/Control", s.addr, s.port, svc.name)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(envelope(svc, action, args)))
	if err != nil { // an address no URL can hold
		return "", s.noAnswer("<urlopen error "+err.Error()+">", err)
	}
	req.Header["Content-Type"] = []string{`text/xml; charset="utf-8"`}
	req.Header["Soapaction"] = []string{fmt.Sprintf(`"%s#%s"`, svc.urn, action)}
	// urllib words a failure while connecting or sending as "<urlopen error ...>", and one
	// while waiting for the reply bare: which it was, the trace says
	var seen firstLine
	var sent atomic.Bool
	req = req.WithContext(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		WroteRequest: func(w httptrace.WroteRequestInfo) { sent.Store(w.Err == nil) },
	}))
	resp, err := transport(&seen).RoundTrip(req)
	if err != nil {
		return "", s.noAnswer(urlopenError(err, &seen, sent.Load()), err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, faultLimit))
		why := fmt.Sprintf("HTTP %d", resp.StatusCode)
		if m := faultCode.FindStringSubmatch(decodeReplace(body)); m != nil {
			why = "UPnP error " + m[1]
		}
		return "", device.Errorf(device.ErrRefused, fmt.Sprintf("the speaker refused %s (%s)", action, why))
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, replyLimit))
	if err != nil {
		return "", s.noAnswer(oserror(err), err)
	}
	return decodeReplace(body), nil
}

// noAnswer is sonos.py's "no answer from the Sonos at <host> (<why>)", why made printable:
// it can quote what the speaker sent (a status line that isn't HTTP).
func (s *Speaker) noAnswer(why string, err error) error {
	return device.Wrap(device.ErrNoAnswer, fmt.Sprintf("no answer from the Sonos at %s (%s)", s.addr, Printable(why)), err)
}

// urlopenError is how urllib words a request that got no reply. A failure while
// connecting or sending is a URLError: "<urlopen error [Errno 111] Connection refused>",
// "<urlopen error timed out>". One after the request was sent, while waiting for the
// reply (sent), is http.client's own, bare: "timed out", "Remote end closed connection
// without response", "[Errno 104] Connection reset by peer"; for a reply that isn't HTTP
// (BadStatusLine), the line it sent.
func urlopenError(err error, seen *firstLine, sent bool) string {
	why := ""
	if s, ok := py.OSError(err); ok {
		why = s
	} else if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		why = "Remote end closed connection without response"
	}
	msg := strings.TrimPrefix(err.Error(), "net/http: HTTP/1.x transport connection broken: ")
	line := seen.line()
	switch {
	case strings.HasPrefix(msg, "malformed HTTP") && line != "":
		return line // HTTP/1.1 abc OK too: Python says the line, whatever it starts with
	case why == "" && line != "" && !strings.HasPrefix(line, "HTTP/"):
		return line // a reply before the request was read, which Go words its own way
	case why == "":
		why = msg
	}
	if sent {
		return why
	}
	return "<urlopen error " + why + ">"
}

// oserror is the OSError text Python gives a reply that breaks off ("timed out").
func oserror(err error) string {
	if s, ok := py.OSError(err); ok {
		return s
	}
	return err.Error()
}

// decodeReplace is bytes.decode(errors="replace"): what isn't UTF-8 is U+FFFD, one for
// each byte that can't start a character, or for the start of one that's cut short (the
// longest part of it that's right so far), as Python replaces it.
func decodeReplace(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	var out strings.Builder
	for len(b) > 0 {
		r, n := utf8.DecodeRune(b)
		if r == utf8.RuneError && n == 1 {
			n = cutShort(b)
		}
		out.WriteRune(r)
		b = b[n:]
	}
	return out.String()
}

// cutShort is how many bytes of b, which don't make a character, start one: 1 for a byte
// that can't, more for a start whose next bytes are right as far as they go.
func cutShort(b []byte) int {
	need, lo, hi := 0, byte(0x80), byte(0xBF) // the character's length, the second byte's range
	switch c := b[0]; {
	case c >= 0xC2 && c <= 0xDF:
		need = 2
	case c == 0xE0:
		need, lo = 3, 0xA0
	case c == 0xED:
		need, hi = 3, 0x9F
	case c >= 0xE1 && c <= 0xEF:
		need = 3
	case c == 0xF0:
		need, lo = 4, 0x90
	case c == 0xF4:
		need, hi = 4, 0x8F
	case c >= 0xF1 && c <= 0xF3:
		need = 4
	default:
		return 1
	}
	n := 1
	if n < len(b) && b[n] >= lo && b[n] <= hi {
		n++
		for n < need && n < len(b) && b[n] >= 0x80 && b[n] <= 0xBF {
			n++
		}
	}
	return n
}

// Printable is text without what Python's str.isprintable() refuses: control characters
// (a terminal's escapes among them), and separators other than a space. What a speaker
// says, or what its broken reply made Go say, is printed to a terminal.
func Printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, s)
}

// field is the text of the reply's first <tag>, made printable: sonos.py's field().
func field(xml, tag string) (string, error) {
	m := tagPattern(tag).FindStringSubmatch(xml)
	if m == nil {
		return "", noField(tag)
	}
	return Printable(m[1]), nil
}

// number is the reply's first <tag> as a whole number: digits (any script's, as Python's
// int() reads them), with whitespace around them.
func number(xml, tag string) (int, error) {
	m := tagPattern(tag).FindStringSubmatch(xml)
	if m == nil {
		return 0, noField(tag)
	}
	n, ok := digits(py.Strip(m[1]))
	if !ok {
		return 0, noField(tag)
	}
	return n, nil
}

// digits is s as a number when it's one or more decimal digits of any script; false for
// anything else. Python's int() takes more: a number past what an int holds (no speaker
// says one), and a digit that isn't a decimal one (², which sonos.py's isdigit() let
// through to int(), and a traceback); both are a reply without the value here.
func digits(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	n := 0
	for _, r := range s {
		d := py.DigitValue(r)
		if d < 0 || n > (math.MaxInt-d)/10 {
			return 0, false
		}
		n = n*10 + d
	}
	return n, true
}

func noField(tag string) error {
	return device.Errorf(device.ErrBadReply, "the speaker's reply had no "+tag)
}

// tagPattern is <tag>([^<]*)</tag>, the flat element sonos.py looks for.
func tagPattern(tag string) *regexp.Regexp {
	return regexp.MustCompile("<" + regexp.QuoteMeta(tag) + ">([^<]*)</" + regexp.QuoteMeta(tag) + ">")
}
