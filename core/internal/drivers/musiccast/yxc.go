package musiccast

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/drivers/speakerutil"
	"github.com/eyadsibai/beam-tv/core/internal/shared/jsonv"
	"github.com/eyadsibai/beam-tv/core/internal/shared/netdial"
	"github.com/eyadsibai/beam-tv/core/internal/shared/textfmt"
)

// maxReply is the longest reply taken: getFeatures is a few KiB, the rest a few hundred
// bytes.
const maxReply = 256 * 1024

// dial connects to the speaker (a var, so tests can hold it to loopback).
var dial speakerutil.Dial = netdial.Dialer{}.DialContext

// get is GET /YamahaExtendedControl/v1/<path>: its JSON object, which must say
// response_code 0 (spec section 3). ctx bounds the whole exchange.
func (s *Speaker) get(ctx context.Context, path string) (*jsonv.Object, error) {
	host, err := speakerutil.CheckHost(s.host)
	if err != nil {
		return nil, err
	}
	fail := func(kind error, what string, err error) error { return speakerutil.Fail(kind, host+" "+what, err) }
	late := func(err error) error { return fail(device.ErrNoAnswer, "didn't answer in time (MusicCast)", err) }
	odd := fail(device.ErrBadReply, "answered something that isn't MusicCast", nil)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://speaker/YamahaExtendedControl/v1/"+path, nil)
	if err != nil {
		return nil, err // (not with the paths above)
	}
	req.Host = hostHeader(host, s.port)
	addr := net.JoinHostPort(host, strconv.Itoa(s.port))
	var seen speakerutil.FirstLine
	tr := speakerutil.Transport(ctx, func(ctx context.Context, network, _ string) (net.Conn, error) {
		return dial(ctx, network, addr) // not the URL's: a link-local address's %zone has no place there
	}, &seen)
	defer tr.CloseIdleConnections() // and a lookup that outlived ctx
	resp, err := tr.RoundTrip(req)
	var body []byte
	if err == nil {
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fail(device.ErrRefused, fmt.Sprintf("answered HTTP %d (MusicCast)", resp.StatusCode), nil)
		}
		body, err = io.ReadAll(io.LimitReader(resp.Body, maxReply+1))
		if errors.Is(err, io.ErrUnexpectedEOF) && resp.ContentLength >= 0 {
			err = nil // shorter than it said: what came is judged as it is, as http.client let it
		}
	}
	if ctx.Err() != nil { // cut off: what came may be only part of it
		return nil, late(ctx.Err())
	}
	if err != nil {
		if speakerutil.TimedOut(err) {
			return nil, late(err)
		}
		why, ok := broken(err, &seen)
		if !ok {
			return nil, odd
		}
		return nil, speakerutil.Fail(device.ErrNoAnswer, fmt.Sprintf("can't reach %s (MusicCast): %s", host, why), err)
	}
	if len(body) > maxReply {
		return nil, fail(device.ErrBadReply, "sent an answer that's too long (MusicCast)", nil)
	}
	reply := speakerutil.JSONObject(body)
	code, isBool, ok := wholeNumber(reply.Get("response_code"))
	if !ok {
		return nil, odd
	}
	if code.Sign() != 0 {
		said := code.String()
		if isBool {
			said = "True"
		}
		path, _, _ := strings.Cut(path, "?")
		return nil, fail(device.ErrRefused, fmt.Sprintf("refused %s (MusicCast response_code %s)", path, said), nil)
	}
	return reply, nil
}

// broken is why there was no reply, in Python's words: the system's ("Connection
// refused"), or http.client's, which for a reply that isn't HTTP are the first line of it;
// no more than 200 characters. False for a reply that began as HTTP and that Go can't read
// (a malformed header, a chunk cut short).
func broken(err error, seen *speakerutil.FirstLine) (string, bool) {
	for _, e := range []error{seen.Lost(), err} {
		if why, ok := speakerutil.Why(e); ok {
			return why, true
		}
	}
	line := seen.Line()
	switch {
	case line == "":
		return "Remote end closed connection without response", true
	case strings.Contains(err.Error(), "headers exceeded") && !strings.HasSuffix(line, "\n"):
		return fmt.Sprintf("got more than %d bytes when reading status line", speakerutil.StatusLineLimit), true
	case strings.HasPrefix(line, "HTTP/") && !strings.Contains(err.Error(), "malformed HTTP"):
		return "", false
	}
	if why := textfmt.Head(speakerutil.Printable(line), 200); why != "" {
		return why, true
	}
	return "BadStatusLine", true
}

// hostHeader is the Host header http.client sends: the address, in brackets and without
// its %zone when it's IPv6, and the port unless it's HTTP's own.
func hostHeader(host string, port int) string {
	if strings.Contains(host, ":") {
		host, _, _ = strings.Cut(host, "%")
		host = "[" + host + "]"
	}
	if port != defaultPort {
		host += ":" + strconv.Itoa(port)
	}
	return host
}

// wholeNumber is a JSON value that's an int to Python, where true and false are 1 and 0
// (isBool).
func wholeNumber(v any) (n *big.Int, isBool, ok bool) {
	switch v := v.(type) {
	case bool:
		if v {
			return big.NewInt(1), true, true
		}
		return new(big.Int), true, true
	case jsonv.Number:
		n, ok = new(big.Int).SetString(string(v), 10) // (not a float's text)
		return n, false, ok
	}
	return nil, false, false
}

// toInt is int(o.get(key, def)): a fraction is cut off, and a str is read as a number.
func toInt(o *jsonv.Object, key string, def int64) (*big.Int, bool) {
	if !o.Has(key) {
		return big.NewInt(def), true
	}
	switch v := o.Get(key).(type) {
	case string:
		return textfmt.Int(v)
	case jsonv.Number:
		if v.IsFloat() {
			f := v.Float()
			if math.IsInf(f, 0) {
				return nil, false
			}
			n, _ := big.NewFloat(f).Int(nil)
			return n, true
		}
	}
	n, _, ok := wholeNumber(o.Get(key))
	return n, ok
}
