//go:build linux || darwin

package lg

import (
	"encoding/base64"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
	"github.com/eyadsibai/rimokon/core/internal/sim/simtest"
)

// This simulator answers as the former Python one did: testdata retains its replies to the
// same traffic, recorded and verified before retiring the Python simulator. Beyond what simtest
// leaves out, the two differ in this:
//
//   - /_sim/set refuses a name, an input or a flag it doesn't know, and a value of the wrong
//     type. The Python one passed over the first three, and turned the last into what it could.
//   - Off, every connection ends at once. The Python one waited for each client to answer its
//     goodbye, up to 10 s, before it went on to the next and only then stopped listening; and
//     an HTTP connection kept open went on being answered, DIAL's too.
//   - A toast or typed text that isn't a string drops the connection. The Python one kept a
//     toast as it was, and text when it replaced what was there.
//   - A request that isn't HTTP gets package http's 400, not aiohttp's. aiohttp also offered
//     WebSocket compression and refused a body over 1 MB; Beam uses neither.
//   - JSON that only Python reads (NaN, half a surrogate pair) isn't read.
//   - The Developer Mode refusal has the link's query as it was sent; yarl tidied it first.
//   - A WebSocket frame without a mask gets a close 1002, as the protocol has it; aiohttp took it.
//   - A client still at the prompt when the TV goes off isn't paired.
//   - An address past this machine is refused, but for tv-emulator's 192.0.2.0/24 with Join or WOL.
//   - In Active Standby, getForegroundAppInfo has no app, as a real LG's (#628); the Python one
//     answered the app it had before. testdata/recorded.txt has the appId "" in those replies.
//   - A volume or mute changed over /_sim/set, as with the TV's own remote, is told to the
//     subscribers a change over SSAP is told to (getVolume's, getStatus's, getSoundOutput's), as a
//     real TV tells getVolume's (#617); the Python one told them nothing. testdata/set.txt and
//     knobs.txt have those replies after their sets of "volume": 45 and 50.
//   - A getForegroundAppInfo subscriber is told appId "" right after the power change into
//     Active Standby, and the app it had again on the wake, before the power change to Active:
//     this matches the real TV, 2026-12-21 capture (#632). The Python one told it neither;
//     testdata/youtube.txt, set.txt and power.txt have the two notices, edited in by hand.
//     turnOnScreen and turnOffScreen out of standby name the app first too, as a wake does
//     (not captured). And "Active Standby" over /_sim/set while in it says nothing; the
//     Python one said Active, then Active Standby.
//
// And what it does as the Python one did, though a real TV may not:
//
//   - A message that isn't an object, or with a value of the wrong type, drops the connection,
//     with no close.
//   - "errors" and "unanswered" are for requests: a subscription to the same URI is taken.
//   - Text changed over /_sim/set isn't told to the keyboard's subscribers. Nor is text typed
//     over SSAP.
//   - The pointer input socket lets in anyone who has its path, and the path stays the same.
//   - The player goes on when the TV turns off, and so does an app slow to start.
//   - Any app closes, whether it was running or not.
var tv = simtest.TV{
	Start:   func() (simtest.Sim, error) { return Start(Options{PromptTime: 20 * time.Millisecond}) },
	TLS:     wssPort,
	Control: controlPort,
	Reset: `{"clear": true, "pairing": "accept", "power": "Active", "keyboard": false, "text": "", "app": "com.webos.app.livetv", ` +
		`"screenshot": [24, 32, 48], "sound_output": "tv_speaker", "stall_handshakes": 0, "volume": 12, "muted": false, ` +
		`"inputs": {"HDMI_1": {"connected": false, "hdmiPlugIn": true}, "HDMI_2": {"connected": true, "hdmiPlugIn": true}, ` +
		`"HDMI_3": {"connected": false, "hdmiPlugIn": false}, "HDMI_4": {"connected": false, "hdmiPlugIn": false}}, ` +
		`"errors": {}, "unanswered": [], "quick_start": false, "dial_reattach": true, "dial_errors": 0, ` +
		`"dial_garbled": 0, "dial_screens": true, "standby_dial": true, "dial_stop_refused": false}`,
	Names: func(host string) [][2]string {
		return [][2]string{{simkit.UUID("lg-" + host), "UUID"}, {simkit.UUID("lg-dmr-" + host), "DMR-UUID"}}
	},
	Random: map[string]*regexp.Regexp{
		"key":     regexp.MustCompile(`"client-key": "([0-9a-f]{32})"`),
		"shot":    regexp.MustCompile(`/resources/([0-9a-f]{40})/capture\.jpg`),
		"pointer": regexp.MustCompile(`/resources/([0-9a-f]{40})/netinput`),
		"session": regexp.MustCompile(`"sessionId": "([\w-]{16})"`),
		"screen":  regexp.MustCompile(`(?:<screenId>|"screen": ")([0-9a-f]{26})[<"]`),
	},
}

// withDLNA is the same TV as it is for beam cast. Give the reserved
// failing-media address the name used by the frozen transcript.
func withDLNA(closedMedia string) simtest.TV {
	dlna := tv
	dlna.Names = func(host string) [][2]string {
		return append(tv.Names(host), [2]string{closedMedia, "127.0.0.1:1"})
	}
	dlna.Start = func() (simtest.Sim, error) {
		opts := Options{PromptTime: 20 * time.Millisecond, DLNA: true, Name: "Tom & Jerry's <Den>", Model: "X<1>"}
		if contract.OneLoopback() {
			opts.Host = "127.0.0.1"
		}
		return Start(opts)
	}
	return dlna
}

// withMoonlight is the TV with Moonlight sideloaded, as the wireless screen's tests have it.
func withMoonlight() simtest.TV {
	moon := tv
	moon.Start = func() (simtest.Sim, error) {
		return Start(Options{PromptTime: 20 * time.Millisecond, Moonlight: true})
	}
	return moon
}

// Moonlight in the apps a TV lists, and started and closed as any app is.
func TestParity_Moonlight(t *testing.T) {
	simtest.Turn(t)
	steps := then(paired)
	for _, r := range [][2]string{
		{"com.webos.applicationManager/listLaunchPoints"}, {"com.webos.applicationManager/listApps"},
		{"system.launcher/launch", `{"id": "com.limelight.webos"}`}, {"com.webos.applicationManager/getForegroundAppInfo"},
		{"system.launcher/close", `{"id": "com.limelight.webos"}`}, {"com.webos.applicationManager/getForegroundAppInfo"},
	} {
		steps = append(steps, ask(1, r[0], r[1]), state)
	}
	withMoonlight().Check(t, "moonlight", steps)
}

// The traffic of the Python contract suites (tests/contract/test_lg*.py and test_beam_lg*.py,
// test_beam_lg.py among them then: its tests are core/internal/contract/lg's now), as the TV
// got it, less the tests whose traffic was the same as another's, and those that time the TV.
func TestParity_ContractSuites(t *testing.T) {
	simtest.Turn(t)
	tv.Check(t, "recorded", simtest.Load(t, "testdata/recorded.jsonl"))
}

func call(method string, port int, path, body string) simtest.Step {
	return simtest.Step{Op: "http", Method: method, Port: port, Path: path, Body: body}
}

func set(changes string) simtest.Step { return call("POST", controlPort, "/_sim/set", changes) }

func open(id int) simtest.Step { return simtest.Step{Op: "open", ID: id, Port: wsPort, Path: "/"} }

func say(id int, text string) simtest.Step { return simtest.Step{Op: "send", ID: id, Text: text} }

func gone(id int) simtest.Step { return simtest.Step{Op: "gone", ID: id} }

func again(port int, path string) simtest.Step {
	return simtest.Step{Op: "again", Port: port, Path: path}
}

func until(state string) simtest.Step { return simtest.Step{Op: "until", Text: state} }

// ask is an SSAP request; payload may be "".
func ask(id int, uri, payload string) simtest.Step {
	if payload != "" {
		payload = `, "payload": ` + payload
	}
	return say(id, `{"id": "r", "type": "request", "uri": "ssap://`+uri+`"`+payload+`}`)
}

func subscribe(id int, uri string) simtest.Step {
	return say(id, fmt.Sprintf(`{"id": "s %s", "type": "subscribe", "uri": "ssap://%[1]s"}`, uri))
}

const pair = `{"id": "reg", "type": "register", "payload": {"pairingType": "PROMPT", "manifest": {}}}`

var state = call("GET", controlPort, "/_sim/state", "")

// paired is a client the TV has let in: connection 1, with {key:1}.
var paired = []simtest.Step{state, open(1), say(1, pair)}

func then(first []simtest.Step, rest ...simtest.Step) []simtest.Step {
	return append(append([]simtest.Step{}, first...), rest...)
}

// subscribeAll is a second client, which hears of everything.
func subscribeAll() []simtest.Step {
	steps := []simtest.Step{open(2), say(2, strings.Replace(pair, `"pairingType"`, `"client-key": "{key:1}", "pairingType"`, 1))}
	for _, uri := range []string{"audio/getVolume", "audio/getStatus", "com.webos.service.apiadapter/audio/getSoundOutput",
		"com.webos.service.tvpower/power/getPowerState", "com.webos.applicationManager/getForegroundAppInfo",
		"com.webos.service.ime/registerRemoteKeyboard"} {
		steps = append(steps, subscribe(2, uri))
	}
	return steps
}

func TestParity_Pairing(t *testing.T) {
	simtest.Turn(t)
	known := strings.Replace(pair, `"pairingType"`, `"client-key": "{key:1}", "pairingType"`, 1)
	tv.Check(t, "pairing", []simtest.Step{
		again(controlPort, "/_sim/state"), again(controlPort, "/description.xml"), again(wsPort, "/nowhere"), again(wssPort, "/nowhere"),
		again(dialPort, "/apps/YouTube"), state, open(1), ask(1, "audio/getVolume", ""), say(1, `{"id": 7, "type": "subscribe", "uri": "ssap://audio/getVolume"}`),
		say(1, pair), ask(1, "audio/getVolume", ""), state,
		// a key it gave out, one it didn't, and one it's asked to forget
		open(2), say(2, known), ask(2, "audio/getVolume", ""), open(3), say(3, strings.Replace(known, "{key:1}", "nonsense", 1)),
		open(4), say(4, strings.Replace(known, `"pairingType"`, `"forcePairing": true, "pairingType"`, 1)),
		open(5), say(5, strings.Replace(known, `"{key:1}"`, "5", 1)), state,
		// no payload, no id, and over TLS
		open(6), say(6, `{"type": "register"}`), open(7), say(7, `{"id": null, "type": "register", "payload": null}`),
		{Op: "open", ID: 8, Port: wssPort, Path: "/"}, say(8, known), ask(8, "audio/getVolume", ""),
		// refused; and one that was in is out when its next register is
		set(`{"pairing": "deny"}`), open(9), say(9, pair), ask(9, "audio/getVolume", ""), say(1, pair),
		ask(1, "audio/getVolume", ""), say(1, known), ask(1, "audio/getVolume", ""),
		set(`{"forget": true}`), open(10), say(10, known), state,
		// two at once
		set(`{"pairing": "accept"}`), open(11), open(12), say(11, pair), say(12, pair), state,
		// what it can't make sense of
		open(13), say(13, `{"type": "register", "payload": [1]}`), open(14), say(14, `{"type": "register", "payload": {"client-key": ["x"]}}`),
		open(15), say(15, `{"type": "register", "payload": "x"}`), state,
		// not where SSAP is
		{Op: "open", ID: 16, Port: wsPort, Path: "/resources/nonsense/netinput.pointer.sock"}, {Op: "open", ID: 17, Port: wsPort, Path: "/x"},
		call("GET", wsPort, "/", ""), call("POST", wsPort, "/", ""), call("GET", wssPort, "/nowhere", ""),
		{Op: "open", ID: 18, Port: wsPort, Path: "/", Headers: map[string]string{"Sec-WebSocket-Version": "12"}},
		{Op: "open", ID: 19, Port: wsPort, Path: "/", Headers: map[string]string{"Sec-WebSocket-Key": ""}},
	})
}

func TestParity_Requests(t *testing.T) {
	simtest.Turn(t)
	steps := then(paired, subscribeAll()...)
	for _, r := range [][2]string{
		{"audio/getVolume"}, {"audio/getStatus"}, {"com.webos.service.apiadapter/audio/getSoundOutput"},
		{"audio/setVolume", `{"volume": 30}`}, {"audio/setVolume", `{"volume": 130}`}, {"audio/setVolume", `{"volume": -3}`},
		{"audio/setVolume", `{"volume": "41"}`}, {"audio/setVolume", `{"volume": 41.9}`}, {"audio/setVolume", `{"volume": true}`},
		{"audio/setVolume", `{"volume": 123456789012345678901234567890}`}, {"audio/setVolume", `{"volume": 99}`}, {"audio/setVolume"},
		{"audio/volumeUp"}, {"audio/volumeUp"}, {"audio/setVolume", `{"volume": 1}`}, {"audio/volumeDown"}, {"audio/volumeDown"},
		{"audio/setMute", `{"mute": true}`}, {"audio/setMute", `{"mute": 0}`}, {"audio/setMute", `{"mute": "no"}`}, {"audio/setMute"},
		{"com.webos.service.tvpower/power/turnOffScreen"}, {"com.webos.service.tvpower/power/getPowerState"},
		{"com.webos.service.tvpower/power/turnOnScreen"}, {"com.webos.service.tvpower/power/getPowerState"},
		{"com.webos.applicationManager/getForegroundAppInfo"}, {"com.webos.applicationManager/listLaunchPoints"},
		{"com.webos.applicationManager/listApps"}, {"system.launcher/launch", `{"id": "netflix"}`},
		{"system.launcher/launch", `{"id": "netflix", "params": {"b": [1, 2.50, {"a": null}], "a": "é"}}`},
		{"system.launcher/launch", `{"id": "com.webos.app.hdmi2", "params": "text"}`}, {"system.launcher/launch", `{"id": "nothing"}`},
		{"system.launcher/launch", `{"id": "com.limelight.webos"}`}, {"system.launcher/launch", `{"id": 5}`}, {"system.launcher/launch", `{"id": null}`},
		{"system.launcher/launch"}, {"system.launcher/close", `{"id": "netflix"}`}, {"system.launcher/close", `{"id": "com.webos.app.hdmi2"}`},
		{"system.launcher/close", `{"id": "nothing"}`}, {"system.launcher/close"}, {"system.launcher/open", `{"target": "https://example.org/"}`},
		{"system.launcher/open"}, {"system/getSystemInfo"}, {"api/getServiceList"}, {"com.webos.service.update/getCurrentSWInformation"},
		{"tv/getExternalInputList"}, {"tv/switchInput", `{"inputId": "HDMI_3"}`}, {"tv/switchInput", `{"inputId": "HDMI_5"}`},
		{"tv/switchInput"}, {"system.notifications/createToast", `{"message": "hello é <b>"}`}, {"system.notifications/createToast"},
		{"media.controls/play"}, {"media.controls/a/b"}, {"media.controls/"}, {"com.webos.service.ime/insertText", `{"text": "né", "replace": 0}`},
		{"com.webos.service.ime/insertText", `{"text": "t \"x\""}`}, {"com.webos.service.ime/registerRemoteKeyboard"},
		{"com.webos.service.ime/deleteCharacters", `{"count": 3}`}, {"com.webos.service.ime/deleteCharacters"},
		{"com.webos.service.ime/deleteCharacters", `{"count": -2}`}, {"com.webos.service.ime/deleteCharacters", `{"count": 90}`},
		{"com.webos.service.ime/insertText", `{"text": "new", "replace": true}`}, {"com.webos.service.ime/insertText"},
		{"com.webos.service.ime/insertText", `{"text": "aéé", "replace": true}`}, {"com.webos.service.ime/deleteCharacters", `{"count": 1}`},
		{"com.webos.service.ime/insertText", `{"replace": true}`}, {"com.webos.service.ime/sendEnterKey"}, {"nothing/here"}, {""},
	} {
		steps = append(steps, ask(1, r[0], r[1]), state)
	}
	tv.Check(t, "requests", steps)
}

// What SSAP messages can be besides a good request.
func TestParity_Messages(t *testing.T) {
	simtest.Turn(t)
	steps := then(paired,
		say(1, "not json"), say(1, ""), say(1, `{"id": 5}`), say(1, `{"id": [1, {"a": 2.0}], "type": "what"}`),
		say(1, `{"type": ["x"], "id": null}`), say(1, `{"type": "request"}`), say(1, `{"type": "request", "uri": "ssap://audio/getVolume"}`),
		say(1, `{"id": "x", "type": "request", "uri": "ssap://audio/getVolume", "payload": null}`),
		say(1, `{"id": "x", "type": "request", "uri": "ssap://audio/getVolume", "payload": ""}`),
		say(1, `{"id": 1, "type": "subscribe"}`), say(1, `{"id": 1, "type": "subscribe", "uri": "ssap://nothing/here"}`),
		say(1, `{"id": 1, "type": "subscribe", "uri": "luna://anything/getPowerState"}`),
		say(1, `{"id": 2, "type": "request", "uri": "ssap://audio/getVolume", "payload": [1]}`), // a payload it doesn't look at
		// twice, and only one is taken back
		say(1, `{"id": 1, "type": "subscribe", "uri": "ssap://audio/getVolume"}`), say(1, `{"id": "1", "type": "subscribe", "uri": "ssap://audio/getVolume"}`),
		ask(1, "audio/volumeUp", ""), say(1, `{"id": 1, "type": "unsubscribe"}`), ask(1, "audio/volumeUp", ""),
		say(1, `{"id": 9, "type": "unsubscribe"}`), say(1, `{"id": "1", "type": "unsubscribe"}`), ask(1, "audio/volumeUp", ""),
		// two clients with the same id: only the one's own goes
		open(2), say(2, strings.Replace(pair, `"pairingType"`, `"client-key": "{key:1}", "pairingType"`, 1)), subscribe(1, "audio/getVolume"),
		subscribe(2, "audio/getVolume"), say(2, `{"id": "s audio/getVolume", "type": "unsubscribe"}`), ask(1, "audio/volumeUp", ""),
		say(1, `{"id": "s audio/getVolume", "type": "unsubscribe"}`),
		// more than 4 MB: SSAP takes any size
		ask(1, "system.notifications/createToast", `{"message": "`+strings.Repeat("x", 100)+`"}`), state)
	// The ones it ends the connection over
	id := 10
	known := strings.Replace(pair, `"pairingType"`, `"client-key": "{key:1}", "pairingType"`, 1)
	for _, bad := range []string{`[]`, `5`, `"text"`, `null`, `{"type": "request", "uri": 5}`, `{"type": "request", "uri": null}`,
		`{"type": "request", "uri": ["x"]}`, `{"type": "subscribe", "uri": 5}`, `{"type": "request", "uri": "ssap://audio/setMute", "payload": [1]}`,
		`{"type": "request", "uri": "ssap://audio/setVolume", "payload": {"volume": "loud"}}`,
		`{"type": "request", "uri": "ssap://audio/setVolume", "payload": {"volume": null}}`,
		`{"type": "request", "uri": "ssap://audio/setVolume", "payload": {"volume": [1]}}`,
		`{"type": "request", "uri": "ssap://audio/setVolume", "payload": {"volume": 1e999}}`,
		`{"type": "request", "uri": "ssap://system.launcher/launch", "payload": {"id": ["x"]}}`,
		`{"type": "request", "uri": "ssap://tv/switchInput", "payload": {"inputId": {}}}`,
		`{"type": "request", "uri": "ssap://com.webos.service.ime/insertText", "payload": {"text": 5}}`,
		`{"type": "request", "uri": "ssap://com.webos.service.ime/deleteCharacters", "payload": {"count": "x"}}`} {
		steps = append(steps, open(id), say(id, known), say(id, bad), gone(id))
		id++
	}
	steps = append(steps, state)
	// frames, slow and cut short ones
	steps = append(steps, open(50), say(50, known), simtest.Step{Op: "slow", ID: 50, Text: `{"id": "r", "type": "request", "uri": "ssap://audio/volumeUp"}`},
		simtest.Step{Op: "part", ID: 50, Text: `{"id": "r", "type": "request"`},
		open(51), say(51, known), subscribe(51, "audio/getVolume"), simtest.Step{Op: "drop", ID: 51},
		open(52), simtest.Step{Op: "frames", ID: 52, Hex: "8b8000000000"}, gone(52), // no such frame
		open(53), simtest.Step{Op: "frames", ID: 53, Hex: "818200000000c328"}, gone(53), // not UTF-8
		open(54), say(54, known), simtest.Step{Op: "frames", ID: 54, Hex: "8282000000007b7d"}, ask(54, "audio/volumeUp", ""), // binary
		simtest.Step{Op: "raw", Port: wsPort, Text: "GET / HT"}, simtest.Step{Op: "raw", Port: dialPort, Text: "nonsense\r\n\r\n"}, state)
	tv.Check(t, "messages", steps)
}

func TestParity_Set(t *testing.T) {
	simtest.Turn(t)
	png := base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\nrest"))
	steps := then(paired, subscribeAll()...)
	for _, changes := range []string{
		`{}`, `[]`, `null`, `nonsense`, ``, `{"volume": 45, "muted": true}`, `{"text": "é"}`, `{"keyboard": true}`, `{"app": "netflix"}`,
		`{"app": "not.one.it.has"}`, `{"sound_output": "external_arc"}`, `{"inputs": {"HDMI_1": {"connected": true}, "HDMI_3": {"hdmiPlugIn": true}}}`,
		`{"inputs": {"HDMI_1": true}}`, `{"inputs": {}}`, `{"power": "nonsense"}`, `{"volume": 3, "power": 5}`,
		`{"power": "Screen Off"}`, `{"power": "on"}`, `{"power": "Active"}`, `{"power": "Active Standby"}`, `{"power": "on"}`,
		`{"stall_handshakes": -4}`, `{"dial_errors": 3, "dial_garbled": -1}`, `{"dial_errors": 0}`, `{"launch_delay": 1.5}`, `{"launch_delay": 0}`,
		`{"mute_delay": 2}`, `{"mute_delay": {"on": 0.25}}`, `{"mute_delay": {"on": 1, "up": 2}}`, `{"mute_delay": -1}`, `{"mute_delay": {"off": "x"}}`,
		`{"mute_delay": 0}`, `{"errors": {"ssap://b": "500 b", "ssap://a": "401 a"}}`, `{"errors": []}`, `{"errors": {"ssap://b": 5}}`, `{"errors": {}}`,
		`{"unanswered": ["ssap://b", "ssap://a", "ssap://b"]}`, `{"unanswered": "ssap://b"}`, `{"unanswered": [5]}`, `{"unanswered": []}`,
		`{"dial_reattach": false, "dial_screens": false, "standby_dial": false, "dial_stop_refused": true}`,
		`{"screenshot": [1, 2]}`, `{"screenshot": "not an image"}`, `{"screenshot": "bm90IGFuIGltYWdl"}`, `{"screenshot": 5}`,
		`{"screenshot": "` + png + `"}`, `{"screenshot": "` + png[:8] + `\n` + png[8:] + `"}`, `{"screenshot": [300, -5, 7]}`,
		`{"quick_start": true}`, `{"name": "A & B", "model": "<C>"}`, `{"clear": true, "launch_delay": 3}`, `{"forget": true}`, `{"forget": false, "clear": false}`,
	} {
		steps = append(steps, set(changes), state)
	}
	steps = append(steps, call("GET", controlPort, "/description.xml", ""), call("GET", controlPort, "/_sim/set", ""),
		call("POST", controlPort, "/_sim/state", ""), call("GET", controlPort, "/dmr.xml", ""), call("POST", controlPort, "/dmr/control/AVTransport", "x"))
	tv.Check(t, "set", steps)
}

func TestParity_Knobs(t *testing.T) {
	simtest.Turn(t)
	const volume, mute = "audio/getVolume", "audio/setMute"
	tv.Check(t, "knobs", then(then(paired, subscribeAll()...),
		// refused, and never answered; subscriptions are taken all the same
		set(`{"errors": {"ssap://audio/getVolume": "401 insufficient permissions", "ssap://nothing/here": "500 é"}, "unanswered": ["ssap://tv/switchInput", "ssap://audio/getVolume"]}`),
		ask(1, volume, ""), ask(1, "nothing/here", ""), ask(1, "tv/switchInput", `{"inputId": "HDMI_1"}`), subscribe(1, volume), state,
		set(`{"unanswered": []}`), ask(1, volume, ""), ask(1, "tv/switchInput", `{"inputId": "HDMI_1"}`), set(`{"errors": {}}`),
		// a mute that takes a while, and one that's dropped (or subscribers would hear of two). What
		// comes late is waited for, or it'd be told at another place on a slow machine
		set(`{"mute_delay": {"on": 0.5}}`), ask(1, mute, `{"mute": true}`), state, until(`"muted": true`), state, ask(1, mute, `{"mute": false}`), state,
		set(`{"mute_delay": 0.2}`), ask(1, mute, `{"mute": true}`), until(`"muted": true`), ask(1, mute, `{}`), until(`"muted": false`),
		set(`{"mute_delay": 0.8}`), ask(1, mute, `{"mute": true}`), set(`{"muted": false, "mute_delay": 1.2}`), ask(1, mute, `{"mute": true}`), until(`"muted": true`),
		set(`{"muted": false, "mute_delay": 0, "volume": 50}`),
		// an app that's slow to start, but not the second time
		set(`{"launch_delay": 0.5}`), ask(1, "system.launcher/launch", `{"id": "netflix"}`), state, until(`"app": "netflix"`), state,
		ask(1, "system.launcher/launch", `{"id": "com.webos.app.livetv"}`), ask(1, "system.launcher/launch", `{"id": "netflix"}`), state,
		ask(1, "com.webos.service.networkinput/getPointerInputSocket", ""),
		// handshakes left unanswered
		set(`{"stall_handshakes": 2}`), call("GET", wsPort, "/", ""), call("GET", wsPort, "/resources/{pointer:1}/netinput.pointer.sock", ""), state, open(3), say(3, pair),
	))
}

func TestParity_YouTube(t *testing.T) {
	simtest.Turn(t)
	const app, yt = "/apps/YouTube", `{"id": "youtube.leanback.v4"}`
	search := func(target string) simtest.Step {
		return ask(1, "system.launcher/launch", `{"id": "youtube.leanback.v4", "params": {"contentTarget": `+target+`}}`)
	}
	get, post, stop := call("GET", dialPort, app, ""), call("POST", dialPort, app, "pairingCode=x"), call("DELETE", dialPort, app+"/run", "")
	closeIt := ask(1, "system.launcher/close", yt)
	tv.Check(t, "youtube", then(then(paired, subscribeAll()...),
		// searches, from the second launch on
		search(`"https://www.youtube.com/tv?launch=search&q=first"`), state, search(`"https://www.youtube.com/tv?launch=search&q=two+w%C3%A9rds%26"`), state,
		search(`"https://www.youtube.com/tv?launch=search"`), state, search(`"https://www.youtube.com/tv?q=x"`), search(`"http://www.youtube.com/tv?launch=search&q=http"`), state,
		search(`"https://www.youtube.com/watch?launch=search&q=watch"`), state, search(`"https://example.org/tv?launch=search&q=other"`), state, search(`5`),
		search(`"https://www.youtube.com/tv?launch=search&launch=search&q=twice"`), state, search(`"https://www.youtube.com/tv?launch=&launch=search&q=&q=blank"`), state, search(`"HTTPS://www.youtube.com/tv?q=a&launch=search&q=b#x"`), state,
		ask(1, "system.launcher/launch", `{"id": "youtube.leanback.v4", "params": ["x"]}`), closeIt, state,
		// DIAL: started by it, so SSAP may not close it
		get, post, get, post, get, state, closeIt, stop, get, stop, state,
		// started over SSAP, and taken over
		ask(1, "system.launcher/launch", yt), get, closeIt, ask(1, "system.launcher/launch", yt), post, get, closeIt, stop,
		// not taken over; then no screen at all
		set(`{"dial_reattach": false}`), ask(1, "system.launcher/launch", yt), post, get, post, get, stop, post, get, stop,
		set(`{"dial_reattach": true, "dial_screens": false}`), post, get, set(`{"dial_screens": true, "dial_stop_refused": true}`), stop, get, set(`{"dial_stop_refused": false}`), stop,
		// stumbling
		set(`{"dial_errors": 2, "dial_garbled": 1}`), get, get, post, get, state,
		simtest.Step{Op: "raw", Port: dialPort, Text: "GET /apps/YouTube HTTP/1.1\r\nHost: tv\r\nConnection: close\r\n\r\n"},
		// the rest of it
		call("GET", dialPort, "/apps/Netflix", ""), call("POST", dialPort, "/apps/Netflix", ""), call("DELETE", dialPort, "/apps/Netflix/run", ""),
		call("DELETE", dialPort, app, ""), call("GET", dialPort, app+"/run", ""), call("GET", dialPort, "/", ""),
		// standby, where DIAL may be silent
		set(`{"power": "Active Standby"}`), get, set(`{"standby_dial": false}`), get, post, stop, ask(1, "audio/getVolume", ""), set(`{"power": "on"}`), get, state,
	))
}

func TestParity_Screenshots(t *testing.T) {
	simtest.Turn(t)
	shot := func(n int) simtest.Step {
		return call("GET", wsPort, fmt.Sprintf("/resources/{shot:%d}/capture.jpg", n), "")
	}
	take := ask(1, "tv/executeOneShot", "")
	steps := then(paired, take, shot(1), set(`{"screenshot": [200, 30, 30]}`), take, shot(2), shot(1), state)
	for i, rgb := range []string{"0, 0, 0", "255, 255, 255", "255, 0, 0", "0, 255, 0", "0, 0, 255", "1, 2, 3", "127, 128, 129", "254, 1, 77"} {
		steps = append(steps, set(`{"screenshot": [`+rgb+`]}`), take, shot(i+3))
	}
	png := base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\nnot much of one"))
	steps = append(steps, shot(1), set(`{"screenshot": "`+png+`"}`), take, shot(11), shot(1), shot(2), // the last ten
		call("HEAD", wsPort, "/resources/{shot:11}/capture.jpg", ""), call("GET", wsPort, "/resources/nonsense/capture.jpg", ""),
		call("POST", wsPort, "/resources/{shot:11}/capture.jpg", ""), simtest.Step{Op: "http", Method: "GET", Port: wssPort, Path: "/resources/{shot:11}/capture.jpg"}, state)
	tv.Check(t, "screenshots", steps)
}

func TestParity_PointerAndPower(t *testing.T) {
	simtest.Turn(t)
	pointer := func(id int) simtest.Step {
		return simtest.Step{Op: "open", ID: id, Port: wsPort, Path: "/resources/{pointer:1}/netinput.pointer.sock"}
	}
	steps := then(paired, subscribeAll()...)
	steps = append(steps, ask(1, "com.webos.service.networkinput/getPointerInputSocket", ""), pointer(3))
	for _, msg := range []string{"type:button\nname:UP\n\n", "type:button\nname:VOLUMEUP\n\n", "type:button\nname:VOLUMEDOWN\n\n", "type:button\nname:MUTE\n\n", "type:button\nname:MUTE\n\n",
		"type:button\nname:HOME\n\n", "type:button\n\n", "type:move\ndx:3\ndy:-4\ndown:0\n\n", "type:click\n\n", "type:scroll\ndx:0\ndy:5\n\n",
		"", "nonsense", "name:UP", "type:button\r\nname:UP", "type:move\ndx:1\ndx:2\nodd:a:b"} {
		steps = append(steps, say(3, msg))
	}
	const off = "system/turnOff"
	steps = append(steps, state, simtest.Step{Op: "frames", ID: 3, Hex: "81ff0000000000800000" + "00000000"}, gone(3), // 8 MB: too big here
		// Quick Start+: still there
		set(`{"quick_start": true}`), ask(1, off, ""), state, ask(1, "com.webos.service.tvpower/power/getPowerState", ""), set(`{"power": "on"}`), state,
		// off: nothing answers but what's for tests
		set(`{"quick_start": false}`), pointer(4), ask(1, off, ""), gone(1), gone(2), gone(4), state, call("GET", wsPort, "/", ""),
		call("GET", dialPort, "/apps/YouTube", ""), call("GET", controlPort, "/description.xml", ""), set(`{"power": "off"}`),
		simtest.Step{Op: "udp", Text: "M-SEARCH * HTTP/1.1\r\nST: ssdp:all\r\n\r\n"},
		// on again, and it remembers who it knew
		set(`{"power": "Screen Off"}`), open(5), say(5, strings.Replace(pair, `"pairingType"`, `"client-key": "{key:1}", "pairingType"`, 1)),
		ask(5, "com.webos.service.tvpower/power/getPowerState", ""), pointer(6), say(6, "type:button\nname:OK\n\n"),
		set(`{"power": "off"}`), gone(5), gone(6), set(`{"power": "on"}`), call("GET", dialPort, "/apps/YouTube", ""),
		simtest.Step{Op: "udp", Text: "M-SEARCH * HTTP/1.1\r\nST: ssdp:all\r\n\r\n"}, state)
	tv.Check(t, "power", steps)
}

func TestParity_DevModeAndSSDP(t *testing.T) {
	simtest.Turn(t)
	search := func(st string) simtest.Step {
		return simtest.Step{Op: "udp", Text: "M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\nMX: 1\r\nST: " + st + "\r\n\r\n"}
	}
	check, reset := "/secure/CheckDevModeSession.dev", "/secure/ResetDevModeSession.dev"
	tv.Check(t, "devmode", []simtest.Step{
		state, call("GET", controlPort, check, ""), call("GET", controlPort, check+"?sessionToken=abc", ""), set(`{"devmode_token": "a b+c"}`),
		call("GET", controlPort, check+"?sessionToken=a%20b%2Bc", ""), call("GET", controlPort, reset+"?sessionToken=a+b%2Bc", ""),
		call("GET", controlPort, check+"?sessionToken=wrong", ""), state, set(`{"devmode_echo": true}`), call("GET", controlPort, reset+"?sessionToken=wr%20ong&x=1", ""),
		call("POST", controlPort, check, ""), state, set(`{"clear": true}`), call("GET", controlPort, check+"?sessionToken=wrong", ""),
		search(secondScreen), search("ssdp:all"), search("upnp:rootdevice"), search(simkit.AVTransport), search("urn:nothing"),
		{Op: "udp", Text: "NOTIFY * HTTP/1.1\r\n\r\n"}, call("GET", controlPort, "/description.xml", ""),
	})
}

func TestParity_DLNA(t *testing.T) {
	simtest.Turn(t)
	closedMedia := simtest.CloseOnAccept(t)
	do := func(service, action, args string) simtest.Step {
		urn := "urn:schemas-upnp-org:service:" + service + ":1"
		return simtest.Step{Op: "http", Method: "POST", Port: controlPort, Path: "/dmr/control/" + service,
			Headers: map[string]string{"SOAPAction": `"` + urn + "#" + action + `"`},
			Body:    `<u:` + action + ` xmlns:u="` + urn + `"><InstanceID>0</InstanceID>` + args + `</u:` + action + `>`}
	}
	av := func(action, args string) simtest.Step { return do("AVTransport", action, args) }
	rc := func(action, args string) simtest.Step { return do("RenderingControl", action, args) }
	load := func(link, meta string) simtest.Step {
		return av("SetAVTransportURI", "<CurrentURI>"+link+"</CurrentURI><CurrentURIMetaData>"+meta+"</CurrentURIMetaData>")
	}
	search := func(st string) simtest.Step {
		return simtest.Step{Op: "udp", Text: "M-SEARCH * HTTP/1.1\r\nST: " + st + "\r\n\r\n"}
	}
	steps := then(paired, subscribeAll()...)
	steps = append(steps, call("GET", controlPort, "/dmr.xml", ""), call("GET", controlPort, "/description.xml", ""),
		search("ssdp:all"), search(simkit.AVTransport), search(simkit.RenderingControl),
		av("GetTransportInfo", ""), av("GetMediaInfo", ""), av("Play", ""), av("Pause", ""), av("Stop", ""), av("Seek", "<Unit>REL_TIME</Unit><Target>0:00:05</Target>"),
		load("http://{media}/video.mp4?a=1&amp;b=2", "&lt;res duration=&quot;1:02:03.000&quot;&gt;x&lt;/res&gt;"), av("GetMediaInfo", ""), av("GetPositionInfo", ""),
		av("Play", "<Speed>1</Speed>"), until(`"fetches": \[200\]`), av("GetTransportInfo", ""), av("Pause", ""),
		av("Seek", "<Unit>REL_TIME</Unit><Target>0:10:00</Target>"), av("GetPositionInfo", ""), av("Play", ""), av("Pause", ""),
		av("Seek", "<Unit>REL_TIME</Unit><Target>9:00:00</Target>"), av("GetPositionInfo", ""), av("Seek", "<Unit>TRACK_NR</Unit><Target>1</Target>"),
		av("Seek", "<Unit>REL_TIME</Unit><Target>soon</Target>"), state, av("Stop", ""), state,
		load("http://{media}/missing", ""), av("Play", ""), until(`"fetches": \[200, 404\]`), av("Stop", ""),
		load("http://"+closedMedia+"/none", ""), av("Play", ""), until(`"fetches": \[200, 404, 0\]`), av("Stop", ""),
		load("https://{media}/video.mp4", ""), av("Play", ""), until(`"fetches": \[200, 404, 0, 0\]`), state,
		rc("GetVolume", ""), rc("SetVolume", "<Channel>Master</Channel><DesiredVolume>33</DesiredVolume>"), rc("SetVolume", "<DesiredVolume>loud</DesiredVolume>"),
		rc("SetVolume", "<DesiredVolume>99999999999999999999999</DesiredVolume>"), rc("GetVolume", ""), rc("SetVolume", ""),
		rc("SetRelativeVolume", "<Adjustment>-40</Adjustment>"), rc("SetRelativeVolume", "<Adjustment>+3</Adjustment>"), rc("SetRelativeVolume", "<Adjustment>3.5</Adjustment>"),
		rc("SetRelativeVolume", "<Adjustment>-99999999999999999999999</Adjustment>"), rc("GetMute", ""), rc("SetMute", "<DesiredMute>true</DesiredMute>"), rc("GetMute", ""),
		rc("SetMute", "<DesiredMute>0</DesiredMute>"), rc("SetMute", "<DesiredMute>yes</DesiredMute>"), rc("Play", ""), av("GetVolume", ""), av("Nonsense", ""),
		do("ConnectionManager", "GetProtocolInfo", ""), call("GET", controlPort, "/dmr/control/AVTransport", ""), call("POST", controlPort, "/dmr/control/AVTransport", ""), state,
		set(`{"clear": true}`), state, av("GetMediaInfo", ""), set(`{"power": "off"}`), call("GET", controlPort, "/dmr.xml", ""), av("GetMediaInfo", ""),
		set(`{"power": "on"}`), av("GetMediaInfo", ""), state)
	withDLNA(closedMedia).Check(t, "dlna", steps)
}
