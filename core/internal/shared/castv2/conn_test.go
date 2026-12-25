package castv2_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/castv2"
	"github.com/eyadsibai/rimokon/core/internal/shared/castv2/casttest"
)

// device is a fake Cast device on 127.0.0.1, with castv2 pointed at it and its timeouts
// short, put back when the test ends.
func device(t *testing.T) *casttest.Device {
	d := casttest.New(t)
	port, connect, request, beat, silence, mdx := castv2.CastPort, castv2.ConnectTimeout, castv2.RequestTimeout,
		castv2.Heartbeat, castv2.Silence, castv2.MDXWait
	castv2.CastPort, castv2.ConnectTimeout, castv2.RequestTimeout, castv2.MDXWait = d.Port, 2*time.Second, time.Second, time.Second
	t.Cleanup(func() {
		castv2.CastPort, castv2.ConnectTimeout, castv2.RequestTimeout, castv2.Heartbeat, castv2.Silence, castv2.MDXWait =
			port, connect, request, beat, silence, mdx
	})
	return d
}

func msg(ns, typ, dest string) casttest.Got { return casttest.Got{NS: ns, Type: typ, Dest: dest} }

func dial(t *testing.T) *castv2.Conn {
	t.Helper()
	c, err := castv2.Dial(context.Background(), "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func TestDialAsksTheReceiverAndCloseSaysGoodbye(t *testing.T) {
	d := device(t)
	d.Muted = true
	c := dial(t)
	st := c.Receiver()
	if st.Level != 0.3 || !st.Muted || st.AppID != "" {
		t.Errorf("status %+v", st)
	}
	want := []casttest.Got{msg("tp.connection", "CONNECT", castv2.Platform), msg("receiver", "GET_STATUS", castv2.Platform)}
	if got := d.Received(); !slices.Equal(got, want) {
		t.Errorf("sent %v", got)
	}
	c.Close()
	<-c.Done()
	deadline := time.Now().Add(2 * time.Second)
	for d.Open() != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := d.Received(); len(got) != 3 || got[2] != (msg("tp.connection", "CLOSE", castv2.Platform)) {
		t.Errorf("sent %v", got)
	}
	if _, err := c.GetStatus(context.Background()); !errors.Is(err, castv2.ErrClosed) {
		t.Errorf("after Close: %v", err)
	}
}

func TestDialRefusedOrSilent(t *testing.T) {
	d := device(t)
	d.Close()
	if _, err := castv2.Dial(context.Background(), "127.0.0.1"); err == nil {
		t.Error("connected to a closed port")
	}
	d = device(t)
	d.Silent = true
	castv2.ConnectTimeout = 300 * time.Millisecond
	start := time.Now()
	_, err := castv2.Dial(context.Background(), "127.0.0.1")
	var te castv2.TimeoutError
	if !errors.As(err, &te) || time.Since(start) > 2*time.Second {
		t.Errorf("silent device: %v after %v", err, time.Since(start))
	}
}

// A device that refuses to say its status isn't connected to (pychromecast waited for one).
func TestDialStatusRefused(t *testing.T) {
	d := device(t)
	d.Deny = map[string]string{"GET_STATUS": "token=abc"}
	c, err := castv2.Dial(context.Background(), "127.0.0.1")
	if !errors.As(err, new(castv2.RefusedError)) || strings.Contains(err.Error(), "abc") {
		t.Errorf("Dial: %v %v", c, err)
	}
	for end := time.Now().Add(2 * time.Second); d.Open() != 0 && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	if d.Open() != 0 {
		t.Error("still connected")
	}
}

// A request whose context is done already isn't sent.
func TestDoneContextSendsNothing(t *testing.T) {
	d := device(t)
	c := dial(t)
	before := len(d.Received())
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.SetMuted(cancelled, true); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
	for range 50 { // its turn comes at once too: either could be seen first
		if err := c.Send(cancelled, castv2.Platform, castv2.NSReceiver, castv2.Payload{"type": "GET_STATUS"}); !errors.Is(err, context.Canceled) {
			t.Fatalf("Send, cancelled: %v", err)
		}
	}
	if _, err := c.Await(cancelled, time.Second, func(castv2.Message, castv2.Payload) bool { return false }, func(context.Context) error {
		t.Error("Await, cancelled: sent")
		return nil
	}); !errors.Is(err, context.Canceled) {
		t.Errorf("Await, cancelled: %v", err)
	}
	past, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	if _, err := c.SetMuted(past, true); !errors.As(err, new(castv2.TimeoutError)) {
		t.Errorf("past its deadline: %v", err)
	}
	if _, err := c.GetStatus(context.Background()); err != nil { // anything sent before it was taken before it
		t.Fatal(err)
	}
	if got := d.Received()[before:]; !slices.Equal(got, []casttest.Got{msg("receiver", "GET_STATUS", castv2.Platform)}) {
		t.Errorf("sent %v", got)
	}
}

func TestVolumeAndMute(t *testing.T) {
	d := device(t)
	c := dial(t)
	st, err := c.SetVolume(context.Background(), 1.5)
	if err != nil || st.Level != 1 || d.Level != 1 {
		t.Errorf("SetVolume(1.5): %+v %v (device %v)", st, err, d.Level)
	}
	if _, err := c.SetMuted(context.Background(), true); err != nil || !c.Receiver().Muted {
		t.Errorf("SetMuted: %v %+v", err, c.Receiver())
	}
}

func TestLaunchAndMedia(t *testing.T) {
	d := device(t)
	c := dial(t)
	st, err := c.Launch(context.Background(), castv2.MediaReceiver)
	if err != nil || st.AppID != castv2.MediaReceiver || st.TransportID == "" || !st.HasNamespace(castv2.NSMedia) {
		t.Fatalf("Launch: %+v %v", st, err)
	}
	if _, err := c.Launch(context.Background(), castv2.MediaReceiver); err != nil || len(d.Types("receiver")) != 2 {
		t.Errorf("launching what's on again: %v, %v", err, d.Types("receiver"))
	}
	if _, err := c.Launch(context.Background(), "NOPE"); !errors.As(err, new(castv2.RefusedError)) {
		t.Errorf("an app it hasn't: %v", err)
	}
	tid := st.TransportID
	ms, err := c.MediaStatus(context.Background(), tid)
	if err != nil || ms.HasSession {
		t.Errorf("no session yet: %+v %v", ms, err)
	}
	if _, err := c.MediaCommand(context.Background(), tid, "PLAY", nil); !errors.Is(err, castv2.ErrNoSession) {
		t.Errorf("PLAY with no session: %v", err)
	}
	d.Play("PLAYING")
	d.Mu.Lock()
	tid = d.Transport
	d.Mu.Unlock()
	if ms, err = c.MediaStatus(context.Background(), tid); err != nil || !ms.HasSession || ms.PlayerState != "PLAYING" ||
		ms.Duration.Value != 60 || ms.ContentID == "" {
		t.Fatalf("a session: %+v %v", ms, err)
	}
	if _, err := c.MediaCommand(context.Background(), tid, "PAUSE", nil); err != nil || d.State != "PAUSED" {
		t.Errorf("PAUSE: %v, %s", err, d.State)
	}
	if got, _ := c.Media(tid); got.PlayerState != "PAUSED" {
		t.Errorf("kept status %+v", got)
	}
	if !slices.Contains(d.Received(), msg("tp.connection", "CONNECT", tid)) {
		t.Errorf("no CONNECT to the app: %v", d.Received())
	}
	// A refusal comes back as one
	d.Mu.Lock()
	d.Session = 999
	d.Mu.Unlock()
	var re castv2.RefusedError
	if _, err := c.MediaCommand(context.Background(), tid, "PLAY", nil); !errors.As(err, &re) || re.Reason != "INVALID_MEDIA_SESSION_ID" {
		t.Errorf("refused PLAY: %v", err)
	}
}

func TestScreenID(t *testing.T) {
	d := device(t)
	c := dial(t)
	st, err := c.Launch(context.Background(), castv2.YouTubeApp)
	if err != nil {
		t.Fatal(err)
	}
	if s, err := c.ScreenID(context.Background(), st.TransportID); err != nil || s != "test-screen-1" {
		t.Errorf("ScreenID: %q %v", s, err)
	}
	d.NoMDX = true
	if _, err := c.ScreenID(context.Background(), st.TransportID); !errors.Is(err, castv2.ErrNoScreen) {
		t.Errorf("no answer: %v", err)
	}
}

func TestRequestTimesOut(t *testing.T) {
	d := device(t)
	castv2.RequestTimeout = 200 * time.Millisecond
	c := dial(t)
	d.Mu.Lock()
	d.Silent = true
	d.Mu.Unlock()
	_, err := c.GetStatus(context.Background())
	var te castv2.TimeoutError
	if !errors.As(err, &te) || te.After != 200*time.Millisecond {
		t.Errorf("%v", err)
	}
	// a context's deadline sooner than that is the wait
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := c.GetStatus(ctx); !errors.As(err, &te) || te.After > 50*time.Millisecond {
		t.Errorf("with a deadline: %v", err)
	}
}

func TestHeartbeat(t *testing.T) {
	d := device(t)
	castv2.Heartbeat, castv2.Silence = 50*time.Millisecond, 400*time.Millisecond
	c := dial(t)
	time.Sleep(300 * time.Millisecond)
	if len(d.Types("tp.heartbeat")) < 2 {
		t.Errorf("pings: %v", d.Types("tp.heartbeat"))
	}
	if got := d.Received(); len(got) != 2 { // CONNECT and GET_STATUS
		t.Errorf("received, without the heartbeats: %v", got)
	}
	select {
	case <-c.Done():
		t.Fatal("closed while the device answers")
	default:
	}
	d.Mu.Lock()
	d.NoPong = true
	d.Mu.Unlock()
	select {
	case <-c.Done():
		var te castv2.TimeoutError
		if !errors.As(c.Err(), &te) {
			t.Errorf("closed for %v", c.Err())
		}
	case <-time.After(3 * time.Second):
		t.Error("still open with the device silent")
	}
}

// The device's own PING is answered with a PONG.
func TestPongs(t *testing.T) {
	d := device(t)
	dial(t)
	d.Ping()
	deadline := time.Now().Add(2 * time.Second)
	for !slices.Contains(d.Types("tp.heartbeat"), "PONG") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !slices.Contains(d.Types("tp.heartbeat"), "PONG") {
		t.Errorf("heartbeat: %v", d.Types("tp.heartbeat"))
	}
}

func eurekaServer(t *testing.T, secure bool, h http.HandlerFunc) int {
	var s *httptest.Server
	if secure {
		s = httptest.NewTLSServer(h)
	} else {
		s = httptest.NewServer(h)
	}
	t.Cleanup(s.Close)
	_, port, _ := net.SplitHostPort(s.Listener.Addr().String())
	n, _ := strconv.Atoi(port)
	return n
}

func TestDeviceInfo(t *testing.T) {
	https, http_, timeout := castv2.EurekaHTTPSPort, castv2.EurekaHTTPPort, castv2.EurekaTimeout
	t.Cleanup(func() { castv2.EurekaHTTPSPort, castv2.EurekaHTTPPort, castv2.EurekaTimeout = https, http_, timeout })
	castv2.EurekaTimeout = time.Second
	var hosts []string
	body := `{"name": "Kitchen", "device_info": {"model_name": "Chromecast Ultra"}}`
	castv2.EurekaHTTPSPort = eurekaServer(t, true, func(w http.ResponseWriter, r *http.Request) {
		hosts = append(hosts, r.Host)
		if r.URL.RequestURI() != "/setup/eureka_info?params=device_info,name" {
			t.Errorf("asked %s", r.URL)
		}
		if r.Host != "" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Write([]byte(body))
	})
	castv2.EurekaHTTPPort = eurekaServer(t, false, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"device_info": {}}`))
	})
	if info, ok := castv2.DeviceInfo(context.Background(), "127.0.0.1"); !ok || info != (castv2.Info{Name: "Kitchen", Model: "Chromecast Ultra", NameKnown: true, ModelKnown: true}) {
		t.Errorf("%+v %v", info, ok)
	}
	if len(hosts) != 2 || hosts[0] != "127.0.0.1:"+strconv.Itoa(castv2.EurekaHTTPSPort) || hosts[1] != "" {
		t.Errorf("Host headers %q", hosts)
	}
	// HTTPS not there: plain HTTP, and its defaults for what it leaves out
	castv2.EurekaHTTPSPort = closedPort(t)
	if info, ok := castv2.DeviceInfo(context.Background(), "127.0.0.1"); !ok || info != (castv2.Info{Name: "Unknown Chromecast", Model: "Unknown model name"}) {
		t.Errorf("%+v %v", info, ok)
	}
	castv2.EurekaHTTPPort = closedPort(t)
	if _, ok := castv2.DeviceInfo(context.Background(), "127.0.0.1"); ok {
		t.Error("no eureka, yet an answer")
	}
}

// The id is the one its mDNS answer has too, however it's written; anything else isn't one.
func TestDeviceInfoID(t *testing.T) {
	https, http_, timeout := castv2.EurekaHTTPSPort, castv2.EurekaHTTPPort, castv2.EurekaTimeout
	t.Cleanup(func() { castv2.EurekaHTTPSPort, castv2.EurekaHTTPPort, castv2.EurekaTimeout = https, http_, timeout })
	castv2.EurekaHTTPSPort, castv2.EurekaTimeout = closedPort(t), time.Second
	const id = "5bb2a2d0-7c3b-11ee-b962-0242ac120002"
	for said, want := range map[string]string{`"` + id + `"`: id, `"` + strings.ToUpper(id) + `"`: id, `"yes"`: "", `""`: "", `12`: "", `null`: "", `"` + id + `0"`: ""} {
		castv2.EurekaHTTPPort = eurekaServer(t, false, func(w http.ResponseWriter, _ *http.Request) {
			w.Write([]byte(`{"device_info": {"ssdp_udn": ` + said + `}}`))
		})
		if info, ok := castv2.DeviceInfo(context.Background(), "127.0.0.1"); !ok || info.ID != want {
			t.Errorf("%s: %q, %v", said, info.ID, ok)
		}
	}
}

func TestDeviceInfoBoundsUntrustedResponseHeaders(t *testing.T) {
	https, httpPort, timeout := castv2.EurekaHTTPSPort, castv2.EurekaHTTPPort, castv2.EurekaTimeout
	t.Cleanup(func() { castv2.EurekaHTTPSPort, castv2.EurekaHTTPPort, castv2.EurekaTimeout = https, httpPort, timeout })
	castv2.EurekaHTTPSPort = closedPort(t)
	castv2.EurekaTimeout = time.Second
	castv2.EurekaHTTPPort = eurekaServer(t, false, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Oversized", strings.Repeat("x", 128<<10))
		w.Write([]byte(`{"name":"Display"}`))
	})
	if _, ok := castv2.DeviceInfo(context.Background(), "127.0.0.1"); ok {
		t.Error("accepted an oversized setup response header")
	}
	castv2.EurekaHTTPPort = eurekaServer(t, false, func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(strings.Repeat(" ", 96<<10) + `{"name":"Display"}`))
	})
	if info, ok := castv2.DeviceInfo(context.Background(), "127.0.0.1"); !ok || info.Name != "Display" {
		t.Errorf("a normal header with a larger permitted body was refused: %+v %v", info, ok)
	}
}

func TestDeviceInfoNameKnown(t *testing.T) {
	https, httpPort, timeout := castv2.EurekaHTTPSPort, castv2.EurekaHTTPPort, castv2.EurekaTimeout
	t.Cleanup(func() { castv2.EurekaHTTPSPort, castv2.EurekaHTTPPort, castv2.EurekaTimeout = https, httpPort, timeout })
	castv2.EurekaHTTPSPort = closedPort(t)
	castv2.EurekaTimeout = time.Second
	for _, tc := range []struct {
		name, body, display string
		known               bool
	}{
		{"omitted", `{}`, "Unknown Chromecast", false},
		{"real default name", `{"name":"Unknown Chromecast"}`, "Unknown Chromecast", true},
		{"empty", `{"name":""}`, "", false},
		{"null", `{"name":null}`, "", false},
		{"non-text", `{"name":123}`, "", false},
		{"nested", `{"name":"Top","device_info":{"name":"Nested"}}`, "Nested", true},
		{"nested empty", `{"name":"Top","device_info":{"name":""}}`, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			castv2.EurekaHTTPPort = eurekaServer(t, false, func(w http.ResponseWriter, r *http.Request) {
				w.Write([]byte(tc.body))
			})
			info, ok := castv2.DeviceInfo(context.Background(), "127.0.0.1")
			if !ok || info.Name != tc.display || info.NameKnown != tc.known {
				t.Errorf("DeviceInfo = %+v, %v; want name %q known %v", info, ok, tc.display, tc.known)
			}
		})
	}
}

func closedPort(t *testing.T) int {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return port
}

// A whole frame whose message doesn't decode is skipped: the connection goes on.
func TestABadMessageIsSkipped(t *testing.T) {
	d := device(t)
	c := dial(t)
	d.Raw([]byte{0, 0, 0, 2, 0x0b, 0x00})       // a field of a wire type there's none of
	d.Raw([]byte{0, 0, 0, 3, 0x08, 0x00, 0x12}) // cut short inside the frame
	st, err := c.GetStatus(context.Background())
	if err != nil || st.Level != 0.3 {
		t.Fatalf("after bad messages: %+v %v", st, err)
	}
	select {
	case <-c.Done():
		t.Fatalf("closed: %v", c.Err())
	default:
	}
	// a frame past the limit still ends it
	d.Raw([]byte{0, 1, 0, 1})
	select {
	case <-c.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("a frame past the limit didn't end the connection")
	}
}

// An app on the device without its transport yet isn't launched: Launch asks for it.
func TestLaunchWithoutTransport(t *testing.T) {
	d := device(t)
	d.Mu.Lock()
	d.App, d.Transport = castv2.YouTubeApp, ""
	d.Mu.Unlock()
	c := dial(t)
	st, err := c.Launch(context.Background(), castv2.YouTubeApp)
	if err != nil || st.TransportID == "" || !slices.Contains(d.Types("receiver"), "LAUNCH") {
		t.Errorf("Launch: %+v %v, sent %v", st, err, d.Types("receiver"))
	}
}

// A device sending only messages that don't decode is silent: the heartbeat closes it.
func TestBadMessagesAreSilence(t *testing.T) {
	d := device(t)
	castv2.Heartbeat, castv2.Silence = 50*time.Millisecond, 300*time.Millisecond
	d.Mu.Lock()
	d.NoPong = true
	d.Mu.Unlock()
	c := dial(t)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(50 * time.Millisecond):
				d.Raw([]byte{0, 0, 0, 2, 0x0b, 0x00})
			}
		}
	}()
	select {
	case <-c.Done():
		var te castv2.TimeoutError
		if !errors.As(c.Err(), &te) {
			t.Errorf("closed for %v", c.Err())
		}
	case <-time.After(3 * time.Second):
		t.Error("still open with the device sending only bad messages")
	}
}

// A launch the device cancels is asked for once more; cancelled again, it's refused.
func TestLaunchCancelled(t *testing.T) {
	d := device(t)
	c := dial(t)
	d.Mu.Lock()
	d.Cancels = 1
	d.Mu.Unlock()
	if st, err := c.Launch(context.Background(), castv2.MediaReceiver); err != nil || st.AppID != castv2.MediaReceiver {
		t.Errorf("cancelled once: %+v %v", st, err)
	}
	d.Mu.Lock()
	d.Cancels, d.Got, d.Sent = 2, nil, nil
	d.Mu.Unlock()
	if _, err := c.Launch(context.Background(), castv2.YouTubeApp); !errors.As(err, new(castv2.RefusedError)) {
		t.Errorf("cancelled twice: %v", err)
	}
	if n := len(d.Payloads("receiver", "LAUNCH")); n != 2 {
		t.Errorf("%d LAUNCHes", n)
	}
	// any other refusal isn't
	d.Mu.Lock()
	d.Deny, d.Got, d.Sent = map[string]string{"LAUNCH": "NOT_FOUND"}, nil, nil
	d.Mu.Unlock()
	c.Launch(context.Background(), castv2.YouTubeApp)
	if n := len(d.Payloads("receiver", "LAUNCH")); n != 1 {
		t.Errorf("refused: %d LAUNCHes", n)
	}
}

// A media command names the app's session, as pychromecast's do; GET_STATUS doesn't.
func TestSessionID(t *testing.T) {
	d := device(t)
	d.Play("PLAYING")
	c := dial(t)
	tid := c.Receiver().TransportID
	if _, err := c.MediaStatus(context.Background(), tid); err != nil {
		t.Fatal(err)
	}
	if _, err := c.MediaCommand(context.Background(), tid, "PAUSE", nil); err != nil {
		t.Fatal(err)
	}
	if p := d.Payloads("media", "PAUSE"); len(p) != 1 || p[0]["sessionId"] != "s-"+tid {
		t.Errorf("PAUSE %v", p)
	}
	if p := d.Payloads("media", "GET_STATUS"); p[0]["sessionId"] != nil {
		t.Errorf("GET_STATUS %v", p)
	}
}

// Follow asks each app that plays media for its status once, as it comes, and no other.
func TestFollow(t *testing.T) {
	d := device(t)
	d.Play("PLAYING")
	c := dial(t)
	asked := func() int { return len(d.Payloads("media", "GET_STATUS")) }
	until := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(2 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("never: %s", what)
			}
		}
	}
	d.SayStatus()
	if _, err := c.GetStatus(context.Background()); err != nil || asked() != 0 {
		t.Errorf("not following, asked %d times (%v)", asked(), err)
	}
	c.Follow()
	until("the app on it", func() bool { ms, _ := c.Media(c.Receiver().TransportID); return ms.HasSession })
	d.SayStatus() // the same app: not asked again
	d.Launch(castv2.Backdrop)
	d.SayStatus()
	until("the backdrop", func() bool { return c.Receiver().AppID == castv2.Backdrop })
	if asked() != 1 {
		t.Errorf("asked %d times", asked())
	}
	d.Play("PAUSED")
	d.SayStatus()
	until("the next app", func() bool {
		ms, _ := c.Media(c.Receiver().TransportID)
		return ms.PlayerState == "PAUSED" && asked() == 2
	})
}
