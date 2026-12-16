package mpris

import (
	"reflect"
	"testing"
)

const sources = `[
 {"index": 57, "name": "speakers.monitor", "properties": {"device.class": "monitor"}},
 {"index": 60, "name": "hdmi.monitor", "properties": {}},
 {"index": 61, "name": "alsa_input.mic", "properties": {"device.class": "sound"}}
]`

// Only an app recording a microphone counts: not one taking what the speakers play, nor a
// stream that's corked.
func TestMicUsers(t *testing.T) {
	outputs := `[
 {"index": 1, "source": 61, "corked": false, "properties": {"application.name": "Google Chrome", "application.process.binary": "chrome"}},
 {"index": 2, "source": 57, "corked": false, "properties": {"application.name": "OBS", "application.process.binary": "obs"}},
 {"index": 3, "source": 60, "corked": false, "properties": {"application.name": "cava"}},
 {"index": 4, "source": 61, "corked": true, "properties": {"application.name": "ZOOM VoiceEngine", "application.process.binary": "zoom"}}
]`
	got, err := micUsers([]byte(outputs), []byte(sources))
	if err != nil {
		t.Fatal(err)
	}
	if want := []micUser{{"Google Chrome", "chrome"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
	if got, err := micUsers([]byte(`[]`), nil); err != nil || got != nil {
		t.Errorf("no streams: %q, %v", got, err)
	}
	if _, err := micUsers([]byte(`not json`), []byte(sources)); err == nil {
		t.Error("pactl's answer unread, and no error")
	}
}

func TestOnCall(t *testing.T) {
	chrome, zoom := micUser{"Google Chrome", "/opt/google/chrome/chrome"}, micUser{"ZOOM VoiceEngine", "zoom"}
	dictation, meter := micUser{"voxtype", "/usr/bin/voxtype"}, micUser{"PulseAudio Volume Control", "pavucontrol"}
	for _, tc := range []struct {
		name  string
		calls Calls
		users []micUser
		want  bool
	}{
		{"no one on the microphone", Calls{}, nil, false},
		{"any app", Calls{}, []micUser{chrome}, true},
		{"dictation isn't a call", Calls{}, []micUser{dictation}, false},
		{"nor a level meter", Calls{}, []micUser{meter}, false},
		{"a call beside dictation", Calls{}, []micUser{dictation, zoom}, true},
		{"an app ignored", Calls{Ignore: []string{"chrome"}}, []micUser{chrome}, false},
		{"only the apps named", Calls{Apps: []string{"zoom", "teams"}}, []micUser{chrome}, false},
		{"one of the apps named", Calls{Apps: []string{"zoom", "teams"}}, []micUser{chrome, zoom}, true},
		{"named, though quiet by default", Calls{Apps: []string{"voxtype"}}, []micUser{dictation}, true},
	} {
		if got := tc.calls.onCall(tc.users); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestCallSettings(t *testing.T) {
	if got := CallWords(" Zoom, teams\tSlack "); !reflect.DeepEqual(got, []string{"zoom", "teams", "slack"}) {
		t.Errorf("%q", got)
	}
	for v, off := range map[string]bool{"": false, "on": false, "1": false, "off": true, "OFF": true, "0": true, "no": true, "false": true} {
		if CallOff(v) != off {
			t.Errorf("BEAM_CALL_PAUSE=%q: off %v, want %v", v, !off, off)
		}
	}
}

// A call starts after two looks with the microphone in use and ends after three without:
// a blip doesn't move the TV.
func TestCallWatch(t *testing.T) {
	var w callWatch
	var got []string
	for _, busy := range []bool{true, false, true, true, true, false, false, true, false, false, false, false} {
		got = append(got, w.look(busy))
	}
	want := []string{"", "", "", "start", "", "", "", "", "", "", "end", ""}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}
