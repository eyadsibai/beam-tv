package lg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/shared/ws"
	"github.com/eyadsibai/beam-tv/core/internal/shared/ws/wstest"
)

// fakeDIAL is a TV's DIAL server for its YouTube app, as tests/sim/lgtv_sim.py has it: one
// started over SSAP says "running" with an empty additionalData until a DIAL launch
// re-attaches it (unless reattach is off), and DELETE .../run stops it.
type fakeDIAL struct {
	mu       sync.Mutex
	running  bool
	started  bool // DIAL launched it
	screen   string
	reattach bool
	errors   int // requests to answer 503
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
		state, extra := "stopped", ""
		if d.running {
			state = "running"
			screen := ""
			if d.screen != "" {
				screen = "<screenId>" + d.screen + "</screenId>"
			}
			extra = `<link rel="run" href="run"/><additionalData>` + screen + `</additionalData>`
		}
		fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>`+"\n"+
			`<service xmlns="urn:dial-multiscreen-org:schemas:dial" dialVer="1.7"><name>YouTube</name>`+
			`<options allowStop="true"/><state>%s</state>%s</service>`, state, extra)
	case r.Method == http.MethodPost && r.URL.Path == "/apps/YouTube":
		d.log = append(d.log, "POST")
		if d.screen == "" && (!d.running || d.started || d.reattach) {
			d.screen = "screen" + strconv.Itoa(len(d.log))
		}
		d.running, d.started = true, true
		w.WriteHeader(http.StatusCreated)
	case r.Method == http.MethodDelete && r.URL.Path == "/apps/YouTube/run":
		d.log = append(d.log, "DELETE")
		if !d.running {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		d.running, d.started, d.screen = false, false, ""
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
func serveDIAL(t *testing.T, d *fakeDIAL) {
	t.Helper()
	srv := httptest.NewServer(d)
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

func fastYoutube(t *testing.T) {
	oldR, oldS := reattach, ytSettle
	reattach, ytSettle = 2, 0
	t.Cleanup(func() { reattach, ytSettle = oldR, oldS })
}

// A YouTube started over SSAP and left in the background is "running" without a screen
// id: a DIAL launch re-attaches it and names one (#148).
func TestYoutubeScreenReattachesARunningAppWithoutAScreen(t *testing.T) {
	fastYoutube(t)
	d := &fakeDIAL{running: true, reattach: true}
	serveDIAL(t, d)
	screen, err := youtubeScreen("127.0.0.1")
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
	screen, err := youtubeScreen("127.0.0.1")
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
	if screen, err := youtubeScreen("127.0.0.1"); screen != "abc" || err != nil {
		t.Fatalf("%q %v", screen, err)
	}
	if got := d.requests(); len(got) != 0 {
		t.Errorf("DIAL got %q", got)
	}
}
