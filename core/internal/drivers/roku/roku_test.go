package roku

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "beam-roku-test-")
	if err != nil {
		panic(err)
	}
	os.Setenv("HOME", home)
	for _, k := range []string{"CONFIG_HOME", "STATE_HOME", "CACHE_HOME", "DATA_HOME", "RUNTIME_DIR"} {
		os.Setenv("XDG_"+k, filepath.Join(home, k))
	}
	os.Setenv("BEAM_NO_DISCOVERY", "1")
	os.Setenv("ROKUTV_HOST", "")
	os.Setenv("BEAM_TV", "")
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

const playerInfo = `<device-info><vendor-name>Roku</vendor-name><model-name>Roku Player</model-name><power-mode>PowerOn</power-mode><wifi-mac>aa:bb:cc:dd:ee:ff</wifi-mac></device-info>`
const tvInfo = `<device-info><vendor-name>Roku</vendor-name><model-name>Roku TV</model-name><is-tv>true</is-tv><power-mode>PowerOn</power-mode></device-info>`

func identifiedTVInfo(mac string) string {
	return strings.Replace(tvInfo, "</device-info>", "<wifi-mac>"+mac+"</wifi-mac></device-info>", 1)
}

func testDriver(t *testing.T, handler http.HandlerFunc, fields map[string]string) *Driver {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	host, port, err := net.SplitHostPort(u.Host)
	if err != nil {
		t.Fatal(err)
	}
	all := map[string]string{"api_port": port}
	for k, v := range fields {
		all[k] = v
	}
	return New(device.Config{Kind: "roku", Host: host, Fields: all}).(*Driver)
}

func TestOEMAndOlderReceiverDeviceInfo(t *testing.T) {
	for _, tc := range []struct {
		name, info string
		tv         bool
	}{
		{"OEM TV", `<device-info><vendor-name>TCL</vendor-name><model-name>Example Model</model-name><friendly-model-name>TCL Roku TV</friendly-model-name><is-tv>true</is-tv><power-mode>PowerOn</power-mode><wifi-mac>aa:bb:cc:dd:ee:ff</wifi-mac></device-info>`, true},
		{"older player", playerInfo, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var presses atomic.Int32
			d := testDriver(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/query/device-info" {
					io.WriteString(w, tc.info)
					return
				}
				presses.Add(1)
			}, nil)
			s, err := d.Connect(context.Background(), device.PairNever)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			err = s.Power(context.Background(), false)
			if tc.tv && (err != nil || presses.Load() != 1) {
				t.Fatalf("TV off: %v, presses=%d", err, presses.Load())
			}
			if !tc.tv && (!errors.Is(err, device.ErrCantDo) || presses.Load() != 0) {
				t.Fatalf("player off: %v, presses=%d", err, presses.Load())
			}
			if !tc.tv {
				if err := s.Key(t.Context(), "home"); err != nil || presses.Load() != 1 {
					t.Fatalf("older player home: %v, presses=%d", err, presses.Load())
				}
			}
		})
	}
}

func TestHTTPRedirectCannotControlAnotherHost(t *testing.T) {
	var redirected atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { redirected.Add(1) }))
	defer other.Close()
	d := testDriver(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/query/device-info":
			io.WriteString(w, identifiedTVInfo("aa:bb:cc:dd:ee:ff"))
		default:
			http.Redirect(w, r, other.URL+"/keypress/Home", http.StatusTemporaryRedirect)
		}
	}, nil)
	s, err := d.Connect(context.Background(), device.PairNever)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Key(context.Background(), "home"); !errors.Is(err, device.ErrRefused) {
		t.Fatalf("redirect = %v", err)
	}
	if redirected.Load() != 0 {
		t.Fatal("control was sent to the redirect target")
	}
}

func TestHoldReleasesAnAmbiguousDownAfterCancellation(t *testing.T) {
	down := make(chan struct{})
	var ups atomic.Int32
	d := testDriver(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/query/device-info":
			io.WriteString(w, identifiedTVInfo("aa:bb:cc:dd:ee:ff"))
		case "/keydown/Right":
			close(down)
			<-r.Context().Done() // down was taken, but the response was lost
		case "/keyup/Right":
			ups.Add(1)
		default:
			http.Error(w, "unexpected", 400)
		}
	}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- d.HoldKey(ctx, "right", time.Second) }()
	select {
	case <-down:
		cancel()
	case <-time.After(5 * time.Second):
		t.Fatal("keydown never arrived")
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("hold error %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled hold stalled")
	}
	if ups.Load() != 1 {
		t.Fatalf("released %d times, want 1", ups.Load())
	}
}

func TestWakeDoesNotBroadcastAfterARefusal(t *testing.T) {
	t.Setenv("BEAM_TEST_NO_WOL", "1")
	d := testDriver(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusForbidden) }, map[string]string{"mac": "aa:bb:cc:dd:ee:ff"})
	msg, err := d.Wake(context.Background())
	if msg != "" || !errors.Is(err, device.ErrRefused) || !strings.Contains(err.Error(), "Control by mobile apps") {
		t.Fatalf("wake = %q %v", msg, err)
	}
}

func TestMalformedAndOversizedInfoAreRefused(t *testing.T) {
	for _, body := range []string{"<not-roku>private-data</not-roku>", "<device-info>" + strings.Repeat("x", maxReply) + "</device-info>"} {
		d := testDriver(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, body) }, nil)
		_, err := d.Connect(context.Background(), device.PairNever)
		if !errors.Is(err, device.ErrBadReply) || strings.Contains(fmt.Sprint(err), "private-data") {
			t.Fatalf("bad reply error %v", err)
		}
	}
}

func TestInvalidHostDoesNotEchoCredentials(t *testing.T) {
	d := New(device.Config{Kind: "roku", Host: "http://user:private@invalid.example"}).(*Driver)
	_, err := d.Host(context.Background())
	if !errors.Is(err, device.ErrCantDo) || strings.Contains(fmt.Sprint(err), "private") {
		t.Fatal("invalid host refusal exposed URL credentials")
	}
}

func TestWakeUsesOnlySavedMACAfterLostConnection(t *testing.T) {
	t.Setenv("BEAM_TEST_NO_WOL", "1") // validate the packet, never broadcast it
	d := testDriver(t, func(w http.ResponseWriter, r *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			conn.Close()
		}
	}, map[string]string{"mac": "aa:bb:cc:dd:ee:ff"})
	if msg, err := d.Wake(context.Background()); err != nil || msg != "sent a wake packet to the Roku" {
		t.Fatalf("wake fallback = %q %v", msg, err)
	}
	delete(d.cfg.Fields, "mac")
	if _, err := d.Wake(context.Background()); !errors.Is(err, device.ErrCantDo) {
		t.Fatalf("wake without MAC = %v", err)
	}
}

func TestLostLiteralRequestDoesNotRetainPrivateText(t *testing.T) {
	d := testDriver(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/query/device-info" {
			io.WriteString(w, identifiedTVInfo("aa:bb:cc:dd:ee:ff"))
			return
		}
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			conn.Close()
		}
	}, nil)
	s, err := d.Connect(context.Background(), device.PairNever)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	err = s.(*session).press(context.Background(), "keypress", "Lit_private")
	if !errors.Is(err, device.ErrUnreachable) {
		t.Fatalf("lost request: %v", err)
	}
	for e := err; e != nil; e = errors.Unwrap(e) {
		if strings.Contains(e.Error(), "private") {
			t.Fatal("lost request retained literal text")
		}
	}
}

func TestSessionRefusesChangedOrMissingReceiverIdentity(t *testing.T) {
	for _, replacementMAC := range []string{"aa:bb:cc:dd:ee:fe", ""} {
		t.Run(replacementMAC, func(t *testing.T) {
			var changed atomic.Bool
			var actions atomic.Int32
			d := testDriver(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/query/device-info" {
					mac := "aa:bb:cc:dd:ee:ff"
					if changed.Load() {
						mac = replacementMAC
					}
					io.WriteString(w, strings.Replace(tvInfo, "</device-info>", "<wifi-mac>"+mac+"</wifi-mac></device-info>", 1))
					return
				}
				actions.Add(1)
			}, nil)
			opened, err := d.Connect(t.Context(), device.PairNever)
			if err != nil {
				t.Fatal(err)
			}
			defer opened.Close()
			s := opened.(*session)
			if err := s.Key(t.Context(), "Home"); err != nil || actions.Load() != 1 {
				t.Fatalf("stable receiver: actions=%d error=%v", actions.Load(), err)
			}
			changed.Store(true)
			if err := s.Key(t.Context(), "Home"); !errors.Is(err, device.ErrCantDo) {
				t.Errorf("changed receiver key: %v", err)
			}
			if err := s.Type(t.Context(), "private", true); !errors.Is(err, device.ErrCantDo) {
				t.Errorf("changed receiver typing: %v", err)
			}
			if actions.Load() != 1 {
				t.Fatalf("sent %d actions to a replacement receiver", actions.Load()-1)
			}
		})
	}
}

func TestIdentityKeepsEitherSavedInterface(t *testing.T) {
	d := testDriver(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, strings.Replace(tvInfo, "</device-info>", `<network-type>ethernet</network-type><wifi-mac>aa:bb:cc:dd:ee:ff</wifi-mac><ethernet-mac>aa:bb:cc:dd:ee:fe</ethernet-mac></device-info>`, 1))
	}, map[string]string{"mac": "aa:bb:cc:dd:ee:ff"})
	if d.Identity(t.Context()) != "aa:bb:cc:dd:ee:ff" {
		t.Fatal("setup changed the receiver's identity when its active interface changed")
	}
}

func TestSessionPinsResolvedEndpoint(t *testing.T) {
	var originalActions, replacementActions atomic.Int32
	original := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/query/device-info" {
			io.WriteString(w, identifiedTVInfo("aa:bb:cc:dd:ee:ff"))
		} else {
			originalActions.Add(1)
		}
	}))
	defer original.Close()
	replacement := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/query/device-info" {
			io.WriteString(w, identifiedTVInfo("aa:bb:cc:dd:ee:ff"))
		} else {
			replacementActions.Add(1)
		}
	}))
	defer replacement.Close()
	var lookups atomic.Int32
	dial := func(ctx context.Context, network, address string) (net.Conn, error) {
		if address == "fixture.invalid:8060" {
			address = original.Listener.Addr().String()
			if lookups.Add(1) != 1 {
				address = replacement.Listener.Addr().String()
			}
		}
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}
	s := &session{d: &Driver{}, host: "fixture.invalid", base: "http://fixture.invalid:8060", client: newHTTPClient(dial)}
	var err error
	s.info, err = s.readReceiver(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Key(t.Context(), "Home"); err != nil {
		t.Fatal(err)
	}
	if lookups.Load() != 1 || originalActions.Load() != 1 || replacementActions.Load() != 0 {
		t.Fatalf("session resolution changed: lookups=%d original=%d replacement=%d", lookups.Load(), originalActions.Load(), replacementActions.Load())
	}
}

func TestHoldPreflightFailureDoesNotSendRelease(t *testing.T) {
	var checks, actions atomic.Int32
	d := testDriver(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/query/device-info" {
			if checks.Add(1) == 2 {
				conn, _, err := w.(http.Hijacker).Hijack()
				if err == nil {
					conn.Close()
				}
				return
			}
			io.WriteString(w, identifiedTVInfo("aa:bb:cc:dd:ee:ff"))
			return
		}
		actions.Add(1)
	}, nil)
	if err := d.HoldKey(t.Context(), "Right", time.Millisecond); !errors.Is(err, device.ErrUnreachable) {
		t.Fatalf("hold preflight failure: %v", err)
	}
	if actions.Load() != 0 {
		t.Fatal("a failed preflight sent a release without any keydown")
	}
}

func TestTypeChecksReceiverBeforeEachAction(t *testing.T) {
	var checks, actions atomic.Int32
	d := testDriver(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/query/device-info" {
			checks.Add(1)
			io.WriteString(w, identifiedTVInfo("aa:bb:cc:dd:ee:ff"))
			return
		}
		actions.Add(1)
	}, nil)
	if err := d.TypeText(t.Context(), "hello", true, false); err != nil {
		t.Fatal(err)
	}
	if checks.Load() != 7 || actions.Load() != 6 {
		t.Fatalf("typing did %d checks and %d actions, want 7 and 6", checks.Load(), actions.Load())
	}
}
