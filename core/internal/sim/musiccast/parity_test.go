//go:build linux || darwin

package musiccast

import (
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/sim/simtest"
)

// This simulator answers as the Python one did (tests/sim/musiccast_sim.py): testdata has what
// that said to the same traffic. Beyond what simtest leaves out, the two differ in this:
//
//   - A /_sim/set body that JSON doesn't read is refused with "send a JSON object", as one that
//     isn't an object is; the Python one said what its parser said. So is JSON that only Python
//     reads: NaN, a byte-order mark, UTF-16, and text that isn't UTF-8. A lone surrogate in a
//     string (\ud800) is U+FFFD here; Python kept it.
//   - /_sim/set refuses true and false as a code; Python took them as 1 and 0, being ints to it.
//   - Start, and so the program, refuses an address past this machine; the Python one took it.
//   - A request package http refuses gets its 400 before the simulator sees it: an HTTP/1.1 one
//     with no Host, a path with a % that isn't an escape, a header value with a control
//     character, or a Content-Length that isn't a whole number. A chunked body is skipped, as
//     the Python one skipped it, and the connection stays in step; so is a GET's body.
//   - A header's value has its trailing spaces and tabs cut, as package http reads it; the
//     Python one kept them in a User-Agent.
//   - A silent answer's connection is closed after its 30 s; the Python one then read the next
//     request on it.
//
// A method that http.server had no handler for (HEAD, PUT, DELETE, OPTIONS) gets its 501, as
// Python 3.14 writes it; sim_test.go has it, since the page differs between Python versions.
var tv = simtest.TV{
	Script:  "musiccast_sim.py",
	Python:  []string{"--port", "8080"},
	Start:   func() (simtest.Sim, error) { return Start(Options{Port: port}) },
	Control: port,
	Reset:   `{"reset": true}`,
	Names:   func(string) [][2]string { return nil },
}

// port is the one both simulators serve on here: a real one's 80 needs root.
const port = 8080

// The traffic of the suites that start the Python simulator, as it got it: the speakers'
// contract suite (then tests/contract/test_beam_speakers.py) in both its modes, and the log's
// (tests/test_log.py's SpeakerTextStaysOut).
func TestParity_Recorded(t *testing.T) {
	simtest.Turn(t)
	tv.Check(t, "recorded", simtest.Load(t, "testdata/recorded.jsonl"))
}

func get(path string) simtest.Step {
	return simtest.Step{Op: "http", Method: "GET", Port: port, Path: path}
}

func post(path, body string) simtest.Step {
	return simtest.Step{Op: "http", Method: "POST", Port: port, Path: path, Body: body}
}

func set(changes string) simtest.Step { return post("/_sim/set", changes) }

func yxc(call string) simtest.Step { return get("/YamahaExtendedControl/v1/" + call) }

var state = get("/_sim/state")

// Every call, and its arguments right and wrong.
func TestParity_Calls(t *testing.T) {
	simtest.Turn(t)
	steps := []simtest.Step{yxc("system/getFeatures"), yxc("main/getStatus"), yxc("zone2/getStatus"), yxc("zone3/getStatus"),
		yxc("system/getStatus"), yxc("main/getFeatures"), yxc("main"), yxc("main/"), yxc(""), yxc("main/getStatus/x"),
		yxc("Main/getStatus"), yxc("main/getstatus"), yxc("main/getStatus?x=1"), yxc("main/getStatus#x"), yxc("main//getStatus"),
		yxc("main%2FgetStatus"), yxc("system/getFeatures?x"), get("/YamahaExtendedControl/v1"), get("/YamahaExtendedControl/v2/main/getStatus"),
		get("//YamahaExtendedControl/v1/main/getStatus")}
	for _, v := range []string{"0", "161", "162", "-1", "80", "", "x", "%207%20", "+9", "%D9%A3", "1_0", "٣", "5.0", "1e1", "%35", "9+",
		"99999999999999999999999", "-0", "00042"} {
		steps = append(steps, yxc("main/setVolume?volume="+v), yxc("main/getStatus"))
	}
	steps = append(steps, yxc("main/setVolume"), yxc("main/setVolume?volume=5&volume=6"), yxc("main/getStatus"),
		yxc("main/setVolume?volume=7#x"), yxc("main/setVolume?volume"), yxc("main/setVolume?&volume=8&"), yxc("main/getStatus"),
		yxc("zone2/setVolume?volume=61"), yxc("zone2/setVolume?volume=60"), yxc("zone2/setVolume?volume=31"), yxc("zone2/getStatus"),
		yxc("zone3/setVolume?volume=1"))
	for _, e := range []string{"true", "false", "True", "", "1", "on", "true%20", "%74rue"} {
		steps = append(steps, yxc("main/setMute?enable="+e), yxc("main/getStatus"))
	}
	steps = append(steps, yxc("main/setMute"), yxc("main/setPower?power=on"), yxc("main/setInput?input=hdmi2"), yxc("zone2/setMute?enable=true"),
		yxc("zone2/getStatus"), state)
	// a response code, and no range
	steps = append(steps, set(`{"code": 5}`), yxc("main/getStatus"), yxc("main/setVolume?volume=3"), yxc("system/getFeatures"),
		yxc("zone9/getStatus"), yxc("main/nothing"), set(`{"code": -0}`), yxc("main/getStatus"), set(`{"code": 99999999999999999999999}`),
		yxc("main/setMute?enable=false"), yxc("system/getFeatures"), set(`{"code": 0, "no_range": true}`), yxc("system/getFeatures"),
		set(`{"no_range": 0}`), yxc("system/getFeatures"), state)
	tv.Check(t, "calls", steps)
}

// /_sim/set: each value right and wrong, which is reported first, and that a refused one
// changes nothing but a reset.
func TestParity_Set(t *testing.T) {
	simtest.Turn(t)
	var steps []simtest.Step
	for _, b := range []string{
		`{"zones": {"main": {"volume": 0}}}`, `{"zones": {"main": {"mute": true, "volume": 161}}}`, `{"zones": {}}`,
		`{"zones": {"zone3": {"volume": 5}}}`, `{"zones": {"zone4": {}}}`, `{"zones": {"main": {"extra": [1, {"a": null}], "min": 10}}}`,
		`{"zones": {"main": {"max": 10000000000000000000000000}}}`, `{"zones": {"main": {"min": -0, "step": -5}}}`,
		`{"zones": {"main": {"volume": 1.0}}}`, `{"zones": {"main": {"volume": true}}}`, `{"zones": {"main": {"volume": null}}}`,
		`{"zones": {"main": {"volume": "1"}}}`, `{"zones": {"main": {"mute": 1}}}`, `{"zones": {"main": {"mute": null}}}`,
		`{"zones": {"main": 5}}`, `{"zones": []}`, `{"zones": null}`, `{"zones": {"main": {"min": 1}, "zone2": {"max": "x"}}}`,
		`{"mode": "drip"}`, `{"mode": "loud"}`, `{"mode": null}`, `{"mode": ["ok"]}`, `{"mode": "ok"}`,
		`{"code": 3}`, `{"code": 1.5}`, `{"code": "3"}`, `{"code": null}`, `{"code": 0}`,
		`{"no_range": true}`, `{"no_range": ""}`, `{"no_range": [0]}`, `{"no_range": null}`, `{"no_range": false}`,
		`{"reset": true}`, `{"reset": true, "mode": "nope"}`, `{"mode": "huge", "reset": true}`, `{"reset": 0, "code": 2}`,
		`{"clear": true}`, `{"clear": 0}`, `{"unknown": 1}`, `{}`, `[]`, `null`, ``, `5`, `"x"`,
		`{"code": "x", "zones": 1}`, `{"mode": 1, "code": "x"}`, `{"zones": {"main": {"volume": 5}}, "mode": 1}`,
		`{"zones": {"zone7": {"volume": 3, "mute": true}, "main": {"step": 4}}, "code": 0, "mode": "ok", "no_range": false, "clear": true}`,
	} {
		steps = append(steps, set(b), state)
	}
	steps = append(steps, yxc("system/getFeatures"), yxc("zone7/getStatus"), yxc("zone7/setVolume?volume=161"), yxc("zone7/setVolume?volume=162"),
		yxc("zone3/getStatus"), state)
	tv.Check(t, "set", steps)
}

// Each way to answer.
func TestParity_Modes(t *testing.T) {
	simtest.Turn(t)
	var steps []simtest.Step
	for _, mode := range Modes {
		if mode == "huge" { // (once is enough: its answer is 300 KiB)
			steps = append(steps, set(`{"mode": "huge"}`), yxc("main/getStatus"), set(`{"clear": true}`))
			continue
		}
		steps = append(steps, set(`{"mode": "`+mode+`"}`), yxc("main/getStatus"), yxc("main/setVolume?volume=42"),
			yxc("system/getFeatures"), yxc("zone9/getStatus"), set(`{"code": 7}`), yxc("main/getStatus"), set(`{"code": 0}`),
			get("/_sim/redirected"), get("/nothing"), state, set(`{"mode": "ok", "zones": {"main": {"volume": 80}}, "clear": true}`))
	}
	steps = append(steps, set(`{"mode": "redirect"}`), yxc("main/getStatus"), get("/_sim/redirected"), get("/_sim/redirected?x"), state)
	tv.Check(t, "modes", steps)
}

// The endpoints for tests: what's there, and what isn't.
func TestParity_Paths(t *testing.T) {
	simtest.Turn(t)
	steps := []simtest.Step{state, get("/_sim/state?x=1"), get("/_sim/state/"), get("//_sim/state"), get("///_sim/state"),
		get("/_sim/set"), get("/"), get("/_sim/"), get("/_SIM/STATE"), get("/_sim/st%61te"), get("/_sim/redirected/"),
		post("/_sim/state", `{"mode": "drip"}`), post("/", ""), post("/_sim/set/", `{"mode": "drip"}`),
		post("//_sim/set", `{"code": 1}`), post("/_sim/set?x=1", `{"mode": "drip"}`), post("/YamahaExtendedControl/v1/main/getStatus", ""),
		state,
		{Op: "again", Port: port, Path: "/YamahaExtendedControl/v1/main/getStatus"},
		{Op: "raw", Port: port, Text: "GET /YamahaExtendedControl/v1/main/getStatus HTTP/1.1\r\nHost: s\r\nConnection: close\r\n\r\n"},
		{Op: "raw", Port: port, Text: "GET /_sim/state HTTP/1.0\r\n\r\n"},
		{Op: "raw", Port: port, Text: "POST /_sim/set HTTP/1.1\r\nHost: s\r\nContent-Length: 11\r\nConnection: close\r\n\r\n{\"code\": 2}"},
		{Op: "raw", Port: port, Text: "GET /_sim/sta"},
		state}
	tv.Check(t, "paths", steps)
}
