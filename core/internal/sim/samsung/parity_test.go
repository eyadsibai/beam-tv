//go:build linux || darwin

package samsung

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/sim/simkit"
	"github.com/eyadsibai/beam-tv/core/internal/sim/simtest"
)

// This simulator answers as the Python one did (formerly tests/sim/samsungtv_sim.py): testdata has what
// that said to the same traffic. Beyond what simtest leaves out, the two differ in this:
//
//   - /_sim/set refuses a name it doesn't know, a power that's neither "on" nor "standby", and
//     a value of the wrong type. The Python one passed over the first two, and kept the third.
//   - A request that isn't HTTP gets package http's 400, not aiohttp's. aiohttp also offered
//     WebSocket compression and refused a body over 1 MB; Beam uses neither.
//   - An appId that isn't a string leaves no app on screen; the Python one put it there as it
//     was. A key that isn't one ends the connection in both, but the Python one noted it first.
//   - A WebSocket frame without a mask gets a close 1002, as the protocol has it; aiohttp took it.
//     So does a message begun inside another; aiohttp joined the two until 3.14.5.
//   - A client still at the prompt when standby begins isn't paired, and isn't counted as one.
//   - JSON that only Python reads (NaN, half a surrogate pair) isn't read.
//   - Standby ends every connection at once. The Python one waited for each client to answer,
//     up to 10 s, before it went on to the next.
//   - A WebSocket frame that says it's 2^63 bytes or more gets a close 1009, as any other that's
//     too big. aiohttp's count overflowed, and it said 1000.
//   - A video's link with no address in it is a fetch that failed. The Python one's thread died
//     of it, so the fetch was never over.
//   - An address past this machine is refused, but for tv-emulator's 192.0.2.0/24 with Join or WOL.
//
// And what it does as the Python one did, though a real TV may not:
//
//   - ed.apps.launch answers 200 and shows the app, whether the TV has it or not.
//   - A key it was never told of is noted, and nothing more.
//   - text that isn't base64, and params that aren't an object, end the connection with no close.
//   - A video's link is fetched over plain HTTP, even an https one.
var tv = simtest.TV{
	Start:   func() (simtest.Sim, error) { return Start(Options{PromptTime: 20 * time.Millisecond}) },
	TLS:     wssPort,
	Control: dlnaPort,
	Reset:   `{"clear": true, "pairing": "accept", "power": "on", "volume": 15, "muted": false, "app": "", "list_apps": true, "issue_token": true, "next_token": "", "garbled": null, "silent": [], "eden_update": true, "noise": false, "apps": null, "refuse": false, "refusal": "", "reason": "", "fault": ""}`,
	Names:   func(host string) [][2]string { return [][2]string{{simkit.UUID("samsung-" + host), "UUID"}} },
	Random: map[string]*regexp.Regexp{
		"token": regexp.MustCompile(`"token": "([^"]+)"`),
		"id":    regexp.MustCompile(`"id": "([0-9a-f]{16})"`),
	},
}

// The traffic of the whole Python contract suite (tests/contract/test_beam_samsung.py, now
// core/internal/contract/samsung), as the TV got it, less the tests whose traffic was the same as another's.
func TestParity_ContractSuite(t *testing.T) {
	simtest.Turn(t)
	tv.Check(t, "recorded", simtest.Load(t, "testdata/recorded.jsonl"))
}

const (
	remote = "/api/v2/channels/samsung.remote.control"
	beam   = "?name=QmVhbQ=="
)

func set(changes string) simtest.Step {
	return simtest.Step{Op: "http", Method: "POST", Port: dlnaPort, Path: "/_sim/set", Body: changes}
}

var state = simtest.Step{Op: "http", Method: "GET", Port: dlnaPort, Path: "/_sim/state"}

func get(port int, path string) simtest.Step {
	return simtest.Step{Op: "http", Method: "GET", Port: port, Path: path}
}

func do(method string, port int, path string) simtest.Step {
	return simtest.Step{Op: "http", Method: method, Port: port, Path: path}
}

func soap(service, action, args string) simtest.Step {
	return simtest.Step{Op: "http", Method: "POST", Port: dlnaPort, Path: "/upnp/control/" + service + "1", Body: "<u>" + args + "</u>",
		Headers: map[string]string{"SOAPAction": `"urn:schemas-upnp-org:service:` + service + `:1#` + action + `"`}}
}

func open(id int, path string) simtest.Step {
	return simtest.Step{Op: "open", ID: id, Port: wssPort, Path: path}
}

func send(id int, texts ...string) (steps []simtest.Step) {
	for _, text := range texts {
		steps = append(steps, simtest.Step{Op: "send", ID: id, Text: text})
	}
	return steps
}

func key(k string) string {
	return `{"method": "ms.remote.control", "params": {"Cmd": "Click", "DataOfCmd": "` + k + `", "Option": "false", "TypeOfRemote": "SendRemoteKey"}}`
}

func emit(event, data string) string {
	return `{"method": "ms.channel.emit", "params": {"event": "` + event + `", "to": "host"` + data + `}}`
}

func TestParity_REST(t *testing.T) {
	simtest.Turn(t)
	apps := "/api/v2/applications/"
	steps := []simtest.Step{{Op: "again", Port: dlnaPort, Path: "/dmr"}, {Op: "again", Port: dlnaPort, Path: "/_sim/state"}}
	for _, port := range []int{wsPort, wssPort} {
		steps = append(steps, simtest.Step{Op: "again", Port: port, Path: "/api/v2/"}, get(port, "/api/v2/"), do("HEAD", port, "/api/v2/"), do("POST", port, "/api/v2/"), get(port, "/api/v2"),
			get(port, "/api/v2/?x=1"), get(port, "/"), get(port, "/api/v2/channels/other"), do("DELETE", port, "/api/v2/channels/other"),
			get(port, apps+"3201907018807"), do("POST", port, apps+"3201907018807"), get(port, apps+"3201907018807"),
			do("DELETE", port, apps+"111299001912"), get(port, apps+"3201907018807"), do("PUT", port, apps+"3201907018807"),
			do("HEAD", port, apps+"3201907018807"), do("DELETE", port, apps+"3201907018807"), get(port, apps+"3201907018807"),
			get(port, apps+"no.such"), do("POST", port, apps+"no.such"), do("DELETE", port, apps+"no.such"), get(port, apps),
			get(port, apps+"org%2Etizen%2Ebrowser"), get(port, apps+"a%2Fb"), get(port, apps+"caf%C3%A9"), get(port, apps+"a/b"))
	}
	steps = append(steps, state, set(`{"garbled": "text"}`), get(wsPort, "/api/v2/"), set(`{"garbled": "no_device"}`), get(wsPort, "/api/v2/"),
		set(`{"garbled": null, "apps": [["a.b", null, 2], ["c", "Café 📺", 4]]}`), get(wsPort, apps+"a.b"), get(wsPort, apps+"c"),
		get(wsPort, apps+"111299001912"), set(`{"apps": null}`), get(wsPort, apps+"111299001912"),
		set(`{"power": "standby"}`), get(wsPort, "/api/v2/"), get(wsPort, apps+"111299001912"), do("POST", wssPort, apps+"111299001912"),
		get(wsPort, remote), get(dlnaPort, "/dmr"), soap("RenderingControl", "GetVolume", ""), soap("AVTransport", "Stop", ""),
		get(dlnaPort, "/nothing"), state, set(`{"power": "on"}`), get(dlnaPort, "/dmr"), do("HEAD", dlnaPort, "/dmr"), do("POST", dlnaPort, "/dmr"),
		do("POST", dlnaPort, "/_sim/state"), get(dlnaPort, "/_sim/set"), state)
	tv.Check(t, "rest", steps)
}

func TestParity_Set(t *testing.T) {
	simtest.Turn(t)
	steps := []simtest.Step{state}
	for _, changes := range []string{
		`{}`, ``, `nonsense`, `[]`, `"on"`, `5`, `null`, `{"a": 1} {}`,
		`{"volume": 3, "pairing": "later"}`, `{"volume": 3, "list_apps": "no"}`, `{"volume": 3, "garbled": "x"}`,
		`{"volume": 3, "silent": ["ws", "dlna"]}`, `{"volume": 3, "silent": "ws"}`,
		`{"volume": 7, "muted": true, "app": "org.tizen.browser", "pairing": "deny", "list_apps": "error", "issue_token": false}`,
		`{"silent": ["rest", "ws"], "eden_update": false, "noise": true, "garbled": "text"}`,
		`{"silent": [], "eden_update": true, "noise": false, "garbled": null, "pairing": "timeout"}`,
		`{"volume": 0, "muted": false, "app": "", "pairing": "accept", "list_apps": false, "issue_token": true}`,
		`{"power": "standby", "refuse": true}`, `{"power": "on", "clear": true, "forget": true, "refuse": false}`,
		`{"clear": false, "forget": false, "list_apps": true}`,
	} {
		steps = append(steps, set(changes), state)
	}
	tv.Check(t, "set", steps)
}

func TestParity_Remote(t *testing.T) {
	simtest.Turn(t)
	steps := append([]simtest.Step{open(1, remote+beam), {Op: "open", ID: 2, Port: wsPort, Path: remote + beam + "&token={token:1}"}},
		send(2, key("KEY_UP"), key("KEY_VOLUP"), key("KEY_VOLDOWN"), key("KEY_VOLDOWN"), key("KEY_MUTE"), key("KEY_HDMI"), key("KEY_HDMI3"),
			key("KEY_HDMI33"), key("KEY_NONSENSE"), key(""), key(`café`),
			`{"method": "ms.remote.control", "params": {"Cmd": "Press", "DataOfCmd": "KEY_LEFT", "TypeOfRemote": "SendRemoteKey"}}`,
			`{"method": "ms.remote.control", "params": {"Cmd": "Release", "DataOfCmd": "KEY_LEFT", "TypeOfRemote": "SendRemoteKey"}}`,
			`{"method": "ms.remote.control", "params": {"Cmd": "Click", "TypeOfRemote": "SendRemoteKey"}}`,
			`{"method": "ms.remote.control", "params": {"Cmd": "aMOpbGxvIPCfk7o=", "TypeOfRemote": "SendInputString", "DataOfCmd": "base64"}}`,
			`{"method": "ms.remote.control", "params": {"Cmd": "/+DigpP/", "TypeOfRemote": "SendInputString"}}`,
			`{"method": "ms.remote.control", "params": {"TypeOfRemote": "SendInputString"}}`,
			`{"method": "ms.remote.control", "params": {"TypeOfRemote": "ProcessMouseDevice"}}`,
			`{"method": "ms.remote.control", "params": null}`, `{"method": "ms.remote.control"}`,
		)...)
	steps = append(steps, state)
	steps = append(steps, send(2,
		`not json`, ``, `[]`, `"method"`, `5`, `{}`, `{"method": null}`, `{"method": 5}`, `{"method": ["x", {"a": 1.50}]}`, `{"method": "ms.other"}`,
		`{"method": "ms.channel.emit"}`, emit("ed.other", ""), emit("ed.installedApp.get", ""),
		emit("ed.apps.launch", `, "data": {"appId": "111299001912", "action_type": "DEEP_LINK", "metaTag": "v=x"}`),
		emit("ed.apps.launch", `, "data": {"metaTag": "", "appId": "no.such"}`), emit("ed.apps.launch", ""), emit("ed.apps.launch", `, "data": []`),
		key("KEY_HOME"))...)
	steps = append(steps, state, set(`{"list_apps": "error"}`))
	steps = append(steps, send(2, emit("ed.installedApp.get", ""))...)
	steps = append(steps, set(`{"list_apps": false}`))
	steps = append(steps, send(2, emit("ed.installedApp.get", ""))...)
	steps = append(steps, set(`{"list_apps": true, "noise": true, "apps": [["a", null, 2], ["b", "é", 4]]}`))
	steps = append(steps, send(1, emit("ed.installedApp.get", ""))...)
	steps = append(steps, set(`{"apps": []}`))
	steps = append(steps, send(1, emit("ed.installedApp.get", ""))...)
	// what broke the Python simulator's handler, a client each: the connection goes, the TV stays
	for i, bad := range []string{
		`{"method": "ms.remote.control", "params": {"Cmd": "abc", "TypeOfRemote": "SendInputString"}}`,
		`{"method": "ms.remote.control", "params": {"Cmd": 5, "TypeOfRemote": "SendInputString"}}`,
		`{"method": "ms.remote.control", "params": [1]}`, `{"method": "ms.channel.emit", "params": "x"}`,
		emit("ed.apps.launch", `, "data": "x"`),
	} {
		steps = append(steps, set(`{"noise": false}`), open(10+i, remote+beam+"&token={token:1}"))
		steps = append(steps, send(10+i, bad)...)
	}
	steps = append(steps, open(20, remote+beam+"&token={token:1}"))
	steps = append(steps, send(20, key("KEY_POWER"))...)
	steps = append(steps, simtest.Step{Op: "gone", ID: 20}, simtest.Step{Op: "gone", ID: 1}, simtest.Step{Op: "gone", ID: 2}, state, open(21, remote+beam+"&token={token:1}"), set(`{"power": "on"}`),
		open(22, remote+beam+"&token={token:1}"), simtest.Step{Op: "drop", ID: 22})
	tv.Check(t, "remote", steps)
}

func TestParity_Pairing(t *testing.T) {
	simtest.Turn(t)
	tv.Check(t, "pairing", []simtest.Step{
		open(1, remote+beam), state,
		open(2, remote+beam+"&token={token:1}"), open(3, remote+beam+"&token=99999999"), open(4, remote+beam+"&token="),
		set(`{"pairing": "deny"}`), open(5, remote+beam), open(6, remote+beam+"&token=99999999"), open(7, remote+beam+"&token={token:1}"), state,
		set(`{"pairing": "timeout"}`), open(8, remote+beam), state,
		set(`{"pairing": "accept", "forget": true}`), open(9, remote+beam+"&token={token:1}"),
		set(`{"next_token": "12345678"}`), open(10, remote+beam), open(11, remote+beam), open(12, remote+beam+"&token=12345678"), state,
		// a TV that issues no token knows a client by its name
		set(`{"issue_token": false, "clear": true}`), open(13, remote+beam), open(14, remote+beam), open(15, remote+"?name=T3RoZXI="), state,
		set(`{"pairing": "deny"}`), open(16, remote+beam), open(17, remote+"?name=VGhpcmQ="),
		set(`{"pairing": "accept", "issue_token": true}`), open(34, remote+beam), // which no token makes a new client
		set(`{"pairing": "deny", "issue_token": false, "forget": true}`), open(18, remote+beam),
		// names
		set(`{"pairing": "accept", "issue_token": true, "clear": true, "eden_update": false}`),
		open(19, remote), open(20, remote+"?name="), open(21, remote+"?name=abc"), open(22, remote+"?name=QmVhbQ"), open(23, remote+"?name=caf%C3%A9"),
		open(24, remote+"?name=8J%2BTug%3D%3D"), open(25, remote+"?name=Qm+Vh%20bQ=="), open(26, remote+"?name=QmVhbQ==&name=WA=="),
		open(27, remote+"?name=Qg==Qg=="), open(28, remote+"?name=/w=="), open(29, remote+"?name=="), state,
		// what a TV says instead
		set(`{"refusal": {"event": "ms.channel.unauthorized", "n": 1.0, "data": {"token": [null, true, "é"]}}}`), open(30, remote+beam),
		set(`{"refusal": {}}`), open(31, remote+beam), set(`{"refusal": ""}`),
		set(`{"reason": "No token 12345678 here"}`), open(32, remote+beam), get(wsPort, remote), set(`{"reason": ""}`),
		// and a TV that says nothing
		set(`{"silent": ["ws"]}`), open(33, remote+beam), {Op: "send", ID: 33, Text: key("KEY_UP")}, set(`{"silent": []}`),
		{Op: "send", ID: 33, Text: key("KEY_UP")}, state,
		// standby ends the ones still open
		set(`{"power": "standby"}`), {Op: "gone", ID: 33}, {Op: "gone", ID: 19}, state,
	})
}

func TestParity_Frames(t *testing.T) {
	simtest.Turn(t)
	// with a mask of nothing and a real one, in pieces with a ping between, then every way to get it wrong
	const z = "00000000" // the mask
	text := func(s string) string { return fmt.Sprintf("%02x%s%x", 0x80|len(s), z, s) }
	up := key("KEY_UP")
	half := len(up) / 2
	big := "81fe" + fmt.Sprintf("%04x", 300) + "00000000" + fmt.Sprintf("%x", `{"method": "`+strings.Repeat("m", 286)+`"}`)
	steps := []simtest.Step{open(1, remote+beam)}
	for i, frames := range []string{
		"81" + text(`{"method": "a"}`), "818f01020304" + "7a206e61756a6b6023382460222f79", big,
		"01" + text(up[:half]) + "89" + text("hi") + "80" + text(up[half:]), "01" + text(up[:half]) + "00" + text("") + "80" + text(up[half:]),
		"82" + text("binary"), "8a" + text(""), "89" + text(""), "81" + text(""), "01" + text("") + "00" + text("") + "80" + text(""),
		"c1" + text("x"), "a1" + text("x"), "91" + text("x"), "83" + text("x"), "8b" + text("x"), "09" + text("x"), "89fe0080" + z, "80" + text("x"),
		"01" + text("x") + "81" + text("y"), "81" + text("\xc3("), "81" + text("\xed\xa0\x80"), "81" + text("") + "81" + text("\xffA"),
		"88" + text(""), "88" + text("\x03"), "88" + text("\x00\x00"), "88" + text("\x03\xe9"), "88" + text("\x03\xec"), "88" + text("\x0b\xb8"),
		"88" + text("\x03\xe8\xc3(a"), "88" + text("\x03\xe8hi"), "88" + text("\x03\xee"),
		"81ff0000000000400000" + z, "81ff0000000100000000" + z, "01" + text("x") + "80ff00000000003fffff" + z,
	} {
		id := 2 + i
		steps = append(steps, open(id, remote+beam+"&token={token:1}"), simtest.Step{Op: "frames", ID: id, Hex: frames})
	}
	steps = append(steps, state)
	// handshakes
	for i, h := range []map[string]string{
		{"Upgrade": ""}, {"Upgrade": "h2c"}, {"Upgrade": "WebSocket"}, {"Connection": ""}, {"Connection": "close"}, {"Connection": "keep-alive, Upgrade"},
		{"Sec-WebSocket-Version": ""}, {"Sec-WebSocket-Version": "12"}, {"Sec-WebSocket-Version": "8"}, {"Sec-WebSocket-Key": ""},
		{"Sec-WebSocket-Key": "short"}, {"Sec-WebSocket-Key": "c2hvcnQ="}, {"Sec-WebSocket-Protocol": "chat"},
	} {
		steps = append(steps, simtest.Step{Op: "open", ID: 100 + i, Port: wsPort, Path: remote + beam + "&token={token:1}", Headers: h})
	}
	// slow ones, and ones that go in the middle of something
	half = len(key("KEY_DOWN")) / 2
	steps = append(steps, open(200, remote+beam+"&token={token:1}"), simtest.Step{Op: "slow", ID: 200, Text: key("KEY_DOWN")},
		open(201, remote+beam+"&token={token:1}"), simtest.Step{Op: "part", ID: 201, Text: key("KEY_DOWN")[:half]},
		simtest.Step{Op: "raw", Port: wsPort, Text: "GET /api/v2/ HT"}, simtest.Step{Op: "raw", Port: wsPort, Text: "GET " + remote + " HTTP/1.1\r\nUpgrade: webs"},
		simtest.Step{Op: "raw", Port: wsPort, Text: "nonsense\r\n\r\n"}, simtest.Step{Op: "raw", Port: dlnaPort, Text: "\x16\x03\x01\x00\r\n\r\n"},
		simtest.Step{Op: "raw", Port: wsPort, Text: "GET /api/v2/ HTTP/1.1\r\nHost: tv\r\nConnection: close\r\n\r\n"},
		open(202, remote+beam+"&token={token:1}"))
	tv.Check(t, "frames", append(steps, state))
}

func TestParity_DLNA(t *testing.T) {
	simtest.Turn(t)
	closedMedia := simtest.CloseOnAccept(t)
	var steps []simtest.Step
	rc := func(action, args string) { steps = append(steps, soap("RenderingControl", action, args)) }
	rc("GetVolume", "")
	for _, v := range []string{"0", "42", "100", "101", "0007", "99999999999999999999999", "-1", "", "x", "4.2", " 5"} {
		rc("SetVolume", "<DesiredVolume>"+v+"</DesiredVolume>")
		rc("GetVolume", "")
	}
	rc("SetVolume", "")
	rc("GetMute", "")
	for _, v := range []string{"1", "0", "true", "false", "True", "2", ""} {
		rc("SetMute", "<Channel>Master</Channel><DesiredMute>"+v+"</DesiredMute>")
		rc("GetMute", "")
	}
	rc("Other", "")
	rc("", "")
	steps = append(steps, simtest.Step{Op: "http", Method: "POST", Port: dlnaPort, Path: "/upnp/control/RenderingControl1"},
		set(`{"fault": "no <token> & \"12345678\""}`))
	rc("GetVolume", "")
	rc("Other", "")
	steps = append(steps, set(`{"fault": ""}`), do("POST", dlnaPort, "/upnp/control/ConnectionManager1"))

	av := func(action, args string) { steps = append(steps, soap("AVTransport", action, args)) }
	info := func() { av("GetTransportInfo", ""); av("GetPositionInfo", ""); av("GetMediaInfo", "") }
	load := func(uri, duration string) {
		av("SetAVTransportURI", "<CurrentURI>"+uri+`</CurrentURI><CurrentURIMetaData>&lt;res duration="`+duration+`"&gt;x&lt;/res&gt;</CurrentURIMetaData>`)
	}
	info()
	for _, action := range []string{"Play", "Pause", "Stop", "Seek", "Next", ""} {
		av(action, "<Unit>REL_TIME</Unit><Target>0:00:01</Target>")
	}
	load("http://{media}/video.mp4?a=1&amp;amp;b=&lt;2&gt;", "1:02:03.500")
	info()
	av("Seek", "<Unit>REL_TIME</Unit><Target>0:10:00</Target>")
	av("Play", "<Speed>1</Speed>")
	// fetched waits for n fetches, all over. A fetch is listed some time after its Play (the
	// Python one's thread does it), so "none is under way" may be too early.
	fetched := func(n int) {
		steps = append(steps, simtest.Step{Op: "until", Text: fmt.Sprintf(`"fetches": \[(\{[^}]*"done": true\}(, )?){%d}\]`, n)})
	}
	fetched(1)
	steps = append(steps, state)
	av("Play", "")
	fetched(2)
	av("Pause", "")
	for _, target := range []string{"0:10:00", "9:00:00", "0:00:05.250", "00:01", "x", "0:1:00"} {
		av("Seek", "<Unit>REL_TIME</Unit><Target>"+target+"</Target>")
		av("GetPositionInfo", "")
	}
	av("Seek", "<Unit>TRACK_NR</Unit><Target>1</Target>")
	info()
	av("Play", "") // goes on: no fetch
	av("GetTransportInfo", "")
	av("Stop", "")
	info()
	steps = append(steps, state, set(`{"clear": true}`), state)
	for _, uri := range []string{"http://{media}/missing?q=a%20b", "https://{media}/video.mp4", "http://" + closedMedia + "/x"} {
		load(uri, "")
		av("Play", "")
		fetched(1)
		steps = append(steps, state, set(`{"clear": true}`))
	}
	steps = append(steps, set(`{"refuse": true}`))
	load("http://{media}/video.mp4", "0:00:10")
	info()
	steps = append(steps, set(`{"refuse": false}`))
	av("SetAVTransportURI", "<CurrentURI>a\nb</CurrentURI>")
	info()
	replay := tv
	replay.Names = func(host string) [][2]string {
		return append(tv.Names(host), [2]string{closedMedia, "HOST:1"})
	}
	replay.Check(t, "dlna", steps)
}

func TestParity_SSDP(t *testing.T) {
	simtest.Turn(t)
	search := func(st string) simtest.Step {
		return simtest.Step{Op: "udp", Text: "M-SEARCH * HTTP/1.1\r\n" + st + "\r\n\r\n"}
	}
	tv.Check(t, "ssdp", []simtest.Step{
		search("ST: ssdp:all"), search("ST: upnp:rootdevice"), search("st:urn:samsung.com:device:RemoteControlReceiver:1"),
		search("MX: 1\r\nsT:   " + simkit.AVTransport), search("ST: urn:schemas-upnp-org:service:AVTransport:2"), search("X-ST: ssdp:all"), search(""),
		{Op: "udp", Text: "NOTIFY * HTTP/1.1\r\nST: ssdp:all\r\n\r\n"}, {Op: "udp", Text: "\xff\xfeM-SEARCH *\r\nST: ssdp:all\xff\r\n\r\n"}, {Op: "udp", Text: ""},
		set(`{"power": "standby"}`), search("ST: ssdp:all"), set(`{"power": "on"}`), search("ST: ssdp:all"),
	})
}
