package samsung

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/shared/beamlog"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
	"github.com/eyadsibai/beam-tv/core/internal/shared/ws/wstest"
)

// fakeTV is a Samsung TV on 127.0.0.1: the REST device info (plain HTTP), the apps' REST
// and the remote WebSocket (TLS), as the native simulator in core/internal/sim/samsung serves them.
type fakeTV struct {
	t        *testing.T
	mu       sync.Mutex
	power    string // "on", "standby"
	info     string // "" for the device info; "text", "no_device", or "=<the body>"
	tokens   map[string]bool
	next     string // the token the next pairing gets
	deny     string // "": accept the prompt; else the event to send (ms.channel.unauthorized, ...)
	extra    string // what a refusal carries besides its event (must never be repeated)
	from     string // who a refusal says it's from ("": host)
	listApps string // "yes", "no" (silent), "error"
	apps     [][2]string
	prompts  int
	keys     []string
	keyTimes []time.Time
	probes   []string
	launches []string
	asks     int
	opens    int      // remote WebSocket connections asked for
	closes   int      // and of those it took, the ones that ended
	noToken  bool     // lets a new client in without issuing a token
	onPrompt func()   // run as the TV asks, before it lets the client in
	links    []string // ed.apps.launch: "<appId> <action_type> <metaTag>"
	sent     []string // every message, as it came
	ws       *wstest.Server
	infoSrv  *httptest.Server
	tlsSrv   *httptest.Server

	beforeKey func() // test-only gate before recording a received key, with mu held
}

func newFakeTV(t *testing.T) *fakeTV {
	tv := &fakeTV{t: t, power: "on", tokens: map[string]bool{}, next: "12345678", listApps: "yes",
		apps: [][2]string{{"111299001912", "YouTube"}, {"3201907018807", "Netflix"}, {"org.tizen.browser", "Internet"}}}
	tv.infoSrv = httptest.NewServer(http.HandlerFunc(tv.serveInfo))
	t.Cleanup(tv.infoSrv.Close)
	var h http.Handler
	tv.ws, h = wstest.Handler(t, tv.open, tv.text)
	mux := http.NewServeMux()
	mux.Handle("/api/v2/channels/samsung.remote.control", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tv.mu.Lock()
		on := tv.power == "on"
		tv.opens++
		tv.mu.Unlock()
		if !on {
			http.Error(w, "standby", http.StatusServiceUnavailable)
			return
		}
		h.ServeHTTP(w, r) // until the connection ends
		tv.mu.Lock()
		tv.closes++
		tv.mu.Unlock()
	}))
	mux.HandleFunc("/api/v2/applications/", tv.serveApp)
	tv.tlsSrv = httptest.NewTLSServer(mux)
	t.Cleanup(tv.tlsSrv.Close)
	return tv
}

// driver is the driver for this TV, set up as "living".
func (tv *fakeTV) driver() *Driver {
	d := New(device.Config{Name: "living", Kind: "samsung", Host: "127.0.0.1",
		Fields: map[string]string{"mac": "02:00:00:00:00:30"}}).(*Driver)
	d.infoPort, d.tlsPort = port(tv.infoSrv), port(tv.tlsSrv)
	d.volume = func(ctx context.Context, host string) (int, bool, error) { return 15, true, nil }
	return d
}

func port(s *httptest.Server) string {
	_, p, _ := net.SplitHostPort(s.Listener.Addr().String())
	return p
}

func (tv *fakeTV) serveInfo(w http.ResponseWriter, r *http.Request) {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	if body, ok := strings.CutPrefix(tv.info, "="); ok {
		fmt.Fprint(w, body)
		return
	}
	switch tv.info {
	case "text":
		fmt.Fprint(w, "<html>Service Unavailable</html>")
	case "no_device":
		fmt.Fprint(w, `{"name": "x"}`)
	default:
		fmt.Fprintf(w, `{"device": {"PowerState": %q, "name": "[TV] Q60", "modelName": "QE55", "wifiMac": "02:00:00:00:00:30"}}`, tv.power)
	}
}

func (tv *fakeTV) serveApp(w http.ResponseWriter, r *http.Request) {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	id := strings.TrimPrefix(r.URL.Path, "/api/v2/applications/")
	if r.Method == http.MethodGet {
		tv.probes = append(tv.probes, id)
	}
	for _, a := range tv.apps {
		if a[0] == id {
			if r.Method == http.MethodPost {
				tv.launches = append(tv.launches, id)
				fmt.Fprint(w, "true")
				return
			}
			fmt.Fprintf(w, `{"id": %q, "name": %q, "running": false, "visible": false}`, id, a[1])
			return
		}
	}
	w.WriteHeader(http.StatusNotFound)
	fmt.Fprint(w, `{"code": 404, "message": "Not found error.", "status": 404}`)
}

// set changes the TV while it may be serving.
func (tv *fakeTV) set(f func()) {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	f()
}

func send(c *wstest.Conn, v any) {
	b, _ := json.Marshal(v)
	c.Text(string(b))
}

// open lets a client in with the token it knows, or asks (a prompt) and issues one.
func (tv *fakeTV) open(c *wstest.Conn, r *http.Request) {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	token := r.URL.Query().Get("token")
	if r.URL.Query().Get("name") != "QmVhbQ==" {
		tv.t.Errorf("the client called itself %q", r.URL.Query().Get("name"))
	}
	data := map[string]any{"clients": []any{}}
	if !tv.tokens[token] {
		tv.prompts++
		if tv.deny != "" {
			from := "host"
			if tv.from != "" {
				from = tv.from
			}
			send(c, map[string]any{"event": tv.deny, "from": from, "detail": tv.extra, "token": "31415926",
				"data": map[string]any{"extra": tv.extra}})
			c.Frame(wstest.OpClose, true, []byte{0x03, 0xe8})
			return
		}
		if tv.onPrompt != nil {
			tv.onPrompt()
		}
		if !tv.noToken {
			tv.tokens[tv.next] = true
			data["token"] = tv.next
		}
	}
	send(c, map[string]any{"event": "ms.channel.connect", "from": "host", "data": data})
	send(c, map[string]any{"event": "ed.edenTV.update", "data": map[string]any{}})
}

func (tv *fakeTV) text(c *wstest.Conn, text string) {
	var req struct {
		Method string         `json:"method"`
		Params map[string]any `json:"params"`
	}
	json.Unmarshal([]byte(text), &req)
	tv.mu.Lock()
	defer tv.mu.Unlock()
	tv.sent = append(tv.sent, text)
	switch {
	case req.Method == "ms.remote.control" && req.Params["Cmd"] == "Click":
		if tv.beforeKey != nil {
			tv.beforeKey()
		}
		tv.keys = append(tv.keys, fmt.Sprint(req.Params["DataOfCmd"]))
		tv.keyTimes = append(tv.keyTimes, time.Now())
	case req.Method == "ms.channel.emit" && req.Params["event"] == "ed.apps.launch":
		d, _ := req.Params["data"].(map[string]any)
		tv.links = append(tv.links, fmt.Sprint(d["appId"], " ", d["action_type"], " ", d["metaTag"]))
	case req.Method == "ms.channel.emit" && req.Params["event"] == "ed.installedApp.get":
		tv.asks++
		switch tv.listApps {
		case "error":
			send(c, map[string]any{"event": "ms.error", "data": map[string]any{"message": "no"}})
		case "yes":
			c.Text("not json")
			var list []any
			for _, a := range tv.apps {
				list = append(list, map[string]any{"appId": a[0], "name": a[1]})
			}
			list = append(list, map[string]any{"appId": "", "name": "no id"})
			send(c, map[string]any{"event": "ed.installedApp.get", "data": map[string]any{"data": list}})
		}
	}
}

func (tv *fakeTV) state() (keys, probes, launches []string, prompts, asks int) {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	return append([]string(nil), tv.keys...), append([]string(nil), tv.probes...),
		append([]string(nil), tv.launches...), tv.prompts, tv.asks
}

// fresh empties the scratch config, keys and state.
func fresh(t *testing.T, config string) {
	t.Helper()
	for _, d := range []string{os.Getenv("XDG_CONFIG_HOME"), os.Getenv("XDG_STATE_HOME")} {
		os.RemoveAll(d)
	}
	dir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "beam")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SAMSUNGTV_HOST", "")
}

const living = "default = \"living\"\ntv.living.kind = \"samsung\"\ntv.living.host = \"127.0.0.1\"\n"

func connect(t *testing.T, d *Driver) *session {
	t.Helper()
	s, err := d.Connect(context.Background(), device.PairIfNeeded)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s.(*session)
}

func TestKeyCodes(t *testing.T) {
	for in, want := range map[string]string{"back": "KEY_RETURN", "ok": "KEY_ENTER", "Select": "KEY_ENTER",
		"volumeup": "KEY_VOLUP", "channeldown": "KEY_CHDOWN", "input": "KEY_SOURCE", "fastforward": "KEY_FF",
		"rew": "KEY_REWIND", "blue": "KEY_CYAN", "up": "KEY_UP", "KEY_MENU": "KEY_MENU", "key_tools": "KEY_TOOLS"} {
		if got := keyCode(in); got != want {
			t.Errorf("keyCode(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStatus(t *testing.T) {
	fresh(t, living)
	tv := newFakeTV(t)
	ctx := context.Background()
	st, err := connect(t, tv.driver()).Status(ctx)
	if err != nil || st.Name != "[TV] Q60 QE55" || st.Power != "on" || !st.Volume.Known || st.Volume.Level != 15 ||
		!st.Answered.Power || !st.Answered.Volume || st.Answered.App {
		t.Errorf("on: %+v, %v", st, err)
	}
	// it saved the MAC
	if b, _ := os.ReadFile(config.ConfigFile()); !strings.Contains(string(b), "mac = '02:00:00:00:00:30'") {
		t.Errorf("config after status: %q", b)
	}
	tv.set(func() { tv.power = "standby" })
	st, err = connect(t, tv.driver()).Status(ctx)
	if !errors.Is(err, device.ErrOff) || st.Power != "standby" || st.Answered.Volume {
		t.Errorf("standby: %+v, %v", st, err)
	}
	tv.set(func() { tv.power, tv.info = "on", "no_device" })
	if st, err = connect(t, tv.driver()).Status(ctx); err != nil || st.Name != "? " || st.Power != "on" {
		t.Errorf("no device: %+v, %v", st, err)
	}
	tv.set(func() { tv.info = "text" })
	_, err = connect(t, tv.driver()).Status(ctx)
	if !errors.Is(err, device.ErrUnreachable) || err.Error() != "TV at 127.0.0.1 not reachable. Is it on? Try: beam on" {
		t.Errorf("not JSON: %v", err)
	}
	// the volume's failure is dlna's, in its voice
	tv.set(func() { tv.info = "" })
	d := tv.driver()
	d.volume = func(ctx context.Context, host string) (int, bool, error) { return 0, false, errors.New("no answer") }
	var te *device.ToolError
	if _, err = connect(t, d).Status(ctx); !errors.As(err, &te) || err.Error() != "dlna: no answer" {
		t.Errorf("dlna failing: %v", err)
	}
}

func TestStatusUnderAnOverrideSavesNothing(t *testing.T) {
	fresh(t, "default = \"living\"\ntv.living.kind = \"samsung\"\ntv.living.host = \"127.0.0.9\"\n")
	tv := newFakeTV(t)
	t.Setenv("SAMSUNGTV_HOST", "127.0.0.1")
	before, _ := os.ReadFile(config.ConfigFile())
	if _, err := connect(t, tv.driver()).Status(context.Background()); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(config.ConfigFile()); string(after) != string(before) {
		t.Errorf("config changed: %q", after)
	}
}

// The first key pairs (a prompt) and saves a private token; the next command gets in
// with it, unasked; keys are a gap apart.
func TestKeysPairOnce(t *testing.T) {
	fresh(t, living)
	tv := newFakeTV(t)
	ctx := context.Background()
	s := connect(t, tv.driver())
	var sent []time.Time
	for _, k := range []device.Key{"up", "back", "KEY_HDMI2"} {
		sent = append(sent, sendKeyAt(t, s, k))
	}
	wantKeyGaps(t, sent)
	s.Close()
	tok := filepath.Join(config.KeysDir(), "living.samsung-token")
	st, err := os.Stat(tok)
	if b, _ := os.ReadFile(tok); err != nil || string(b) != "12345678" || st.Mode().Perm() != 0o600 {
		t.Fatalf("token %q, %v", b, err)
	}
	s = connect(t, tv.driver())
	if err := s.Key(ctx, "down"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	keys, _, _, prompts, _ := tv.state()
	if strings.Join(keys, " ") != "KEY_UP KEY_RETURN KEY_HDMI2 KEY_DOWN" || prompts != 1 {
		t.Errorf("keys %v, prompts %d", keys, prompts)
	}
}

// Record the sender's timestamp, set after the actual WebSocket send returns.
// Check the time belongs to this Key call rather than trusting a stale timestamp.
func sendKeyAt(t *testing.T, s *session, key device.Key) time.Time {
	t.Helper()
	began := time.Now()
	if err := s.Key(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	ended := time.Now()
	if s.lastKey.Before(began) || s.lastKey.After(ended) {
		t.Fatalf("key %s timestamp %v is outside its send call [%v, %v]", key, s.lastKey, began, ended)
	}
	return s.lastKey
}

func wantKeyGaps(t *testing.T, sent []time.Time) {
	t.Helper()
	for i := 1; i < len(sent); i++ {
		if gap := sent[i].Sub(sent[i-1]); gap < 200*time.Millisecond {
			t.Errorf("sender key %d went %v after key %d, want at least 200ms", i+1, gap, i)
		}
	}
}

// Delay processing of the first key until all three have been sent. Like a
// descheduled simulator, its single reader catches up on buffered frames.
func TestKeysPacedWithDelayedReceiver(t *testing.T) {
	fresh(t, living)
	tv := newFakeTV(t)
	token := "12345678"
	if err := config.WritePrivate(filepath.Join(config.KeysDir(), "living.samsung-token"), []byte(token)); err != nil {
		t.Fatal(err)
	}
	first, allRead := make(chan struct{}), make(chan struct{})
	gate, release := context.WithCancel(t.Context())
	defer release()
	var once sync.Once
	reads := 0 // only the receiver callback, with tv.mu held
	tv.set(func() {
		tv.tokens[token] = true
		tv.beforeKey = func() {
			once.Do(func() {
				close(first)
				<-gate.Done()
			})
			reads++
			if reads == 3 {
				close(allRead)
			}
		}
	})

	s := connect(t, tv.driver())
	var sent []time.Time
	for _, key := range []device.Key{"up", "down", "left"} {
		sent = append(sent, sendKeyAt(t, s, key))
		if len(sent) == 1 {
			select {
			case <-first:
			case <-time.After(5 * time.Second):
				t.Fatal("receiver never reached the first key")
			}
		}
	}
	wantKeyGaps(t, sent)

	released := time.Now()
	release()
	select {
	case <-allRead:
	case <-time.After(5 * time.Second):
		t.Fatal("receiver did not catch up with the three keys")
	}
	s.Close()
	tv.mu.Lock()
	keys, arrived := append([]string(nil), tv.keys...), append([]time.Time(nil), tv.keyTimes...)
	opens := tv.opens
	tv.mu.Unlock()
	if strings.Join(keys, " ") != "KEY_UP KEY_DOWN KEY_LEFT" || opens != 1 {
		t.Fatalf("keys %v over %d connections", keys, opens)
	}
	if len(arrived) != len(sent) || arrived[0].Before(released) {
		t.Fatalf("receiver processed a key before its gate opened: %v", arrived)
	}
	t.Logf("sender gaps %v, %v; receiver gaps %v, %v", sent[1].Sub(sent[0]), sent[2].Sub(sent[1]),
		arrived[1].Sub(arrived[0]), arrived[2].Sub(arrived[1]))
}

// A refusal says the TV's event, as samsungtv did, and nothing else the TV sent; the old
// token stays.
func TestRefusedSaysOnlyTheEvent(t *testing.T) {
	fresh(t, living)
	tv := newFakeTV(t)
	tok := filepath.Join(config.KeysDir(), "living.samsung-token")
	if err := config.WritePrivate(tok, []byte("87654321")); err != nil {
		t.Fatal(err)
	}
	for _, event := range []string{"ms.channel.unauthorized", "ms.channel.timeOut"} {
		tv.set(func() { tv.deny, tv.extra = event, "31415926 https://example.com/private" })
		err := connect(t, tv.driver()).Key(context.Background(), "up")
		want := "TV at 127.0.0.1 didn't take the key press ({'event': '" + event + "', 'from': 'host'}). Is it on and paired?"
		if !errors.Is(err, device.ErrNotPaired) || err == nil || err.Error() != want {
			t.Errorf("%s: %v", event, err)
		}
		if b, _ := os.ReadFile(tok); string(b) != "87654321" {
			t.Errorf("%s: the token is now %q", event, b)
		}
	}
	tv.set(func() { tv.deny, tv.from = "ms.channel.weird", tv.extra })
	if err := connect(t, tv.driver()).Key(context.Background(), "up"); err == nil ||
		strings.Contains(err.Error(), "31415926") || !strings.Contains(err.Error(), "'ms.channel.weird'") {
		t.Errorf("another event: %v", err)
	}
}

// What a key says when the connection fails: never the token (it's in the link).
func TestKeyFailuresNeverSayTheToken(t *testing.T) {
	fresh(t, living)
	tv := newFakeTV(t)
	tok := filepath.Join(config.KeysDir(), "living.samsung-token")
	config.WritePrivate(tok, []byte("27182818"))
	tv.set(func() { tv.tokens["27182818"] = true })
	tv.set(func() { tv.power = "standby" }) // the WebSocket says 503
	err := connect(t, tv.driver()).Key(context.Background(), "up")
	if err == nil || !strings.Contains(err.Error(), "(Handshake status 503 Service Unavailable)") ||
		strings.Contains(err.Error(), "27182818") {
		t.Errorf("standby: %v", err)
	}
	// nothing listens
	d := tv.driver()
	d.tlsPort = port(tv.infoSrv)
	tv.infoSrv.Close()
	err = connect(t, d).Key(context.Background(), "up")
	if !refusedKeyDiagnostic(err, "27182818", syscall.ECONNREFUSED) {
		t.Errorf("refused: %v", err)
	}
	// a TV that never says anything
	tv.set(func() { tv.power = "on" })
	tv.ws.Deaf = true
	old := connectWait
	connectWait = 300 * time.Millisecond
	defer func() { connectWait = old }()
	err = connect(t, tv.driver()).Key(context.Background(), "up")
	if !errors.Is(err, device.ErrNoAnswer) || !strings.Contains(err.Error(), "(Connection timed out)") {
		t.Errorf("silent: %v", err)
	}
}

// The expectation is independent of the code producing the diagnostic. Both
// Unix errno values are exercised even when this test runs on only one OS.
func refusedKeyDiagnostic(err error, token string, errno syscall.Errno) bool {
	if err == nil {
		return false
	}
	message := err.Error()
	refused := fmt.Sprintf("([Errno %d] Connection refused)", int(errno))
	return !strings.Contains(message, token) &&
		(strings.Contains(message, refused) || strings.Contains(message, "(Connection refused)"))
}

func TestRefusedKeyDiagnosticUsesPlatformErrno(t *testing.T) {
	const token = "27182818"
	for _, tc := range []struct {
		name, reason string
		errno        syscall.Errno
		want         bool
	}{
		{"Linux", "[Errno 111] Connection refused", 111, true},
		{"Darwin", "[Errno 61] Connection refused", 61, true},
		{"legacy refusal", "Connection refused", 61, true},
		{"wrong platform", "[Errno 111] Connection refused", 61, false},
		{"wrong wording", "[Errno 111] Connection timed out", 111, false},
		{"leaked token", "[Errno 111] Connection refused) token=" + token + " (", 111, false},
		{"unrelated error", "Connection timed out", 61, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := fmt.Errorf("TV at 127.0.0.1 didn't take the key press (%s). Is it on and paired?", tc.reason)
			if got := refusedKeyDiagnostic(err, token, tc.errno); got != tc.want {
				t.Errorf("refusal match = %v, want %v", got, tc.want)
			}
		})
	}
	if refusedKeyDiagnostic(nil, token, syscall.ECONNREFUSED) {
		t.Error("accepted a missing refusal diagnostic")
	}
}

func TestApps(t *testing.T) {
	fresh(t, living)
	tv := newFakeTV(t)
	ctx := context.Background()
	apps, err := connect(t, tv.driver()).Apps(ctx)
	var names []string
	for _, a := range apps {
		names = append(names, a.Name)
	}
	if err != nil || strings.Join(names, ",") != "Internet,Netflix,YouTube" {
		t.Errorf("listed: %v, %v", names, err)
	}
	note := filepath.Join(config.StateDir(), "samsung-unlisted-127.0.0.1")
	tv.set(func() { tv.listApps = "error" })
	s := connect(t, tv.driver())
	if _, err := s.Apps(ctx); !errors.Is(err, device.ErrUnsupported) {
		t.Errorf("ms.error: %v", err)
	}
	if _, err := os.Stat(note); err != nil || !s.wontList() {
		t.Errorf("the note: %v", err)
	}
	if f := s.FallbackApps(); len(f) == 0 || f[0] != (device.App{ID: "3201907018807", Name: "Netflix"}) {
		t.Errorf("fallback: %v", f[:1])
	}
	tv.set(func() { tv.listApps = "yes" })
	if _, err := connect(t, tv.driver()).Apps(ctx); err != nil || fileExists(note) {
		t.Errorf("listed again: %v, the note there %v", err, fileExists(note))
	}
	// a TV that doesn't answer: unlisted, and nothing noted
	d := tv.driver()
	d.tlsPort = "1"
	if _, err := connect(t, d).Apps(ctx); !errors.Is(err, device.ErrUnsupported) || fileExists(note) {
		t.Errorf("unreachable: %v, note %v", err, fileExists(note))
	}
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func TestResolveAndLaunch(t *testing.T) {
	fresh(t, living)
	tv := newFakeTV(t)
	ctx := context.Background()
	for _, c := range []struct {
		words      string
		id, name   string
		probes     string
		asks       int
		launchErr  string
		launchedID string
	}{
		{"netflix", "3201907018807", "Netflix", "3201907018807", 0, "", "3201907018807"},
		{"internet", "org.tizen.browser", "Internet", "org.tizen.browser", 0, "", "org.tizen.browser"},
		{"tizen.br", "org.tizen.browser", "Internet", "", 1, "", "org.tizen.browser"},
		{"tube", "111299001912", "YouTube", "", 1, "", "111299001912"},
		{"3201512006785", "3201512006785", "Prime Video", "", 0, "the TV doesn't have Prime Video", ""},
		{"disney", "3202204027038", "Disney+", "3202204027038 3202009021709 3201901017640", 1, "the TV doesn't have Disney+", ""},
		{"com.example.nope", "com.example.nope", "com.example.nope", "", 1, "the TV doesn't have com.example.nope", ""},
	} {
		tv.mu.Lock()
		tv.probes, tv.launches, tv.asks = nil, nil, 0
		tv.mu.Unlock()
		s := connect(t, tv.driver())
		a, err := s.Resolve(ctx, strings.Fields(c.words))
		if err != nil || a.ID != c.id || a.Name != c.name {
			t.Errorf("%s: resolved %v, %v", c.words, a, err)
			continue
		}
		err = s.Launch(ctx, a, nil)
		if (err == nil) != (c.launchErr == "") || err != nil && err.Error() != c.launchErr {
			t.Errorf("%s: launch %v, want %q", c.words, err, c.launchErr)
		}
		_, probes, launches, _, asks := tv.state()
		if strings.Join(probes, " ") != c.probes || asks != c.asks || strings.Join(launches, "") != c.launchedID {
			t.Errorf("%s: probes %v, asks %d, launches %v", c.words, probes, asks, launches)
		}
	}
	if err := connect(t, tv.driver()).Launch(ctx, device.App{ID: "x"}, device.Params{"a": 1}); !errors.Is(err, device.ErrUnsupported) {
		t.Errorf("params: %v", err)
	}
	// a TV that's off: said with the name as asked
	d := tv.driver()
	d.tlsPort = "1"
	s := connect(t, d)
	a, _ := s.Resolve(ctx, []string{"net"})
	if err := s.Launch(ctx, a, nil); err == nil ||
		err.Error() != "couldn't launch net: TV unreachable or feature not supported on this model." {
		t.Errorf("off: %v", err)
	}
}

func TestWakeAndTurnOff(t *testing.T) {
	fresh(t, living)
	tv := newFakeTV(t)
	ctx := context.Background()
	d := tv.driver()
	if msg, err := d.Wake(ctx); msg != "already on" || err != nil {
		t.Errorf("on: %q, %v", msg, err)
	}
	tv.set(func() { tv.power = "standby" })
	if msg, err := d.Wake(ctx); msg != wakeNote || err != nil {
		t.Errorf("standby: %q, %v", msg, err)
	}
	if msg, err := d.TurnOff(ctx); msg != "already off" || err != nil {
		t.Errorf("off in standby: %q, %v", msg, err)
	}
	d.mac = ""
	if _, err := d.Wake(ctx); err == nil || err.Error() != "no MAC address saved yet; run beam status once while the TV is on" {
		t.Errorf("no MAC: %v", err)
	}
	t.Setenv("SAMSUNGTV_HOST", "127.0.0.9")
	if _, err := d.Wake(ctx); err == nil || !strings.Contains(err.Error(), "SAMSUNGTV_HOST points elsewhere") {
		t.Errorf("elsewhere: %v", err)
	}
	t.Setenv("SAMSUNGTV_HOST", "")
	tv.set(func() { tv.power, tv.info = "on", "no_device" })
	if _, err := d.TurnOff(ctx); err == nil || !strings.Contains(err.Error(), "isn't a device description") {
		t.Errorf("no device: %v", err)
	}
	tv.set(func() { tv.info = "" })
	if msg, err := d.TurnOff(ctx); msg != "" || err != nil {
		t.Errorf("off: %q, %v", msg, err)
	}
	if keys, _, _, _, _ := tv.state(); strings.Join(keys, " ") != "KEY_POWER" {
		t.Errorf("keys %v", keys)
	}
}

// SAMSUNGTV_HOST at another address has a token of its own, which moves to the TV's own
// file once that address is the one set up.
func TestOverrideToken(t *testing.T) {
	fresh(t, "default = \"living\"\ntv.living.kind = \"samsung\"\ntv.living.host = \"127.0.0.9\"\n")
	d := New(device.Config{Name: "living", Kind: "samsung", Host: "127.0.0.9"}).(*Driver)
	t.Setenv("SAMSUNGTV_HOST", "127.0.0.1")
	own := filepath.Join(config.KeysDir(), "override-127.0.0.1.token")
	if f, _ := d.tokenFile(); f != own {
		t.Errorf("override: %s", f)
	}
	config.WritePrivate(own, []byte("11223344"))
	t.Setenv("SAMSUNGTV_HOST", "")
	d.host = "127.0.0.1"
	main := filepath.Join(config.KeysDir(), "living.samsung-token")
	if f, err := d.tokenFile(); f != main || err != nil || fileExists(own) {
		t.Errorf("moved: %s, %v, still there %v", f, err, fileExists(own))
	}
	if b, _ := os.ReadFile(main); string(b) != "11223344" {
		t.Errorf("token %q", b)
	}
}

func TestTighten(t *testing.T) {
	fresh(t, living)
	d := New(device.Config{Name: "living", Kind: "samsung", Host: "127.0.0.1"}).(*Driver)
	main := filepath.Join(config.KeysDir(), "living.samsung-token")
	config.WritePrivate(main, []byte("1"))
	os.Chmod(main, 0o644)
	os.Chmod(config.KeysDir(), 0o755)
	d.Connect(context.Background(), device.PairIfNeeded)
	st, _ := os.Stat(main)
	dir, _ := os.Stat(config.KeysDir())
	if st.Mode().Perm() != 0o600 || dir.Mode().Perm() != 0o700 {
		t.Errorf("modes %v %v", st.Mode(), dir.Mode())
	}
}

func TestInputs(t *testing.T) {
	fresh(t, living)
	tv := newFakeTV(t)
	ctx := context.Background()
	s := connect(t, tv.driver())
	if _, err := s.Inputs(ctx); !errors.Is(err, device.ErrUnsupported) {
		t.Errorf("inputs: %v", err)
	}
	if err := s.InputMenu(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.SetInput(ctx, device.Input{ID: "HDMI_3"}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if keys, _, _, _, _ := tv.state(); strings.Join(keys, " ") != "KEY_SOURCE KEY_HDMI3" {
		t.Errorf("keys %v", keys)
	}
}

// opened is how many remote WebSocket connections were asked for.
func (tv *fakeTV) opened() int {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	return tv.opens
}

// Status, the volume, mute, on and off (of a TV that's off) use REST and DLNA only: they
// never open the remote WebSocket, so they never make the pairing prompt appear.
func TestOnlyKeysAndAppsOpenTheRemote(t *testing.T) {
	fresh(t, living)
	tv := newFakeTV(t)
	ctx := context.Background()
	d := tv.driver()
	d.setVolume = func(ctx context.Context, host string, level int) error { return nil }
	d.setMute = func(ctx context.Context, host string, on bool) error { return nil }
	s := connect(t, d)
	if _, err := s.Status(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Volume(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.SetVolume(ctx, device.VolumeChange{To: 5}); err != nil {
		t.Fatal(err)
	}
	if err := s.Mute(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := s.Power(ctx, true); err != nil {
		t.Fatal(err)
	}
	tv.set(func() { tv.power = "standby" })
	if err := s.Power(ctx, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Status(ctx); !errors.Is(err, device.ErrOff) {
		t.Fatal(err)
	}
	if n := tv.opened(); n != 0 {
		t.Errorf("opened the remote %d times", n)
	}
	tv.set(func() { tv.power = "on" })
	if err := s.Key(ctx, "up"); err != nil || tv.opened() != 2 {
		t.Errorf("a key: %v, opened %d", err, tv.opened())
	}
}

// The TV's TLS is Python's: 1.2 at least, and Go's forward-secret suites, not the RSA key
// exchange ws.TLSConfig adds for old LG TVs.
func TestTLSIsTwelveAtLeast(t *testing.T) {
	for _, h := range []string{"127.0.0.1", "tv.local"} {
		cfg := tlsConfig(h)
		if cfg.MinVersion < tls.VersionTLS12 || cfg.CipherSuites != nil || !cfg.InsecureSkipVerify {
			t.Errorf("%s: min %x, suites %v", h, cfg.MinVersion, cfg.CipherSuites)
		}
	}
	if tlsConfig("tv.local").ServerName != "tv.local" || tlsConfig("127.0.0.1").ServerName != "" {
		t.Error("server name")
	}
}

// A first pairing waits longer than a connection with a saved token.
func TestConnectWaits(t *testing.T) {
	if connectWait != 10*time.Second || pairWait != 45*time.Second || pairDialWait != 25*time.Second {
		t.Fatalf("waits %v %v %v, want 10s for a reconnect and 25s to open plus 45s to pair", connectWait, pairDialWait, pairWait)
	}
	fresh(t, living)
	tv := newFakeTV(t)
	tv.ws.Deaf = true
	oc, op := connectWait, pairWait
	connectWait, pairWait = 100*time.Millisecond, 900*time.Millisecond
	defer func() { connectWait, pairWait = oc, op }()
	took := func() time.Duration {
		start := time.Now()
		if err := connect(t, tv.driver()).Key(context.Background(), "up"); !errors.Is(err, device.ErrNoAnswer) {
			t.Fatalf("silent: %v", err)
		}
		return time.Since(start)
	}
	if d := took(); d < 800*time.Millisecond {
		t.Errorf("without a token it waited %v, want pairWait", d)
	}
	config.WritePrivate(filepath.Join(config.KeysDir(), "living.samsung-token"), []byte("27182818"))
	if d := took(); d > 600*time.Millisecond {
		t.Errorf("with a token it waited %v, want connectWait", d)
	}
}

// An address url.Parse would refuse never puts the token (or the URL) in the error, or
// the log.
func TestOddAddressesNeverSayTheToken(t *testing.T) {
	fresh(t, living)
	t.Setenv("BEAM_DEBUG", "1")
	log := beamlog.Path()
	for _, h := range []string{"fe80::1%lo", "a b", "a%zz", "1.2.3.4%"} {
		d := New(device.Config{Name: "living", Kind: "samsung", Host: h}).(*Driver)
		d.infoPort, d.tlsPort = "1", "1"
		config.WritePrivate(filepath.Join(config.KeysDir(), "living.samsung-token"), []byte("27182818"))
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := connect(t, d).Key(ctx, "HOME")
		cancel()
		logged, _ := os.ReadFile(log)
		if err == nil || strings.Contains(err.Error(), "27182818") || strings.Contains(err.Error(), "token=") ||
			strings.Contains(string(logged), "27182818") {
			t.Errorf("%q: %v\nlog: %s", h, err, logged)
		}
		// the address is in the redacted part of the line
		if !strings.Contains(string(logged), "samsung: connecting: "+h) {
			t.Errorf("%q: not logged as it should be:\n%s", h, logged)
		}
	}
	// an error url's package made, which quotes the URL, never comes through either
	ue := &url.Error{Op: "parse", URL: "wss://h:8002/x?token=27182818", Err: errors.New("invalid")}
	if err := dialErr(fmt.Errorf("dial: %w", ue)); strings.Contains(err.Error(), "27182818") || !errors.Is(err, device.ErrCantDo) {
		t.Errorf("url.Error: %v", err)
	}
}

func TestGuestHandshakeNeverReplacesTheSavedPairing(t *testing.T) {
	for _, reply := range []string{"saved-token", "different-token"} {
		name := "same"
		if strings.HasPrefix(reply, "different") {
			name = "changed"
		}
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "token")
			if err := os.WriteFile(path, []byte("saved-token"), 0600); err != nil {
				t.Fatal(err)
			}
			before, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			ch := &channel{msgs: make(chan string, 1), done: make(chan struct{})}
			raw, _ := json.Marshal(map[string]any{"event": "ms.channel.connect", "data": map[string]any{"token": reply}})
			ch.msgs <- string(raw)
			s := &session{d: &Driver{fixedHost: true}, mode: device.PairNever}
			_, err = s.handshake(t.Context(), ch, time.Second, path)
			if (reply == "saved-token" && err != nil) || (reply != "saved-token" && !errors.Is(err, device.ErrNotPaired)) {
				t.Fatalf("restricted handshake result: %v", err)
			}
			after, statErr := os.Stat(path)
			data, readErr := os.ReadFile(path)
			if statErr != nil || readErr != nil || string(data) != "saved-token" || !os.SameFile(before, after) {
				t.Fatal("restricted handshake wrote the pairing file")
			}
		})
	}
}
