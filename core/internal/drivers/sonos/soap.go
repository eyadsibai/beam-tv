package sonos

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptrace"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/drivers/speakerutil"
	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/netdial"
)

// A Sonos's two services beam uses: their control path's name, and their URN.
type service struct{ name, urn string }

var (
	renderingControl  = service{"RenderingControl", "urn:schemas-upnp-org:service:RenderingControl:1"}
	avTransport       = service{"AVTransport", "urn:schemas-upnp-org:service:AVTransport:1"}
	zoneGroupTopology = service{"ZoneGroupTopology", "urn:schemas-upnp-org:service:ZoneGroupTopology:1"}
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

// escaper is xml.sax.saxutils.escape's: &, < and >, as sonos.py escaped an argument.
var escaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// envelope is the SOAP request for action, byte for byte as sonos.py built it.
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
var dial speakerutil.Dial = netdial.Dialer{}.DialContext

// transport sends one action on a connection of its own, to the speaker itself: never
// through a proxy (a speaker is on the LAN; sonos.py's urllib took HTTP_PROXY, this
// doesn't), and never anywhere a redirect points: a 3xx is a refusal like any other status
// that isn't 2xx. What the speaker sends first is kept in seen, for a reply that isn't
// HTTP: Python's words for one are its first line.
func transport(ctx context.Context, seen *speakerutil.FirstLine) *http.Transport {
	return speakerutil.Transport(ctx, dial, seen)
}

// faultCode is a UPnP fault's error code. \p{Nd} is Python's \d, which sonos.py's pattern
// uses: any script's digits.
var faultCode = regexp.MustCompile(`<errorCode>(\p{Nd}+)</errorCode>`)

// call does one UPnP action on the speaker, and returns the reply's body as text (the
// first 64 KiB of it, as sonos.py read it). Its errors are *device.Error values saying
// what sonos.py said: ErrNoAnswer for no reply, ErrRefused for a status that isn't 2xx.
func (s *Speaker) call(ctx context.Context, svc service, action string, args []arg) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	host := s.addr
	if strings.HasPrefix(host, "[") { // a link-local address's %eth0, as a URL writes it (RFC 6874)
		host = strings.Replace(host, "%", "%25", 1)
	}
	path := "/MediaRenderer/" + svc.name + "/Control"
	if svc == zoneGroupTopology {
		path = "/ZoneGroupTopology/Control"
	}
	url := fmt.Sprintf("http://%s:%d%s", host, s.port, path)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(envelope(svc, action, args)))
	if err != nil { // an address no URL can hold
		return "", s.noAnswer("<urlopen error "+err.Error()+">", err)
	}
	req.Header["Content-Type"] = []string{`text/xml; charset="utf-8"`}
	req.Header["Soapaction"] = []string{fmt.Sprintf(`"%s#%s"`, svc.urn, action)}
	// urllib words a failure while connecting or sending as "<urlopen error ...>", and one
	// while waiting for the reply bare: which it was, the trace says
	var seen speakerutil.FirstLine
	var sent atomic.Bool
	req = req.WithContext(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		WroteRequest: func(w httptrace.WroteRequestInfo) { sent.Store(w.Err == nil) },
	}))
	tr := transport(ctx, &seen)
	defer tr.CloseIdleConnections() // and a lookup that outlived callTimeout
	resp, err := tr.RoundTrip(req)
	if err != nil {
		return "", s.noAnswer(urlopenError(err, &seen, sent.Load()), err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, faultLimit))
		why := fmt.Sprintf("HTTP %d", resp.StatusCode)
		if m := faultCode.FindStringSubmatch(py.DecodeReplace(body)); m != nil {
			why = "UPnP error " + m[1]
			return "", device.Wrap(device.ErrRefused, fmt.Sprintf("the speaker refused %s (%s)", action, why),
				&transportFault{code: m[1], host: s.info.Host, service: svc})
		}
		return "", device.Errorf(device.ErrRefused, fmt.Sprintf("the speaker refused %s (%s)", action, why))
	}
	limit := int64(replyLimit)
	if svc == zoneGroupTopology || svc == avTransport && (action == "GetPositionInfo" || action == "GetMediaInfo") {
		limit = 1024 * 1024 // a household topology or current item's metadata can be much larger
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return "", s.noAnswer(oserror(err), err)
	}
	return py.DecodeReplace(body), nil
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
func urlopenError(err error, seen *speakerutil.FirstLine, sent bool) string {
	why := ""
	if s, ok := py.OSError(err); ok {
		why = s
	} else if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		why = "Remote end closed connection without response"
	}
	msg := strings.TrimPrefix(err.Error(), "net/http: HTTP/1.x transport connection broken: ")
	line := seen.Line()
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

// tagPattern is <tag>([^<]*)</tag>, the flat element sonos.py looked for.
func tagPattern(tag string) *regexp.Regexp {
	return regexp.MustCompile("<" + regexp.QuoteMeta(tag) + ">([^<]*)</" + regexp.QuoteMeta(tag) + ">")
}
