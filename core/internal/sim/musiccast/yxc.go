//go:build linux || darwin

package musiccast

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/sim/simkit"
)

const (
	base      = "/YamahaExtendedControl/v1/"
	badStatus = "\x1b[2J\x1b]0;owned\x07 device nonsense\r\n\r\n" // not HTTP, and a terminal escape
	huge      = 300 * 1024                                        // past the driver's 256 KiB cap
	server    = "BaseHTTP/0.6 Python/3.14"                        // http.server's own
)

// silence is how long a silent answer waits: longer than any client's deadline. drip is the
// time between a dripping answer's bytes.
const (
	silence = 30 * time.Second
	drip    = 200 * time.Millisecond
)

// errNotJSON is /_sim/set's answer to a body JSON doesn't read, or that isn't an object. (The
// Python one said what its parser said, for one it didn't read.)
var errNotJSON = errors.New("send a JSON object")

// answer is the HTTP status and JSON object for one YXC request (s.mu held).
func (s *Sim) answer(path string) (int, *py.Object) {
	u, _ := py.SplitURL(path) // (a path that starts with base has no netloc to be wrong)
	q := simkit.ParseQSL(u.Query)
	what := strings.TrimPrefix(u.Path, base)
	ok := func(kv ...any) (int, *py.Object) {
		return 200, simkit.Dict(append([]any{"response_code", s.code}, kv...)...)
	}
	refuse := func(code int) (int, *py.Object) { return 200, simkit.Dict("response_code", code) }
	switch what {
	case "system/getDeviceInfo":
		return ok("model_name", "WXC-50", "device_id", "SIMULATED001", "api_version", py.Number("2.04"))
	case "system/getNetworkStatus":
		return ok("network_name", "MusicCast room", "ip_address", s.host)
	}
	if what == "system/getFeatures" {
		zones := []any{}
		for _, name := range s.zones.Keys {
			z := s.zone(name)
			zone := simkit.Dict("id", name, "func_list", []any{"power", "volume", "mute"})
			if !s.noRange {
				zone.Set("range_step", []any{simkit.Dict("id", "volume", "min", z.Get("min"), "max", z.Get("max"), "step", z.Get("step"))})
			}
			zones = append(zones, zone)
		}
		return ok("system", simkit.Dict("func_list", []any{}), "zone", zones)
	}
	name, call, _ := strings.Cut(what, "/")
	if !s.zones.Has(name) {
		return refuse(3)
	}
	z := s.zone(name)
	if py.Truthy(s.code) {
		return ok()
	}
	switch call {
	case "getStatus":
		return ok("power", "on", "sleep", 0, "volume", z.Get("volume"), "mute", z.Get("mute"), "max_volume", z.Get("max"),
			"input", "hdmi1")
	case "setVolume":
		v, given := q["volume"]
		n, whole := py.Int(v)
		lo, _ := wholeNumber(z.Get("min"))
		hi, _ := wholeNumber(z.Get("max"))
		if !given || !whole || n.Cmp(lo) < 0 || n.Cmp(hi) > 0 {
			return refuse(4)
		}
		z.Set("volume", py.Number(n.String()))
		return ok()
	case "setMute":
		enable, given := q["enable"]
		if !given || enable != "true" && enable != "false" {
			return refuse(4)
		}
		z.Set("mute", enable == "true")
		return ok()
	}
	return refuse(3)
}

// ServeHTTP is YXC, and the endpoints for tests, as the Python one's http.server answered them.
func (s *Sim) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" && r.Method != "POST" {
		simkit.Unsupported(w, r.Method, server)
		return
	}
	// http.server read the request line as Latin-1, and made one / of any at its start
	path := simkit.Latin1(r.RequestURI)
	if strings.HasPrefix(path, "//") {
		path = "/" + strings.TrimLeft(path, "/")
	}
	if r.Method == "GET" {
		s.get(w, path, simkit.Latin1(r.Header.Get("User-Agent")))
		return
	}
	var data []byte
	if r.ContentLength > 0 { // (http.server read no chunked body)
		data, _ = io.ReadAll(r.Body)
	}
	if path != "/_sim/set" {
		send(w, 404, "{}", "application/json")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(data) == 0 {
		data = []byte("null")
	}
	err := errNotJSON
	if v, lerr := py.Load(data); lerr == nil && utf8.Valid(data) {
		err = s.set(py.AsObject(v))
	}
	if err != nil {
		send(w, 400, py.Dumps(py.NewObject().Set("error", err.Error()), true), "application/json")
		return
	}
	send(w, 200, s.stateJSON(), "application/json")
}

func (s *Sim) get(w http.ResponseWriter, path, agent string) {
	s.mu.Lock()
	switch {
	case path == "/_sim/state":
		defer s.mu.Unlock()
		send(w, 200, s.stateJSON(), "application/json")
		return
	case path == "/_sim/redirected":
		s.redirected++
		s.mu.Unlock()
		send(w, 200, `{"response_code": 0, "volume": 1, "mute": false}`, "application/json")
		return
	case !strings.HasPrefix(path, base):
		s.mu.Unlock()
		send(w, 404, "{}", "application/json")
		return
	}
	s.requests = append(s.requests, Request{Path: path, Agent: agent})
	mode := s.mode
	var status int
	var obj *py.Object
	if slices.Contains(answers, mode) {
		status, obj = s.answer(path)
	}
	s.mu.Unlock()
	var body string
	if obj != nil {
		body = py.Dumps(obj, true)
	}
	switch mode {
	case "silent", "bad-status", "hangup", "short", "cut-chunk", "bad-header", "many-headers":
		s.raw(w, mode, body)
	case "redirect":
		w.Header().Set("Location", fmt.Sprintf("http://%s:%d/_sim/redirected", s.host, s.port))
		send(w, 302, "", "application/json")
	case "http500":
		send(w, 500, "<html>Internal Server Error</html>", "text/html")
	case "not-json":
		send(w, 200, "<html>\x1b[2Jnot musiccast</html>", "text/html")
	case "huge":
		send(w, 200, `{"response_code": 0, "x": "`+strings.Repeat("a", huge)+`"}`, "application/json")
	case "nan":
		send(w, status, strings.Replace(body, "{", `{"x": NaN, `, 1), "application/json")
	case "drip": // a byte at a time: each in time, the whole reply not
		w.Header().Set("Server", server)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(status)
		rc := http.NewResponseController(w)
		for i := range len(body) {
			if _, err := io.WriteString(w, body[i:i+1]); err != nil || rc.Flush() != nil {
				return
			}
			select {
			case <-time.After(drip):
			case <-s.done:
				return
			}
		}
	default:
		send(w, status, body, "application/json")
	}
}

// raw is an answer that isn't HTTP's, or none, written on the connection itself; then it
// ends.
func (s *Sim) raw(w http.ResponseWriter, mode, body string) {
	conn, _, end, err := s.server.Hijack(w)
	if err != nil {
		panic(http.ErrAbortHandler)
	}
	defer end()
	var out string
	switch mode {
	case "silent": // longer than any client's deadline; the client gives up first
		select {
		case <-time.After(silence):
		case <-s.done:
		}
		return
	case "bad-status":
		out = badStatus
	case "hangup":
		return
	case "short":
		out = fmt.Sprintf("Content-Length: %d\r\n", len(body)+99)
	case "bad-header":
		out = fmt.Sprintf("Content-Length: %d\r\nsecret \x1b[2J\r\n", len(body))
	case "many-headers":
		out = fmt.Sprintf("Content-Length: %d\r\n", len(body)) + strings.Repeat("X-More: 1\r\n", 120)
	case "cut-chunk":
		out, body = "Transfer-Encoding: chunked\r\n", fmt.Sprintf("%x\r\n", len(body)+99)+body
	}
	if mode != "bad-status" {
		out = "HTTP/1.1 200 OK\r\n" + out + "\r\n" + body
	}
	io.WriteString(conn, out)
}

// send answers as the Python one's send did: always a content type and a length.
func send(w http.ResponseWriter, status int, body, contentType string) {
	w.Header().Set("Server", server)
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	io.WriteString(w, body)
}
