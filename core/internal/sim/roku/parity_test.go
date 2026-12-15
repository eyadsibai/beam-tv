//go:build linux || darwin

package roku

import (
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/sim/simtest"
)

// This simulator answers as the Python one did (tests/sim/roku_sim.py): testdata has what that
// said to the same traffic. Beyond what simtest leaves out, the two differ in this:
//
//   - A /_sim/set body that JSON doesn't read is refused with "send a JSON object", as one that
//     isn't an object is; the Python one said what its parser said ("Expecting value: line 1
//     column 1 (char 0)"). So is JSON that only Python reads: NaN, Infinity, a byte-order mark,
//     UTF-16, and text that isn't UTF-8. Half a surrogate pair is U+FFFD.
//   - An app given to /_sim/set with a version that isn't a string is refused. The Python one
//     took it, and then failed every request that listed the app, hanging up.
//   - A request package http refuses gets its 400 before the simulator sees it: an HTTP/1.1 one
//     with no Host, a path with a % that isn't an escape (/keypress/Lit_%zz), or a Content-Length
//     that isn't a number. A chunked body is skipped: only a Content-Length that's a number above
//     0 is read, as the Python one did, and package http reads past the chunks, so the connection
//     stays in step (the Python one read them as what came next on it).
//   - A request with no HTTP version (HTTP/0.9's GET /path) gets a 400; the Python one answered it,
//     and took a request line cut short by a hang-up as one.
//   - An address past this machine is refused, but for tv-emulator's 192.0.2.0/24 with Join.
//
// A request line that isn't HTTP gets package http's 400, as Python 3.14's http.server answers;
// before 3.14 it answered with the error page alone, as HTTP/0.9 has it. So it isn't compared.
//
// A method that http.server had no handler for (PATCH, OPTIONS) gets its 501, as Python 3.14
// writes it; sim_test.go has it, since the page differs between Python versions.
var tv = simtest.TV{
	Script:  "roku_sim.py",
	Start:   func() (simtest.Sim, error) { return Start(Options{}) },
	Control: DefaultPort,
	Reset:   `{"clear": true, "kind": "tv", "power": "PowerOn", "control": "enabled", "app": "", "text": "", "muted": false, "volume": 20, "screensaver": false, "apps": null, "name": null, "ssdp": true, "limited_allow": ["/", "/query/device-info"]}`,
	Names:   func(string) [][2]string { return nil },
}

// The traffic of the Python simulator's own tests (tests/test_roku_sim.py), as it got it: the
// Roku contract suite (tests/contract/test_roku.py) skips until Beam has a Roku driver. Less one
// request whose answer is Python's JSON parser's words ("{bad json").
func TestParity_Recorded(t *testing.T) {
	simtest.Turn(t)
	tv.Check(t, "recorded", simtest.Load(t, "testdata/recorded.jsonl"))
}

func do(method, path string) simtest.Step {
	return simtest.Step{Op: "http", Method: method, Port: DefaultPort, Path: path}
}

func get(path string) simtest.Step  { return do("GET", path) }
func post(path string) simtest.Step { return do("POST", path) }

func set(changes string) simtest.Step {
	return simtest.Step{Op: "http", Method: "POST", Port: DefaultPort, Path: "/_sim/set", Body: changes}
}

var state = get("/_sim/state")

func TestParity_Queries(t *testing.T) {
	simtest.Turn(t)
	queries := []string{"/", "/query/device-info", "/query/apps", "/query/active-app", "/query/media-player", "/query/icon/837"}
	var steps []simtest.Step
	for _, kind := range []string{`{"kind": "tv"}`, `{"kind": "stick"}`} {
		steps = append(steps, set(kind))
		for _, q := range queries {
			steps = append(steps, get(q))
		}
	}
	steps = append(steps, set(`{"kind": "tv", "clear": true}`))
	for _, method := range []string{"HEAD", "POST", "PUT", "DELETE"} {
		for _, q := range queries {
			steps = append(steps, do(method, q))
		}
	}
	steps = append(steps,
		get("/query/apps/"), get("/query/apps?x=1"), get("//query/apps"), get("///query/device-info"), get("/query"), get("/QUERY/APPS"),
		get("/query/device%2Dinfo"), get("/nothing"), get("/query/icon/"), get("/query/icon/12/x"), get("/query/icon/99999"),
		get("/query/icon/tvinput%2Ehdmi1"), do("HEAD", "/query/icon/12"),
		do("HEAD", "/query/icon/nope"), do("HEAD", "/_sim/state"), do("POST", "/_sim/state"), get("/_sim/set"), do("PUT", "/_sim/set"),
		get("/_sim/"), get("/_sim/state/"), get("/_sim/state?x=1"), state,
		// names, and apps of every shape
		set(`{"name": "Den & <Kitchen> \"TV\" 'é' 📺"}`), get("/"), get("/query/device-info"), state,
		set(`{"name": ""}`), get("/query/device-info"), set(`{"name": null}`), get("/"),
		set(`{"apps": [{"id": 7, "name": "Seven"}, {"id": true, "name": "Truth"}, {"id": -0, "name": "Zero"}, {"id": "a\"b", "name": "Quote"}, {"id": "a'b\"c", "name": "Both"}, {"id": "x\ny\tz\r", "name": "<Lines & tabs>"}, {"id": "v", "name": "Versioned", "version": "9'9"}, {"id": "w", "name": "W", "extra": 1}, {"id": "12", "name": "Netflix again"}]}`),
		get("/query/apps"), state, set(`{"app": "a\"b"}`), get("/query/active-app"), set(`{"app": "True"}`), get("/query/active-app"),
		set(`{"app": "0"}`), get("/query/active-app"), get("/query/icon/a%22b"), get("/query/icon/0"), get("/query/icon/x%0Ay%09z%0D"),
		set(`{"apps": []}`), get("/query/apps"), get("/query/active-app"), set(`{"kind": "stick"}`), get("/query/apps"),
		set(`{"kind": "tv", "apps": null, "app": "nope", "screensaver": true}`), get("/query/active-app"), get("/query/media-player"),
		set(`{"app": "tvinput.hdmi3"}`), get("/query/active-app"), state, set(`{"app": "", "screensaver": false}`), get("/query/active-app"),
		simtest.Step{Op: "again", Port: DefaultPort, Path: "/query/device-info"}, simtest.Step{Op: "again", Port: DefaultPort, Path: "/_sim/state"},
		simtest.Step{Op: "raw", Port: DefaultPort, Text: "GET / HTTP/1.1\r\nHost: tv\r\nConnection: close\r\n\r\n"},
		simtest.Step{Op: "raw", Port: DefaultPort, Text: "GET /query/apps HTTP/1.0\r\n\r\n"}, simtest.Step{Op: "raw", Port: DefaultPort, Text: "GET /query/apps HT"},
		simtest.Step{Op: "raw", Port: DefaultPort, Text: "POST /keypress/Up HTTP/1.1\r\nHost: tv\r\nContent-Length: 3\r\nConnection: close\r\n\r\nabc"},
		state)
	tv.Check(t, "queries", steps)
}

func TestParity_Keys(t *testing.T) {
	simtest.Turn(t)
	var steps []simtest.Step
	press := func(keys ...string) {
		for _, k := range keys {
			steps = append(steps, post("/keypress/"+k))
		}
	}
	press("Home", "Rev", "Fwd", "Play", "Select", "Left", "Right", "Down", "Up", "Back", "InstantReplay", "Info", "Backspace",
		"Search", "Enter", "FindRemote", "ChannelUp", "ChannelDown")
	steps = append(steps, state)
	press("home", "HOME", "NoSuchKey", "", "Lit_", "Lit_a", "Lit_abc", "Lit_%C3%A9", "Lit_%E2%82", "Lit_%ff%fe", "Lit_%2F", "Lit_/",
		"Lit_+", "Lit_%20", "Lit_%F0%9F%93%BA", "Lit_caf%C3%A9", "Lit_a/b", "a/b", "Home/", "%48ome", "Lit%5Fx",
		"Backspace", "Backspace")
	steps = append(steps, state, set(`{"text": "a📺"}`))
	press("Backspace")
	steps = append(steps, state)
	press("Backspace", "Backspace", "Backspace")
	steps = append(steps, state)
	for _, action := range []string{"keydown", "keyup"} {
		for _, k := range []string{"Right", "Lit_x", "VolumeUp", "PowerOff", "NoSuchKey", "Home"} {
			steps = append(steps, post("/"+action+"/"+k))
		}
	}
	steps = append(steps, state, post("/keypress"), post("/keypress/"), post("/keypresses/Home"), post("/KEYPRESS/Home"),
		get("/keypress/Home"), do("HEAD", "/keypress/Home"), do("PUT", "/keydown/Home"), do("DELETE", "/keyup/Home"), get("/keypress/NoSuchKey"))
	// volume, and its ends
	steps = append(steps, set(`{"volume": 99}`))
	press("VolumeUp", "VolumeUp", "VolumeUp", "VolumeMute")
	steps = append(steps, state)
	press("VolumeMute", "VolumeMute", "VolumeDown")
	steps = append(steps, state, set(`{"volume": 1, "muted": true}`))
	press("VolumeDown", "VolumeDown")
	steps = append(steps, state)
	// power, on a TV
	press("PowerOff", "Up", "Lit_x", "VolumeUp", "VolumeMute", "Home", "InputHDMI1", "Backspace")
	steps = append(steps, state, get("/query/device-info"))
	press("PowerOff", "Power", "Power", "PowerOn", "PowerOn", "Power", "PowerOff", "PowerOn")
	steps = append(steps, state)
	// inputs
	press("InputHDMI1", "InputHDMI2", "InputHDMI3", "InputHDMI4", "InputAV1", "InputTuner", "InputHDMI5", "InputHdmi1")
	steps = append(steps, state, get("/query/active-app"))
	press("Home")
	steps = append(steps, state)
	// and on a stick
	steps = append(steps, set(`{"kind": "stick", "clear": true}`))
	press("PowerOff", "Power", "PowerOn", "InputHDMI1", "InputTuner", "Up")
	steps = append(steps, state, get("/query/device-info"))
	// Play pauses and plays what a deep link started
	steps = append(steps, set(`{"kind": "tv"}`))
	press("Play")
	steps = append(steps, state, post("/launch/837?contentId=abc&mediaType=movie"))
	press("Play")
	steps = append(steps, get("/query/media-player"))
	press("Play")
	steps = append(steps, get("/query/media-player"), state)
	press("Up", "Play", "Home")
	steps = append(steps, state, get("/query/media-player"), set(`{"screensaver": true}`))
	press("Home")
	steps = append(steps, state)
	tv.Check(t, "keys", steps)
}

func TestParity_Launch(t *testing.T) {
	simtest.Turn(t)
	steps := []simtest.Step{
		post("/launch/12"), get("/query/active-app"), get("/query/media-player"), state,
		post("/launch/837?contentId=dQw4w9WgXcQ&mediaType=live"), get("/query/media-player"), state,
		post("/launch/837?contentId=a&contentId=b&mediaType=&x&=y&z=1+2&w=%41%zz&v=caf%C3%A9&u=%ff&mediaType=episode"), state,
		post("/launch/837?contentId=&mediaType=movie"), get("/query/media-player"), state,
		post("/launch/837?contentid=x"), get("/query/media-player"),
		post("/launch/837?mediaType=movie&contentId=q"), get("/query/media-player"), state,
		post("/launch/837?a=1;b=2&c=3"), post("/launch/837?%3D=%26&+=+&a+b=c+d"), post("/launch/837?"), post("/launch/837?#x"), state,
		post("/launch/424242"), post("/launch/"), post("/launch"), post("/launch/12/x"), post("/launch/%31%32"), post("/launch/tvinput.hdmi1"),
		get("/query/active-app"), get("/launch/12"), do("HEAD", "/launch/12"), do("PUT", "/launch/12"), get("/launch/nope"), state,
		// launching wakes a TV, and ends its screensaver
		set(`{"power": "DisplayOff", "screensaver": true, "app": ""}`), post("/launch/13"), state,
		set(`{"app": "12"}`), get("/query/media-player"),
		post("/launch/12?contentId=z"), set(`{"app": "13"}`), get("/query/media-player"), state,
		set(`{"apps": [{"id": "x", "name": "X"}], "kind": "stick"}`), post("/launch/12"), post("/launch/x?contentId=1"),
		get("/query/media-player"), post("/launch/tvinput.dtv"), state,
		// input to the app on screen
		post("/input?query=hello&kind=test"), post("/input"), post("/input?"), post("/input?a=1&a=2&b=&c"), post("/input?q=%E2%82&r=a+b"),
		post("/input/"), get("/input?a=1"), do("PUT", "/input?a=1"), post("/INPUT?a=1"), state,
		set(`{"clear": true}`), state,
	}
	tv.Check(t, "launch", steps)
}

func TestParity_Control(t *testing.T) {
	simtest.Turn(t)
	everything := []simtest.Step{get("/"), get("/query/device-info"), get("/query/apps"), get("/query/active-app"),
		get("/query/media-player"), get("/query/icon/12"), post("/keypress/Home"), post("/keydown/Up"), post("/launch/12"),
		post("/input?a=1"), get("/nothing"), get("/keypress/Home"), do("HEAD", "/"), do("HEAD", "/query/apps"), do("DELETE", "/")}
	steps := []simtest.Step{set(`{"control": "limited"}`)}
	steps = append(steps, everything...)
	steps = append(steps, state, set(`{"limited_allow": ["/query/apps", "/keypress/Home", "/nothing", "/query/icon/12", "/_sim/state"]}`))
	steps = append(steps, everything...)
	steps = append(steps, state, set(`{"limited_allow": []}`))
	steps = append(steps, everything...)
	steps = append(steps, state, set(`{"control": "disabled", "limited_allow": ["/", "/query/device-info"]}`))
	steps = append(steps, everything...)
	steps = append(steps, state, set(`{"control": "enabled", "clear": true}`))
	steps = append(steps, everything...)
	steps = append(steps, state)
	tv.Check(t, "control", steps)
}

func TestParity_Set(t *testing.T) {
	simtest.Turn(t)
	steps := []simtest.Step{state}
	for _, changes := range []string{
		`{}`, ``, `[]`, `[1]`, `5`, `"on"`, `null`, `true`, `{"unknown": 1}`,
		`{"kind": "box"}`, `{"kind": []}`, `{"kind": null}`, `{"kind": "TV"}`, `{"control": "off"}`, `{"control": 1}`,
		`{"power": "Asleep"}`, `{"power": "on"}`, `{"power": null}`,
		`{"app": 5}`, `{"app": null}`, `{"text": ["a"]}`, `{"text": null}`, `{"name": 5}`, `{"name": false}`,
		`{"volume": -1}`, `{"volume": 101}`, `{"volume": 50.0}`, `{"volume": 5e1}`, `{"volume": true}`, `{"volume": "5"}`,
		`{"volume": null}`, `{"volume": 1e999}`, `{"volume": 100000000000000000000000}`,
		`{"screensaver": 1}`, `{"screensaver": null}`, `{"muted": "yes"}`, `{"muted": 0}`,
		`{"limited_allow": "/"}`, `{"limited_allow": [1]}`, `{"limited_allow": ["/", null]}`, `{"limited_allow": null}`,
		`{"apps": [1]}`, `{"apps": {}}`, `{"apps": "x"}`, `{"apps": [{"name": "x"}]}`, `{"apps": [{"id": "x"}]}`,
		`{"apps": [{"id": 1.5, "name": "x"}]}`, `{"apps": [{"id": 1e2, "name": "x"}]}`, `{"apps": [{"id": null, "name": "x"}]}`,
		`{"apps": [{"id": "x", "name": 5}]}`, `{"apps": [{"id": ["x"], "name": "x"}]}`,
		// the first wrong one is what's said, and nothing changes
		`{"volume": 7, "muted": true, "apps": [1]}`, `{"apps": [1], "kind": "box", "volume": -1, "app": 5}`,
		`{"volume": -1, "screensaver": 1, "app": 5, "name": 5}`, `{"limited_allow": 1, "muted": 1}`,
		// and what's right
		`{"volume": 0}`, `{"volume": 100}`, `{"volume": -0}`, `{"volume": 1, "volume": 2}`,
		`{"kind": "stick", "power": "DisplayOff", "app": "tvinput.hdmi1"}`, `{"power": "DisplayOff"}`, `{"app": "tvinput.dtv"}`,
		`{"kind": "tv", "power": "DisplayOff", "app": "tvinput.hdmi1"}`, `{"kind": "stick"}`,
		`{"kind": "tv", "control": "limited", "power": "PowerOn", "app": "12", "screensaver": true, "muted": true, "text": "typed", "name": "Den"}`,
		`{"ssdp": false}`, `{"ssdp": "no"}`, `{"ssdp": 0}`, `{"ssdp": []}`, `{"ssdp": {}}`, `{"ssdp": ""}`, `{"ssdp": [0]}`, `{"ssdp": null}`,
		`{"ssdp": 0.0}`, `{"ssdp": 2}`, `{"ssdp": true}`,
		`{"clear": false}`, `{"clear": 0}`, `{"clear": "yes"}`, `{"clear": 1}`,
		`{"limited_allow": []}`, `{"limited_allow": ["/a", "/a", "é"]}`,
		`{"apps": [{"id": "1", "name": "One", "version": "2"}]}`, `{"apps": null}`, `{"name": null, "control": "enabled"}`,
		`{"text": "é📺"}`, `{"text": ""}`,
	} {
		steps = append(steps, set(changes), state)
	}
	tv.Check(t, "set", steps)
}

func TestParity_SSDP(t *testing.T) {
	simtest.Turn(t)
	search := func(st string) simtest.Step {
		return simtest.Step{Op: "udp", Text: "M-SEARCH * HTTP/1.1\r\nHost: 239.255.255.250:1900\r\nMan: \"ssdp:discover\"\r\n" + st + "\r\nMX: 1\r\n\r\n"}
	}
	tv.Check(t, "ssdp", []simtest.Step{
		search("ST: roku:ecp"), search("ST: ssdp:all"), search("ST: upnp:rootdevice"), search("st:roku:ecp"), search("sT:   roku:ecp"),
		search("ST: urn:schemas-upnp-org:device:MediaRenderer:1"), search("ST: roku:ecp:1"), search("ST: Roku:ECP"), search("X-ST: roku:ecp"),
		search(""), {Op: "udp", Text: "NOTIFY * HTTP/1.1\r\nST: roku:ecp\r\n\r\n"}, {Op: "udp", Text: "m-search * HTTP/1.1\r\nST: roku:ecp\r\n\r\n"},
		{Op: "udp", Text: "\xff\xfeM-SEARCH *\r\nST: roku:ecp\xff\r\n\r\n"}, {Op: "udp", Text: ""},
		set(`{"control": "disabled", "power": "DisplayOff"}`), search("ST: roku:ecp"),
		set(`{"ssdp": false}`), search("ST: roku:ecp"), search("ST: ssdp:all"), set(`{"ssdp": true, "control": "enabled"}`), search("ST: roku:ecp"),
		set(`{"kind": "stick", "name": "Den"}`), search("ST: roku:ecp"),
	})
}
