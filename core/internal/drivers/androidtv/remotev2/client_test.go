package remotev2

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
	"github.com/eyadsibai/beam-tv/core/internal/shared/pbwire"
	"github.com/eyadsibai/beam-tv/core/internal/sim/atvremote"
)

func startSim(t *testing.T, opts atvremote.Options) *atvremote.Sim {
	t.Helper()
	s, err := atvremote.Start(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func set(t *testing.T, s *atvremote.Sim, changes map[string]any) {
	t.Helper()
	raw := map[string]json.RawMessage{}
	for k, v := range changes {
		b, _ := json.Marshal(v)
		raw[k] = b
	}
	if err := s.Set(raw); err != nil {
		t.Fatal(err)
	}
}

func addr(s *atvremote.Sim, port int) string {
	return net.JoinHostPort(s.Host(), strconv.Itoa(port))
}

// newClient makes an identity in a scratch dir, as the driver will.
func newClient(t *testing.T) *Client {
	t.Helper()
	dir := t.TempDir()
	cert, key := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if _, err := EnsureIdentity(cert, key, "Beam", config.WritePrivate); err != nil {
		t.Fatal(err)
	}
	id, err := LoadIdentity(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	return &Client{Identity: id, Name: "Beam"}
}

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	return c
}

func pairWith(t *testing.T, s *atvremote.Sim, c *Client) {
	t.Helper()
	p, err := c.StartPairing(ctx(t), addr(s, s.PairPort()))
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Finish(ctx(t), s.State().Code); err != nil {
		t.Fatal(err)
	}
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("no %s", what)
}

func TestPairingThenTheRemote(t *testing.T) {
	s := startSim(t, atvremote.Options{})
	c := newClient(t)

	if _, err := c.Connect(ctx(t), addr(s, s.APIPort()), nil); !errors.Is(err, ErrNotPaired) {
		t.Fatalf("before pairing: %v", err)
	}

	p, err := c.StartPairing(ctx(t), addr(s, s.PairPort()))
	if err != nil {
		t.Fatal(err)
	}
	code := s.State().Code
	if len(code) != 6 {
		t.Fatalf("code on the screen %q", code)
	}
	if err := p.Finish(ctx(t), strings.ToLower(code)); err != nil { // the code in either case
		t.Fatal(err)
	}
	if st := s.State(); len(st.Pairings) != 1 || st.Pairings[0].Client != "Beam" || st.Pairings[0].Service != "atvremote" {
		t.Fatalf("pairings: %+v", st.Pairings)
	}

	var mu sync.Mutex
	var events []Event
	r, err := c.Connect(ctx(t), addr(s, s.APIPort()), func(e Event) {
		mu.Lock()
		events = append(events, e)
		mu.Unlock()
	})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	waitFor(t, "the app and volume", func() bool {
		st := r.State()
		return st.App == "com.google.android.tvlauncher" && st.Volume != nil
	})
	st := r.State()
	if !st.On || st.Volume.Level != 25 || st.Volume.Max != 100 || st.Device.Vendor != atvremote.DefaultVendor ||
		st.Device.Model != atvremote.DefaultModel {
		t.Errorf("state: %+v %+v", st, *st.Volume)
	}

	if err := r.SendKey(KeyVolumeUp, Short); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the key", func() bool { return len(s.State().Keys) == 1 })
	if k := s.State().Keys[0]; k.Code != int(KeyVolumeUp) || k.Direction != int(Short) {
		t.Errorf("key %+v", k)
	}
	waitFor(t, "the volume event", func() bool { v := r.State().Volume; return v != nil && v.Level == 26 })

	if err := r.LaunchApp("market://launch?id=com.netflix.ninja"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the launch", func() bool { return len(s.State().Launches) == 1 })
	waitFor(t, "the app", func() bool { return r.State().App == "com.netflix.ninja" })

	set(t, s, map[string]any{"ime_field": true})
	waitFor(t, "the text field", func() bool { return r.State().FieldCounter != 0 })
	if err := r.SendText("héllo"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the text", func() bool { return len(s.State().Edits) == 1 })
	e := s.State().Edits[0]
	st = r.State()
	if e.Text != "héllo" || e.Start != 5 || e.End != 5 || e.Insert != 1 || e.ImeCounter != int(st.ImeCounter) ||
		e.FieldCounter != int(st.FieldCounter) {
		t.Errorf("edit %+v (state %+v)", e, st)
	}

	set(t, s, map[string]any{"power": "standby"})
	waitFor(t, "standby", func() bool { return !r.State().On })
	mu.Lock()
	kinds := map[EventKind]int{}
	for _, e := range events {
		kinds[e.Kind]++
	}
	mu.Unlock()
	if kinds[EventPower] < 2 || kinds[EventApp] < 2 || kinds[EventVolume] < 2 {
		t.Errorf("events: %v", kinds)
	}
}

// The code is checked here first: a code that can't be the TV's isn't sent, and the
// pairing stays open for the right one.
func TestAWrongCodeIsntSent(t *testing.T) {
	s := startSim(t, atvremote.Options{})
	c := newClient(t)
	p, err := c.StartPairing(ctx(t), addr(s, s.PairPort()))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	code := s.State().Code
	first, _ := strconv.ParseUint(code[:2], 16, 8)
	wrong := fmt.Sprintf("%02X%s", (first+1)%256, code[2:])
	for _, bad := range []string{wrong, "12345", "ZZZZZZ"} {
		if err := p.Finish(ctx(t), bad); !errors.Is(err, ErrWrongCode) {
			t.Fatalf("%q: %v", bad, err)
		}
	}
	if err := p.Finish(ctx(t), code); err != nil {
		t.Fatalf("the right code after wrong ones: %v", err)
	}
	if n := len(s.State().Pairings); n != 1 {
		t.Fatalf("%d pairings", n)
	}
}

func TestTheTVEndingThePairing(t *testing.T) {
	for name, tc := range map[string]struct {
		set    map[string]any
		status int
	}{
		"a wrong secret (402)": {map[string]any{"reject_secret": true}, StatusBadSecret},
		"the TV closes it":     {map[string]any{"close_pairing": true}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			s := startSim(t, atvremote.Options{})
			set(t, s, tc.set)
			c := newClient(t)
			p, err := c.StartPairing(ctx(t), addr(s, s.PairPort()))
			if err != nil {
				t.Fatal(err)
			}
			err = p.Finish(ctx(t), s.State().Code)
			if !errors.Is(err, ErrPairingClosed) {
				t.Fatalf("%v", err)
			}
			var se *StatusError
			if got := errors.As(err, &se); got != (tc.status != 0) || (got && se.Status != tc.status) {
				t.Fatalf("status: %v", err)
			}
			if _, err := c.Connect(ctx(t), addr(s, s.APIPort()), nil); !errors.Is(err, ErrNotPaired) {
				t.Fatalf("not paired after: %v", err)
			}
		})
	}
}

// A TV that says nothing: each pairing step waits StepTimeout, then gives up.
func TestASilentTV(t *testing.T) {
	s := startSim(t, atvremote.Options{})
	set(t, s, map[string]any{"silent": []string{"pair", "api"}})
	c := newClient(t)
	c.StepTimeout = 200 * time.Millisecond
	started := time.Now()
	if _, err := c.StartPairing(ctx(t), addr(s, s.PairPort())); !errors.Is(err, ErrPairingClosed) {
		t.Fatalf("pairing: %v", err)
	}
	if d := time.Since(started); d > 5*time.Second {
		t.Fatalf("took %v", d)
	}
	// the remote: waiting for the TV to start is the caller's context's
	set(t, s, map[string]any{"silent": []string{}})
	pairWith(t, s, c)
	set(t, s, map[string]any{"silent": []string{"api"}})
	short, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, err := c.Connect(short, addr(s, s.APIPort()), nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("connect: %v", err)
	}
	waitFor(t, "the silent connection to close", func() bool { return s.State().Admitted == 0 })
}

// The TV pings; each ping is answered, and keeps the connection from going idle.
func TestPingsAreAnsweredAndAnIdleConnectionCloses(t *testing.T) {
	s := startSim(t, atvremote.Options{})
	c := newClient(t)
	pairWith(t, s, c)
	c.IdleTimeout = 600 * time.Millisecond
	set(t, s, map[string]any{"ping_every": 0.1})
	r, err := c.Connect(ctx(t), addr(s, s.APIPort()), nil)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "pongs", func() bool { return s.State().Pongs >= 10 }) // over a second: past the idle timeout
	select {
	case <-r.Done():
		t.Fatalf("closed while pinged: %v", r.Err())
	default:
	}
	r.Close()
	if !errors.Is(r.Err(), ErrClosed) || errors.Is(r.Err(), ErrIdle) {
		t.Fatalf("closed here: %v", r.Err())
	}
	if err := r.SendKey(KeyPower, Short); !errors.Is(err, ErrClosed) {
		t.Fatalf("a key after close: %v", err)
	}

	set(t, s, map[string]any{"ping_every": 0})
	r, err = c.Connect(ctx(t), addr(s, s.APIPort()), nil)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-r.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("never went idle")
	}
	if !errors.Is(r.Err(), ErrIdle) {
		t.Fatalf("%v", r.Err())
	}
}

// A TV that forgets this client closes the connection; the next one is "pair again".
func TestATVThatForgetsTheClient(t *testing.T) {
	s := startSim(t, atvremote.Options{})
	c := newClient(t)
	pairWith(t, s, c)
	r, err := c.Connect(ctx(t), addr(s, s.APIPort()), nil)
	if err != nil {
		t.Fatal(err)
	}
	set(t, s, map[string]any{"forget_client": true})
	select {
	case <-r.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("still open")
	}
	if !errors.Is(r.Err(), ErrClosed) {
		t.Fatalf("%v", r.Err())
	}
	if _, err := c.Connect(ctx(t), addr(s, s.APIPort()), nil); !errors.Is(err, ErrNotPaired) {
		t.Fatalf("after: %v", err)
	}
}

// A refused link is an event naming the request, never the link.
func TestARefusedLink(t *testing.T) {
	s := startSim(t, atvremote.Options{})
	c := newClient(t)
	pairWith(t, s, c)
	set(t, s, map[string]any{"refuse_link": 1})
	events := make(chan Event, 16)
	r, err := c.Connect(ctx(t), addr(s, s.APIPort()), func(e Event) { events <- e })
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	link := "https://example.com/watch?token=SECRET123"
	if err := r.LaunchApp(link); err != nil {
		t.Fatal(err)
	}
	for end := time.After(10 * time.Second); ; {
		select {
		case e := <-events:
			if e.Kind != EventError {
				continue
			}
			if !e.RefusedLink() || strings.Contains(fmt.Sprintf("%+v", e), "SECRET123") {
				t.Fatalf("%+v", e)
			}
			return
		case <-end:
			t.Fatal("no refusal")
		}
	}
}

func TestPeerIdentity(t *testing.T) {
	for _, style := range []string{"nexus", "shield"} {
		s := startSim(t, atvremote.Options{CertStyle: style, Name: "Den TV", MAC: "02:00:00:00:00:41"})
		name, mac, err := newClient(t).PeerIdentity(ctx(t), addr(s, s.PairPort()))
		if err != nil || name != "Den TV" || mac != "02:00:00:00:00:41" {
			t.Errorf("%s: %q %q %v", style, name, mac, err)
		}
	}
}

func TestNoIdentityIsNotPaired(t *testing.T) {
	c := &Client{Name: "Beam"}
	if _, err := c.Connect(ctx(t), "127.0.0.1:1", nil); !errors.Is(err, ErrNotPaired) {
		t.Errorf("connect: %v", err)
	}
	if _, err := c.StartPairing(ctx(t), "127.0.0.1:1"); !errors.Is(err, ErrNotPaired) {
		t.Errorf("pair: %v", err)
	}
}

// A TV whose certificate request names a CA: the self-signed identity goes anyway, as
// OpenSSL sends it (Go's own choice would send none, and the TV would turn it away).
func TestATVThatNamesCAs(t *testing.T) {
	s := startSim(t, atvremote.Options{NamesCAs: true})
	c := newClient(t)
	pairWith(t, s, c)
	r, err := c.Connect(ctx(t), addr(s, s.APIPort()), nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Close()
}

// stall listens on loopback and takes connections without a word: not even TLS.
func stall(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { c.Close() })
		}
	}()
	return l.Addr().String()
}

// A TV that never finishes the handshake: with no deadline on ctx, StepTimeout bounds it.
func TestAStalledHandshake(t *testing.T) {
	a := stall(t)
	c := newClient(t)
	c.StepTimeout = 200 * time.Millisecond
	for name, try := range map[string]func() error{
		"pairing": func() error { _, err := c.StartPairing(context.Background(), a); return err },
		"connect": func() error { _, err := c.Connect(context.Background(), a, nil); return err },
		"name":    func() error { _, _, err := c.PeerIdentity(context.Background(), a); return err },
	} {
		errc := make(chan error, 1)
		go func() { errc <- try() }()
		select {
		case err := <-errc:
			if err == nil {
				t.Errorf("%s: no error", name)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: still waiting", name)
		}
	}
}

// quietTV is a pairing port that answers the first `answers` steps with the TV's messages,
// then reads and says nothing.
func quietTV(t *testing.T, answers int) string {
	t.Helper()
	certPEM, keyPEM, err := MakeIdentity("tv")
	if err != nil {
		t.Fatal(err)
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	l, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert},
		ClientAuth: tls.RequireAnyClientCert})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	steps := []string{"tv-pairing-request-ack", "tv-options", "tv-configuration-ack"}
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		for i := 0; ; i++ {
			if _, err := pbwire.ReadFrame(r, maxFrame); err != nil {
				return
			}
			if i < answers {
				c.Write(pbwire.AppendFrame(nil, golden(t, steps[i])))
			}
		}
	}()
	return l.Addr().String()
}

// ctx ending during a pairing step stops it there, with ctx's error.
func TestACancelDuringAStep(t *testing.T) {
	c := newClient(t) // (StepTimeout the default 10 s: it's the cancel that ends it)
	cx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	started := time.Now()
	if _, err := c.StartPairing(cx, quietTV(t, 1)); !errors.Is(err, context.Canceled) {
		t.Fatalf("start: %v", err)
	}
	if d := time.Since(started); d > 5*time.Second {
		t.Fatalf("start took %v", d)
	}

	p, err := c.StartPairing(ctx(t), quietTV(t, 3))
	if err != nil {
		t.Fatal(err)
	}
	cx, cancel = context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	started = time.Now()
	if err := p.Finish(cx, codeFor(t, c, p)); !errors.Is(err, context.Canceled) {
		t.Fatalf("finish: %v", err)
	}
	if d := time.Since(started); d > 5*time.Second {
		t.Fatalf("finish took %v", d)
	}
}

// codeFor is a code that passes the local check for p: the TV's would.
func codeFor(t *testing.T, _ *Client, p *Pairing) string {
	t.Helper()
	for nonce := 0; nonce < 1<<16; nonce++ {
		for first := 0; first < 256; first++ {
			code := fmt.Sprintf("%02X%04X", first, nonce)
			if _, ok := Secret(p.client, p.server, code); ok {
				return code
			}
		}
	}
	t.Fatal("no code")
	return ""
}
