package lg

import (
	"encoding/json"
	"slices"
	"testing"
	"time"
)

// volumeAnswer is getVolume's answer as webOS 5 and later word it, to the subscription
// or after a change.
func volumeAnswer(volume string, muted bool) string {
	m := `false`
	if muted {
		m = `true`
	}
	return `{"type":"response","id":"vol","payload":{"returnValue":true,"subscribed":true,"callerId":"secondscreen.client",` +
		`"volumeStatus":{"activeStatus":true,"adjustVolume":true,"maxVolume":100,"muteStatus":` + m + `,"volume":` + volume + `,"mode":"normal","soundOutput":"tv_speaker"}}}`
}

type volumeStep struct{ tv, line string }

// volumePipe is a pipe that has subscribed to getVolume and has heard nothing from it yet.
func volumePipe(t *testing.T) pointerPipe {
	t.Helper()
	noPeriodicPointerPing(t, time.Hour)
	pointer, _ := pointerPeer(t)
	p := pipeWithPointer(t, pointer)
	waitUntil(t, "the volume subscription", func() bool { return p.subscribedTo("ssap://audio/getVolume") })
	return p
}

// saysAfter has the TV send each step's message, and wants the line the step names next
// (none when it's ""); then that nothing more came: the next line is the power the TV says
// after them.
func (p pointerPipe) saysAfter(t *testing.T, steps []volumeStep) {
	t.Helper()
	for _, step := range steps {
		p.ssap.Text(step.tv)
		if step.line == "" {
			continue
		}
		select {
		case got := <-p.lines:
			if got != step.line {
				t.Fatalf("after %s the pipe said %q, want %q", step.tv, got, step.line)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("the pipe didn't say %q", step.line)
		}
	}
	p.ssap.Text(`{"type":"response","id":"pw","payload":{"state":"Active"}}`)
	select {
	case got := <-p.lines:
		if got != `{"power": "Active"}` {
			t.Fatalf("the pipe said %q, want the power line", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the pipe didn't say the power")
	}
}

// The pipe subscribes to getVolume and says each change of the TV's own volume or mute,
// whichever way webOS words it; the answer to the subscription itself is where it starts,
// and replies it can't read say nothing (#617).
func TestPipeSaysTheTVsVolumeChanges(t *testing.T) {
	volumePipe(t).saysAfter(t, []volumeStep{
		{volumeAnswer("12", false), ""}, // where it starts: the bar has it from beam status
		{volumeAnswer("12", false), ""},
		{volumeAnswer("13", false), `{"volume": 13, "muted": false}`},
		{volumeAnswer("13", true), `{"volume": 13, "muted": true}`},
		// webOS before 5: volume and muted at the top
		{`{"type":"response","id":"vol","payload":{"returnValue":true,"subscribed":true,"volume":20,"muted":true}}`, `{"volume": 20, "muted": true}`},
		{`{"type":"error","id":"vol","error":"401 insufficient permissions","payload":{"returnValue":false}}`, ""},
		{`{"type":"response","id":"vol","payload":{"volumeStatus":"loud"}}`, ""},
		{volumeAnswer(`"21"`, false), ""},
		{volumeAnswer("21.5", false), ""},
		// A level outside 0-100 isn't one (#643)
		{volumeAnswer("150", false), ""},
		{volumeAnswer("-1", false), ""},
		{volumeAnswer("101", true), ""},
		{`{"type":"response","id":"vol","payload":{"returnValue":true,"subscribed":true}}`, ""},
		{volumeAnswer("20", false), `{"volume": 20, "muted": false}`},
		{volumeAnswer("0", false), `{"volume": 0, "muted": false}`},
		{volumeAnswer("100", false), `{"volume": 100, "muted": false}`},
	})
}

// Only the subscription's own answer is where the pipe starts. When that answer can't be
// read (refused, no level, a level out of range), the first level it can read is a change
// the TV made after, and the pipe says it (#643).
func TestPipeSaysTheFirstLevelAfterAnUnreadableStart(t *testing.T) {
	for name, start := range map[string]string{
		"refused":      `{"type":"error","id":"vol","error":"401 insufficient permissions","payload":{"returnValue":false}}`,
		"no level":     `{"type":"response","id":"vol","payload":{"returnValue":true,"subscribed":true}}`,
		"out of range": volumeAnswer("150", false),
	} {
		t.Run(name, func(t *testing.T) {
			volumePipe(t).saysAfter(t, []volumeStep{
				{start, ""},
				{volumeAnswer("12", false), `{"volume": 12, "muted": false}`},
				{volumeAnswer("12", false), ""},
				{volumeAnswer("12", true), `{"volume": 12, "muted": true}`},
			})
		})
	}
}

func (p pointerPipe) subscribedTo(uri string) bool {
	return slices.ContainsFunc(p.ssapServer.Messages(), func(raw string) bool {
		var req struct{ Type, URI string }
		return json.Unmarshal([]byte(raw), &req) == nil && req.Type == "subscribe" && req.URI == uri
	})
}
