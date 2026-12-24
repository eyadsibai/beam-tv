package lg

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/ws"
	"github.com/eyadsibai/rimokon/core/internal/shared/ws/wstest"
)

// fakeLauncher is the part of SSAP a YouTube search on the TV uses: the app on screen,
// and launches. screens, when set, is what each foreground request after the first
// launch answers in turn (the last one again once they run out).
type fakeLauncher struct {
	mu       sync.Mutex
	app      string
	screens  []string
	launches []string
	refuse   string      // a URI the TV refuses
	power    []string    // what each getPowerState answers in turn (the last one again); none: no state
	asked    int         // getPowerState requests
	onPower  func(n int) // called with each getPowerState request's count, before it's answered
}

func (f *fakeLauncher) answer(c *wstest.Conn, text string) {
	var req struct {
		ID, URI string
		Payload struct {
			ID     string
			Params struct{ ContentTarget string }
		}
	}
	if json.Unmarshal([]byte(text), &req) != nil {
		return
	}
	f.mu.Lock()
	payload := map[string]any{"returnValue": true}
	switch {
	case req.URI == f.refuse:
		payload = map[string]any{"returnValue": false, "errorText": "401 insufficient permissions"}
	case strings.HasSuffix(req.URI, "/getPowerState"):
		f.asked++
		if f.onPower != nil {
			f.onPower(f.asked)
		}
		if len(f.power) > 0 {
			payload["state"] = f.power[0]
			if len(f.power) > 1 {
				f.power = f.power[1:]
			}
		}
	case strings.HasSuffix(req.URI, "/getForegroundAppInfo"):
		if len(f.launches) > 0 && len(f.screens) > 0 {
			f.app = f.screens[0]
			if len(f.screens) > 1 {
				f.screens = f.screens[1:]
			}
		}
		payload["appId"] = f.app
	case strings.HasSuffix(req.URI, "/launch"):
		f.launches = append(f.launches, req.Payload.Params.ContentTarget)
		f.app = req.Payload.ID
		payload["id"] = req.Payload.ID
	}
	f.mu.Unlock()
	data, _ := json.Marshal(map[string]any{"type": "response", "id": req.ID, "payload": payload})
	c.Text(string(data))
}

func (f *fakeLauncher) launched() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.launches...)
}

// launcherSession is a session on f, as if connected and paired, for the TV called den.
func launcherSession(t *testing.T, f *fakeLauncher) *session {
	t.Helper()
	srv := wstest.New(t, f.answer)
	c, err := ws.Dial(context.Background(), srv.WSURL())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Abort)
	tv := &TV{conf: tvConf{name: "den", host: "127.0.0.1"}, host: "127.0.0.1", ws: c,
		pending: map[string]chan message{}, events: make(chan message, 1024), done: make(chan struct{})}
	go tv.read()
	return &session{tv: tv}
}

func TestYoutubeSearchTarget(t *testing.T) {
	for q, want := range map[string]string{
		"nature documentary":         "nature%20documentary",
		" cats  &\tdogs #shorts/~x ": "cats%20%26%20dogs%20%23shorts%2F~x",
		"وثائقي":                     "%D9%88%D8%AB%D8%A7%D8%A6%D9%82%D9%8A",
	} {
		if got := youtubeSearchTarget(q); got != ytSearch+want {
			t.Errorf("youtubeSearchTarget(%q) = %q", q, got)
		}
	}
}

func TestSearchYouTube(t *testing.T) {
	t.Setenv("LGTV_YT_SETTLE", "0")
	target := ytSearch + "rain"
	for _, c := range []struct {
		name     string
		f        *fakeLauncher
		want     string
		launches int
		noted    string // what close goes back to
	}{
		{"from another app: started, then said again", &fakeLauncher{app: "com.webos.app.livetv"}, ytShown, 2, "com.webos.app.livetv"},
		{"YouTube on screen takes it at once", &fakeLauncher{app: youtubeApp}, ytShown, 1, ""},
		{"the TV won't say what's on", &fakeLauncher{}, ytUnsure, 1, ""},
		{"the viewer moved on while it settled", &fakeLauncher{app: "com.webos.app.livetv", screens: []string{youtubeApp, "netflix"}},
			ytLeft, 1, "com.webos.app.livetv"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := launcherSession(t, c.f)
			got, err := s.SearchYouTube(context.Background(), "rain", noSay(t))
			if err != nil || got != c.want {
				t.Fatalf("got %q, %v; want %q", got, err, c.want)
			}
			if l := c.f.launched(); len(l) != c.launches || l[0] != target {
				t.Errorf("launches %q", l)
			}
			if prev := takePrevious(s.tv.conf, youtubeApp); prev != c.noted {
				t.Errorf("noted %q, want %q", prev, c.noted)
			}
		})
	}
}

func TestSearchYouTubeFailures(t *testing.T) {
	t.Setenv("LGTV_YT_START", "0.3")
	f := &fakeLauncher{app: "netflix", screens: []string{"netflix"}} // it never comes on screen
	if _, err := launcherSession(t, f).SearchYouTube(context.Background(), "rain", noSay(t)); err != errYTNotUp {
		t.Errorf("never on screen: %v", err)
	}
	f = &fakeLauncher{app: "netflix", refuse: "ssap://system.launcher/launch"}
	_, err := launcherSession(t, f).SearchYouTube(context.Background(), "rain", noSay(t))
	if !errors.Is(err, device.ErrRefused) || err.Error() != "401 insufficient permissions" {
		t.Errorf("refused: %v", err)
	}
	// ctx's end stops the settle at once
	t.Setenv("LGTV_YT_SETTLE", "60")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	began := time.Now()
	f = &fakeLauncher{app: "netflix"}
	if _, err := launcherSession(t, f).SearchYouTube(ctx, "rain", noSay(t)); !errors.Is(err, context.DeadlineExceeded) || time.Since(began) > 5*time.Second {
		t.Errorf("cancelled: %v after %v", err, time.Since(began))
	}
	if l := f.launched(); len(l) != 1 {
		t.Errorf("launches after the cancel: %q", l)
	}
}

func TestYTSeconds(t *testing.T) {
	for v, want := range map[string]time.Duration{"": 8 * time.Second, "x": 8 * time.Second, " 1.5 ": 1500 * time.Millisecond,
		"0": 0, "-3": 0, "nan": 0, "1_0": 10 * time.Second, "inf": 1e9 * time.Second} {
		t.Setenv("LGTV_YT_SETTLE", v)
		if got := ytSeconds("LGTV_YT_SETTLE", ytSettleWait); got != want {
			t.Errorf("LGTV_YT_SETTLE=%q: %v, want %v", v, got, want)
		}
	}
}

func TestAwaitOnWithoutAMAC(t *testing.T) {
	t.Setenv("LGTV_HOST", "127.0.0.1")
	d := &Driver{conf: tvConf{name: "den", host: "127.0.0.1"}, port: "1"} // nothing listens on port 1
	var said []string
	if err := d.AwaitOn(context.Background(), func(s string) { said = append(said, s) }); err != errNoAnswerOff || said != nil {
		t.Errorf("%v, said %q", err, said)
	}
}

// A launch that was given up on while the TV said what it shows isn't sent any more: it would
// open over what's asked of the TV next.
func TestALaunchGivenUpOn(t *testing.T) {
	f := &fakeLauncher{app: "netflix"}
	ctx, stop := context.WithCancel(context.Background())
	stop()
	if err := launcherSession(t, f).Launch(ctx, device.App{ID: youtubeApp}, nil); err != context.Canceled || len(f.launched()) != 0 {
		t.Errorf("%v, launches %q", err, f.launched())
	}
}

// noSay is a say that fails the test: the TV is on, so nothing is said before the results.
func noSay(t *testing.T) func(string) {
	return func(msg string) { t.Errorf("said %q", msg) }
}

func TestSearchYouTubeLeavesATVThatWontSayItsPowerAsItIs(t *testing.T) {
	t.Setenv("LGTV_YT_SETTLE", "0")
	for _, refuse := range []string{"", "ssap://com.webos.service.tvpower/power/getPowerState"} {
		f := &fakeLauncher{app: youtubeApp, refuse: refuse}
		s := launcherSession(t, f)
		s.tv.conf.mac = "a0:b1:c2:d3:e4:f5"
		if got, err := s.SearchYouTube(context.Background(), "rain", noSay(t)); err != nil || got != ytShown {
			t.Errorf("refuse %q: %q, %v", refuse, got, err)
		}
	}
}

func TestSearchYouTubeWakingFromStandbyLosesItsConnection(t *testing.T) {
	t.Setenv("BEAM_TEST_NO_WOL", "1")
	f := &fakeLauncher{app: youtubeApp, power: []string{"Active Standby"}}
	s := launcherSession(t, f)
	s.tv.conf.mac = "a0:b1:c2:d3:e4:f5"
	f.onPower = func(n int) {
		if n == 2 { // the TV goes as it wakes
			s.tv.ws.Abort()
		}
	}
	var said []string
	began := time.Now()
	_, err := s.SearchYouTube(context.Background(), "rain", func(msg string) { said = append(said, msg) })
	if !errors.Is(err, device.ErrUnreachable) || time.Since(began) > 10*time.Second {
		t.Errorf("got %v after %v, want the connection lost at once", err, time.Since(began))
	}
	if !slices.Equal(said, []string{wakingUp}) || len(f.launched()) != 0 {
		t.Errorf("said %q, launched %q", said, f.launched())
	}
}
