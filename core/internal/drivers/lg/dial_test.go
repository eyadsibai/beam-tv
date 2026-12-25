package lg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/urlopen"
	"github.com/eyadsibai/rimokon/core/internal/shared/ws"
	"github.com/eyadsibai/rimokon/core/internal/shared/ws/wstest"
)

// fakeDIAL is a TV's DIAL server for its YouTube app, as the LG simulator has it: one
// started over SSAP says "running" with an empty additionalData until a DIAL launch
// re-attaches it (unless reattach is off), and DELETE .../run stops it.
type fakeDIAL struct {
	mu       sync.Mutex
	running  bool
	started  bool   // DIAL launched it
	fresh    bool   // its current run began with a DIAL launch (not over SSAP)
	refuse   bool   // DELETE answers 403
	goneOn   string // request that answers 404; on DELETE the app has just exited
	screen   string
	reattach bool
	noScreen bool // never names a screen (an app stuck starting)
	errors   int  // requests to answer 503
	noPOST   bool // a launch answers 503
	after    int  // how many requests after each launch answer 503
	stale    int  // for so many looks it says "stopped", with the screen it had before
	stays    bool // DELETE is answered, but it runs on
	log      []string
}

func (d *fakeDIAL) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.errors > 0 {
		d.errors--
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/apps/YouTube":
		if d.goneOn == http.MethodGet {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		state, extra := "stopped", ""
		if d.running {
			state = "running"
			screen := ""
			if d.screen != "" {
				screen = "<screenId>" + d.screen + "</screenId>"
			}
			if d.stale > 0 {
				d.stale--
				state, screen = "stopped", "<screenId>old</screenId>"
			}
			extra = `<link rel="run" href="run"/><additionalData>` + screen + `</additionalData>`
		}
		fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>`+"\n"+
			`<service xmlns="urn:dial-multiscreen-org:schemas:dial" dialVer="1.7"><name>YouTube</name>`+
			`<options allowStop="true"/><state>%s</state>%s</service>`, state, extra)
	case r.Method == http.MethodPost && r.URL.Path == "/apps/YouTube":
		d.log = append(d.log, "POST")
		if d.goneOn == http.MethodPost {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if d.noPOST {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		d.errors = d.after
		if !d.running {
			d.fresh = true
		}
		if !d.noScreen && d.screen == "" && (d.fresh || d.reattach) {
			d.screen = "screen" + strconv.Itoa(len(d.log))
		}
		d.running, d.started = true, true
		w.WriteHeader(http.StatusCreated)
	case r.Method == http.MethodDelete && r.URL.Path == "/apps/YouTube/run":
		d.log = append(d.log, "DELETE")
		if d.refuse {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if d.goneOn == http.MethodDelete {
			d.running, d.started, d.fresh, d.screen = false, false, false, ""
			d.goneOn = ""
		}
		if !d.running {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if d.stays {
			return
		}
		d.running, d.started, d.fresh, d.screen = false, false, false, ""
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (d *fakeDIAL) requests() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string{}, d.log...)
}

// serveDIAL serves d as the DIAL server on 127.0.0.1, for the length of the test.
func serveDIAL(t *testing.T, d *fakeDIAL) { serveDIALOn(t, d, "127.0.0.1") }

func serveDIALOn(t *testing.T, d *fakeDIAL, host string) {
	t.Helper()
	srv := httptest.NewUnstartedServer(d)
	l, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		t.Fatal(err)
	}
	srv.Listener.Close()
	srv.Listener = l
	srv.Start()
	t.Cleanup(srv.Close)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	old := dialPort
	dialPort, _ = strconv.Atoi(port)
	t.Cleanup(func() { dialPort = old })
}

// closingTV is a TV at 127.0.0.1 whose SSAP close answers closeErr (nothing: it closes),
// and the URIs it was asked for.
func closingTV(t *testing.T, closeErr string) (*TV, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var uris []string
	ssap := wstest.New(t, func(c *wstest.Conn, text string) {
		var req struct{ ID, URI string }
		json.Unmarshal([]byte(text), &req)
		mu.Lock()
		uris = append(uris, req.URI)
		mu.Unlock()
		if req.URI == "ssap://system.launcher/close" && closeErr != "" {
			c.Text(fmt.Sprintf(`{"id":%q,"type":"error","error":%q,"payload":{}}`, req.ID, closeErr))
			return
		}
		c.Text(fmt.Sprintf(`{"id":%q,"type":"response","payload":{"returnValue":true}}`, req.ID))
	})
	conn, err := ws.Dial(context.Background(), ssap.WSURL())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conn.Abort)
	tv := &TV{host: "127.0.0.1", ws: conn, pending: map[string]chan message{}, events: make(chan message, 1024), done: make(chan struct{})}
	go tv.read()
	return tv, &uris
}

// What DIAL launched, the TV won't let SSAP close (403): DIAL's DELETE stops it (#147).
func TestCloseFallsBackToDIALOnA403(t *testing.T) {
	d := &fakeDIAL{running: true, started: true, screen: "s"}
	serveDIAL(t, d)
	tv, _ := closingTV(t, "403 access denied")
	if err := closeApp(tv, youtubeApp); err != nil {
		t.Fatal(err)
	}
	if got := d.requests(); !reflect.DeepEqual(got, []string{"DELETE"}) {
		t.Errorf("DIAL got %q", got)
	}
	if d.running {
		t.Error("YouTube still running")
	}
	// beam close's way, the session's Quit, does the same
	d.running, d.started, d.log = true, true, nil
	if err := (&session{tv: tv}).Quit(context.Background(), device.App{ID: youtubeApp}); err != nil {
		t.Fatal(err)
	}
	if got := d.requests(); !reflect.DeepEqual(got, []string{"DELETE"}) {
		t.Errorf("Quit: DIAL got %q", got)
	}
}

func TestCloseKeepsTheRefusalOtherwise(t *testing.T) {
	d := &fakeDIAL{running: true, started: true}
	serveDIAL(t, d)
	for _, c := range []struct {
		app, refusal string
		dialErrors   int
	}{
		{"netflix", "403 access denied", 0},             // an app DIAL doesn't know
		{youtubeApp, "401 insufficient permissions", 0}, // not the 403
		{youtubeApp, "403 access denied", 5},            // DIAL can't stop it either: the 403 is said
	} {
		d.log, d.errors = nil, c.dialErrors
		tv, _ := closingTV(t, c.refusal)
		err := closeApp(tv, c.app)
		var te tvError
		if !errors.As(err, &te) || te.text != c.refusal {
			t.Errorf("%s, %q: got %v", c.app, c.refusal, err)
		}
		if got := d.requests(); len(got) != 0 {
			t.Errorf("%s, %q: DIAL got %q", c.app, c.refusal, got)
		}
		var de *device.Error
		if err := (&session{tv: tv}).Quit(context.Background(), device.App{ID: c.app}); !errors.As(err, &de) ||
			!strings.Contains(err.Error(), c.refusal) {
			t.Errorf("Quit %s, %q: got %v", c.app, c.refusal, err)
		}
	}
}

// The simulated app changes state on a request, not a timer. Keep the same
// number of polls before a restart and the same deadlines relative to it.
const testDialTick = 125 * time.Millisecond

func fastYoutube(t *testing.T) {
	oldTick := dialTick
	dialTick = testDialTick
	t.Cleanup(func() { dialTick = oldTick })
	oldR, oldS := reattach, ytSettle
	reattach, ytSettle = 2, 0
	launchedMu.Lock()
	launched = map[string]time.Time{}
	launchedMu.Unlock()
	t.Cleanup(func() { reattach, ytSettle = oldR, oldS })
}

// A YouTube started over SSAP and left in the background is "running" without a screen
// id: a DIAL launch re-attaches it and names one (#148).
func TestYoutubeScreenReattachesARunningAppWithoutAScreen(t *testing.T) {
	fastYoutube(t)
	d := &fakeDIAL{running: true, reattach: true}
	serveDIAL(t, d)
	screen, err := youtubeScreen("127.0.0.1", 20*time.Second)
	if err != nil || screen == "" {
		t.Fatalf("%q %v", screen, err)
	}
	if got := d.requests(); !reflect.DeepEqual(got, []string{"POST"}) {
		t.Errorf("DIAL got %q", got)
	}
}

// One that won't re-attach is stopped over DIAL and started again.
func TestYoutubeScreenRestartsOneThatWontReattach(t *testing.T) {
	fastYoutube(t)
	d := &fakeDIAL{running: true}
	serveDIAL(t, d)
	start := time.Now()
	screen, err := youtubeScreen("127.0.0.1", 20*time.Second)
	if err != nil || screen == "" {
		t.Fatalf("%q %v", screen, err)
	}
	if got := d.requests(); !reflect.DeepEqual(got, []string{"POST", "DELETE", "POST"}) {
		t.Errorf("DIAL got %q", got)
	}
	if time.Since(start) > 10*time.Second {
		t.Errorf("took %v", time.Since(start))
	}
}

// One already running with a screen id is used as it is: no launch.
func TestYoutubeScreenUsesARunningAppsScreen(t *testing.T) {
	fastYoutube(t)
	d := &fakeDIAL{running: true, started: true, screen: "abc"}
	serveDIAL(t, d)
	if screen, err := youtubeScreen("127.0.0.1", 20*time.Second); screen != "abc" || err != nil {
		t.Fatalf("%q %v", screen, err)
	}
	if got := d.requests(); len(got) != 0 {
		t.Errorf("DIAL got %q", got)
	}
}

// However long DIAL takes, youtubeScreen gives up by its deadline; with time left after
// the re-attach wait, it stops the app and starts it again first.
func TestYoutubeScreenIsBoundedByItsDeadline(t *testing.T) {
	fastYoutube(t)
	d := &fakeDIAL{running: true, noScreen: true}
	serveDIAL(t, d)
	start := time.Now()
	if _, err := youtubeScreen("127.0.0.1", 4*testDialTick); err == nil || !strings.Contains(err.Error(), "didn't give a screen id") {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 7*testDialTick {
		t.Errorf("took %v", took)
	}
	if got := d.requests(); !reflect.DeepEqual(got, []string{"POST", "DELETE", "POST"}) {
		t.Errorf("DIAL got %q", got)
	}
}

// When the re-attach wait outlasts the deadline, the app is never stopped.
func TestYoutubeScreenDoesntStopWhenTheReattachWaitOutlastsTheDeadline(t *testing.T) {
	fastYoutube(t)
	reattach = 10
	d := &fakeDIAL{running: true, noScreen: true}
	serveDIAL(t, d)
	start := time.Now()
	if _, err := youtubeScreen("127.0.0.1", 2*testDialTick); err == nil {
		t.Fatal("no error")
	}
	if took := time.Since(start); took > 5*testDialTick {
		t.Errorf("took %v, past its deadline", took)
	}
	if got := d.requests(); !reflect.DeepEqual(got, []string{"POST"}) {
		t.Errorf("DIAL got %q", got)
	}
}

// An app this process launched moments ago may only be starting: it's launched again,
// never stopped.
func TestYoutubeScreenDoesntStopAnAppItJustLaunched(t *testing.T) {
	fastYoutube(t)
	d := &fakeDIAL{noScreen: true}
	serveDIAL(t, d)
	if _, err := youtubeScreen("127.0.0.1", 2*testDialTick); err == nil {
		t.Fatal("no error")
	}
	if _, err := youtubeScreen("127.0.0.1", 3*testDialTick); err == nil {
		t.Fatal("no error")
	}
	if got := d.requests(); !reflect.DeepEqual(got, []string{"POST", "POST"}) {
		t.Errorf("DIAL got %q", got)
	}
}

// lgtv youtube's "is the TV on?": DIAL answering says so. When DIAL answers 503 and SSAP's
// port listens, the TV's power state decides: on (Active, Screen Off), or off with Quick
// Start+ (Active Standby), or unknown, which is woken. Nothing on SSAP's port is off.
func TestYoutubeTVOnWhenDIALDoesntAnswer(t *testing.T) {
	var ssap net.Listener
	for i := 0; i < 20 && ssap == nil; i++ { // a loopback address of its own, for SSAP's fixed port
		ssap, _ = net.Listen("tcp", fmt.Sprintf("127.%d.77.%d:3001", 64+i, 1+i))
	}
	if ssap == nil {
		t.Skip("no loopback address free for port 3001")
	}
	defer ssap.Close()
	go func() {
		for {
			c, err := ssap.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	host, _, _ := net.SplitHostPort(ssap.Addr().String())
	d := &fakeDIAL{errors: 1000} // DIAL answers 503
	serveDIALOn(t, d, host)
	oldPower, oldApp, oldWait := peekPower, peekApp, dialRetryWait
	t.Cleanup(func() { peekPower, peekApp, dialRetryWait = oldPower, oldApp, oldWait })
	dialRetryWait = 10 * time.Millisecond
	driver := &Driver{port: "3001"}
	power := ""
	peekPower = func(context.Context, tvConf, string, string, bool) (string, string) { return power, "netflix" }
	peekApp = func(context.Context, tvConf, string) string { return "netflix" }
	for _, c := range []struct {
		power string
		on    bool
	}{{"Active", true}, {"Screen Off", true}, {"Screen Saver", true}, {"Active Standby", false}, {"", false}} {
		power = c.power
		on, app := driver.youtubeTVOn(t.Context(), host, true)
		if want := map[bool]string{true: "netflix", false: ""}[c.on]; on != c.on || app != want {
			t.Errorf("DIAL 503, power %q: %v %q", c.power, on, app)
		}
	}
	// A TV that won't say its power state (no key used lately) whose DIAL answers when asked
	// again is on: not woken (#148)
	power = ""
	d.mu.Lock()
	d.errors = 2 // the first ask and one retry
	d.mu.Unlock()
	if on, app := driver.youtubeTVOn(t.Context(), host, true); !on || app != "netflix" {
		t.Errorf("DIAL back on a retry: %v %q", on, app)
	}
	// DIAL answering is on, whatever the power peek would say
	d.mu.Lock()
	d.errors = 0
	d.mu.Unlock()
	if on, app := driver.youtubeTVOn(t.Context(), host, true); !on || app != "netflix" {
		t.Errorf("DIAL answers: %v %q", on, app)
	}
	// Nothing on SSAP's port either: off (the knock says so before any peek)
	ssap.Close()
	d.mu.Lock()
	d.errors = 1000
	d.mu.Unlock()
	peekPower = func(context.Context, tvConf, string, string, bool) (string, string) {
		t.Error("peeked at a TV that doesn't answer")
		return "", ""
	}
	if on, app := driver.youtubeTVOn(t.Context(), host, true); on || app != "" {
		t.Errorf("DIAL 503, nothing on 3001: %v %q", on, app)
	}
}

// peekOn says the power state the TV gave, even when the wait runs out before the app on
// screen comes (as the Python lgtv did); and both when both come.
func TestPeekKeepsThePowerStateAtItsDeadline(t *testing.T) {
	for _, answerApp := range []bool{false, true} {
		ssap := wstest.NewTLS(t, func(c *wstest.Conn, text string) {
			var req struct{ ID, Type, URI string }
			json.Unmarshal([]byte(text), &req)
			switch {
			case req.Type == "register":
				c.Text(`{"id":"register","type":"registered","payload":{"client-key":"k"}}`)
			case strings.HasSuffix(req.URI, "/getPowerState"):
				c.Text(fmt.Sprintf(`{"id":%q,"type":"response","payload":{"returnValue":true,"state":"Active"}}`, req.ID))
			case strings.HasSuffix(req.URI, "/getForegroundAppInfo") && answerApp:
				c.Text(fmt.Sprintf(`{"id":%q,"type":"response","payload":{"returnValue":true,"appId":"netflix"}}`, req.ID))
			}
		})
		host, port, _ := net.SplitHostPort(strings.TrimPrefix(ssap.URL, "https://"))
		conf := tvConf{name: "living", host: host}
		keyfile, err := conf.keyFile()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(keyfile), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(keyfile, []byte("k"), 0o600); err != nil {
			t.Fatal(err)
		}
		tv := &TV{conf: conf, host: host, port: port}
		power, app := peekOn(context.Background(), tv, 1500*time.Millisecond, true, true)
		want := map[bool]string{false: "", true: "netflix"}[answerApp]
		if power != "Active" || app != want {
			t.Errorf("app answered %v: %q %q", answerApp, power, app)
		}
	}
}

func TestAwaitOnUsesPowerWhenDIALIsSilent(t *testing.T) {
	for _, tc := range []struct {
		power     string
		elsewhere bool
		want      error
	}{
		{"Active", false, nil}, {"Screen Off", false, nil}, {"Screen Saver", false, nil}, {"", false, errNoAnswerOff},
		{"Active Standby", false, errNoAnswerOff}, {"Suspend", false, errNoAnswerOff},
		{"Active Standby", true, device.ErrCantDo},
	} {
		name := tc.power
		if tc.elsewhere {
			name += " at override address"
		}
		t.Run(name, func(t *testing.T) {
			ssap := wstest.NewTLS(t, func(c *wstest.Conn, text string) {
				var req struct{ ID, Type, URI string }
				json.Unmarshal([]byte(text), &req)
				switch {
				case req.Type == "register":
					c.Text(`{"id":"register","type":"registered","payload":{"client-key":"k"}}`)
				case strings.HasSuffix(req.URI, "/getPowerState"):
					c.Text(fmt.Sprintf(`{"id":%q,"type":"response","payload":{"returnValue":true,"state":%q}}`, req.ID, tc.power))
				}
			})
			host, port, _ := net.SplitHostPort(strings.TrimPrefix(ssap.URL, "https://"))
			serveDIALOn(t, &fakeDIAL{errors: 1000}, host)
			oldWait := dialRetryWait
			dialRetryWait = time.Millisecond
			t.Cleanup(func() { dialRetryWait = oldWait })
			t.Setenv("LGTV_HOST", host)
			d := &Driver{conf: tvConf{name: "standby", host: host}, port: port}
			if tc.elsewhere {
				t.Setenv("BEAM_TEST_NO_WOL", "1")
				d.conf.host, d.conf.mac = "127.0.0.2", "02:00:00:00:00:01"
			}
			freshKey(t, d.conf, time.Now())
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if err := d.AwaitOn(ctx, func(msg string) { t.Errorf("unexpected wake: %s", msg) }); !errors.Is(err, tc.want) {
				t.Errorf("got %v, want %v", err, tc.want)
			}
		})
	}
}

// The TV answers DIAL but won't stop the app: that's what's said, not "is the TV on?".
func TestYoutubeScreenSaysWhenTheStopIsRefused(t *testing.T) {
	fastYoutube(t)
	d := &fakeDIAL{running: true, refuse: true}
	serveDIAL(t, d)
	_, err := youtubeScreen("127.0.0.1", 20*time.Second)
	if want := "couldn't stop the TV's YouTube app over DIAL to start it again (HTTP Error 403: Forbidden)"; err == nil || err.Error() != want {
		t.Errorf("got %v", err)
	}
}

// A YouTube started over SSAP that won't re-attach gets no screen id from any number of
// DIAL launches: only a fresh start names one.
func TestFakeDIALReattachIsOffForEveryLaunch(t *testing.T) {
	d := &fakeDIAL{running: true}
	serveDIAL(t, d)
	for i := 0; i < 2; i++ {
		if _, err := urlopen.Text(dialURL("127.0.0.1", "YouTube"), []byte{}, ytOrigin, time.Second); err != nil {
			t.Fatal(err)
		}
	}
	if _, screen, _ := dialYoutube("127.0.0.1"); screen != "" {
		t.Errorf("screen %q after two launches", screen)
	}
}

// A TV woken for a search is on once DIAL answers, or once SSAP answers and its power state is
// Active or Screen Off: one that may not DIAL once it's on isn't given up on. Active Standby
// isn't on, and playing a video still needs DIAL.
func TestAWokenTVIsOnForASearchByItsPower(t *testing.T) {
	ssap, err := net.Listen("tcp", "127.0.0.1:0") // the knock's
	if err != nil {
		t.Fatal(err)
	}
	defer ssap.Close()
	go func() {
		for {
			c, err := ssap.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	host, port, _ := net.SplitHostPort(ssap.Addr().String())
	serveDIALOn(t, &fakeDIAL{errors: 1000000}, host) // DIAL answers 503
	oldPower, oldWait, oldEvery, oldRetry := peekPower, wakeWait, wakeEvery, dialRetryWait
	t.Cleanup(func() { peekPower, wakeWait, wakeEvery, dialRetryWait = oldPower, oldWait, oldEvery, oldRetry })
	// The fake advances one power state per request. Leave fifty chances
	// to get through the longest script (three answers), even under load.
	wakeWait, wakeEvery, dialRetryWait = 500*time.Millisecond, 10*time.Millisecond, time.Millisecond
	t.Setenv("BEAM_TEST_NO_WOL", "1")
	t.Setenv("LGTV_HOST", host)
	for _, c := range []struct {
		name       string
		foreground bool
		powers     []string // what each peek says in turn, the last one again
		want       error
	}{
		{"a search, on once its power says so", false, []string{"Active Standby", "Active Standby", "Active"}, nil},
		{"a search, its screen off", false, []string{"Active Standby", "Screen Off"}, nil},
		{"a search, still in standby", false, []string{"Active Standby"}, errDidntWake},
		{"a search, saying nothing", false, []string{"Active Standby", ""}, errDidntWake},
		{"a video, which needs DIAL", true, []string{"Active Standby", "Active"}, errDidntWake},
	} {
		t.Run(c.name, func(t *testing.T) {
			var mu sync.Mutex
			asked := 0
			peekPower = func(context.Context, tvConf, string, string, bool) (string, string) {
				mu.Lock()
				defer mu.Unlock()
				asked++
				return c.powers[min(asked, len(c.powers))-1], ""
			}
			d := &Driver{conf: tvConf{name: "den", host: host, mac: "02:00:00:00:00:01"}, port: port}
			var said []string
			_, err := d.awaitYoutubeTV(t.Context(), host, c.foreground, func(msg string) { said = append(said, msg) })
			if err != c.want || !slices.Equal(said, []string{wakingUp}) {
				t.Errorf("got %v, said %q; want %v, one wake", err, said, c.want)
			}
			mu.Lock()
			defer mu.Unlock()
			if c.foreground && asked != 1 {
				t.Errorf("asked the power %d times; a video waits on DIAL alone once it's woken", asked)
			}
		})
	}
}
