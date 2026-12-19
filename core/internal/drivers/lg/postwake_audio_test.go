package lg

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/shared/ws"
	"github.com/eyadsibai/beam-tv/core/internal/shared/ws/wstest"
)

// The peer answers status and records each request. Its audio readiness
// changes only at the test's barrier, while power and foreground stay put.
type postWakeAudioPeer struct {
	mu     sync.Mutex
	ready  bool
	volume int
	muted  bool
	refuse func(string) map[string]any
}

func (p *postWakeAudioPeer) answer(c *wstest.Conn, text string) {
	var request struct {
		ID, URI string
		Payload struct {
			Volume int
			Mute   bool
		}
	}
	if err := json.Unmarshal([]byte(text), &request); err != nil {
		return
	}
	p.mu.Lock()
	payload := map[string]any{"returnValue": true}
	response := map[string]any{"type": "response", "id": request.ID, "payload": payload}
	switch request.URI {
	case "ssap://com.webos.service.tvpower/power/getPowerState":
		payload["state"] = "Active"
	case "ssap://com.webos.applicationManager/getForegroundAppInfo":
		payload["appId"] = "com.webos.app.hdmi1"
	case "ssap://audio/getVolume":
		payload["volume"], payload["muted"] = p.volume, p.muted
	case "ssap://audio/setVolume", "ssap://audio/volumeUp", "ssap://audio/volumeDown", "ssap://audio/setMute":
		if !p.ready {
			response = p.refuse(request.ID)
		} else {
			switch request.URI {
			case "ssap://audio/setVolume":
				p.volume = request.Payload.Volume
			case "ssap://audio/volumeUp":
				p.volume++
			case "ssap://audio/volumeDown":
				p.volume--
			case "ssap://audio/setMute":
				p.muted = request.Payload.Mute
			}
		}
	default:
		response = map[string]any{"type": "error", "id": request.ID, "error": "unexpected URI"}
	}
	p.mu.Unlock()
	data, _ := json.Marshal(response)
	c.Text(string(data))
}

func postWakeAudioSession(t *testing.T, p *postWakeAudioPeer) (*session, *wstest.Server) {
	t.Helper()
	srv := wstest.New(t, p.answer)
	c, err := ws.Dial(t.Context(), srv.WSURL())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Abort)
	tv := &TV{conf: tvConf{name: "den", host: "127.0.0.1"}, host: "127.0.0.1", ws: c,
		pending: map[string]chan message{}, events: make(chan message, 1024), done: make(chan struct{})}
	go tv.read()
	return &session{tv: tv}, srv
}

func postWakeURIs(t *testing.T, srv *wstest.Server, start int, want ...string) {
	t.Helper()
	var uris []string
	for _, text := range srv.Messages()[start:] {
		var request struct{ URI string }
		if err := json.Unmarshal([]byte(text), &request); err != nil {
			t.Fatal(err)
		}
		uris = append(uris, request.URI)
	}
	if !slices.Equal(uris, want) {
		t.Errorf("SSAP actions: %q, want %q", uris, want)
	}
}

// There are two possible SSAP error envelopes. Both are explicit refusal,
// and the current driver reports the text from the response. A persistent
// identical error is not proof that the TV will eventually accept a write.
func TestPostWakeAudioRefusalIsOneAttempt(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		refuse     func(string) map[string]any
	}{
		{"error message", "19 Invalid Parameters requested", func(id string) map[string]any {
			return map[string]any{"type": "error", "id": id, "error": "19 Invalid Parameters requested"}
		}},
		{"response error code", "Invalid Parameters requested", func(id string) map[string]any {
			return map[string]any{"type": "response", "id": id, "payload": map[string]any{
				"returnValue": false, "errorCode": 19, "errorText": "Invalid Parameters requested"}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			p := &postWakeAudioPeer{volume: 12, refuse: tc.refuse}
			s, srv := postWakeAudioSession(t, p)
			ctx := context.Background()
			status, err := s.Status(ctx)
			if err != nil || status.Power != "Active" || status.App != "com.webos.app.hdmi1" || !status.Volume.Known || status.Volume.Level != 12 || status.Volume.Muted {
				t.Fatalf("initial reads: %+v, %v", status, err)
			}
			postWakeURIs(t, srv, 0, "ssap://com.webos.service.tvpower/power/getPowerState", "ssap://com.webos.applicationManager/getForegroundAppInfo", "ssap://audio/getVolume")
			for _, command := range []struct {
				uri string
				run func() error
			}{
				{"ssap://audio/setVolume", func() error { return s.SetVolume(ctx, device.VolumeChange{To: 20}) }},
				{"ssap://audio/volumeUp", func() error { return s.SetVolume(ctx, device.VolumeChange{Step: 1}) }},
				{"ssap://audio/volumeDown", func() error { return s.SetVolume(ctx, device.VolumeChange{Step: -1}) }},
				{"ssap://audio/setMute", func() error { return s.Mute(ctx, true) }},
				{"ssap://audio/setMute", func() error { return s.Mute(ctx, false) }},
			} {
				before := len(srv.Messages())
				if err := command.run(); !errors.Is(err, device.ErrRefused) || err.Error() != tc.text {
					t.Errorf("%s: %v, want explicit refusal %q", command.uri, err, tc.text)
				}
				postWakeURIs(t, srv, before, command.uri)
			}
			p.mu.Lock()
			if p.volume != 12 || p.muted {
				t.Errorf("refused writes changed volume or mute: %d %v", p.volume, p.muted)
			}
			p.ready = true
			p.mu.Unlock()
			before := len(srv.Messages())
			if err := s.SetVolume(ctx, device.VolumeChange{Step: 1}); err != nil {
				t.Fatal(err)
			}
			if err := s.Mute(ctx, true); err != nil {
				t.Fatal(err)
			}
			postWakeURIs(t, srv, before, "ssap://audio/volumeUp", "ssap://audio/setMute", "ssap://audio/getVolume")
			p.mu.Lock()
			defer p.mu.Unlock()
			if p.volume != 13 || !p.muted {
				t.Errorf("a new command after readiness: volume %d, mute %v", p.volume, p.muted)
			}
		})
	}
}
