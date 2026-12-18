//go:build linux || darwin

package chromecast

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestStatus_JSONYouTubeAtVolume25(t *testing.T) {
	h := newCast(t)
	h.sim.Set(map[string]any{"app": "233637DE", "name": "Kitchen", "volume": 25})
	r := h.Beam("status", "--json")
	if r.Code != 0 || r.Err != "" {
		t.Fatalf("status --json: exit %d, stderr %q", r.Code, r.Err)
	}
	type tvStatus struct {
		Backend string
		Volume  int
		App     string
		On      bool
	}
	var got struct{ TV tvStatus }
	if err := json.Unmarshal([]byte(r.Out), &got); err != nil {
		t.Fatal(err)
	}
	want := tvStatus{Backend: "chromecast", Volume: 25, App: "YouTube", On: true}
	if got.TV != want {
		t.Errorf("TV status = %+v, want %+v", got.TV, want)
	}
}

func TestTVStatusAndYouTubeLinkReachTheCastDevice(t *testing.T) {
	h := newCast(t)
	h.sim.Set(map[string]any{"volume": 25})
	h.Beam("vol", "30").Want(0, "30\n", "")
	h.wantVolume(30, false)
	h.wantTypeCount("receiver", "SET_VOLUME", 1)
	h.reset()
	h.Beam("tv", "status").Want(0, textStatus(deviceName, "idle", "30"), "")
	want := []message{{"tp.connection", "CONNECT", "receiver-0"}, {"receiver", "GET_STATUS", "receiver-0"}}
	if got := h.sent(); len(got) < len(want) || !slices.Equal(got[:len(want)], want) {
		t.Errorf("device received %v, want it to start with %v", got, want)
	}
	h.reset()
	h.Beam("tv", "youtube", "https://youtu.be/dQw4w9WgXcQ").WantMatch(1, "", loungeDown)
	h.wantYouTube(1)
}

func TestCastFileDispatchBothCommandsOnChromecast(t *testing.T) {
	h := newCast(t)
	// The caster has its own integration suites; here verify the selected
	// Chromecast and the argument vector passed to its client.
	h.Stub("cast", "printf '%s|%s\\n' \"$BEAM_TV\" \"$*\"")
	for _, args := range [][]string{{"cast", "movie.mp4"}, {"tv", "cast", "movie.mp4"}} {
		h.Beam(args...).Want(0, "kitchen|play movie.mp4\n", "")
	}
	h.wantNoMessages()
}
