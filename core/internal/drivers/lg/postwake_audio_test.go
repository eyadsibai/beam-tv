package lg

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/ws"
	"github.com/eyadsibai/rimokon/core/internal/shared/ws/wstest"
	lgsim "github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

// The peer answers status and records each request. Its audio readiness
// changes only at the test's barrier, while power and foreground stay put.
type postWakeAudioPeer struct {
	mu       sync.Mutex
	ready    bool
	volume   int
	muted    bool
	omitMute bool
	refuse   func(string) map[string]any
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
		payload["volume"] = p.volume
		if !p.omitMute {
			payload["muted"] = p.muted
		}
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
	if response == nil {
		return // the peer applied the request but lost the reply
	}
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

func noteTestWake(t *testing.T, s *session) {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("LGTV_HOST", "")
	t.Setenv("BEAM_TEST_NO_WOL", "1")
	s.tv.conf.mac = lgsim.DefaultMAC
	if _, err := s.tv.conf.wake(); err != nil {
		t.Fatal(err)
	}
}

func TestPostWakeAudioRetriesOnlyCode19(t *testing.T) {
	for _, tc := range []struct {
		name string
		code int
		text string
	}{
		{"transient", 19, "Invalid Parameters requested"},
		{"persistent permission refusal", 401, "Invalid Parameters requested"},
		{"structured refusal takes precedence", 401, "19 Invalid Parameters requested"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &postWakeAudioPeer{volume: 12}
			p.refuse = func(id string) map[string]any {
				p.ready = true
				return map[string]any{"type": "response", "id": id, "payload": map[string]any{
					"returnValue": false, "errorCode": tc.code, "errorText": tc.text}}
			}
			s, srv := postWakeAudioSession(t, p)
			noteTestWake(t, s)
			err := s.SetVolume(t.Context(), device.VolumeChange{Step: 1})
			if tc.code == 19 {
				if err != nil {
					t.Errorf("retry: %v", err)
				}
				postWakeURIs(t, srv, 0, "ssap://audio/volumeUp", "ssap://audio/volumeUp")
			} else {
				if !errors.Is(err, device.ErrRefused) {
					t.Errorf("persistent refusal: %v", err)
				}
				postWakeURIs(t, srv, 0, "ssap://audio/volumeUp")
			}
		})
	}
}

func TestPostWakeAudioRetryHonorsCancellationAndLatestMute(t *testing.T) {
	t.Run("cancel", func(t *testing.T) {
		p := &postWakeAudioPeer{volume: 12, refuse: func(id string) map[string]any {
			return map[string]any{"type": "error", "id": id, "error": "19 Invalid Parameters requested"}
		}}
		s, srv := postWakeAudioSession(t, p)
		noteTestWake(t, s)
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		if err := s.SetVolume(ctx, device.VolumeChange{To: 20}); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("retry cancellation: %v", err)
		}
		postWakeURIs(t, srv, 0, "ssap://audio/setVolume")
	})
	t.Run("superseded mute", func(t *testing.T) {
		p := &postWakeAudioPeer{volume: 12}
		p.refuse = func(id string) map[string]any {
			config.Want("lg-127.0.0.1.want", "unmute")
			p.ready = true
			return map[string]any{"type": "error", "id": id, "error": "19 Invalid muteVolume Parameters requested"}
		}
		s, srv := postWakeAudioSession(t, p)
		noteTestWake(t, s)
		// The TV refused this one (code 19) and a later request replaced it before a
		// retry: it wasn't taken, so it isn't a success (#625)
		if err := s.Mute(t.Context(), true); !errors.Is(err, device.ErrSuperseded) || err.Error() != "superseded by a later mute/unmute" {
			t.Errorf("superseded request: %v, want ErrSuperseded", err)
		}
		postWakeURIs(t, srv, 0, "ssap://audio/setMute")
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.muted {
			t.Error("superseded mute was applied")
		}
	})
}

func TestPostWakeAudioIgnoresExpiredWake(t *testing.T) {
	p := &postWakeAudioPeer{volume: 12, refuse: func(id string) map[string]any {
		return map[string]any{"type": "error", "id": id, "error": "19 Invalid Parameters requested"}
	}}
	s, srv := postWakeAudioSession(t, p)
	noteTestWake(t, s)
	past := time.Now().Add(-audioWakeWindow - time.Second)
	if err := os.Chtimes(s.tv.conf.wakeMarker(), past, past); err != nil {
		t.Fatal(err)
	}
	if err := s.SetVolume(t.Context(), device.VolumeChange{To: 20}); !errors.Is(err, device.ErrRefused) {
		t.Errorf("expired wake: %v", err)
	}
	postWakeURIs(t, srv, 0, "ssap://audio/setVolume")
}

func TestPostWakeAudioDeadlineKeepsSupersessionAndUncertainty(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		inFlight, superseded bool
		want                 error
	}{
		{"expiry between writes", false, false, device.ErrRefused},
		{"superseded during last sleep", false, true, device.ErrSuperseded},
		{"applied retry loses reply", true, false, device.ErrNoAnswer},
		{"superseded during in-flight retry", true, true, device.ErrSuperseded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &postWakeAudioPeer{volume: 12}
			var replaced atomic.Bool
			attempts := 0
			p.refuse = func(id string) map[string]any {
				attempts++
				if tc.inFlight && attempts == 2 {
					p.volume = 20
					replaced.Store(tc.superseded)
					return nil
				}
				return map[string]any{"type": "error", "id": id, "error": "19 Invalid Parameters requested"}
			}
			s, srv := postWakeAudioSession(t, p)
			noteTestWake(t, s)
			remaining := 400 * time.Millisecond
			if tc.inFlight {
				remaining += audioRetryEvery
			}
			stamp := time.Now().Add(-audioWakeWindow + remaining)
			if err := os.Chtimes(s.tv.conf.wakeMarker(), stamp, stamp); err != nil {
				t.Fatal(err)
			}
			var changedAt time.Time
			superseded := func() bool {
				if tc.inFlight {
					return replaced.Load()
				}
				if changedAt.IsZero() {
					changedAt = time.Now().Add(50 * time.Millisecond)
				}
				return tc.superseded && !time.Now().Before(changedAt)
			}
			err := s.audioWrite(t.Context(), "ssap://audio/setVolume", map[string]any{"volume": 20}, superseded)
			if !errors.Is(err, tc.want) {
				t.Errorf("deadline returned %v, want %v", err, tc.want)
			}
			want := []string{"ssap://audio/setVolume"}
			if tc.inFlight {
				want = append(want, want[0])
			}
			postWakeURIs(t, srv, 0, want...)
			p.mu.Lock()
			defer p.mu.Unlock()
			wantVolume := 12
			if tc.inFlight {
				wantVolume = 20
			}
			if p.volume != wantVolume {
				t.Errorf("fixture volume %d, want %d", p.volume, wantVolume)
			}
		})
	}
}

func TestVolumePolicyLGRechecksBeforeFirstWrite(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if err := os.MkdirAll(config.ConfigDir(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.ConfigFile(), []byte(`[tv.den]
kind="lg"
host="127.0.0.1"
[volume_limits]
timezone="UTC"
[volume_limits.tv.den]
quiet_hours=[{from="00:00",to="12:00",max=10},{from="12:00",to="00:00",max=10}]
`), 0600); err != nil {
		t.Fatal(err)
	}
	p := &postWakeAudioPeer{volume: 12, muted: true, ready: true}
	s, srv := postWakeAudioSession(t, p)
	for _, req := range []struct {
		uri     string
		payload any
	}{{"ssap://audio/setVolume", map[string]any{"volume": 20}}, {"ssap://audio/setMute", map[string]any{"mute": false}}} {
		if err := s.audioWrite(t.Context(), req.uri, req.payload, nil); !errors.Is(err, device.ErrVolumePolicy) {
			t.Errorf("%s: %v", req.uri, err)
		}
	}
	postWakeURIs(t, srv, 0, "ssap://audio/getVolume")
}

func TestVolumePolicyLGRawToggleRecordsAndHonorsIntent(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	if err := os.MkdirAll(config.ConfigDir(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.ConfigFile(), []byte(`[tv.den]
kind="lg"
host="127.0.0.1"
[volume_limits]
timezone="UTC"
[volume_limits.tv.den]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
`), 0600); err != nil {
		t.Fatal(err)
	}
	s, _ := postWakeAudioSession(t, &postWakeAudioPeer{volume: 12, omitMute: true, ready: true})
	want := "lg-" + s.tv.host + ".want"
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	unlock, err := config.LockState(ctx, s.AudioDestination().PolicyLockNames(ctx)[0])
	if err != nil {
		t.Fatal(err)
	}
	var sent atomic.Int32
	accepted := config.Want(want, "mute")
	done := make(chan error, 1)
	go func() { done <- s.policyKey(ctx, "MUTE", nil, func() error { sent.Add(1); return nil }) }()
	path := filepath.Join(config.StateDir(), want)
	// The raw toggle reserves its order before waiting, but must not
	// supersede the already-admitted mute until the toggle is authorized.
	for {
		data, _ := os.ReadFile(path)
		fields := strings.Fields(string(data))
		if len(fields) > 0 {
			n, _ := strconv.ParseInt(fields[0], 10, 64)
			reserved, _ := os.ReadFile(path + ".seq")
			v, _ := strconv.ParseInt(strings.TrimSpace(string(reserved)), 10, 64)
			high := max(n, v)
			if high > accepted {
				if n != accepted {
					t.Error("unvalidated raw toggle superseded admitted mute")
				}
				break
			}
		}
		select {
		case <-ctx.Done():
			unlock()
			<-done
			t.Fatal("raw intent not reserved before lock")
		case <-time.After(10 * time.Millisecond):
		}
	}
	config.Want(want, "mute")
	unlock()
	if err := <-done; err != nil || sent.Load() != 0 {
		t.Fatalf("superseded raw toggle: sent=%d err=%v", sent.Load(), err)
	}
	if err := s.policyKey(ctx, "MUTE", nil, func() error { sent.Add(1); return nil }); err != nil || sent.Load() != 1 {
		t.Fatalf("next raw toggle: sent=%d err=%v", sent.Load(), err)
	}
	data, err := os.ReadFile(path)
	if err != nil || !strings.HasSuffix(string(data), " 0 toggle\n") {
		t.Fatalf("raw intent not settled: %q, %v", data, err)
	}
}

func TestVolumePolicyLGBadSequenceStillChecksLimit(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	if err := os.MkdirAll(config.ConfigDir(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.ConfigFile(), []byte(`[tv.den]
kind="lg"
host="127.0.0.1"
[volume_limits]
timezone="UTC"
[volume_limits.tv.den]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
`), 0600); err != nil {
		t.Fatal(err)
	}
	p := &postWakeAudioPeer{volume: 12, muted: true, ready: true}
	s, srv := postWakeAudioSession(t, p)
	want := s.muteIntentFile()
	accepted := config.Want(want, "mute")
	if accepted == 0 {
		t.Fatal("couldn't record safe mute")
	}
	// A nonempty directory cannot be atomically replaced. Safe unmute
	// still checks the cap and uses the accepted intent where possible.
	if err := os.MkdirAll(filepath.Join(config.StateDir(), want+".seq", "keep"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.Mute(t.Context(), false); err != nil {
		t.Errorf("safe unmute after failed reservation: %v", err)
	}
	p.mu.Lock()
	if p.muted {
		t.Error("safe unmute left TV muted")
	}
	p.muted, p.volume = true, 40
	p.mu.Unlock()
	before := len(srv.Messages())
	if err := s.Mute(t.Context(), false); !errors.Is(err, device.ErrVolumePolicy) || !strings.Contains(err.Error(), "volume limit is 25 right now") {
		t.Errorf("unsafe unmute: %v", err)
	}
	if err := s.policyKey(t.Context(), "MUTE", nil, func() error { t.Error("unguarded raw toggle sent"); return nil }); !errors.Is(err, device.ErrVolumePolicy) || !strings.Contains(err.Error(), "volume limit is 25 right now") {
		t.Errorf("unsafe raw toggle: %v", err)
	}
	for _, msg := range srv.Messages()[before:] {
		if strings.Contains(msg, "audio/setMute") {
			t.Errorf("guarded write reached TV: %s", msg)
		}
	}
	p.mu.Lock()
	p.volume = 12
	p.mu.Unlock()
	if err := s.policyKey(t.Context(), "MUTE", nil, func() error { t.Error("expected explicit unmute"); return nil }); err != nil {
		t.Errorf("safe raw toggle: %v", err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.muted {
		t.Error("safe raw toggle left TV muted")
	}
}

// The ordering file may be unavailable while the policy lock survives.
// Best effort here does not bypass the actual volume-cap check.
func TestVolumePolicyLGUnwritableIntentStillChecksLimit(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	if err := os.MkdirAll(config.ConfigDir(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.ConfigFile(), []byte(`[tv.den]
kind="lg"
host="127.0.0.1"
[volume_limits]
timezone="UTC"
[volume_limits.tv.den]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
`), 0600); err != nil {
		t.Fatal(err)
	}
	p := &postWakeAudioPeer{volume: 12, muted: true, ready: true}
	s, _ := postWakeAudioSession(t, p)
	if err := os.MkdirAll(filepath.Join(config.StateDir(), s.muteIntentFile()), 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.Mute(t.Context(), false); err != nil {
		t.Fatalf("safe unmute without ordering: %v", err)
	}
	p.mu.Lock()
	if p.muted {
		t.Error("safe unmute left TV muted")
	}
	p.muted, p.volume = true, 40
	p.mu.Unlock()
	if err := s.Mute(t.Context(), false); !errors.Is(err, device.ErrVolumePolicy) {
		t.Errorf("unsafe unmute without ordering: %v", err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.muted {
		t.Error("unsafe unmute reached TV")
	}
}

func TestVolumePolicyLGNoRulesVolumeKeysDoNotReadVolume(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	p := &postWakeAudioPeer{volume: 12, ready: true}
	s, srv := postWakeAudioSession(t, p)
	before := len(srv.Messages())
	var keys []string
	for _, key := range []string{"VOLUMEUP", "VOLUMEDOWN", "MUTE"} {
		if err := s.policyKey(t.Context(), key, nil, func() error { keys = append(keys, key); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(keys, []string{"VOLUMEUP", "VOLUMEDOWN", "MUTE"}) {
		t.Errorf("raw keys: %v", keys)
	}
	postWakeURIs(t, srv, before)
}
