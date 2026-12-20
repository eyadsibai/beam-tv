//go:build linux || darwin

package heos

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/sim/simtest"
)

// This simulator answers as the Python one did (now retired): testdata has what that
// said to the same traffic. Beyond what simtest leaves out, the two differ in this:
//
//   - A /_sim/set body that JSON doesn't read is refused with "send a JSON object", as one that
//     isn't an object is; the Python one said what its parser said. So is JSON that only Python
//     reads: NaN, a byte-order mark, UTF-16, and text that isn't UTF-8. A lone surrogate in a
//     string (\ud800) is U+FFFD here; Python kept it.
//   - /_sim/set refuses true and false as a volume; Python took them as 1 and 0, being ints to
//     it.
//   - Start, and so the program, refuses an address past this machine; the Python one took it.
//   - A request package http refuses gets its 400 before the simulator sees it: an HTTP/1.1 one
//     with no Host, a path with a % that isn't an escape, a header value with a control
//     character, or a Content-Length that isn't a whole number. A chunked body is skipped, as
//     the Python one skipped it, and the connection stays in step; so is a GET's body.
//
// A method that http.server had no handler for (HEAD, PUT, DELETE, OPTIONS) gets its 501, as
// Python 3.14 writes it; sim_test.go has it, since the page differs between Python versions.
var tv = simtest.TV{
	Start:    func() (simtest.Sim, error) { return Start(Options{}) },
	Control:  ControlPort,
	Reset:    `{"reset": true}`,
	Names:    func(string) [][2]string { return nil },
	Answered: ends,
}

// ends says whether a line ends an answer: it isn't a JSON object (garbled, say), or it's one
// with a result that isn't an event or "command under process".
func ends(line string) bool {
	var r struct {
		HEOS struct {
			Command string
			Result  *string
			Message string
		} `json:"heos"`
	}
	if json.Unmarshal([]byte(line), &r) != nil {
		return true
	}
	return r.HEOS.Result != nil && !strings.HasPrefix(r.HEOS.Command, "event/") && r.HEOS.Message != "command under process"
}

// The traffic of the suites that start the Python simulator, as it got it: the speakers'
// contract suite (then tests/contract/test_beam_speakers.py) in both its modes, the log's
// (tests/test_log.py's SpeakerTextStaysOut) and its own (ported to sim_test.go).
func TestParity_Recorded(t *testing.T) {
	simtest.Turn(t)
	replay := tv
	replay.LiteralLoopback = true
	if contract.OneLoopback() {
		replay.Start = func() (simtest.Sim, error) { return Start(Options{Host: "127.0.0.1"}) }
	}
	replay.Check(t, "recorded", simtest.Load(t, "testdata/recorded.jsonl"))
}

func get(path string) simtest.Step {
	return simtest.Step{Op: "http", Method: "GET", Port: ControlPort, Path: path}
}

func set(changes string) simtest.Step {
	return simtest.Step{Op: "http", Method: "POST", Port: ControlPort, Path: "/_sim/set", Body: changes}
}

var state = get("/_sim/state")

// on is a command line on connection id.
func on(id int, text string) simtest.Step {
	return simtest.Step{Op: "line", ID: id, Port: DefaultPort, Text: text}
}

// cmd is a command as Beam sends it, on a connection of its own.
func cmd(id int, command string) []simtest.Step {
	return []simtest.Step{on(id, "heos://"+command+"\r\n"), {Op: "lineend", ID: id}}
}

// Every command, and its arguments right and wrong.
func TestParity_Commands(t *testing.T) {
	simtest.Turn(t)
	var steps []simtest.Step
	id := 0
	ask := func(commands ...string) {
		id++
		for _, c := range commands {
			steps = append(steps, on(id, "heos://"+c+"\r\n"))
		}
		steps = append(steps, simtest.Step{Op: "lineend", ID: id})
	}
	ask("player/get_players", "player/get_volume?pid=-1234", "player/get_volume?pid=77", "player/get_volume?pid=5",
		"player/get_volume", "player/get_volume?pid=", "player/get_volume?pid=-1234&pid=77", "player/get_volume?pid=%37%37",
		"player/get_volume?pid=7+7", "player/get_volume?pid= 77", "player/get_mute?pid=77", "player/get_play_state?pid=77")
	for _, level := range []string{"44", "0", "100", "101", "-1", "", "abc", " 07 ", "+5", "1_0", "٣", "5.0", "1e1",
		"99999999999999999999999", "-0", "%35%30", "5+", "0x10"} {
		ask("player/set_volume?pid=-1234&level="+level, "player/get_volume?pid=-1234")
	}
	ask("player/set_volume?pid=-1234", "player/set_volume?level=5", "player/set_volume?pid=99&level=5")
	steps = append(steps, set(`{"volume": {"-1234": 97, "77": 3}}`))
	for _, step := range []string{"", "1", "10", "0", "11", "-1", "x", " 3 ", "2.5", "99999999999999999999999", "+2", "%32"} {
		q := "&step=" + step
		if step == "" {
			q = ""
		}
		ask("player/volume_up?pid=-1234"+q, "player/get_volume?pid=-1234", "player/volume_down?pid=77"+q, "player/get_volume?pid=77")
	}
	ask("player/volume_up?pid=-1234&step=", "player/volume_down?pid=5&step=1")
	for _, state := range []string{"on", "off", "ON", "", "1", "on ", "true"} {
		ask("player/set_mute?pid=77&state="+state, "player/get_mute?pid=77")
	}
	ask("player/set_mute?pid=77")
	for _, play := range []string{"pause", "stop", "play"} {
		steps = append(steps, set(`{"play": "`+play+`"}`))
		ask("player/get_play_state?pid=-1234", "player/get_play_state?pid=77")
	}
	ask("system/heart_beat", "player/get_now_playing_media?pid=77", "player/", "player", "", "group/get_groups",
		"player/get_players/x", "PLAYER/GET_VOLUME?pid=77", "player/get_volume/?pid=77", "player//get_volume?pid=77")
	steps = append(steps, state)
	tv.Check(t, "commands", steps)
}

// How a command line can be written: what urlsplit makes of it.
func TestParity_Lines(t *testing.T) {
	simtest.Turn(t)
	var steps []simtest.Step
	for i, line := range []string{
		"heos://player/get_volume?pid=77\r\n",
		"heos://player/get_volume?pid=77\n",
		"player/get_volume?pid=77\r\n",
		"HEOS://player/get_volume?pid=77\r\n",
		"heos:player/get_volume?pid=77\r\n",
		"http://player/get_volume?pid=77\r\n",
		"heos://player/get_volume?pid=77#x\r\n",
		"heos://player/get_volume#?pid=77\r\n",
		"  \theos://player/get_volume?pid=77 \t \r\n",
		"heos://player/get_\tvolume?pid=77\r\n",
		"\x01heos://player/get_volume?pid=77\r\n",
		"heos://player/get_volume?pid=77\x0b\r\n",
		"heos://player/get_volume?pid=77 \r\n",
		"heos://player/get_volume?pid=77 \r\n",
		"heos://player/get_volume?pid=77\r\n",
		"heos://player/get_volume?pid=\xff\r\n",
		"heos://pl\xffayer/get_volume?pid=77\r\n",
		"heos://player/get_volume?pid=%FF\r\n",
		"heos://player/get_volume?&&pid=77&&\r\n",
		"heos://player/get_volume?pid\r\n",
		"heos://player/get_volume?=77\r\n",
		"heos://player/get_volume?pid=77;x=1\r\n",
		"heos://player/get_volume??pid=77\r\n",
		"heos:///player/get_volume?pid=77\r\n",
		"heos://user@player/get_volume?pid=77\r\n",
		"heos://player:1255/get_volume?pid=77\r\n",
		"\r\n",
		"heos://\r\n",
		"heos://player/get_players heos://player/get_players\r\n",
		"heos://pléyer/get_volume?pid=77\r\n",
		"heos://[player/get_volume?pid=77\r\n",
		"heos://player]/get_volume?pid=77\r\n",
		"heos://[::1]/get_volume?pid=77\r\n",
		"heos://[v1.x]/get_volume?pid=77\r\n",
		"heos://[nope]/get_volume?pid=77\r\n",
		"heos://pla／yer/get_volume?pid=77\r\n",
		"heos://pla℀yer/get_volume?pid=77\r\n",
	} {
		steps = append(steps, on(i+1, line), on(i+1, "heos://player/get_mute?pid=77\r\n"), simtest.Step{Op: "lineend", ID: i + 1})
	}
	// Many on one connection, and one that went
	steps = append(steps, on(100, "heos://player/get_players\r\n"), on(100, "heos://player/get_volume?pid=77\r\n"),
		on(100, "heos://player/set_volume?pid=77&level=9\r\n"), on(101, "heos://player/get_volume?pid=77\r\n"),
		on(100, "heos://player/get_volume?pid=77\r\n"), simtest.Step{Op: "lineend", ID: 100},
		on(101, "heos://player/get_mute?pid=77\r\n"), simtest.Step{Op: "lineend", ID: 101}, state)
	tv.Check(t, "lines", steps)
}

// /_sim/set: each value right and wrong, which is reported first, and that a refused one
// changes nothing but a reset.
func TestParity_Set(t *testing.T) {
	simtest.Turn(t)
	var steps []simtest.Step
	for _, b := range []string{
		`{"volume": {"-1234": 0, "77": 100}}`, `{"volume": {"-1234": 101}}`, `{"volume": {"-1234": -1}}`, `{"volume": {"-1234": 5.0}}`,
		`{"volume": {"-1234": "5"}}`, `{"volume": {"-1234": null}}`, `{"volume": {"-1234": -0}}`, `{"volume": {}}`, `{"volume": null}`,
		`{"volume": [1]}`, `{"volume": {"99": 5}}`, `{"volume": {"99": 5, "1": 1}, "muted": {"5": true, "99": false}}`,
		`{"muted": {"77": true}}`, `{"muted": {"77": 1}}`, `{"muted": {"77": null}}`, `{"muted": "x"}`, `{"muted": {}}`,
		`{"players": [{"pid": 77, "name": "Kitchen"}, {"pid": 8}, {"pid": -1234}]}`, `{"muted": {"77": false}}`,
		`{"play": "pause"}`, `{"play": "PLAY"}`, `{"play": null}`, `{"play": ["play"]}`, `{"play": "stop"}`,
		`{"mode": "chatty"}`, `{"mode": "loud"}`, `{"mode": null}`, `{"mode": "ok"}`,
		`{"refuse": {"eid": 2, "text": "ID Not Valid"}}`, `{"refuse": {}}`, `{"refuse": {"x": 1}}`, `{"refuse": []}`,
		`{"refuse": "no"}`, `{"refuse": {"text": "t", "eid": 3}}`, `{"refuse": null}`,
		`{"string_pids": true}`, `{"string_pids": ""}`, `{"string_pids": [0]}`, `{"string_pids": 0}`, `{"string_pids": null}`,
		`{"string_pids": "x"}`, `{"string_pids": false}`,
		`{"players": [{"name": "Den", "pid": -1234}]}`, `{"players": [{"name": "Study", "pid": 5, "ip": "192.0.2.5"}, {"pid": -1234}]}`,
		`{"players": []}`, `{"players": [{"name": "x"}]}`, `{"players": [5]}`, `{"players": {"pid": 1}}`, `{"players": null}`,
		`{"players": [{"pid": true}]}`, `{"players": [{"pid": 1.5}]}`, `{"players": [{"pid": null}]}`, `{"players": [{"pid": [1]}]}`,
		`{"players": [{"pid": "abc", "name": "Text"}, {"pid": -0, "x": [1, {"y": null}], "name": "é"}, {"pid": 99999999999999999999999}]}`,
		`{"players": [{"pid": 1, "name": "One"}, {"pid": "1", "name": "Again"}], "volume": {"1": 9}}`,
		`{"reset": true}`, `{"reset": true, "mode": "nope"}`, `{"mode": "terse", "reset": true}`, `{"reset": 0, "play": "stop"}`,
		`{"clear": true}`, `{"clear": 0}`, `{"clear": "x"}`, `{"unknown": 1}`, `{}`, `[]`, `null`, ``, `5`, `"x"`,
		`{"volume": {"-1234": 101}, "players": 1}`, `{"muted": {"77": 1}, "volume": {"77": 101}}`, `{"mode": 1, "play": 1}`,
		`{"refuse": 1, "mode": 1}`, `{"volume": {"99": 1}, "play": 1}`, `{"volume": 1, "muted": 1}`,
		`{"players": [{"pid": 3}], "volume": {"-1234": 5}}`,
	} {
		steps = append(steps, set(b), state)
	}
	steps = append(steps, set(`{"players": [{"name": "Den", "pid": -1234, "model": "HEOS 1"}, {"pid": "abc"}, {"pid": -0}], "volume": {"abc": 4}}`),
		set(`{"string_pids": true}`))
	steps = append(steps, cmd(1, "player/get_players")...)
	steps = append(steps, cmd(2, "player/get_volume?pid=abc")...)
	steps = append(steps, cmd(3, "player/get_volume?pid=0")...)
	steps = append(steps, cmd(4, "player/get_volume?pid=-0")...)
	steps = append(steps, set(`{"string_pids": false}`))
	steps = append(steps, cmd(5, "player/get_players")...)
	steps = append(steps, set(`{"refuse": {"eid": 7, "text": "a&b=c%d e\u001b[2J\n"}}`))
	for i, c := range []string{"player/get_volume?pid=-1234", "player/get_volume?pid=5", "player/get_players", "system/heart_beat"} {
		steps = append(steps, cmd(10+i, c)...)
	}
	for i, r := range []string{`{}`, `{"eid": 12}`, `{"text": "x", "eid": 3}`, `{"eid": 1.5}`, `{"eid": true}`, `{"eid": null}`,
		`{"eid": [1, "a", null, 2.0]}`, `{"eid": {"a": 1, "b": "c"}}`, `{"eid": 1e400}`, `{"eid": -0}`, `{"eid": 0.1}`, `{"text": "é "}`} {
		steps = append(steps, set(`{"refuse": `+r+`}`))
		steps = append(steps, cmd(20+i, "player/set_mute?pid=77&state=on")...)
	}
	steps = append(steps, state)
	tv.Check(t, "set", steps)
}

// Each way to answer.
func TestParity_Modes(t *testing.T) {
	simtest.Turn(t)
	var steps []simtest.Step
	id := 0
	for _, mode := range Modes {
		steps = append(steps, set(`{"mode": "`+mode+`"}`))
		id++
		steps = append(steps, on(id, "heos://player/get_volume?pid=77\r\n"), on(id, "heos://player/get_players\r\n"),
			on(id, "heos://player/get_volume?pid=5\r\n"), on(id, "heos://system/heart_beat\r\n"), simtest.Step{Op: "lineend", ID: id})
		id++
		steps = append(steps, on(id, "heos://player/set_volume?pid=-1234&level=40\r\n"), simtest.Step{Op: "lineend", ID: id})
		if mode != "silent" && mode != "hangup" {
			id++
			steps = append(steps, on(id, "heos://[x\r\n"), on(id, "heos://player/get_mute?pid=77\r\n"), simtest.Step{Op: "lineend", ID: id})
		}
		steps = append(steps, set(`{"refuse": {"eid": 2, "text": "ID Not Valid"}}`))
		id++
		steps = append(steps, on(id, "heos://player/get_mute?pid=77\r\n"), simtest.Step{Op: "lineend", ID: id})
		steps = append(steps, set(`{"refuse": null, "string_pids": true}`))
		id++
		steps = append(steps, on(id, "heos://player/get_players\r\n"), simtest.Step{Op: "lineend", ID: id})
		steps = append(steps, set(`{"string_pids": false}`), state, set(`{"clear": true}`))
	}
	steps = append(steps, set(`{"mode": "ok"}`), state)
	tv.Check(t, "modes", steps)
}

// The endpoints for tests: what's there, and what isn't.
func TestParity_Paths(t *testing.T) {
	simtest.Turn(t)
	post := func(path, body string) simtest.Step {
		return simtest.Step{Op: "http", Method: "POST", Port: ControlPort, Path: path, Body: body}
	}
	steps := []simtest.Step{state, get("/_sim/state?x=1"), get("/_sim/state/"), get("//_sim/state"), get("///_sim/state"),
		get("/_sim/set"), get("/"), get("/_sim/"), get("/_SIM/STATE"), get("/_sim/st%61te"),
		post("/_sim/state", `{"mode": "chatty"}`), post("/", ""), post("/_sim/set/", `{"mode": "chatty"}`), post("//_sim/set", `{"mode": "terse"}`),
		post("/_sim/set?x=1", `{"mode": "chatty"}`), state,
		{Op: "again", Port: ControlPort, Path: "/_sim/state"},
		{Op: "raw", Port: ControlPort, Text: "GET /_sim/state HTTP/1.1\r\nHost: s\r\nConnection: close\r\n\r\n"},
		{Op: "raw", Port: ControlPort, Text: "GET /_sim/state HTTP/1.0\r\n\r\n"},
		{Op: "raw", Port: ControlPort, Text: "POST /_sim/set HTTP/1.1\r\nHost: s\r\nContent-Length: 16\r\nConnection: close\r\n\r\n{\"play\": \"stop\"}"},
		{Op: "raw", Port: ControlPort, Text: "GET /_sim/sta"},
		state}
	tv.Check(t, "paths", steps)
}
