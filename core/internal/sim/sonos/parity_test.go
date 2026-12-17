//go:build linux || darwin

package sonos

import (
	"fmt"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/sim/simtest"
)

// This simulator answers as the Python one did (tests/sim/sonos_sim.py): testdata has what that
// said to the same traffic. Beyond what simtest leaves out, the two differ in this:
//
//   - A /_sim/set body that JSON doesn't read is refused with "send a JSON object", as one that
//     isn't an object is; the Python one said what its parser said. So is JSON that only Python
//     reads: NaN, a byte-order mark, UTF-16, and text that isn't UTF-8. A lone surrogate in a
//     string (\ud800) is U+FFFD here; Python kept it.
//   - /_sim/set refuses true and false as a volume or an error code; Python took them as 1 and
//     0, being ints to it. It refuses a garbled kind that's a list or an object; the Python one
//     failed there, and hung up with no answer.
//   - Start, and so the program's --volume, refuses a volume out of 0-100, and an address past
//     this machine; the Python one took both. An empty room name at the start is Den (Set can
//     make it empty).
//   - A request package http refuses gets its 400 before the simulator sees it: an HTTP/1.1 one
//     with no Host, a path with a % that isn't an escape, a header value with a control
//     character, or a Content-Length that isn't a whole number (the Python one read a negative
//     one as "all there is", and hung up on one that wasn't a number). A chunked body is
//     skipped, as the Python one skipped it, and the connection stays in step (the Python one
//     read the chunks as the next request); so is a GET's body (the Python one never read it).
//   - A header's value has its trailing spaces and tabs cut, as package http reads it; the
//     Python one kept them in a User-Agent.
//   - A silent answer's connection is closed after its 30 s; the Python one then read the next
//     request on it.
//
// A method that http.server had no handler for (HEAD, PUT, DELETE, OPTIONS) gets its 501, as
// Python 3.14 writes it; sim_test.go has it, since the page differs between Python versions.
var tv = simtest.TV{
	Script:  "sonos_sim.py",
	Start:   func() (simtest.Sim, error) { return Start(Options{}) },
	Control: DefaultPort,
	Reset:   `{"volume": 25, "muted": false, "playback": "PLAYING", "errors": {}, "silent": [], "garbled": {}, "clear": true}`,
	Names: func(host string) [][2]string {
		mac := (&Sim{host: host}).mac()
		return [][2]string{{mac, "MAC"}, {strings.ReplaceAll(mac, ":", "-"), "MAC-"}, {strings.ReplaceAll(mac, ":", ""), "MACHEX"}}
	},
}

// The traffic of the suites that start the Python simulator, as it got it: the speakers'
// contract suite (then tests/contract/test_beam_speakers.py) in both its modes, and the log's
// (tests/test_log.py's SpeakerTextStaysOut). The test's own User-Agent stands in for theirs,
// and "junk" for "huge", whose 128 KiB TestHuge has.
func TestParity_Recorded(t *testing.T) {
	simtest.Turn(t)
	steps := simtest.Load(t, "testdata/recorded.jsonl")
	for i := range steps {
		steps[i].Body = strings.ReplaceAll(steps[i].Body, `"huge"`, `"junk"`)
	}
	tv.Check(t, "recorded", steps)
}

func do(method, path, body string) simtest.Step {
	return simtest.Step{Op: "http", Method: method, Port: DefaultPort, Path: path, Body: body}
}

func get(path string) simtest.Step { return do("GET", path, "") }

func set(changes string) simtest.Step { return do("POST", "/_sim/set", changes) }

var state = get("/_sim/state")

// The control paths, by service.
var control = map[string]string{"RenderingControl": "/MediaRenderer/RenderingControl/Control",
	"AVTransport": "/MediaRenderer/AVTransport/Control", "ZoneGroupTopology": "/ZoneGroupTopology/Control",
	"DeviceProperties": "/DeviceProperties/Control"}

// call is an action as a client sends it: args is its arguments' XML.
func call(svc, name, args string) simtest.Step {
	urn := "urn:schemas-upnp-org:service:" + svc + ":1"
	return raw(svc, `"`+urn+"#"+name+`"`, soapBody(urn, name, args))
}

func soapBody(urn, name, args string) string {
	return `<?xml version="1.0" encoding="utf-8"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" ` +
		`s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body><u:` + name + ` xmlns:u="` + urn + `">` +
		args + `</u:` + name + `></s:Body></s:Envelope>`
}

// raw is a POST to svc's control path with this SOAPACTION ("": none) and body.
func raw(svc, action, body string) simtest.Step {
	s := do("POST", control[svc], body)
	if action != "" {
		s.Headers = map[string]string{"SOAPACTION": action}
	}
	return s
}

const master = "<InstanceID>0</InstanceID><Channel>Master</Channel>"

func rcCall(name, args string) simtest.Step { return call("RenderingControl", name, args) }

func avtCall(name, args string) simtest.Step { return call("AVTransport", name, args) }

// Every action, as clients send it, and as they shouldn't.
func TestParity_Actions(t *testing.T) {
	simtest.Turn(t)
	var steps []simtest.Step
	for _, svc := range []struct {
		name    string
		actions []string
	}{{"RenderingControl", []string{"GetVolume", "GetMute"}},
		{"AVTransport", []string{"GetTransportInfo", "GetPositionInfo", "GetMediaInfo"}},
		{"ZoneGroupTopology", []string{"GetZoneGroupState", "GetZoneGroupAttributes"}},
		{"DeviceProperties", []string{"GetHouseholdID", "GetZoneAttributes", "GetZoneInfo"}}} {
		args := ""
		switch svc.name {
		case "RenderingControl":
			args = master
		case "AVTransport":
			args = "<InstanceID>0</InstanceID>"
		}
		for _, name := range svc.actions {
			steps = append(steps, call(svc.name, name, args))
		}
	}
	steps = append(steps, state, set(`{"clear": true}`))
	// the volume, and what it refuses
	for _, v := range []string{"40", "0", "100", "101", "-1", "abc", "", " 50 ", "5_0", "+7", "-0", "٥", "1e2", "50.0",
		"00042", " 33 ", "1__0"} {
		steps = append(steps, rcCall("SetVolume", master+"<DesiredVolume>"+v+"</DesiredVolume>"), rcCall("GetVolume", master))
	}
	steps = append(steps, rcCall("SetVolume", master), rcCall("SetVolume", "<Channel>Master</Channel><DesiredVolume>9</DesiredVolume>"),
		rcCall("SetVolume", "<InstanceID>1</InstanceID><Channel>Master</Channel><DesiredVolume>9</DesiredVolume>"),
		rcCall("SetVolume", "<InstanceID> 0</InstanceID><Channel>Master</Channel><DesiredVolume>9</DesiredVolume>"),
		rcCall("SetVolume", "<InstanceID>0</InstanceID><Channel>LF</Channel><DesiredVolume>9</DesiredVolume>"),
		rcCall("GetVolume", "<InstanceID>0</InstanceID>"), rcCall("GetMute", "<Channel>Master</Channel>"), state)
	for _, v := range []string{"5", "-3", "200", "-1000", "99999999999999999999999999", "-99999999999999999999999999", "x", "", "-0", "+0"} {
		steps = append(steps, rcCall("SetRelativeVolume", master+"<Adjustment>"+v+"</Adjustment>"))
	}
	steps = append(steps, rcCall("SetRelativeVolume", master), set(`{"volume": 50}`))
	for _, v := range []string{"1", "0", "true", "2", "", " 1", "01"} {
		steps = append(steps, rcCall("SetMute", master+"<DesiredMute>"+v+"</DesiredMute>"), rcCall("GetMute", master))
	}
	steps = append(steps, rcCall("SetMute", master), state)
	// playback
	one := "<InstanceID>0</InstanceID>"
	for _, name := range []string{"Pause", "Pause", "Play", "Stop", "Pause", "Play", "Pause", "Play"} {
		args := one
		if name == "Play" {
			args += "<Speed>1</Speed>"
		}
		steps = append(steps, avtCall(name, args), avtCall("GetTransportInfo", one))
	}
	steps = append(steps, avtCall("Play", ""), avtCall("Stop", "<InstanceID>2</InstanceID>"), avtCall("Play", "<Speed>1</Speed>"),
		set(`{"playback": "TRANSITIONING"}`), avtCall("Pause", one), avtCall("GetTransportInfo", one), state, set(`{"clear": true}`))
	// actions it doesn't have, and another service's
	steps = append(steps, avtCall("Seek", one+"<Unit>REL_TIME</Unit><Target>0:01:00</Target>"), avtCall("GetVolume", master),
		rcCall("Play", one), call("ZoneGroupTopology", "BecomeCoordinatorOfStandaloneGroup", one),
		call("DeviceProperties", "SetLEDState", "<DesiredLEDState>On</DesiredLEDState>"),
		rcCall("Getvolumé", master), rcCall("GetVolume_", master), rcCall("_", ""), state)
	tv.Check(t, "actions", steps)
}

// SOAPACTION and the body, written in every way the Python one read, and some it didn't.
func TestParity_SOAP(t *testing.T) {
	simtest.Turn(t)
	urn := "urn:schemas-upnp-org:service:RenderingControl:1"
	getVolume := soapBody(urn, "GetVolume", master)
	var steps []simtest.Step
	for _, action := range []string{`"` + urn + `#GetVolume"`, urn + "#GetVolume", `"` + urn + "#GetVolume", urn + `#GetVolume"`,
		"  \t" + urn + "#GetVolume \t", `""` + urn + `#GetVolume"`, `"` + urn + `#GetVolume""`, urn + "#", "#GetVolume",
		urn, "", urn + "#Get Volume", urn + "#GetVolume#x", `"urn:a"b#GetVolume"`, "urn:schemas-upnp-org:service:AVTransport:1#GetVolume",
		strings.ToUpper(urn) + "#GetVolume", urn + "#Get-Volume", urn + "#Getvolumé", " " + urn + "#GetVolume ",
		urn + "#GetVolume\u0085"} {
		steps = append(steps, raw("RenderingControl", action, getVolume))
	}
	steps = append(steps, raw("RenderingControl", "", getVolume))
	action := `"` + urn + `#SetVolume"`
	try := func(xml string) {
		steps = append(steps, raw("RenderingControl", action, xml), rcCall("GetVolume", master))
	}
	for _, args := range []string{
		"<InstanceID>0</InstanceID><Channel>Master</Channel><DesiredVolume>11</DesiredVolume>",
		"<InstanceID>0</InstanceID><Channel>Master</Channel><DesiredVolume>1</DesiredVolume><DesiredVolume>12</DesiredVolume>",
		"<DesiredVolume>13</DesiredVolume><InstanceID>0</InstanceID><Channel>Master</Channel>",
		"<InstanceID>0</InstanceID><Channel>Master</Channel><DesiredVolume><b>14</b></DesiredVolume>",
		"<InstanceID>0</InstanceID><Channel>Master</Channel><DesiredVolume>15</desiredvolume>",
		"<InstanceID>0</InstanceID><Channel>Master</Channel><DesiredVolume a=\"1\">16</DesiredVolume>",
		"<InstanceID>0</InstanceID><Channel>Master</Channel><x:DesiredVolume>17</x:DesiredVolume>",
		"<InstanceID>0</InstanceID><Channel>Master</Channel><DesiredVolume>1&amp;8</DesiredVolume>",
		"<InstanceID>0</InstanceID><Channel>Master</Channel><Désiré>x</Désiré><DesiredVolume>19</DesiredVolume>",
		"<<InstanceID>0</InstanceID><Channel>Master</Channel>><DesiredVolume>20</DesiredVolume>",
	} {
		try(soapBody(urn, "SetVolume", args))
	}
	full := "<InstanceID>0</InstanceID><Channel>Master</Channel><DesiredVolume>%d</DesiredVolume>"
	for i, wrap := range []string{
		"<SetVolume>" + full + "</SetVolume>",
		"<u:SetVolume>" + full + "</u:SetVolume>",
		"<SetVolume xmlns=\"x\">" + full + "</v:SetVolume>",
		"<SetVolumeX>" + full + "</SetVolumeX>",
		"<SetVolume>" + full + "</SetVolumeX>",
		"<u:SetVolume>" + full + "</u:SetVolume><u:SetVolume><DesiredVolume>99</DesiredVolume></u:SetVolume>",
		"<SetVolume><DesiredVolume>98</DesiredVolume></SetVolume>junk<SetVolume>" + full + "</SetVolume>",
		"<a:b:SetVolume>" + full + "</a:b:SetVolume>",
		"<é:SetVolume>" + full + "</é:SetVolume>",
		"<SetVolumeé>" + full + "</SetVolumeé>",
		"<SetVolume/>" + full + "</SetVolume>",
		"<SetVolume\n>" + full + "</SetVolume>",
		"<SetVolume>" + full,
		full,
		"",
		"\xff\xfe<SetVolume>" + full + "</SetVolume>\xff",
		"<SetVolume>" + strings.Replace(full, "Master", "Mas\xffter", 1) + "</SetVolume>",
	} {
		try(strings.Replace(wrap, "%d", fmt.Sprint(30+i), 1))
	}
	steps = append(steps, state)
	tv.Check(t, "soap", steps)
}

// What isn't SOAP: the descriptions, the paths it doesn't have, and requests that aren't
// what any client sends.
func TestParity_Paths(t *testing.T) {
	simtest.Turn(t)
	steps := []simtest.Step{get("/xml/device_description.xml"), get("/xml/RenderingControl1.xml"), get("/xml/AVTransport1.xml"),
		get("/xml/ZoneGroupTopology1.xml"), get("/xml/DeviceProperties1.xml"), get("/xml/Foo1.xml"), get("/xml/AVTransport.xml"),
		get("/xml/AVTransport11.xml"), get("/xml/AVTransport1.xml?x=1"), get("/xml/AVTransport1.xmlx"), get("/xml/1.xml"),
		get("/xml/avtransport1.xml"), get("/xml/AV%54ransport1.xml"), get("//xml/device_description.xml"),
		get("///xml/AVTransport1.xml"), get("/xml/device_description.xml/"), get("/xml/device_description.xml?x"),
		get("/"), get("/nothing"), get("/_sim/state?x=1"), get("/_sim/state/"), get("/_sim/set"), get("/_sim/"),
		get("/MediaRenderer/RenderingControl/Control"), get("/img/icon-S18.png"),
		do("POST", "/_sim/state", ""), do("POST", "/", ""), do("POST", "/nothing", get("/").Body),
		do("POST", "/MediaRenderer/RenderingControl/Control/", ""), do("POST", "//ZoneGroupTopology/Control", ""),
		do("POST", "/mediarenderer/renderingcontrol/control", ""), do("POST", "/MediaRenderer/RenderingControl/Event", ""),
		do("POST", "/MediaRenderer/RenderingControl/Control?x=1", ""),
		set(`{"name": "Den & <Kitchen> \"Sonos\" 'é' 🔊"}`), get("/xml/device_description.xml"),
		call("ZoneGroupTopology", "GetZoneGroupState", ""), call("ZoneGroupTopology", "GetZoneGroupAttributes", ""),
		call("DeviceProperties", "GetZoneAttributes", ""), state,
		set(`{"name": "it's"}`), call("ZoneGroupTopology", "GetZoneGroupState", ""),
		set(`{"name": "a\"b'c\n\t\r"}`), call("ZoneGroupTopology", "GetZoneGroupState", ""), get("/xml/device_description.xml"),
		set(`{"name": ""}`), call("ZoneGroupTopology", "GetZoneGroupState", ""), state,
		{Op: "again", Port: DefaultPort, Path: "/xml/device_description.xml"}, {Op: "again", Port: DefaultPort, Path: "/_sim/state"},
		{Op: "raw", Port: DefaultPort, Text: "GET /xml/device_description.xml HTTP/1.1\r\nHost: s\r\nConnection: close\r\n\r\n"},
		{Op: "raw", Port: DefaultPort, Text: "GET /_sim/state HTTP/1.0\r\n\r\n"},
		{Op: "raw", Port: DefaultPort, Text: "POST /_sim/set HTTP/1.1\r\nHost: s\r\nContent-Length: 13\r\nConnection: close\r\n\r\n{\"volume\": 3}"},
		{Op: "raw", Port: DefaultPort, Text: "GET /xml/device_d"},
		state}
	tv.Check(t, "paths", steps)
}

// /_sim/set: each value right and wrong, which is reported first, and that a refused one
// changes nothing.
func TestParity_Set(t *testing.T) {
	simtest.Turn(t)
	var steps []simtest.Step
	for _, b := range []string{
		`{"volume": 0}`, `{"volume": 100}`, `{"volume": 101}`, `{"volume": -1}`, `{"volume": 25.0}`, `{"volume": "25"}`,
		`{"volume": null}`, `{"volume": 1e1}`, `{"volume": -0}`, `{"volume": 100000000000000000000000}`, `{"volume": [5]}`,
		`{"muted": true}`, `{"muted": false}`, `{"muted": 1}`, `{"muted": "true"}`, `{"muted": null}`,
		`{"playback": "PAUSED_PLAYBACK"}`, `{"playback": "STOPPED"}`, `{"playback": "TRANSITIONING"}`, `{"playback": "PLAYING"}`,
		`{"playback": "playing"}`, `{"playback": null}`, `{"playback": ["PLAYING"]}`, `{"playback": 1}`, `{"playback": ""}`,
		`{"errors": {"GetVolume": 501, "SetMute": -5, "Odd é": 0}}`, `{"errors": {}}`, `{"errors": []}`, `{"errors": {"a": "1"}}`,
		`{"errors": {"a": 1.5}}`, `{"errors": {"a": null}}`, `{"errors": null}`, `{"errors": {"a": 10000000000000000000000000000}}`,
		`{"errors": {"a": 1, "a": 2, "b": 3}}`, `{"errors": {"a": -0}}`,
		`{"name": "Kitchen"}`, `{"name": ""}`, `{"name": 5}`, `{"name": null}`, `{"name": "Den"}`,
		`{"silent": ["GetVolume", "*"]}`, `{"silent": []}`, `{"silent": "GetVolume"}`, `{"silent": [1]}`, `{"silent": ["a", null]}`,
		`{"silent": null}`, `{"silent": {}}`,
		`{"garbled": {"GetVolume": "junk", "SetMute": "hangup"}}`, `{"garbled": {}}`, `{"garbled": {"a": "nope"}}`,
		`{"garbled": {"a": 1}}`, `{"garbled": {"a": null}}`, `{"garbled": []}`, `{"garbled": null}`, `{"garbled": {"a": "JUNK"}}`,
		`{"clear": false}`, `{"clear": 0}`, `{"clear": ""}`, `{"clear": []}`, `{"clear": {}}`, `{"clear": null}`, `{"clear": 1}`,
		`{"clear": "x"}`, `{"clear": [0]}`, `{"clear": 0.0}`, `{"clear": true}`,
		`{"unknown": 1, "volume": 7}`, `{}`, `[]`, `null`, ``, `5`, `"x"`, `true`,
		`{"volume": 101, "muted": 1}`, `{"muted": 1, "volume": 101}`, `{"name": 1, "errors": 1}`, `{"garbled": 1, "silent": 1}`,
		`{"silent": 1, "name": 1}`, `{"playback": 1, "muted": 1}`, `{"errors": 1, "playback": 1}`,
		`{"volume": 9, "muted": true, "playback": "STOPPED", "name": "All", "errors": {"x": 1}, "silent": ["y"], "garbled": {"z": "huge"}, "clear": true}`,
		`{"volume": 10, "garbled": {"z": "nope"}}`,
	} {
		steps = append(steps, set(b), state)
	}
	tv.Check(t, "set", steps)
}

// Actions refused, never answered, and answered with something that isn't SOAP.
func TestParity_Misbehaving(t *testing.T) {
	simtest.Turn(t)
	steps := []simtest.Step{set(`{"errors": {"GetVolume": 501, "Seek": 714, "GetZoneInfo": 0, "SetMute": -1}}`),
		rcCall("GetVolume", master), avtCall("Seek", ""), call("DeviceProperties", "GetZoneInfo", ""), rcCall("SetMute", ""), rcCall("GetMute", master),
		avtCall("GetVolume", ""), state, set(`{"errors": {}, "clear": true}`)}
	for _, how := range []string{"junk", "http503", "badstatus", "badversion", "hangup"} {
		steps = append(steps, set(`{"garbled": {"GetMute": "`+how+`", "Nope": "`+how+`"}}`), rcCall("GetMute", master),
			avtCall("Nope", ""), rcCall("GetVolume", master))
	}
	steps = append(steps, state, set(`{"garbled": {}, "silent": ["GetVolume"], "clear": true}`), rcCall("GetVolume", master),
		rcCall("GetMute", master), set(`{"silent": ["*"], "errors": {"GetMute": 501}}`), rcCall("GetMute", master),
		call("DeviceProperties", "Nope", ""), raw("RenderingControl", "", ""), do("POST", "/nothing", ""), get("/xml/device_description.xml"),
		state, set(`{"silent": [], "garbled": {"GetVolume": "junk"}, "errors": {"GetVolume": 1}}`), rcCall("GetVolume", master),
		set(`{"silent": ["GetVolume"]}`), rcCall("GetVolume", master), state)
	tv.Check(t, "misbehaving", steps)
}
