package web

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	_ "github.com/eyadsibai/beam-tv/core/internal/drivers/androidtv"
	_ "github.com/eyadsibai/beam-tv/core/internal/drivers/chromecast"
	_ "github.com/eyadsibai/beam-tv/core/internal/drivers/dlnatv"
	_ "github.com/eyadsibai/beam-tv/core/internal/drivers/lg"
	_ "github.com/eyadsibai/beam-tv/core/internal/drivers/samsung"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

func guestFixture(t *testing.T) (*Server, *atomic.Value) {
	t.Helper()
	_, beam := newFake(t)
	t.Setenv("LGTV_HOST", "")
	if err := os.MkdirAll(filepath.Dir(config.ConfigFile()), 0700); err != nil {
		t.Fatal(err)
	}
	guestConfig(t, "127.0.0.2")
	if err := os.MkdirAll(config.KeysDir(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config.KeysDir(), "living.lg-client-key"), []byte("fixture-key"), 0600); err != nil {
		t.Fatal(err)
	}
	var key atomic.Value
	key.Store("local-administrator-test-key")
	s := &Server{Beam: beam, keyNow: func() string { return key.Load().(string) }}
	t.Cleanup(s.guests.close)
	return s, &key
}

func guestConfig(t *testing.T, host string) {
	t.Helper()
	if err := os.WriteFile(config.ConfigFile(), []byte("[tv.living]\nkind = 'lg'\nhost = '"+host+"'\n"), 0600); err != nil {
		t.Fatal(err)
	}
}

func issuePass(t *testing.T, s *Server, duration time.Duration) (*guestPass, string) {
	t.Helper()
	_, binding, err := guestTV("living")
	if err != nil {
		t.Fatal(err)
	}
	s.guests.refresh(s.currentKey)
	p, key, err := s.guests.create(s.currentKey(), "living", duration, 40, binding, s.currentKey)
	if err != nil {
		t.Fatal(err)
	}
	return p, key
}

func guestRequest(s *Server, path, body, key string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.AddCookie(&http.Cookie{Name: guestCookie, Value: key})
	w := httptest.NewRecorder()
	s.handle(w, r)
	return w
}

// A device operation blocked before its volume reply is a pending write. The
// context must end when the pass ends, and another queued action must do nothing.
type guestFakeSession struct {
	device.Session
	volume device.Volume
	read   func(context.Context) (device.Volume, error)
	writes atomic.Int32
}

func (f *guestFakeSession) Volume(ctx context.Context) (device.Volume, error) {
	if f.read != nil {
		return f.read(ctx)
	}
	return f.volume, nil
}
func (f *guestFakeSession) SetVolume(ctx context.Context, change device.VolumeChange) error {
	f.writes.Add(1)
	f.volume.Level = change.To
	return nil
}
func (f *guestFakeSession) Mute(ctx context.Context, on bool) error {
	f.writes.Add(1)
	f.volume.Muted = on
	return nil
}
func (f *guestFakeSession) Key(context.Context, device.Key) error { f.writes.Add(1); return nil }
func (f *guestFakeSession) Close() error                          { return nil }

func TestGuestPendingAndQueuedWritesAreCanceled(t *testing.T) {
	for _, how := range []string{"revoke", "expire", "rotate", "change"} {
		t.Run(how, func(t *testing.T) {
			s, key := guestFixture(t)
			duration := time.Hour
			if how == "expire" {
				duration = 3 * time.Second
			}
			pass, token := issuePass(t, s, duration)
			entered := make(chan struct{})
			var opens atomic.Int32
			fake := &guestFakeSession{read: func(ctx context.Context) (device.Volume, error) {
				close(entered)
				<-ctx.Done()
				return device.Volume{Known: true, Level: 10}, nil
			}}
			s.guestConnect = func(ctx context.Context, cfg device.Config) (device.Session, error) { opens.Add(1); return fake, nil }
			first := make(chan *httptest.ResponseRecorder, 1)
			go func() { first <- guestRequest(s, "/guest/api/volume", `{"step":"up"}`, token) }()
			select {
			case <-entered:
			case <-time.After(10 * time.Second):
				t.Fatal("guest volume read never started")
			}
			second := make(chan *httptest.ResponseRecorder, 1)
			go func() { second <- guestRequest(s, "/guest/api/key", `{"key":"up"}`, token) }()
			switch how {
			case "revoke":
				s.guests.revoke(pass.ID)
			case "rotate":
				key.Store("new-administrator-test-key")
			case "change":
				guestConfig(t, "127.0.0.3")
			}
			for _, result := range []chan *httptest.ResponseRecorder{first, second} {
				select {
				case r := <-result:
					if r.Code != 403 {
						t.Errorf("pending action answered %d, want 403", r.Code)
					}
				case <-time.After(10 * time.Second):
					t.Fatal("pending action did not stop")
				}
			}
			if fake.writes.Load() != 0 || opens.Load() != 1 {
				t.Fatalf("revoked/expired pass opened %d sessions and sent %d writes", opens.Load(), fake.writes.Load())
			}
		})
	}
}

func TestGuestCanceledConnectionDoesNotBecomeSuccess(t *testing.T) {
	s, _ := guestFixture(t)
	pass, token := issuePass(t, s, time.Hour)
	entered := make(chan struct{})
	s.guestConnect = func(ctx context.Context, cfg device.Config) (device.Session, error) {
		close(entered)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- guestRequest(s, "/guest/api/key", `{"key":"up"}`, token) }()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("guest did not connect")
	}
	s.guests.revoke(pass.ID)
	select {
	case r := <-done:
		if r.Code != 403 {
			t.Fatalf("canceled connection returned %d", r.Code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("connection did not cancel")
	}
}

func TestGuestAudioRefusesUnknownAndAboveLimit(t *testing.T) {
	pass := &guestPass{MaxVolume: 40}
	for _, volume := range []device.Volume{{Known: false}, {Known: true, Level: 41}, {Known: true, Level: -1}, {Known: true, Level: 101}} {
		for _, body := range []object{{"step": "up"}, {"mute": false}} {
			f := &guestFakeSession{volume: volume}
			answer := guestEffect(context.Background(), f, pass, "lg", "volume", body, func() bool { return true })
			if answer.ok || f.writes.Load() != 0 {
				t.Fatalf("unsafe guest audio was accepted: %+v %v", volume, body)
			}
		}
	}
	f := &guestFakeSession{volume: device.Volume{Known: true, Level: 39, Muted: true}}
	if answer := guestEffect(context.Background(), f, pass, "lg", "volume", object{"step": "up"}, func() bool { return true }); !answer.ok || f.volume.Level != 40 {
		t.Fatal("safe absolute volume was refused")
	}
	if answer := guestEffect(context.Background(), f, pass, "lg", "volume", object{"mute": false}, func() bool { return true }); !answer.ok || f.volume.Muted {
		t.Fatal("safe unmute was refused")
	}
}

func TestGuestOwnerCannotBeReachedThroughRemotePeerOrForwardedHeaders(t *testing.T) {
	s, key := guestFixture(t)
	r := httptest.NewRequest(http.MethodPost, "/guest/owner", strings.NewReader(`{"action":"list"}`))
	r.RemoteAddr = "192.0.2.2:12345"
	r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.ParseIP("192.0.2.1"), Port: 8770}))
	r.Header.Set("Content-Type", "application/json")
	instance, err := s.guests.instance()
	if err != nil {
		t.Fatal(err)
	}
	proof, err := GuestOwnerProof(key.Load().(string), instance, []byte(`{"action":"list"}`))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set(GuestOwnerProofHeader, proof)
	r.Header.Set("X-Forwarded-For", "127.0.0.1")
	w := httptest.NewRecorder()
	s.handle(w, r)
	if w.Code != 403 {
		t.Fatalf("remote owner request answered %d", w.Code)
	}
}

func TestGuestDriversDoNotTakeAddressOverrides(t *testing.T) {
	for kind, env := range map[string]string{"lg": "LGTV_HOST", "samsung": "SAMSUNGTV_HOST", "androidtv": "ANDROIDTV_HOST", "chromecast": "CAST_HOST", "dlna": "CAST_HOST"} {
		t.Run(kind, func(t *testing.T) {
			t.Setenv(env, "127.0.0.9")
			drv, err := device.Open(device.Config{Name: "guest", Kind: kind, Host: "127.0.0.2", FixedHost: true})
			if err != nil {
				t.Fatal(err)
			}
			got, err := drv.(device.Locator).Host(t.Context())
			if err != nil || got != "127.0.0.2" {
				t.Fatalf("fixed guest driver targeted a different address: %q, %v", got, err)
			}
		})
	}
}

// Independently construct an owner proof to pin its domain and exact bytes.
func testOwnerProof(key, instance, body string, when time.Time, nonce string) string {
	prefix := strconv.FormatInt(when.Unix(), 10) + "." + nonce
	h := hmac.New(sha256.New, []byte(key))
	h.Write([]byte("beam-web-guest-owner-v1\nPOST\n/guest/owner\n" + instance + "\n" + prefix + "\n" + body))
	return prefix + "." + base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

func TestGuestOwnerProofIsFreshAndSingleUse(t *testing.T) {
	s, key := guestFixture(t)
	run := func(body, proof string) int {
		r := httptest.NewRequest(http.MethodPost, "/guest/owner", strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:12345"
		r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 8770}))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Beam-Owner-Proof", proof)
		w := httptest.NewRecorder()
		s.handle(w, r)
		return w.Code
	}
	const body = `{"action":"list"}`
	instance, err := s.guests.instance()
	if err != nil {
		t.Fatal(err)
	}
	nonce := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	proof := testOwnerProof(key.Load().(string), instance, body, time.Now(), nonce)
	if got := run(body, proof); got != 200 {
		t.Fatalf("fresh owner proof returned %d", got)
	}
	if got := run(body, proof); got != 403 {
		t.Fatalf("replayed owner proof returned %d", got)
	}
	freshNonce := base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("a", 32)))
	freshProof := testOwnerProof(key.Load().(string), instance, body, time.Now(), freshNonce)
	if got := run(`{"action":"revoke","id":"nope"}`, freshProof); got != 403 {
		t.Fatalf("changed body returned %d", got)
	}
	if got := run(body, freshProof); got != 200 {
		t.Fatalf("tampering consumed a valid proof: %d", got)
	}
	for _, when := range []time.Time{time.Now().Add(-time.Minute), time.Now().Add(time.Minute)} {
		if got := run(body, testOwnerProof(key.Load().(string), instance, body, when, base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("b", 32))))); got != 403 {
			t.Fatalf("out-of-window proof returned %d", got)
		}
	}
}

func TestGuestCreateRechecksOwnerKeyAfterApproval(t *testing.T) {
	s, key := guestFixture(t)
	_, binding, err := guestTV("living")
	if err != nil {
		t.Fatal(err)
	}
	old := s.guests.refresh(s.currentKey)
	// The proof was valid, but reading the binding took time. Rotating the
	// administrator key during that interval cannot mint another pass.
	key.Store("new-admin-key")
	pass, _, err := s.guests.create(old, "living", time.Hour, 40, binding, s.currentKey)
	if err == nil || pass != nil {
		t.Fatal("an old administrator key minted a guest pass after rotation")
	}
}

func TestGuestRequestTimeoutDoesNotEndItsPass(t *testing.T) {
	s, _ := guestFixture(t)
	pass, token := issuePass(t, s, time.Hour)
	unlock, _ := s.guests.lock(t.Context())
	defer unlock()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r := httptest.NewRequest(http.MethodPost, "/guest/api/key", strings.NewReader(`{"key":"up"}`)).WithContext(ctx)
	r.Header.Set("Content-Type", "application/json")
	r.AddCookie(&http.Cookie{Name: guestCookie, Value: token})
	w := httptest.NewRecorder()
	s.handle(w, r)
	if w.Code == 403 || pass.ctx.Err() != nil {
		t.Fatal("a canceled request was mistaken for an ended guest pass")
	}
}

func TestGuestOwnerNonceCacheIsBoundedAndPrunesExpiredEntries(t *testing.T) {
	s, key := guestFixture(t)
	s.guests.refresh(s.currentKey)
	instance, err := s.guests.instance()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	s.guests.ownerNonces = map[[32]byte]time.Time{}
	for i := range maxOwnerNonces {
		digest := sha256.Sum256([]byte(strconv.Itoa(i)))
		s.guests.ownerNonces[digest] = now.Add(time.Minute)
	}
	body := []byte(`{"action":"list"}`)
	proof, err := GuestOwnerProof(key.Load().(string), instance, body)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.guests.authorizeOwner(s.currentKey, proof, body); ok {
		t.Fatal("owner nonce cache accepted more entries than its bound")
	}
	expired := sha256.Sum256([]byte("0"))
	s.guests.ownerNonces[expired] = now.Add(-time.Second)
	if _, ok := s.guests.authorizeOwner(s.currentKey, proof, body); !ok {
		t.Fatal("expired cache entry was not reclaimed")
	}
	if len(s.guests.ownerNonces) != maxOwnerNonces {
		t.Fatal("nonce cache exceeded its bound")
	}
}

func TestGuestCastAudioFailsClosedUntilExactLevelIsAvailable(t *testing.T) {
	for _, limit := range []int{40, 100} {
		// The Cast driver currently rounds a fractional level down and reports
		// its default 100 as known on absent state. Neither can prove a cap.
		pass := &guestPass{MaxVolume: limit}
		f := &guestFakeSession{volume: device.Volume{Known: true, Level: limit}}
		status := guestEffect(t.Context(), f, pass, "chromecast", "status", object{}, func() bool { return true })
		if !status.ok || status.data.(object)["volume"] != nil {
			t.Fatal("Cast default/rounded level was presented as an exact level")
		}
		for _, body := range []object{{"mute": false}, {"step": "up"}, {"step": "down"}} {
			f := &guestFakeSession{volume: device.Volume{Known: true, Level: limit, Muted: true}}
			result := guestEffect(t.Context(), f, pass, "chromecast", "volume", body, func() bool { return true })
			if result.ok || f.writes.Load() != 0 {
				t.Fatalf("Cast guest applied an audio write without an exact level at cap %d", limit)
			}
		}
	}
}

func TestGuestSamsungMaximumIsUnknownUntilRawDLNALevelIsAvailable(t *testing.T) {
	// The ordinary Samsung DLNA reader clamps every reported value above 100.
	// At a guest cap of 100 the displayed value cannot prove an unmute is safe.
	pass := &guestPass{MaxVolume: 100}
	f := &guestFakeSession{volume: device.Volume{Known: true, Level: 100, Muted: true}}
	result := guestEffect(t.Context(), f, pass, "samsung", "volume", object{"mute": false}, func() bool { return true })
	if result.ok || f.writes.Load() != 0 {
		t.Fatal("guest unmuted a Samsung without an exact maximum level")
	}
}
