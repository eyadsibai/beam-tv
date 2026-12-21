package lg

import (
	"encoding/json"
	"slices"
	"testing"
	"time"
)

// The pipe subscribes to getVolume and says each change of the TV's own volume or mute,
// whichever way webOS words it; the answer to the subscription itself is where it starts,
// and replies it can't read say nothing (#617).
func TestPipeSaysTheTVsVolumeChanges(t *testing.T) {
	noPeriodicPointerPing(t, time.Hour)
	pointer, _ := pointerPeer(t)
	p := pipeWithPointer(t, pointer)
	waitUntil(t, "the volume subscription", func() bool { return p.subscribedTo("ssap://audio/getVolume") })
	current := func(volume string, muted bool) string {
		m := `false`
		if muted {
			m = `true`
		}
		return `{"type":"response","id":"vol","payload":{"returnValue":true,"subscribed":true,"callerId":"secondscreen.client",` +
			`"volumeStatus":{"activeStatus":true,"adjustVolume":true,"maxVolume":100,"muteStatus":` + m + `,"volume":` + volume + `,"mode":"normal","soundOutput":"tv_speaker"}}}`
	}
	for _, step := range []struct{ tv, line string }{
		{current("12", false), ""}, // where it starts: the bar has it from beam status
		{current("12", false), ""},
		{current("13", false), `{"volume": 13, "muted": false}`},
		{current("13", true), `{"volume": 13, "muted": true}`},
		// webOS before 5: volume and muted at the top
		{`{"type":"response","id":"vol","payload":{"returnValue":true,"subscribed":true,"volume":20,"muted":false}}`, `{"volume": 20, "muted": false}`},
		{`{"type":"error","id":"vol","error":"401 insufficient permissions","payload":{"returnValue":false}}`, ""},
		{`{"type":"response","id":"vol","payload":{"volumeStatus":"loud"}}`, ""},
		{current(`"21"`, false), ""},
		{current("21.5", false), ""},
		{`{"type":"response","id":"vol","payload":{"returnValue":true,"subscribed":true}}`, ""},
		{current("20", true), `{"volume": 20, "muted": true}`},
	} {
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
	// Nothing came between: the next line is the power the TV says after them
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

func (p pointerPipe) subscribedTo(uri string) bool {
	return slices.ContainsFunc(p.ssapServer.Messages(), func(raw string) bool {
		var req struct{ Type, URI string }
		return json.Unmarshal([]byte(raw), &req) == nil && req.Type == "subscribe" && req.URI == uri
	})
}
