package chromecast

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/shared/castv2"
	"github.com/eyadsibai/beam-tv/core/internal/shared/castv2/casttest"
	"github.com/eyadsibai/beam-tv/core/internal/shared/youtube"
)

// TestMain gives every test here a scratch home, and none of the user's settings: nothing
// in this package can read the real config, or reach a real device through it.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "beam-chromecast-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	for k, v := range map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "config"),
		"XDG_STATE_HOME": filepath.Join(home, "state"), "XDG_DATA_HOME": filepath.Join(home, "share"),
		"XDG_CACHE_HOME": filepath.Join(home, "cache"), "XDG_RUNTIME_DIR": filepath.Join(home, "run"),
		"BEAM_TV": "", "CAST_HOST": "", "BEAM_NO_DISCOVERY": "1"} {
		os.Setenv(k, v)
	}
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

// fakeDevice is a fake Cast device on 127.0.0.1 with castv2 pointed at it (and its eureka
// ports at ports nothing answers on), and the driver for it.
func fakeDevice(t *testing.T) (*casttest.Device, *Driver) {
	d := casttest.New(t)
	port, https, http_, request := castv2.CastPort, castv2.EurekaHTTPSPort, castv2.EurekaHTTPPort, castv2.RequestTimeout
	castv2.CastPort, castv2.EurekaHTTPSPort, castv2.EurekaHTTPPort = d.Port, closedPort(t), closedPort(t)
	castv2.RequestTimeout = 2 * time.Second
	t.Cleanup(func() {
		castv2.CastPort, castv2.EurekaHTTPSPort, castv2.EurekaHTTPPort, castv2.RequestTimeout = port, https, http_, request
	})
	return d, New(device.Config{Name: "kitchen", Kind: "chromecast", Host: "127.0.0.1"}).(*Driver)
}

func closedPort(t *testing.T) int {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func connect(t *testing.T, drv *Driver) *session {
	t.Helper()
	s, err := drv.Connect(context.Background(), device.PairIfNeeded)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s.(*session)
}

func TestStatus(t *testing.T) {
	d, drv := fakeDevice(t)
	d.Level, d.Muted = 0.45, true
	st, err := connect(t, drv).Status(context.Background())
	want := device.Status{Name: "127.0.0.1", Power: "Active", App: "idle", Volume: device.Volume{Level: 45, Known: true, Muted: true},
		Answered: device.Answered{Power: true, App: true, Volume: true}}
	if err != nil || st != want {
		t.Errorf("no eureka, idle: %+v %v", st, err)
	}
	// round(level * 100), as Python rounds: 0.29 is 28.999...
	d.Mu.Lock()
	d.Level = 0.29
	d.Mu.Unlock()
	if v, _ := connect(t, drv).Volume(context.Background()); v.Level != 29 {
		t.Errorf("0.29: %d", v.Level)
	}
	// with eureka's name, and an app on it
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"name": "Kitchen TV", "device_info": {"model_name": "Chromecast Ultra"}}`))
	}))
	defer srv.Close()
	_, p, _ := net.SplitHostPort(srv.Listener.Addr().String())
	castv2.EurekaHTTPPort, _ = strconv.Atoi(p)
	d.Launch(castv2.MediaReceiver)
	st, _ = connect(t, drv).Status(context.Background())
	if st.Name != "Kitchen TV" || st.App != "Default Media Receiver" {
		t.Errorf("%+v", st)
	}
	// and nothing launched to find that out (#180)
	if slices.Contains(d.Types("receiver"), "LAUNCH") || len(d.Types("media")) != 0 {
		t.Errorf("status sent %v", d.Received())
	}
}

func TestUnreachable(t *testing.T) {
	d, drv := fakeDevice(t)
	d.Close()
	_, err := drv.Connect(context.Background(), device.PairIfNeeded)
	if err == nil || err.Error() != "can't reach the Cast device at 127.0.0.1" || !errors.Is(err, device.ErrUnreachable) {
		t.Errorf("%v", err)
	}
	if err := drv.PlayYouTube(context.Background(), "dQw4w9WgXcQ", nil); err == nil || err.Error() != "can't reach the Cast device at 127.0.0.1" {
		t.Errorf("youtube: %v", err)
	}
}

func TestCastHost(t *testing.T) {
	t.Setenv("CAST_HOST", "127.0.0.9")
	drv := New(device.Config{Name: "kitchen", Kind: "chromecast", Host: "10.0.0.3"})
	if got := drv.Info(); got != (device.Info{Kind: "chromecast", Name: "kitchen", Host: "127.0.0.9"}) {
		t.Errorf("%+v", got)
	}
}

func TestVolume(t *testing.T) {
	d, drv := fakeDevice(t)
	s := connect(t, drv)
	for _, c := range []struct {
		ch   device.VolumeChange
		want int
	}{{device.VolumeChange{To: 45}, 45}, {device.VolumeChange{Step: 1}, 50}, {device.VolumeChange{Step: -1}, 45},
		{device.VolumeChange{To: 100}, 100}, {device.VolumeChange{Step: 1}, 100}, {device.VolumeChange{To: 3}, 3},
		{device.VolumeChange{Step: -1}, 0}} {
		if err := s.SetVolume(context.Background(), c.ch); err != nil {
			t.Fatal(err)
		}
		if v, _ := s.Volume(context.Background()); v.Level != c.want {
			t.Errorf("%+v: %d, want %d", c.ch, v.Level, c.want)
		}
		d.Mu.Lock()
		got := d.Level
		d.Mu.Unlock()
		if int(got*100+0.5) != c.want {
			t.Errorf("%+v: the device has %v", c.ch, got)
		}
	}
	if err := s.Mute(context.Background(), true); err != nil || !d.Muted {
		t.Errorf("mute: %v", err)
	}
	if v, _ := s.Volume(context.Background()); !v.Muted {
		t.Error("muted, not said")
	}
	// a device that doesn't answer: pychromecast's words
	d.Mu.Lock()
	d.Silent = true
	d.Mu.Unlock()
	castv2.RequestTimeout = 300 * time.Millisecond
	s = connect2(t, drv, d)
	err := s.Mute(context.Background(), false)
	if err == nil || err.Error() != "the Cast device didn't unmute (Execution of mute volume timed out after 0.3 s.)" ||
		!errors.Is(err, device.ErrNoAnswer) {
		t.Errorf("silent: %v", err)
	}
}

// A step goes from the level the device has, rounded to the nearest: 45.6 is 46, so up is 51
// and down is 41, not 50 and 40 as a level cut short would have it (#408).
func TestVolumeStepsFromTheNearestLevel(t *testing.T) {
	for _, c := range []struct {
		step int
		want int
	}{{1, 51}, {-1, 41}} {
		d, drv := fakeDevice(t)
		s := connect(t, drv)
		d.Mu.Lock()
		d.Level = 0.456
		d.Mu.Unlock()
		d.SayStatus()
		deadline := time.Now().Add(5 * time.Second)
		for v, _ := s.Volume(context.Background()); v.Level != 46; v, _ = s.Volume(context.Background()) {
			if time.Now().After(deadline) {
				t.Fatalf("the device's 0.456 is %d, not 46", v.Level)
			}
			time.Sleep(10 * time.Millisecond)
		}
		if err := s.SetVolume(context.Background(), device.VolumeChange{Step: c.step}); err != nil {
			t.Fatal(err)
		}
		d.Mu.Lock()
		got := d.Level
		d.Mu.Unlock()
		if int(got*100+0.5) != c.want {
			t.Errorf("step %d from 45.6: the device has %v, want %d", c.step, got, c.want)
		}
	}
}

// connect2 connects to a device that's gone silent: it answers the connection's first
// status, then nothing.
func connect2(t *testing.T, drv *Driver, d *casttest.Device) *session {
	d.Mu.Lock()
	d.Silent = false
	d.Mu.Unlock()
	s := connect(t, drv)
	d.Mu.Lock()
	d.Silent = true
	d.Mu.Unlock()
	return s
}

func TestMedia(t *testing.T) {
	d, drv := fakeDevice(t)
	old := mediaWait
	mediaWait = 300 * time.Millisecond
	t.Cleanup(func() { mediaWait = old })
	// Nothing on it: stop is done, play and pause say so; nothing is launched (#180)
	s := connect(t, drv)
	for _, a := range []string{"play", "pause", "stop"} {
		err := s.Media(context.Background(), a)
		if a == "stop" {
			if err != nil {
				t.Errorf("stop: %v", err)
			}
		} else if !errors.Is(err, device.ErrCantDo) || err.Error() != "nothing is playing on the Cast device" {
			t.Errorf("%s: %v", a, err)
		}
	}
	if len(d.Received()) != 2 {
		t.Errorf("sent %v", d.Received())
	}
	// The receiver with nothing playing: asked, then the same
	d.Launch(castv2.MediaReceiver)
	s = connect(t, drv)
	if err := s.Media(context.Background(), "pause"); !errors.Is(err, device.ErrCantDo) || err.Error() != "nothing is playing on the Cast device" {
		t.Errorf("pause: %v", err)
	}
	if !slices.Equal(d.Types("media"), []string{"GET_STATUS"}) {
		t.Errorf("media: %v", d.Types("media"))
	}
	// Playing: pause, play, stop
	d.Play("PLAYING")
	s = connect(t, drv)
	for _, c := range []struct{ action, state string }{{"pause", "PAUSED"}, {"play", "PLAYING"}, {"stop", ""}} {
		if err := s.Media(context.Background(), c.action); err != nil {
			t.Fatal(err)
		}
		d.Mu.Lock()
		state := d.State
		d.Mu.Unlock()
		if state != c.state {
			t.Errorf("%s: %q", c.action, state)
		}
	}
	// On refusal, say a documented reason or the response type, and leave the
	// media unchanged. Arbitrary reason text never appears in the error.
	for _, refusal := range []struct{ reason, want string }{
		{"NOT_SUPPORTED", "NOT_SUPPORTED"},
		{"INVALID_MEDIA_SESSION_ID", "INVALID_MEDIA_SESSION_ID"},
		{"private provider note", "INVALID_PLAYER_STATE"},
		{"", "INVALID_PLAYER_STATE"},
	} {
		for _, action := range []string{"pause", "play", "stop"} {
			before := "PLAYING"
			if action == "play" {
				before = "PAUSED"
			}
			d.Play(before)
			set(d, func() { d.Refuse, d.RefuseReason = true, refusal.reason })
			s = connect(t, drv)
			err := s.Media(context.Background(), action)
			want := fmt.Sprintf("the Cast device's app refused to %s (%s)", action, refusal.want)
			if !errors.Is(err, device.ErrRefused) || err.Error() != want {
				t.Errorf("refused %s: got %v, want %q", action, err, want)
			}
			set(d, func() {
				if d.State != before {
					t.Errorf("refused %s changed state to %q", action, d.State)
				}
			})
		}
	}
	if err := s.Media(context.Background(), "ff"); !errors.Is(err, device.ErrUnsupported) {
		t.Errorf("ff: %v", err)
	}
}

// No status reply from an active app doesn't establish that nothing is playing.
func TestMediaUnansweredStatus(t *testing.T) {
	d, drv := fakeDevice(t)
	d.Launch(castv2.MediaReceiver)
	s := connect(t, drv)
	old := mediaWait
	mediaWait = 100 * time.Millisecond
	t.Cleanup(func() { mediaWait = old })
	set(d, func() { d.Silent = true })
	err := s.Media(context.Background(), "pause")
	if !errors.Is(err, device.ErrRefused) || err.Error() != "the Cast device didn't pause (Failed to execute pause.)" {
		t.Errorf("unanswered media status: %v", err)
	}
	if slices.Contains(d.Types("receiver"), "LAUNCH") || slices.Contains(d.Types("media"), "PAUSE") {
		t.Errorf("sent %v", d.Received())
	}
}

func TestCant(t *testing.T) {
	_, drv := fakeDevice(t)
	s := connect(t, drv)
	ctx := context.Background()
	for name, err := range map[string]error{"off": s.Power(ctx, false), "key": s.Key(ctx, "UP"),
		"launch": s.Launch(ctx, device.App{}, nil), "quit": s.Quit(ctx, device.App{}), "input": s.SetInput(ctx, device.Input{})} {
		if !errors.Is(err, device.ErrUnsupported) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := s.Apps(ctx); !errors.Is(err, device.ErrUnsupported) {
		t.Errorf("apps: %v", err)
	}
	if err := s.Power(ctx, true); err != nil {
		t.Errorf("on: %v", err)
	}
}

// fakeLounge is YouTube's lounge as casttube used it: a token, a bind (RID 0), then
// setPlaylist (RID 1); or, with down, failing every request. It returns what it was told
// so far, as a copy.
func fakeLounge(t *testing.T, down bool) func() []string {
	var mu sync.Mutex
	var told []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		mu.Lock()
		defer mu.Unlock()
		q := r.URL.Query()
		switch {
		case down:
			http.Error(w, "no", http.StatusServiceUnavailable)
		case r.URL.Path == "/pairing/get_lounge_token_batch":
			told = append(told, "screen "+r.PostForm.Get("screen_ids"))
			w.Write([]byte(`{"screens": [{"loungeToken": "tok"}]}`))
		case r.Header.Get("X-YouTube-LoungeId-Token") != "tok":
			http.Error(w, "no token", http.StatusUnauthorized)
		case q.Get("RID") == "0":
			told = append(told, "bind "+r.PostForm.Get("name")+" "+r.PostForm.Get("app"))
			w.Write([]byte("40\n[[0,[\"c\",\"SID1\",\"\",8]],\n[1,[\"S\",\"GS1\"]]]\n"))
		case q.Get("RID") == "1" && q.Get("SID") == "SID1" && q.Get("gsessionid") == "GS1":
			told = append(told, r.PostForm.Get("req0__sc")+" "+r.PostForm.Get("req0_videoId")+" "+
				r.PostForm.Get("req0_currentIndex"))
		default:
			told = append(told, "unexpected "+r.URL.RawQuery)
		}
	}))
	t.Cleanup(srv.Close)
	old := youtube.Lounge
	youtube.Lounge = srv.URL
	t.Cleanup(func() { youtube.Lounge = old })
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(told)
	}
}

func TestYouTube(t *testing.T) {
	d, drv := fakeDevice(t)
	told := fakeLounge(t, false)
	if err := drv.PlayYouTube(context.Background(), "https://youtu.be/dQw4w9WgXcQ?t=42", nil); err != nil {
		t.Fatal(err)
	}
	d.Mu.Lock()
	app := d.App
	d.Mu.Unlock()
	if app != castv2.YouTubeApp || !slices.Equal(told(), []string{"screen test-screen-1",
		"bind Beam android-phone-13.14.55", "setPlaylist dQw4w9WgXcQ -1"}) {
		t.Errorf("app %s, told %q", app, told())
	}
	if got := d.Types("urn:x-cast:com.google.youtube.mdx"); !slices.Equal(got, []string{"getMdxSessionStatus"}) {
		t.Errorf("mdx: %v", got)
	}
	// YouTube already on: not launched again
	if err := drv.PlayYouTube(context.Background(), "dQw4w9WgXcQ", nil); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(strings.Join(d.Types("receiver"), " "), "LAUNCH"); n != 1 {
		t.Errorf("%d LAUNCHes", n)
	}
	// The lounge down, and the app that names no screen
	fakeLounge(t, true)
	err := drv.PlayYouTube(context.Background(), "dQw4w9WgXcQ", nil)
	if err == nil || err.Error() != "the YouTube app didn't take the video (HTTP Error 503: Service Unavailable)" {
		t.Errorf("lounge down: %v", err)
	}
	old := castv2.MDXWait
	castv2.MDXWait = 200 * time.Millisecond
	t.Cleanup(func() { castv2.MDXWait = old })
	d.Mu.Lock()
	d.NoMDX = true
	d.Mu.Unlock()
	err = drv.PlayYouTube(context.Background(), "dQw4w9WgXcQ", nil)
	if err == nil || err.Error() != "the YouTube app didn't take the video (it didn't say its screen id)" {
		t.Errorf("no screen: %v", err)
	}
	// a bad link: nothing sent
	time.Sleep(100 * time.Millisecond) // the last connection's goodbye
	before := len(d.Received())
	if err := drv.PlayYouTube(context.Background(), "notalink", nil); err == nil ||
		!regexp.MustCompile(`^can't find a YouTube video id`).MatchString(err.Error()) || len(d.Received()) != before {
		t.Errorf("bad link: %v", err)
	}
}

// A device's refusal is said in Beam's words: its reason is its own text, whatever is in it.
func TestRefusalReasonIsntSaid(t *testing.T) {
	d, drv := fakeDevice(t)
	fakeLounge(t, false)
	s := connect(t, drv)
	const reason = "see http://192.0.2.7/?token=abc"
	d.Mu.Lock()
	d.Deny = map[string]string{"LAUNCH": reason, "SET_VOLUME": reason}
	d.Mu.Unlock()
	for want, err := range map[string]error{
		"the YouTube app didn't take the video (the device refused it)":    drv.PlayYouTube(context.Background(), "dQw4w9WgXcQ", nil),
		"the Cast device didn't change its volume (the device refused it)": s.SetVolume(context.Background(), device.VolumeChange{To: 9}),
		"the Cast device didn't mute (the device refused it)":              s.Mute(context.Background(), true),
	} {
		if err == nil || err.Error() != want || !errors.Is(err, device.ErrRefused) {
			t.Errorf("%v, want %s", err, want)
		}
		for e := err; e != nil; e = errors.Unwrap(e) {
			if strings.Contains(e.Error(), "token") {
				t.Errorf("the reason is in %T", e)
			}
		}
	}
}

// A connection given up on while the device's name is still being asked for is closed, not kept
// with no name.
func TestConnectGivenUpWhileItsNameIsAsked(t *testing.T) {
	d, _ := fakeDevice(t)
	asked := make(chan struct{}, 9)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked <- struct{}{}
		<-r.Context().Done()
	}))
	defer srv.Close()
	castv2.EurekaHTTPPort, _ = strconv.Atoi(srv.URL[strings.LastIndex(srv.URL, ":")+1:])
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		s, err := Connect(ctx, "127.0.0.1")
		if s != nil {
			s.Close()
		}
		done <- err
	}()
	<-asked
	for end := time.Now().Add(5 * time.Second); len(d.Payloads("receiver", "GET_STATUS")) == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("it never connected")
		}
	}
	time.Sleep(100 * time.Millisecond) // the connection is made, and only its name is waited for
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Error("it connected:", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("it waits on")
	}
}
