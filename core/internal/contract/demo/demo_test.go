//go:build linux || darwin

package demo

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

func TestDemoEntryBeforeSettingsAndLogging(t *testing.T) {
	h := contract.New(t)
	if err := os.MkdirAll(h.Path("config/rimokon/keys"), 0700); err != nil {
		t.Fatal(err)
	}
	h.File("config/rimokon/config.toml", "default = [\n", 0600)
	h.File("config/rimokon/keys/den", "owner-only\n", 0600)
	if err := os.MkdirAll(h.Path("state/rimokon"), 0700); err != nil {
		t.Fatal(err)
	}
	h.File("state/rimokon/beam.log", "sentinel log\n", 0600)
	for _, args := range [][]string{{"demo", "--help"}, {"help", "demo"}} {
		r := h.Run("rimokon", args...)
		if r.Code != 0 || !strings.Contains(r.Out, "Usage: rimokon demo") || !strings.Contains(r.Out, "simulated") || !strings.Contains(r.Out, "sample.mp4") || r.Err != "" {
			t.Fatalf("demo help before settings: code=%d, stderr=%q", r.Code, r.Err)
		}
	}
	if r := h.Run("rimokon", "demo", "unexpected"); r.Code != 2 || !strings.Contains(r.Err, "Usage: rimokon demo") {
		t.Fatalf("invalid demo options returned %d", r.Code)
	}
	if r := h.Run("rimokon", "--rimokon-demo-child"); r.Code != 1 || !strings.Contains(r.Err, "demo channel") {
		t.Fatalf("unauthenticated child entry returned %d", r.Code)
	}
	if got, err := os.ReadFile(h.Path("state/rimokon/beam.log")); err != nil || string(got) != "sentinel log\n" {
		t.Fatal("demo entry touched live log")
	}

	if got, err := os.ReadFile(h.Path("config/rimokon/keys/den")); err != nil || string(got) != "owner-only\n" {
		t.Fatal("demo entry touched a pairing key")
	}
}

var demoLink = regexp.MustCompile(`https?://127\.0\.0\.1:[0-9]+/\?t=[A-Z0-9]+`)

type browser struct {
	client *http.Client
	origin string
	cookie *http.Cookie
}

func browserFor(t *testing.T, output string) browser {
	t.Helper()
	link := demoLink.FindString(output)
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" || u.Query().Get("t") == "" {
		t.Fatal("missing authenticated loopback demo link")
	}
	client := &http.Client{Transport: &http.Transport{}, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	t.Cleanup(client.CloseIdleConnections)
	resp, err := client.Get(link)
	if err != nil {
		t.Fatal("demo link could not be opened")
	}
	defer resp.Body.Close()
	cookies := resp.Cookies()
	if resp.StatusCode != 303 || len(cookies) != 1 {
		t.Fatal("demo link did not authenticate")
	}
	return browser{client: client, origin: "http://" + u.Host, cookie: cookies[0]}
}

func (b browser) post(t *testing.T, path, body string) []byte {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, b.origin+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(b.cookie)
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.client.Do(req)
	if err != nil {
		t.Fatal("demo browser request failed")
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("demo browser status %d", resp.StatusCode)
	}
	return data
}

type tvState struct {
	TVVolume      int    `json:"tv_volume"`
	LastKey       string `json:"last_key"`
	SpeakerVolume int    `json:"speaker_volume"`
	CastState     string `json:"cast_state"`
	CastPosition  int    `json:"cast_position"`
	CastBytes     int64  `json:"cast_bytes"`
	CasterStatus  string `json:"-"`
	CasterError   string `json:"-"`
}

func (b browser) state(t *testing.T) tvState {
	t.Helper()
	var reply struct {
		OK   bool `json:"ok"`
		Data struct {
			Demo tvState `json:"demo_state"`
			Cast struct {
				State string `json:"state"`
				Error string `json:"message"`
			} `json:"cast"`
		} `json:"data"`
	}
	if err := json.Unmarshal(b.post(t, "/api/status", "{}"), &reply); err != nil || !reply.OK {
		t.Fatal("invalid demo state reply")
	}
	reply.Data.Demo.CasterStatus = reply.Data.Cast.State
	reply.Data.Demo.CasterError = reply.Data.Cast.Error
	return reply.Data.Demo
}

func TestDemoInstalledCommandTourAndBrowser(t *testing.T) {
	h := contract.New(t)
	if err := os.MkdirAll(h.Path("config/rimokon/keys"), 0700); err != nil {
		t.Fatal(err)
	}
	h.File("config/rimokon/config.toml", "default = [\n", 0600)
	h.File("config/rimokon/keys/den", "user-owned\n", 0600)
	if err := os.MkdirAll(h.Path("state/rimokon"), 0700); err != nil {
		t.Fatal(err)
	}
	h.File("state/rimokon/beam.log", "sentinel log\n", 0600)
	h.ForbidTools("ffprobe", "ffmpeg", "yt-dlp", "sonos", "omarchy-shell", "qs", "open", "xdg-open")
	p := h.Script(`cd "$HOME" && exec rimokon demo`)
	h.Within(12*time.Second, "demo prompt", func() bool { return strings.Contains(p.Out(), "demo> ") || p.Ended() })
	if p.Ended() {
		t.Fatalf("demo exited before the prompt: %s", p.Err())
	}
	b := browserFor(t, p.Out())
	initial := b.state(t)
	p.Write("rimokon status\nrimokon tv vol 32\nrimokon key HOME\nrimokon sonos volume 45\nrimokon cast status\n")
	h.Within(10*time.Second, "tour commands", func() bool { return strings.Count(p.Out(), "demo> ") >= 6 || p.Ended() })
	if p.Ended() {
		t.Fatal("demo stopped during tour")
	}
	state := b.state(t)
	if initial.TVVolume == 32 || state.TVVolume != 32 || state.LastKey != "HOME" || state.SpeakerVolume != 45 {
		t.Fatalf("actual simulator state did not reflect the tour: %+v", state)
	}
	b.post(t, "/api/key", `{"key":"left"}`)
	if state := b.state(t); state.LastKey != "LEFT" {
		t.Fatal("browser key did not reach the simulator")
	}
	if strings.Contains(p.Err(), "exit ") {
		t.Fatalf("tour command failed: %s", p.Err())
	}
	p.CtrlC()
	if r := p.Wait(); r.Code != 0 {
		t.Fatalf("interrupt exited %d (%s)", r.Code, r.Err)
	}
	addr := strings.TrimPrefix(b.origin, "http://")
	l, err := net.Listen("tcp4", addr)
	if err != nil {
		t.Fatal("demo browser listener survived interrupt")
	}
	l.Close()
	if got, err := os.ReadFile(h.Path("config/rimokon/keys/den")); err != nil || string(got) != "user-owned\n" {
		t.Fatal("tour touched a live key")
	}
	if got, err := os.ReadFile(h.Path("state/rimokon/beam.log")); err != nil || string(got) != "sentinel log\n" {
		t.Fatal("live log changed")
	}
}

func TestDemoSamplePlaybackUsesOwnedCaster(t *testing.T) {
	h := contract.New(t)
	h.ForbidTools("ffprobe", "ffmpeg", "yt-dlp", "sonos")
	h.File("sample.mp4", "this is not a movie", 0600)
	p := h.Script(`cd "$HOME" && exec rimokon demo`)
	h.Within(12*time.Second, "demo prompt", func() bool { return strings.Contains(p.Out(), "demo> ") || p.Ended() })
	if p.Ended() {
		t.Fatal("demo exited before sample test")
	}
	b := browserFor(t, p.Out())
	if !strings.Contains(p.Out(), "bundled sample.mp4") {
		t.Error("tour must say which clip works")
	}
	p.Write("rimokon cast sample.mp4\n")
	h.Within(12*time.Second, "sample playing", func() bool {
		state := b.state(t)
		return state.CastState == "PLAYING" || state.CasterStatus == "error" || strings.Contains(p.Err(), "exit ")
	})
	if got := b.state(t); got.CastState != "PLAYING" {
		t.Fatalf("sample never played: caster %s: %s; %s", got.CasterStatus, got.CasterError, p.Err())
	}
	h.Within(6*time.Second, "simulated clock advancing and media bytes fetched", func() bool { state := b.state(t); return state.CastPosition >= 1 && state.CastBytes > 0 })
	b.post(t, "/api/cast", `{"cmd":"pause"}`)
	h.Within(6*time.Second, "sample paused", func() bool { return b.state(t).CastState == "PAUSED_PLAYBACK" })
	b.post(t, "/api/cast", `{"cmd":"resume"}`)
	h.Within(6*time.Second, "sample resumed", func() bool { return b.state(t).CastState == "PLAYING" })
	p.Write("rimokon cast stop\n")
	h.Within(6*time.Second, "sample stopped", func() bool { return b.state(t).CastState == "STOPPED" })
	p.Write("exit\n")
	if r := p.Wait(); r.Code != 0 {
		t.Fatalf("sample tour exited %d", r.Code)
	}
}

func TestDemoRawRemoteCtrlCEndsSession(t *testing.T) {
	h := contract.New(t)
	terminal := h.Terminal("demo")
	terminal.WaitFor("demo> ")
	terminal.Type("rimokon remote\r")
	terminal.WaitFor("remote: arrows move")
	terminal.WaitRaw()
	terminal.Type("\x03")
	h.Within(5*time.Second, "raw Ctrl-C to stop the whole demo", terminal.Ended)
	if r := terminal.End(); r.Code != 0 {
		t.Fatalf("raw Ctrl-C exited %d", r.Code)
	}
}

func TestDemoCanCastOnlyTheBundledSample(t *testing.T) {
	h := contract.New(t)
	h.File("sample.mp4", "same name in the caller's folder", 0600)
	h.File("chosen.mp4", "a real file but not the sample", 0600)
	if err := os.Symlink(h.Path("chosen.mp4"), h.Path("shortcut.mp4")); err != nil {
		t.Fatal(err)
	}
	p := h.Script(`cd "$HOME" && exec rimokon demo`)
	h.Within(12*time.Second, "demo prompt", func() bool { return strings.Contains(p.Out(), "demo> ") || p.Ended() })
	if p.Ended() {
		t.Fatal("demo didn't start")
	}
	for _, source := range []string{h.Path("chosen.mp4"), h.Path("shortcut.mp4"), h.Path("tmp") + "/../sample.mp4", h.Dir, "https://example.invalid/movie.mp4"} {
		p.Write("rimokon cast '" + source + "'\n")
	}
	p.Write("rimokon cast https://example.invalid/movie?v=one&lang=en\n")
	p.Write("exit\n")
	r := p.Wait()
	if r.Code != 0 || r.Err != strings.Repeat("The demo can cast only sample.mp4. To cast your own files, run rimokon setup.\n", 6) {
		t.Errorf("expected one refusal per file, got exit %d and %q", r.Code, r.Err)
	}
	if got, err := os.ReadFile(h.Path("sample.mp4")); err != nil || string(got) != "same name in the caller's folder" {
		t.Fatal("sample changed the caller's file")
	}
	entries, err := filepath.Glob(h.Path("tmp", "rimokon-demo-*"))
	if err != nil || len(entries) != 0 {
		t.Fatal("exit left a scratch profile")
	}
}

func TestDemoCommandIsListed(t *testing.T) {
	h := contract.New(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--help"}, "  demo       try Rimokon"},
		{[]string{"help", "all"}, "  rimokon demo "},
		{[]string{"--complete", "help"}, "demo\n"},
	} {
		r := h.Run("rimokon", tc.args...)
		if r.Code != 0 || !strings.Contains(r.Out, tc.want) {
			t.Errorf("demo missing from %v", tc.args)
		}
	}
}

func TestDemoSessionOwnsOnlyItsOwnProfileAndListener(t *testing.T) {
	h := contract.New(t)
	first, second := h.Script("exec rimokon demo"), h.Script("exec rimokon demo")
	h.Within(12*time.Second, "two simultaneous demos", func() bool {
		return strings.Contains(first.Out(), "demo> ") && strings.Contains(second.Out(), "demo> ") || first.Ended() || second.Ended()
	})
	a, b := browserFor(t, first.Out()), browserFor(t, second.Out())
	if a.origin == b.origin || a.cookie.Name == b.cookie.Name || a.cookie.Value == b.cookie.Value {
		t.Fatal("sessions reused the same browser or credentials")
	}
	a.post(t, "/api/key", `{"key":"up"}`)
	if b.state(t).LastKey == "UP" {
		t.Fatal("session received another session's key")
	}
	first.Signal(syscall.SIGTERM)
	if r := first.Wait(); r.Code != 0 {
		t.Fatalf("TERM: %d %s", r.Code, r.Err)
	}
	b.post(t, "/api/key", `{"key":"right"}`)
	if b.state(t).LastKey != "RIGHT" {
		t.Fatal("the surviving session lost its TV")
	}
	second.CloseInput()
	if r := second.Wait(); r.Code != 0 {
		t.Fatalf("EOF: %d %s", r.Code, r.Err)
	}
	for _, remote := range []browser{a, b} {
		l, err := net.Listen("tcp4", strings.TrimPrefix(remote.origin, "http://"))
		if err != nil {
			t.Error("closed session kept a listener")
			continue
		}
		l.Close()
	}
}

func TestDemoAbnormalExitStopsItsCasterAndReleasesPorts(t *testing.T) {
	h := contract.New(t)
	p := h.Script(`exec rimokon demo`)
	h.Within(12*time.Second, "prompt", func() bool { return strings.Contains(p.Out(), "demo> ") || p.Ended() })
	if p.Ended() {
		t.Fatal("demo never opened")
	}
	b := browserFor(t, p.Out())
	p.Write("rimokon cast sample.mp4\n")
	h.Within(10*time.Second, "movie plays", func() bool { return b.state(t).CastBytes > 0 || p.Ended() })
	// An uncatchable death bypasses every defer. The Unix control channel
	// is the last thing that still carries the foreground owner's lifetime.
	roots, err := filepath.Glob(h.Path("tmp", "rimokon-demo-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(roots) != 1 {
		t.Fatal("private scratch folder unavailable in test profile")
	}
	sock := filepath.Join(roots[0], "runtime", "cast", "control.sock")
	if _, err := os.Lstat(sock); err != nil {
		t.Fatal("demo caster missing before termination")
	}
	p.Signal(syscall.SIGKILL)
	h.Within(6*time.Second, "caster to leave after the prompt died", func() bool {
		conn, err := net.DialTimeout("unix", sock, 100*time.Millisecond)
		if err == nil {
			conn.Close()
			return false
		}
		return true
	})
	h.Within(5*time.Second, "demo browser to stop", func() bool {
		l, err := net.Listen("tcp4", strings.TrimPrefix(b.origin, "http://"))
		if err != nil {
			return false
		}
		l.Close()
		return true
	})
}

// The first command in the tour must be enough. The visitor cannot approve
// a prompt on the fake TV, and might look for one on a physical screen.
func TestDemoTourDoesNotTellPeopleToPair(t *testing.T) {
	h := contract.New(t)
	r := h.Input("rimokon status\nexit\n").Run("rimokon", "demo")
	if r.Code != 0 || !strings.Contains(r.Out, "volume") || strings.Contains(r.Out+r.Err, "pairing prompt") {
		t.Fatalf("tour did not start paired (code %d, error %q)", r.Code, r.Err)
	}
}

func TestDemoChangesRemoteControlsWithTheSimulatedSource(t *testing.T) {
	h := contract.New(t)
	p := h.Script("exec rimokon demo")
	h.Within(12*time.Second, "prompt", func() bool { return strings.Contains(p.Out(), "demo> ") || p.Ended() })
	if p.Ended() {
		t.Fatal("demo quit before the prompt")
	}
	b := browserFor(t, p.Out())
	read := func(mode string) string {
		t.Helper()
		var j struct {
			Data struct {
				Strip   struct{ Mode, Source string } `json:"contextual"`
				Speaker struct{ ID string }
			}
		}
		// A command at the prompt can change the simulated TV while the
		// browser still has a cached status for the previous app.
		h.Within(8*time.Second, "phone controls for "+mode, func() bool {
			if err := json.Unmarshal(b.post(t, "/api/status", "{}"), &j); err != nil {
				t.Fatal(err)
			}
			return j.Data.Strip.Mode == mode || p.Ended()
		})
		if j.Data.Strip.Source == "" || j.Data.Speaker.ID != "demo_speaker" {
			t.Fatalf("want %s with linked speaker, got %q and %q", mode, j.Data.Strip.Mode, j.Data.Speaker.ID)
		}
		return j.Data.Strip.Source
	}
	do := func(command string) {
		t.Helper()
		before := strings.Count(p.Out(), "demo> ")
		p.Write(command + "\n")
		h.Within(8*time.Second, "next prompt", func() bool { return strings.Count(p.Out(), "demo> ") > before || p.Ended() })
		if p.Ended() || p.Err() != "" {
			t.Fatalf("demo command failed: %s", p.Err())
		}
	}
	read("basic")
	do("rimokon app YouTube")

	yt := read("youtube")
	if !strings.Contains(string(b.post(t, "/api/tvsearch", `{"q":"wild birds"}`)), `"ok":true`) {
		t.Fatal("the simulated TV refused a local YouTube search")
	}
	read("youtube")
	do("rimokon tv app com.webos.app.hdmi1")

	hdmi := read("hdmi")
	if hdmi == yt {
		t.Fatal("YouTube binding survived input change")
	}
	data := b.post(t, "/api/inputs", `{"source":"`+hdmi+`"}`)
	if !strings.Contains(string(data), `"HDMI_2"`) {
		t.Fatal("missing simulated HDMI 2")
	}
	if !strings.Contains(string(b.post(t, "/api/inputs", `{"source":"`+hdmi+`","id":"HDMI_2"}`)), `"ok":true`) {
		t.Fatal("input switch refused")
	}
	if read("hdmi") == hdmi {
		t.Fatal("HDMI selection did not change the source")
	}
	initial := b.state(t)
	b.post(t, "/api/volume", `{"step":"up"}`)
	if state := b.state(t); state.SpeakerVolume <= initial.SpeakerVolume || state.TVVolume != initial.TVVolume {
		t.Fatal("volume did not control only the speaker")
	}
	do("rimokon -s demo_speaker sonos pause")
	p.CloseInput()
	if r := p.Wait(); r.Code != 0 || r.Err != "" {
		t.Fatalf("speaker pause: %s", r.Err)
	}
}

func TestDemoUnavailableCommandPointsToHelp(t *testing.T) {
	h := contract.New(t)
	r := h.Input("rimokon discover\nexit\n").Run("rimokon", "demo")
	if r.Code != 0 || r.Err != "command is unavailable in the demo. Type help to see what works.\n" {
		t.Fatalf("refusal: code %d and %q", r.Code, r.Err)
	}
}
