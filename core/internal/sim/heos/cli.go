//go:build linux || darwin

package heos

import (
	"errors"
	"io"
	"math/big"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/sim/simkit"
)

// how a command line is answered: with the bytes answer gives, or not.
type how int

const (
	answered how = iota
	silent       // never: the connection is held open, and what comes on it read
	hangUp       // the connection is closed
)

// commands are the player commands it has, but get_players.
var bigHundred = big.NewInt(100)

var commands = []string{"player/get_volume", "player/set_volume", "player/volume_up", "player/volume_down",
	"player/get_mute", "player/set_mute", "player/get_play_state"}

// answer is what to send for one command line.
func (s *Sim) answer(line string) ([]byte, how) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, line)
	switch s.mode {
	case "silent":
		return nil, silent
	case "garbled":
		return []byte("<html>not heos</html>\r\n"), answered
	case "not-an-object":
		return []byte("[1, 2]\r\n"), answered
	case "huge":
		return []byte("{" + strings.Repeat(" ", huge)), answered
	case "hangup":
		return nil, hangUp
	}
	u, err := py.SplitURL(line)
	if err == nil {
		err = py.CheckNetloc(u.Netloc)
	}
	if err != nil { // the Python one failed there, and hung up
		return nil, hangUp
	}
	name := u.Netloc + u.Path
	pad := " " + strings.ReplaceAll(name, "/", "/ ") + " "
	if s.mode == "terse" {
		pad = name
	}
	var pre string
	switch s.mode {
	case "chatty":
		pre = reply("pid=1&level=5", nil, "success", "event/player_volume_changed") + reply("command under process", nil, "success", pad)
	case "terse": // an event says no result
		pre = py.Dumps(simkit.Dict("heos", simkit.Dict("command", "event/player_volume_changed", "message", "pid=1&level=5&mute=off")), true) + "\r\n"
	}
	out := s.respond(name, parseQSL(u.Query), pad)
	if s.mode == "nan" {
		return []byte(strings.Replace(out, "{", `{"x": NaN, `, 1)), answered
	}
	return []byte(pre + out), answered
}

// respond is the answer to a command, as the Python one gave it (s.mu held).
func (s *Sim) respond(name string, q map[string]string, pad string) string {
	if name == "player/get_players" {
		players := []any{}
		for _, p := range s.players {
			if s.stringPIDs {
				c := py.NewObject()
				for _, k := range p.Keys {
					c.Set(k, p.Get(k))
				}
				p = c.Set("pid", pid(p))
			}
			players = append(players, p)
		}
		return reply("", players, "success", pad)
	}
	if !strings.HasPrefix(name, "player/") || !slices.Contains(commands, name) {
		return reply("eid=1&text=Unrecognized Command", nil, "fail", pad)
	}
	if s.refuse != nil {
		var parts []string
		for _, k := range s.refuse.Keys {
			parts = append(parts, k+"="+quote(py.Str(s.refuse.Get(k))))
		}
		return reply(strings.Join(parts, "&"), nil, "fail", pad)
	}
	id := q["pid"]
	if !slices.ContainsFunc(s.players, func(p *py.Object) bool { return pid(p) == id }) {
		return reply("eid=2&text=ID Not Valid&pid="+id, nil, "fail", pad)
	}
	volume, _ := strconv.Atoi(string(s.volume.Get(id).(py.Number)))
	outOfRange := reply("eid=9&text=Parameter out of range", nil, "fail", pad)
	switch name {
	case "player/get_volume":
		return reply("pid="+id+"&level="+strconv.Itoa(volume), nil, "success", pad)
	case "player/set_volume":
		level, ok := q["level"]
		n, whole := py.Int(level)
		if !ok || !whole || n.Sign() < 0 || n.Cmp(bigHundred) > 0 {
			return outOfRange
		}
		s.volume.Set(id, py.Number(n.String()))
		return reply("pid="+id+"&level="+n.String(), nil, "success", pad)
	case "player/volume_up", "player/volume_down":
		step := int64(5)
		if v, ok := q["step"]; ok {
			step = 0
			if n, whole := py.Int(v); whole && n.IsInt64() {
				step = n.Int64()
			}
		}
		if step < 1 || step > 10 {
			return outOfRange
		}
		if name == "player/volume_down" {
			volume -= int(step)
		} else {
			volume += int(step)
		}
		s.volume.Set(id, py.Number(strconv.Itoa(min(100, max(0, volume)))))
		return reply("pid="+id+"&step="+strconv.FormatInt(step, 10), nil, "success", pad)
	case "player/get_mute":
		state := "off"
		if s.muted.Get(id).(bool) {
			state = "on"
		}
		return reply("pid="+id+"&state="+state, nil, "success", pad)
	case "player/set_mute":
		state, ok := q["state"]
		if !ok || state != "on" && state != "off" {
			return outOfRange
		}
		s.muted.Set(id, state == "on")
		return reply("pid="+id+"&state="+state, nil, "success", pad)
	}
	return reply("pid="+id+"&state="+s.play, nil, "success", pad) // get_play_state
}

// reply is one answer's line.
func reply(message string, payload any, result, command string) string {
	r := simkit.Dict("heos", simkit.Dict("command", command, "result", result, "message", message))
	if payload != nil {
		r.Set("payload", payload)
	}
	return py.Dumps(r, true) + "\r\n"
}

// quote is '&', '=' and '%' encoded in a message's values, as the spec has them (3.1).
func quote(value string) string {
	return strings.NewReplacer("%", "%25", "&", "%26", "=", "%3D").Replace(value)
}

// parseQSL is dict(urllib.parse.parse_qsl(query)): pairs split at &, + a space, %XX decoded,
// and a pair with no = or an empty value left out; a name given twice has its last value.
func parseQSL(query string) map[string]string {
	q := map[string]string{}
	for _, pair := range strings.Split(query, "&") {
		name, value, ok := strings.Cut(pair, "=")
		if !ok || value == "" {
			continue
		}
		q[py.Unquote(strings.ReplaceAll(name, "+", " "))] = py.Unquote(strings.ReplaceAll(value, "+", " "))
	}
	return q
}

// errNotJSON is /_sim/set's answer to a body JSON doesn't read, or that isn't an object. (The
// Python one said what its parser said, for one it didn't read.)
var errNotJSON = errors.New("send a JSON object")

// ServeHTTP is the endpoints for tests, as the Python one's http.server answered them.
func (s *Sim) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" && r.Method != "POST" {
		simkit.Unsupported(w, r.Method, "BaseHTTP/0.6 Python/3.14")
		return
	}
	// http.server read the request line as Latin-1, and made one / of any at its start
	path := simkit.Latin1(r.RequestURI)
	if strings.HasPrefix(path, "//") {
		path = "/" + strings.TrimLeft(path, "/")
	}
	if r.Method == "GET" {
		s.mu.Lock()
		defer s.mu.Unlock()
		if path == "/_sim/state" {
			jsonReply(w, 200, s.stateJSON())
			return
		}
		jsonReply(w, 404, `{"error": "not found"}`)
		return
	}
	var data []byte
	if r.ContentLength > 0 { // (http.server read no chunked body)
		data, _ = io.ReadAll(r.Body)
	}
	if path != "/_sim/set" {
		jsonReply(w, 404, `{"error": "not found"}`)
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
		jsonReply(w, 400, py.Dumps(py.NewObject().Set("error", err.Error()), true))
		return
	}
	jsonReply(w, 200, s.stateJSON())
}

func jsonReply(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	io.WriteString(w, body)
}
