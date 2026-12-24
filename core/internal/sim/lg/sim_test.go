//go:build linux || darwin

package lg

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/dlna"
	"github.com/eyadsibai/rimokon/core/internal/shared/ws"
	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
	"github.com/eyadsibai/rimokon/core/internal/sim/simtest"
)

func tvOn(t *testing.T) *Sim {
	t.Helper()
	s, err := Start(Options{PromptTime: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestRendererAppearsAfterWake(t *testing.T) {
	simtest.Turn(t)
	s, err := Start(Options{DLNA: true, DLNAWakeDelay: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	find := func(wait time.Duration) (*dlna.Player, error) {
		ctx, cancel := context.WithTimeout(t.Context(), wait)
		defer cancel()
		return dlna.FindPlayer(ctx, s.Host(), 0)
	}
	if p, err := find(time.Second); err != nil || p == nil {
		t.Fatalf("renderer before power off: %v, %v", p, err)
	}
	if err := s.Set(map[string]any{"power": "off"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Set(map[string]any{"power": "on"}); err != nil {
		t.Fatal(err)
	}
	if s.State().Power != active {
		t.Fatal("SSAP TV must be on while renderer starts")
	}
	if p, err := find(300 * time.Millisecond); p != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("renderer answered immediately after wake: %v, %v", p, err)
	}
	eventually(t, "late DLNA renderer", func() bool {
		p, err := find(300 * time.Millisecond)
		return p != nil && err == nil
	})
}

// With LoadTransition, the renderer loads a video as a real LG does (#629): for a moment it
// still says PLAYING for the video before, at 0:00; then STOPPED; then TRANSITIONING, first
// without a duration, then with it and its clock running; then PLAYING, its clock well on. Its
// replies are slow from STOPPED until a while after that. A resume isn't a load.
func TestARendererLoadsAsARealLG(t *testing.T) {
	load := Load{Stale: 600 * time.Millisecond, Stopped: 600 * time.Millisecond, Unknown: time.Second,
		Running: 1600 * time.Millisecond, Slow: 200 * time.Millisecond, Settle: 800 * time.Millisecond}
	s, err := Start(Options{DLNA: true, LoadTransition: load})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	video := func(name string) string { return "http://" + s.Host() + ":9/" + name }
	ask := func(action, args string) (string, time.Duration) { t.Helper(); return askDMR(t, s, action, args) }
	field := replyField
	// play loads a video and follows it until a while after it plays, asking for its state and
	// its position by turns. It says what each said, in order, the same in a row once.
	play := func(name string) (states, places []string) {
		t.Helper()
		ask("SetAVTransportURI", "<CurrentURI>"+video(name)+"</CurrentURI><CurrentURIMetaData>"+
			html.EscapeString(`<res duration="0:00:40.000">`+video(name)+`</res>`)+"</CurrentURIMetaData>")
		if _, took := ask("Play", "<Speed>1</Speed>"); took >= load.Slow {
			t.Errorf("Play took %s: it's slow only once it loads", took)
		}
		note := func(list *[]string, what string) {
			if len(*list) == 0 || (*list)[len(*list)-1] != what {
				*list = append(*list, what)
			}
		}
		var playing time.Time
		for {
			reply, took := ask("GetTransportInfo", "")
			state, asked := field(reply, "CurrentTransportState"), time.Now().Add(-took)
			stale := state == "PLAYING" && (len(states) == 0 || slices.Equal(states, []string{"PLAYING"}))
			switch {
			case stale && took >= load.Slow:
				t.Errorf("the stale PLAYING took %s", took)
			case playing.IsZero() && !stale && state != "STOPPED" && took < load.Slow:
				t.Errorf("%s took %s while it loaded", state, took)
			case !playing.IsZero() && asked.After(playing.Add(load.Settle)) && took >= load.Slow:
				t.Errorf("%s took %s, %s after it played", state, took, asked.Sub(playing))
			}
			note(&states, state)
			if state == "PLAYING" && len(states) > 1 && playing.IsZero() {
				playing = time.Now()
			}
			reply, _ = ask("GetPositionInfo", "")
			uri, length, at := field(reply, "TrackURI"), field(reply, "TrackDuration"), field(reply, "RelTime")
			if strings.HasSuffix(uri, name) && length != "0:00:00" && at != "0:00:00" {
				note(&places, uri[strings.LastIndexByte(uri, '/')+1:]+" "+length+" running")
			} else {
				note(&places, uri[strings.LastIndexByte(uri, '/')+1:]+" "+length+" "+at)
			}
			if !playing.IsZero() && time.Since(playing) > load.Settle+3*load.Slow {
				if at < "0:00:01" {
					t.Errorf("%s: playing, its clock is at %s, not on from its TRANSITIONING", name, at)
				}
				return states, places
			}
		}
	}
	states, places := play("a.mp4")
	if want := []string{"STOPPED", "TRANSITIONING", "PLAYING"}; !slices.Equal(states, want) {
		t.Errorf("the first video's load said %q, want %q", states, want)
	}
	if want := []string{" NOT_IMPLEMENTED 0:00:00", "a.mp4 0:00:00 0:00:00", "a.mp4 0:00:40.000 0:00:00", "a.mp4 0:00:40.000 running"}; !slices.Equal(places, want) {
		t.Errorf("the first video's load placed it %q, want %q", places, want)
	}
	states, places = play("b.mp4")
	if want := []string{"PLAYING", "STOPPED", "TRANSITIONING", "PLAYING"}; !slices.Equal(states, want) {
		t.Errorf("the next video's load said %q, want %q", states, want)
	}
	if want := []string{"a.mp4 0:00:40.000 0:00:00", "b.mp4 0:00:00 0:00:00", "b.mp4 0:00:40.000 0:00:00", "b.mp4 0:00:40.000 running"}; !slices.Equal(places, want) {
		t.Errorf("the next video's load placed it %q, want %q", places, want)
	}
	ask("Pause", "")
	if _, took := ask("Play", ""); took >= load.Slow {
		t.Errorf("a resume took %s", took)
	}
	if reply, took := ask("GetTransportInfo", ""); field(reply, "CurrentTransportState") != "PLAYING" || took >= load.Slow {
		t.Errorf("after a resume: %s in %s, want PLAYING at once", field(reply, "CurrentTransportState"), took)
	}
}

// askDMR asks its renderer's AVTransport: what it said, and how long it took to.
func askDMR(t *testing.T, s *Sim, action, args string) (string, time.Duration) {
	t.Helper()
	status, reply, took := tellDMR(t, s, action, args)
	if status != 200 {
		t.Fatalf("%s: %d %s", action, status, reply)
	}
	return reply, took
}

// tellDMR is askDMR for one the renderer may refuse.
func tellDMR(t *testing.T, s *Sim, action, args string) (int, string, time.Duration) {
	t.Helper()
	urn := simkit.AVTransport
	req, err := http.NewRequestWithContext(t.Context(), "POST", "http://"+s.Host()+":1817/dmr/control/AVTransport",
		strings.NewReader(`<u:`+action+` xmlns:u="`+urn+`"><InstanceID>0</InstanceID>`+args+`</u:`+action+`>`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("SOAPAction", `"`+urn+"#"+action+`"`)
	began := time.Now()
	resp, err := simtest.HTTP.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), time.Since(began)
}

// replyField is the text of a reply's element name, or "?".
func replyField(reply, name string) string {
	if m := regexp.MustCompile(`<` + name + `>([^<]*)</` + name + `>`).FindStringSubmatch(reply); m != nil {
		return m[1]
	}
	return "?"
}

// A video the renderer has played before, by its file name, loads as a real LG's did (#636):
// STOPPED, then PLAYING with no TRANSITIONING, its clock running though it says 0:00 for Still;
// then the clock as it is, which started Behind after the PLAYING. Its replies aren't slow. A load without Again or Still loads it as
// the first time, and another file is loaded as the first time.
func TestARendererLoadsAVideoItHasPlayedAgainAsARealLG(t *testing.T) {
	load := Load{Stale: 300 * time.Millisecond, Stopped: 300 * time.Millisecond, Unknown: 400 * time.Millisecond,
		Running: 400 * time.Millisecond, Slow: 150 * time.Millisecond, Settle: 300 * time.Millisecond,
		Again: 600 * time.Millisecond, Still: 2000 * time.Millisecond, Behind: 500 * time.Millisecond}
	for _, tc := range []struct {
		name string
		load Load
		want []string // what it says as it loads the first video again
	}{{"again", load, []string{"STOPPED", "PLAYING"}}, {"not set", Load{Stale: load.Stale, Stopped: load.Stopped,
		Unknown: load.Unknown, Running: load.Running}, []string{"PLAYING", "STOPPED", "TRANSITIONING", "PLAYING"}}} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Start(Options{DLNA: true, LoadTransition: tc.load})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { s.Close() })
			// each load has an address of its own, as the caster's do
			video := func(token, name string) string {
				return "http://" + s.Host() + ":9/file/" + token + "/" + name + "?n=1"
			}
			give := func(uri string) {
				askDMR(t, s, "SetAVTransportURI", "<CurrentURI>"+html.EscapeString(uri)+"</CurrentURI><CurrentURIMetaData>"+
					html.EscapeString(`<res duration="0:00:40.000">`+html.EscapeString(uri)+`</res>`)+"</CurrentURIMetaData>")
				askDMR(t, s, "Play", "<Speed>1</Speed>")
			}
			// follow asks by turns until it has played for a while: what it said, the same in a
			// row once; where it said it was then, and first after 0:00; and how far its own
			// clock was on at most while it said 0:00. quick: none of its replies may be slow.
			follow := func(uri string, played time.Duration, quick bool) (states []string, at, first string, behind time.Duration) {
				give(uri)
				began := time.Now()
				for time.Since(began) < played {
					reply, took := askDMR(t, s, "GetTransportInfo", "")
					if took >= load.Slow && quick {
						t.Errorf("%s took %s", replyField(reply, "CurrentTransportState"), took)
					}
					if state := replyField(reply, "CurrentTransportState"); len(states) == 0 || states[len(states)-1] != state {
						states = append(states, state)
					}
					reply, _ = askDMR(t, s, "GetPositionInfo", "")
					at = replyField(reply, "RelTime")
					if first == "" && at != "0:00:00" {
						first = at
					}
					if own := s.Played(); at == "0:00:00" && own > 0 && strings.HasSuffix(replyField(reply, "TrackURI"), uri[strings.LastIndexByte(uri, '/'):]) {
						behind = max(behind, time.Duration(own)*time.Second)
					}
					time.Sleep(50 * time.Millisecond)
				}
				return states, at, first, behind
			}
			if states, _, _, _ := follow(video("t1", "a.mp4"), 2500*time.Millisecond, false); !slices.Equal(states, []string{"STOPPED", "TRANSITIONING", "PLAYING"}) {
				t.Errorf("its first load of a.mp4 said %q", states)
			}
			if states, _, _, _ := follow(video("t2", "b.mp4"), 2500*time.Millisecond, false); !slices.Equal(states, []string{"PLAYING", "STOPPED", "TRANSITIONING", "PLAYING"}) {
				t.Errorf("its first load of b.mp4 said %q", states)
			}
			states, at, first, behind := follow(video("t3", "a.mp4"), load.Again+load.Still+1200*time.Millisecond, tc.name == "again")
			if !slices.Equal(states, tc.want) {
				t.Errorf("a.mp4 again, at a new address, said %q, want %q", states, tc.want)
			}
			if tc.name != "again" {
				return
			}
			if s.Loading() != "" || at < "0:00:01" {
				t.Errorf("a while after its clock stood: %s, at %s", s.Loading(), at)
			}
			if behind < time.Second {
				t.Errorf("its clock never ran while it said 0:00 (%s behind at most)", behind)
			}
			// its clock started Behind after its PLAYING: 1.5 s once Still is over, not 2
			if first != "0:00:01" {
				t.Errorf("once its clock stood for Still, it said %s first, want 0:00:01", first)
			}
			// a conversion's address names every video alike: each is a first load
			stream := func(token string, n int) string {
				return fmt.Sprintf("http://%s:9/stream/%s/video.mkv?t=0&n=%d", s.Host(), token, n)
			}
			for i, uri := range []string{stream("s1", 1), stream("s2", 2)} {
				if states, _, _, _ := follow(uri, 2500*time.Millisecond, false); !slices.Contains(states, "TRANSITIONING") {
					t.Errorf("conversion %d (another video) said %q, not as a first load", i+1, states)
				}
			}
			give(video("t4", "a.mp4"))
			time.Sleep(load.Again + 100*time.Millisecond)
			if reply, _ := askDMR(t, s, "GetPositionInfo", ""); s.Loading() != "still" || replyField(reply, "RelTime") != "0:00:00" ||
				replyField(reply, "TrackDuration") != "0:00:40.000" || !strings.HasSuffix(replyField(reply, "TrackURI"), "/t4/a.mp4?n=1") {
				t.Errorf("while its clock stands (%s): %s", s.Loading(), reply)
			}
		})
	}
}

// dial is Beam's own WebSocket client on SSAP, over TLS, let in.
func dial(t *testing.T, s *Sim) *ws.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := ws.Dial(ctx, "wss://"+s.Host()+":3001/")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Abort)
	stop := time.AfterFunc(20*time.Second, c.Abort) // a message that never comes
	t.Cleanup(func() { stop.Stop() })
	c.Send(pair)
	hear(t, c, "PROMPT")
	hear(t, c, "client-key")
	return c
}

func hear(t *testing.T, c *ws.Conn, want string) string {
	t.Helper()
	msg, err := c.Recv()
	if err != nil || !strings.Contains(msg, want) {
		t.Fatalf("got %q, %v; want a message with %s", msg, err, want)
	}
	return msg
}

func at(s *Sim, port int) string { return net.JoinHostPort(s.Host(), strconv.Itoa(port)) }

func request(uri, payload string) string {
	return `{"id": "r", "type": "request", "uri": "ssap://` + uri + `", "payload": ` + payload + `}`
}

func eventually(t *testing.T, what string, is func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !is(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("never: " + what)
		}
	}
}

func TestDLNAFetchRecordsFailureWhenPeerCloses(t *testing.T) {
	s := newSim(Options{Host: "127.0.0.1", DLNA: true})
	t.Cleanup(s.player.Close)
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	link := "http://" + l.Addr().String() + "/none"
	if status, body := s.player.Do("SetAVTransportURI", "<CurrentURI>"+link+"</CurrentURI>"); status != 200 {
		t.Fatalf("load: %d %s", status, body)
	}
	if status, body := s.player.Do("Play", ""); status != 200 {
		t.Fatalf("play: %d %s", status, body)
	}
	if err := l.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	conn, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil || line != "GET /none HTTP/1.1\r\n" {
		t.Fatalf("media request: %q (%v)", line, err)
	}
	// The real media fetch is waiting on a live connection. The LG state
	// does not count it as a failure yet. Closing it makes the result
	// visible without waiting for the fetch's 20-second deadline.
	if fetches := s.State().DLNA.Fetches; len(fetches) != 0 {
		t.Fatalf("fetch completed before the peer closed: %v", fetches)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "failed video fetch recorded", func() bool {
		return slices.Equal(s.State().DLNA.Fetches, []int{0})
	})
}

// With Keyframes, a Seek between them has the renderer say the target for SeekBehind, then go on from
// the keyframe before it, as a real LG did (#781).
func TestASeekLandsOnAKeyframe(t *testing.T) {
	s, err := Start(Options{DLNA: true, LoadTransition: Load{SeekBehind: 700 * time.Millisecond, Keyframes: 10 * time.Second}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	askDMR(t, s, "SetAVTransportURI", "<CurrentURI>http://"+s.Host()+":9/file/t1/a.mp4</CurrentURI><CurrentURIMetaData></CurrentURIMetaData>")
	askDMR(t, s, "Play", "")
	for _, to := range []struct {
		target string
		want   []string
	}{{"0:00:35", []string{"0:00:35", "0:00:30", "0:00:31"}}, {"0:00:40", []string{"0:00:40", "0:00:41"}}} {
		askDMR(t, s, "Seek", "<Unit>REL_TIME</Unit><Target>"+to.target+"</Target>")
		var said []string
		for began := time.Now(); time.Since(began) < 2*time.Second; time.Sleep(20 * time.Millisecond) {
			reply, _ := askDMR(t, s, "GetPositionInfo", "")
			if at := replyField(reply, "RelTime"); len(said) == 0 || at != said[len(said)-1] {
				said = append(said, at)
			}
		}
		if !slices.Equal(said, to.want) {
			t.Errorf("taken to %s it said %q, not %q", to.target, said, to.want)
		}
	}
}

// Told to refuse a Seek, or while it's paused with PausedSeekRefused, the renderer stays where it is.
func TestRefusedSeeks(t *testing.T) {
	s, err := Start(Options{DLNA: true, PausedSeekRefused: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	seek := func(want int) {
		t.Helper()
		if got, _, _ := tellDMR(t, s, "Seek", "<Unit>REL_TIME</Unit><Target>0:01:00</Target>"); got != want {
			t.Errorf("it answered %d, not %d", got, want)
		}
	}
	video := httptest.NewServer(http.NotFoundHandler())
	defer video.Close()
	askDMR(t, s, "SetAVTransportURI", "<CurrentURI>"+video.URL+"/a.mp4</CurrentURI><CurrentURIMetaData></CurrentURIMetaData>")
	askDMR(t, s, "Play", "")
	s.RefuseSeeks(1)
	seek(500)
	if at := s.Played(); at >= 60 {
		t.Error("it went to", at)
	}
	seek(200)
	if at := s.Played(); at < 60 {
		t.Error("it stayed at", at)
	}
	askDMR(t, s, "Pause", "")
	seek(500)
	askDMR(t, s, "Play", "")
	seek(200)
}

// button_delay holds a button on the pointer socket back, so what comes over SSAP after it is
// pressed first: two connections, which the TV needn't take in the order they were sent.
func TestButtonDelay(t *testing.T) {
	simtest.Turn(t)
	s := tvOn(t)
	if err := s.Set(map[string]any{"button_delay": 0.3}); err != nil {
		t.Fatal(err)
	}
	c := dial(t, s)
	c.Send(request("com.webos.service.networkinput/getPointerInputSocket", "{}"))
	path := regexp.MustCompile(`"socketPath": ?"([^"]+)"`).FindStringSubmatch(hear(t, c, "socketPath"))
	if path == nil {
		t.Fatal("no socketPath")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	p, err := ws.Dial(ctx, path[1])
	if err != nil {
		t.Fatal(err)
	}
	defer p.Abort()
	p.Send("type:button\nname:UP\n\n")
	c.Send(request("com.webos.service.ime/sendEnterKey", "{}"))
	hear(t, c, `"returnValue"`)
	eventually(t, "both keys", func() bool { return len(s.State().Keys) == 2 })
	if keys := s.State().Keys; !slices.Equal(keys, []string{"ENTER", "UP"}) {
		t.Errorf("keys %q, want ENTER first", keys)
	}
	s.Set(map[string]any{"clear": true})
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.more.buttonDelay != 0 {
		t.Error("clear kept button_delay")
	}
}

// foreground_delay answers an ask for the app on screen late, with the app on screen then;
// leave_once_seen switches apps once an answer has named the first (once), as a viewer would
// once Beam has seen it.
func TestForegroundDelayAndLeaveOnceSeen(t *testing.T) {
	simtest.Turn(t)
	s := tvOn(t)
	first := s.State().App
	if err := s.Set(map[string]any{"foreground_delay": 0.3, "leave_once_seen": map[string]any{first: "netflix"}}); err != nil {
		t.Fatal(err)
	}
	c := dial(t, s)
	ask := request("com.webos.applicationManager/getForegroundAppInfo", "{}")
	start := time.Now()
	c.Send(ask)
	hear(t, c, first)
	if took := time.Since(start); took < 300*time.Millisecond {
		t.Errorf("answered in %v", took)
	}
	if app := s.State().App; app != "netflix" {
		t.Errorf("on screen once seen: %q", app)
	}
	s.Set(map[string]any{"app": first})
	c.Send(ask)
	hear(t, c, first)
	if app := s.State().App; app != first {
		t.Errorf("switched twice: %q", app)
	}
	s.Set(map[string]any{"leave_once_seen": map[string]any{first: "netflix"}, "clear": true})
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.more.foregroundDelay != 0 || s.more.leaveOnceSeen != [2]string{} {
		t.Errorf("clear kept %v, %q", s.more.foregroundDelay, s.more.leaveOnceSeen)
	}
}

// Close doesn't wait out a delay: a request held back by foreground_delay or button_delay
// ends with the simulator, and the test that closes it goes on.
func TestCloseDuringADelay(t *testing.T) {
	for _, delay := range []string{"foreground_delay", "button_delay"} {
		t.Run(delay, func(t *testing.T) {
			simtest.Turn(t)
			s := tvOn(t)
			if err := s.Set(map[string]any{delay: 60}); err != nil {
				t.Fatal(err)
			}
			c := dial(t, s)
			if delay == "foreground_delay" {
				c.Send(request("com.webos.applicationManager/getForegroundAppInfo", "{}"))
			} else {
				c.Send(request("com.webos.service.networkinput/getPointerInputSocket", "{}"))
				path := regexp.MustCompile(`"socketPath": ?"([^"]+)"`).FindStringSubmatch(hear(t, c, "socketPath"))
				if path == nil {
					t.Fatal("no socketPath")
				}
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				p, err := ws.Dial(ctx, path[1])
				if err != nil {
					t.Fatal(err)
				}
				defer p.Abort()
				p.Send("type:button\nname:UP\n\n")
			}
			time.Sleep(200 * time.Millisecond) // the request is in its delay
			closed := make(chan struct{})
			go func() { s.Close(); close(closed) }()
			select {
			case <-closed:
			case <-time.After(5 * time.Second):
				t.Fatalf("Close waited out the %s", delay)
			}
		})
	}
}

// A test of Beam would use it like this: from the test's own process, through its methods.
func TestFromGo(t *testing.T) {
	simtest.Turn(t)
	s := tvOn(t)
	if err := s.Set(map[string]any{"volume": 3, "errors": map[string]string{"ssap://x": "500 no"}, "unanswered": []string{"ssap://y"}}); err != nil {
		t.Fatal(err)
	}
	c := dial(t, s)
	for _, r := range [][2]string{{"audio/volumeUp", "{}"}, {"system.launcher/launch", `{"id": "youtube.leanback.v4", "params": {"a": [1, {"b": null}]}}`},
		{"system.launcher/launch", `{"id": "youtube.leanback.v4", "params": {"contentTarget": "https://www.youtube.com/tv?launch=search&q=cats"}}`},
		{"system.notifications/createToast", `{"message": "hi"}`}, {"tv/executeOneShot", "{}"}, {"media.controls/play", "{}"}} {
		c.Send(request(r[0], r[1]))
		hear(t, c, `"returnValue": true`)
	}
	s.mu.Lock()
	s.st.Pointer = append(s.st.Pointer, Pointer{Type: "move", DX: "1", DY: "2", Down: "0", said: pointerFields("type:move\ndx:1\ndy:2\ndown:0")})
	s.mu.Unlock()
	st := s.State()
	if st.Power != "Active" || st.Volume != 4 || st.App != youTube || st.Paired != 1 || st.Prompts != 1 || st.Registrations != 1 || st.Shots != 1 ||
		!reflect.DeepEqual(st.Toasts, []string{"hi"}) || !reflect.DeepEqual(st.Media, []string{"play"}) || st.YouTubeSearch != "cats" ||
		!reflect.DeepEqual(st.Running, []string{liveTV, youTube}) || st.Errors["ssap://x"] != "500 no" || st.DLNA != nil {
		t.Errorf("%+v", st)
	}
	if l := st.Launches; len(l) != 2 || l[0].ID != youTube || !reflect.DeepEqual(l[0].Params, map[string]any{"a": []any{1.0, map[string]any{"b": nil}}}) {
		t.Errorf("launches: %+v", l)
	}
	st.Toasts[0], st.Inputs["HDMI_1"] = "changed", Input{} // a copy
	if now := s.State(); now.Toasts[0] != "hi" || !now.Inputs["HDMI_1"].HDMIPlugIn {
		t.Error("State gave its own away")
	}

	// the same, over /_sim/ as the contract harness asks
	resp, err := simtest.HTTP.Get(fmt.Sprintf("http://%s:%d/_sim/state", s.Host(), s.ControlPort()))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var over State
	if err := json.NewDecoder(resp.Body).Decode(&over); err != nil {
		t.Fatal(err)
	}
	want := s.State()
	for i := range want.Launches {
		want.Launches[i].said = nil
	}
	want.Pointer[0].said = nil
	if !reflect.DeepEqual(over, want) {
		t.Errorf("over HTTP %+v\nfrom Go    %+v", over, want)
	}
}

// What /_sim/set refuses, with nothing changed (where the Python simulator didn't refuse).
func TestSet_Strict(t *testing.T) {
	simtest.Turn(t)
	s := tvOn(t)
	before := fmt.Sprintf("%+v", s.State())
	for name, values := range map[string][]any{
		"power": {"standby", nil}, "volume": {"3", 1.5}, "muted": {1}, "app": {nil, ""}, "keyboard": {"yes"}, "text": {5}, "pairing": {"later", nil},
		"sound_output": {nil}, "quick_start": {0}, "stall_handshakes": {"2"}, "launch_delay": {"1", -1, nil}, "button_delay": {"1", -1}, "foreground_delay": {"1", -1},
		"leave_once_seen": {nil, "netflix", map[string]any{}, map[string]any{"a": 1}, map[string]any{"a": ""}, map[string]any{"": "b"}, map[string]any{"a": "b", "c": "d"}}, "mute_delay": {nil, true},
		"dial_reattach": {1}, "dial_screens": {1}, "dial_stop_refused": {1}, "dial_stop_race": {1}, "dial_errors": {1.5}, "dial_garbled": {nil}, "standby_dial": {"no"},
		"devmode_token": {5}, "devmode_echo": {1}, "name": {5}, "model": {nil}, "forget": {1}, "clear": {"yes"}, "volumes": {3},
		"inputs": {nil, []any{}, map[string]any{"HDMI_9": map[string]any{}}, map[string]any{"HDMI_1": map[string]any{"on": true}}, map[string]any{"HDMI_1": map[string]any{"connected": 1}}},
		"errors": {nil}, "unanswered": {nil}, "screenshot": {nil, []any{1, 2, "3"}, []any{1, 2, 3, 4}},
	} {
		for _, bad := range values {
			err := s.Set(map[string]any{"app": "x", name: bad, "zzz": true})
			if err == nil {
				t.Errorf("%s: %v was taken", name, bad)
			} else if !strings.Contains(err.Error(), name) {
				t.Errorf("%s: %v: %v", name, bad, err)
			}
		}
	}
	if after := fmt.Sprintf("%+v", s.State()); after != before {
		t.Errorf("a refused change changed it:\n%s\n%s", before, after)
	}
}

func TestStart_Refuses(t *testing.T) {
	simtest.Turn(t)
	for _, o := range []Options{{Host: "192.0.2.1"}, {Host: "localhost"},
		{Host: "0.0.0.0", Join: "127.0.0.1"}, {Host: "0.0.0.0", WOL: true, MAC: "02:00:00:00:00:01"}, {Host: "198.51.100.7", Join: "127.0.0.1"}, {Pairing: "timeout"}, {Host: "127.0.0.1", WOL: true, MAC: "02:00"}} {
		if s, err := Start(o); err == nil {
			s.Close()
			t.Errorf("%+v started", o)
		}
	}
}

// A wake with one of its ports taken leaves it off, not "Active" with nothing listening, and
// keeps none of them; the next wake works.
func TestWake_CantListen(t *testing.T) {
	simtest.Turn(t)
	s := tvOn(t)
	for _, port := range []int{wsPort, wssPort, dialPort} {
		s.Set(map[string]any{"power": "off"})
		squatter, err := net.Listen("tcp4", at(s, port))
		if err != nil {
			t.Fatal(err)
		}
		for _, power := range []string{"Active", "on", "Screen Off"} {
			if s.Set(map[string]any{"power": power}); s.State().Power != "off" {
				t.Errorf("%d taken, and %s is %s", port, power, s.State().Power)
			}
		}
		squatter.Close()
		if s.Set(map[string]any{"power": "Active"}); s.State().Power != "Active" {
			t.Errorf("the wake after %d was taken left it %s", port, s.State().Power)
		}
		dial(t, s)
	}
}

// Off, its ports are free at once, with clients still connected, and it can be on and off again
// as fast as anyone asks.
func TestOffAndOn(t *testing.T) {
	simtest.Turn(t)
	s := tvOn(t)
	for range 20 {
		c := dial(t, s)
		s.Set(map[string]any{"power": "off"})
		for _, port := range []int{wsPort, wssPort, dialPort} {
			if c, err := net.Dial("tcp", at(s, port)); err == nil {
				c.Close()
				t.Fatalf("off, and %d is open", port)
			}
		}
		if msg, err := c.Recv(); err == nil {
			t.Fatalf("off, and it said %s", msg)
		}
		s.Set(map[string]any{"power": "on"})
	}
}

// Ports taken are an error and leave nothing behind; Close frees them all, whatever its clients
// are doing, and can be called again.
func TestClose(t *testing.T) {
	simtest.Alone(t) // it counts goroutines
	s := tvOn(t)
	if _, err := Start(Options{Host: s.Host()}); !errors.Is(err, syscall.EADDRINUSE) {
		t.Errorf("a second one on %s: %v", s.Host(), err)
	}
	before := runtime.NumGoroutine()
	dial(t, s)
	s.Set(map[string]any{"stall_handshakes": 1})
	for _, port := range []int{wsPort, wssPort, dialPort} { // a stalled handshake, half a TLS one, and half a request
		c, err := net.Dial("tcp", at(s, port))
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if io.WriteString(c, "GET / HTTP/1.1\r\n"); port == wsPort {
			io.WriteString(c, "Host: tv\r\n\r\n")
		}
	}
	eventually(t, "a stalled handshake", func() bool { return s.State().Stalled == 1 })
	done := make(chan bool)
	go func() { s.Close(); s.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close is stuck")
	}
	eventually(t, "its goroutines gone", func() bool { return runtime.NumGoroutine() < before })
	s.Set(map[string]any{"power": "off"}) // off and on again, once it's closed: nothing listens
	s.Set(map[string]any{"power": "on"})
	again, err := Start(Options{Host: s.Host()})
	if err != nil {
		t.Fatalf("its ports aren't free: %v", err)
	}
	again.Close()
}

// Close doesn't wait for the person at the TV.
func TestClose_WhilePrompting(t *testing.T) {
	simtest.Turn(t)
	s, err := Start(Options{PromptTime: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	c, err := ws.Dial(within(t, 10*time.Second), "ws://"+s.Host()+":3000/")
	if err != nil {
		t.Fatal(err)
	}
	defer time.AfterFunc(20*time.Second, c.Abort).Stop()
	defer c.Abort()
	c.Send(pair)
	hear(t, c, "PROMPT")
	done := make(chan bool)
	go func() { s.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close is stuck")
	}
}

// A handshake left unanswered ends when the TV goes off.
func TestStall_Off(t *testing.T) {
	simtest.Turn(t)
	s := tvOn(t)
	s.Set(map[string]any{"stall_handshakes": 1})
	c, err := net.Dial("tcp", s.Host()+":3000")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	io.WriteString(c, "GET / HTTP/1.1\r\nHost: tv\r\n\r\n")
	eventually(t, "a stalled handshake", func() bool { return s.State().Stalled == 1 })
	s.Set(map[string]any{"power": "off"})
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if b, err := io.ReadAll(c); err != nil && !errors.Is(err, syscall.ECONNRESET) || len(b) > 0 {
		t.Errorf("%q, %v", b, err)
	}
}

// offAtHijack is a connection taken over just as the TV goes off.
type offAtHijack struct {
	http.ResponseWriter
	off func()
}

func (w offAtHijack) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	w.off()
	return http.NewResponseController(w.ResponseWriter).Hijack()
}

// A handshake that comes as the TV goes off, on one of its own ports no longer: refused once
// it's off, stalls or not, and said goodbye to when it goes off in between.
func TestOff_Meanwhile(t *testing.T) {
	simtest.Turn(t)
	s := tvOn(t)
	off := func() { s.Set(map[string]any{"power": "off"}) }
	var srv simkit.Server
	defer srv.Close()
	l, err := simkit.Listen(s.Host(), 0)
	if err != nil {
		t.Fatal(err)
	}
	srv.Serve(l, nil, simkit.Routes{{Methods: "GET", Path: "/", Handle: func(w http.ResponseWriter, r *http.Request, _ string) {
		s.socket(0, s.ssap)(offAtHijack{w, off}, r, "")
	}}})
	shake := func() string {
		c, err := net.Dial("tcp", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		io.WriteString(c, "GET / HTTP/1.1\r\nHost: x\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: AAAAAAAAAAAAAAAAAAAAAA==\r\nSec-WebSocket-Version: 13\r\n\r\n")
		c.Write([]byte{0x88, 0x80, 0, 0, 0, 0})
		c.SetReadDeadline(time.Now().Add(5 * time.Second))
		resp, err := http.ReadResponse(bufio.NewReader(c), nil)
		if err != nil {
			return err.Error()
		}
		return resp.Status
	}
	if got := shake(); got != "101 Switching Protocols" || s.State().Power != "off" {
		t.Errorf("going off: %s", got)
	}
	s.Set(map[string]any{"stall_handshakes": 1})
	if got := shake(); got != "503 Service Unavailable" || s.State().Stalled != 0 {
		t.Errorf("off: %s, %d stalled", got, s.State().Stalled)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.sockets) != 0 {
		t.Errorf("%d connections, and it's off", len(s.sockets))
	}
}

// The TV waits for the person at it, and going off takes the prompt away for good.
func TestPrompt(t *testing.T) {
	simtest.Turn(t)
	s, err := Start(Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.opts.PromptTime != 300*time.Millisecond {
		t.Errorf("the person takes %v", s.opts.PromptTime)
	}
	began := time.Now()
	dial(t, s)
	if took := time.Since(began); took < 300*time.Millisecond {
		t.Errorf("let in after %v", took)
	}
	c, err := ws.Dial(within(t, 10*time.Second), "ws://"+s.Host()+":3000/")
	if err != nil {
		t.Fatal(err)
	}
	defer time.AfterFunc(20*time.Second, c.Abort).Stop()
	defer c.Abort()
	c.Send(pair)
	hear(t, c, "PROMPT")
	s.Set(map[string]any{"power": "off"})
	s.Set(map[string]any{"power": "on"})
	if msg, err := c.Recv(); err == nil {
		t.Errorf("off, and it said %s", msg)
	}
	time.Sleep(400 * time.Millisecond) // past when the person would have said yes
	if st := s.State(); st.Paired != 1 || st.Prompts != 2 {
		t.Errorf("%d paired of %d prompts", st.Paired, st.Prompts)
	}
}

// How long the delays take, which the parity tests can't compare.
func TestDelays(t *testing.T) {
	simtest.Turn(t)
	s := tvOn(t)
	c := dial(t, s)
	s.Set(map[string]any{"launch_delay": 0.3, "mute_delay": map[string]any{"on": 0.2, "off": 0.1}})
	for _, d := range []struct {
		uri, payload string
		least        time.Duration
		is           func(State) bool
	}{
		{"system.launcher/launch", `{"id": "netflix"}`, 300 * time.Millisecond, func(st State) bool { return st.App == "netflix" }},
		{"audio/setMute", `{"mute": true}`, 200 * time.Millisecond, func(st State) bool { return st.Muted }},
		{"audio/setMute", `{"mute": false}`, 100 * time.Millisecond, func(st State) bool { return !st.Muted }},
	} {
		began := time.Now()
		c.Send(request(d.uri, d.payload))
		eventually(t, d.uri, func() bool { return d.is(s.State()) })
		if took := time.Since(began); took < d.least || took > d.least+2*time.Second {
			t.Errorf("%s %s took %v, not %v", d.uri, d.payload, took, d.least)
		}
	}
}

// A client that stops reading holds up nobody else, and one that's gone is forgotten.
func TestStuckReader(t *testing.T) {
	simtest.Turn(t)
	s := tvOn(t)
	gone := dial(t, s)
	gone.Send(`{"id": 1, "type": "subscribe", "uri": "ssap://audio/getVolume"}`)
	hear(t, gone, "volumeStatus")
	gone.Abort()
	left := func() (sockets, subs int) {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.sockets), len(s.subs)
	}
	eventually(t, "a gone client forgotten", func() bool { a, b := left(); return a+b == 0 })

	const asks = 3000 // about 2 KB back for each, and nothing reads them
	c := dial(t, s)
	for range asks {
		c.Send(request("com.webos.applicationManager/listLaunchPoints", "{}"))
	}
	c.Send(request("audio/setVolume", `{"volume": 77}`))
	for end := time.Now().Add(20 * time.Second); s.State().Volume != 77; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("it's still answering")
		}
	}
	began := time.Now()
	dial(t, s)
	s.Set(map[string]any{"power": "off"})
	s.State()
	s.Close()
	if took := time.Since(began); took > 3*time.Second {
		t.Errorf("another client, off and the end took %v", took)
	}
}

// An ordinary successful DELETE would give the same sequence of
// launches in the command's log. Check the one-shot race directly.
func TestDIAL_ExitJustBeforeStop(t *testing.T) {
	simtest.Turn(t)
	s := tvOn(t)
	if err := s.Set(map[string]any{"dial_stop_race": true}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []int{http.StatusNotFound, http.StatusOK} {
		s.dial(s.dialLaunch)(httptest.NewRecorder(), httptest.NewRequest("POST", "/apps/YouTube", nil), "YouTube")
		stop := httptest.NewRecorder()
		s.dial(s.dialStop)(stop, httptest.NewRequest("DELETE", "/apps/YouTube/run", nil), "YouTube")
		if stop.Code != want || s.State().DIAL.Screen != "" {
			t.Fatalf("stop returned %d, want %d and no active screen", stop.Code, want)
		}
	}
}

// DIAL's connections in a standby it isn't served in are reset, not ended.
func TestDIAL_Reset(t *testing.T) {
	simtest.Turn(t)
	s := tvOn(t)
	s.Set(map[string]any{"power": "Active Standby", "standby_dial": false})
	c, err := net.Dial("tcp", at(s, dialPort))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	io.WriteString(c, "GET /apps/YouTube HTTP/1.1\r\nHost: tv\r\n\r\n")
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if b, err := io.ReadAll(c); !errors.Is(err, syscall.ECONNRESET) || len(b) > 0 {
		t.Errorf("%q, %v", b, err)
	}
}

// Several TVs at once, each with an address and a state of its own.
func TestSideBySide(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only Linux has more than one loopback address")
	}
	simtest.Turn(t)
	var sims []*Sim
	for i := range 4 {
		s := tvOn(t)
		if err := s.Set(map[string]any{"volume": i}); err != nil {
			t.Fatal(err)
		}
		sims = append(sims, s)
	}
	for i, s := range sims {
		if v := s.State().Volume; v != i {
			t.Errorf("TV %d has volume %d", i, v)
		}
	}
}

// Moonlight is on the TV for the wireless screen only.
func TestMoonlight(t *testing.T) {
	simtest.Turn(t)
	s, err := Start(Options{Moonlight: true, PromptTime: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c := dial(t, s)
	for _, uri := range []string{"com.webos.applicationManager/listLaunchPoints", "com.webos.applicationManager/listApps"} {
		c.Send(request(uri, "{}"))
		hear(t, c, `"id": "com.limelight.webos", "title": "Moonlight"`)
	}
	c.Send(request("system.launcher/launch", `{"id": "com.limelight.webos"}`))
	hear(t, c, `"returnValue": true`)
	if len(launchPoints) != 5 || s.State().App != "com.limelight.webos" {
		t.Errorf("%v, showing %s", launchPoints, s.State().App)
	}
}

// within is a context that ends with the test, or after d: no wait in a test is without an end.
func within(t *testing.T, d time.Duration) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	t.Cleanup(cancel)
	return ctx
}

// A DIAL request that waited for the TV while it went off isn't answered: it's reset, as one
// that came in standby with no DIAL is.
func TestDIAL_OffMeanwhile(t *testing.T) {
	simtest.Turn(t)
	s := tvOn(t)
	var srv simkit.Server
	defer srv.Close()
	l, err := simkit.Listen(s.Host(), 0)
	if err != nil {
		t.Fatal(err)
	}
	waiting := make(chan struct{})
	srv.Serve(l, nil, simkit.Routes{{Methods: "GET", Path: "/apps/{name}", Handle: func(w http.ResponseWriter, r *http.Request, app string) {
		close(waiting) // and then waits for s.mu, which the test holds
		s.dial(s.dialApp)(w, r, app)
	}}})
	c, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	s.mu.Lock()
	io.WriteString(c, "GET /apps/YouTube HTTP/1.1\r\nHost: tv\r\n\r\n")
	select {
	case <-waiting:
	case <-time.After(10 * time.Second):
		s.mu.Unlock()
		t.Fatal("the request never came")
	}
	s.turnOff()
	s.mu.Unlock()
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if b, err := io.ReadAll(c); !errors.Is(err, syscall.ECONNRESET) || len(b) > 0 {
		t.Errorf("answered %q, %v; want a reset", b, err)
	}
}

// /_sim/state is one moment's: what a /_sim/set changes together is never half there.
func TestStateJSON_OneMoment(t *testing.T) {
	simtest.Turn(t)
	s := tvOn(t)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			if i%2 == 0 {
				s.Set(map[string]any{"volume": 20, "errors": map[string]any{"ssap://audio/getVolume": "401 no"}})
			} else {
				s.Set(map[string]any{"volume": 12, "errors": map[string]any{}})
			}
		}
	}()
	defer func() { close(stop); <-done }()
	for range 3000 {
		var got struct {
			Volume int               `json:"volume"`
			Errors map[string]string `json:"errors"`
		}
		if err := json.Unmarshal([]byte(simkit.JSON(s.stateJSON())), &got); err != nil {
			t.Fatal(err)
		}
		if (got.Volume == 20) != (len(got.Errors) == 1) {
			t.Fatalf("volume %d with errors %v: two moments", got.Volume, got.Errors)
		}
	}
}

// A start that fails partway, at Wake-on-LAN, leaves nothing behind: its ports free, the
// player closed and the TV's life over.
func TestStart_FailsAtWakeOnLAN(t *testing.T) {
	simtest.Turn(t)
	var s *Sim
	err := simkit.OwnHost(func(host string) error {
		s = newSim(Options{Host: host, WOL: true, MAC: "not a MAC", Pairing: "accept", PromptTime: time.Millisecond})
		return s.listen()
	})
	if err == nil || !strings.Contains(err.Error(), "isn't a MAC address") {
		t.Fatalf("started: %v", err)
	}
	if s.turnedOn == nil || s.turnedOn.Err() == nil {
		t.Error("the TV's life goes on")
	}
	if !s.player.Closed() {
		t.Error("the player is still open")
	}
	for _, port := range []int{wsPort, wssPort, dialPort, controlPort} {
		l, err := net.Listen("tcp4", at(s, port))
		if err != nil {
			t.Errorf("%d: %v", port, err)
			continue
		}
		l.Close()
	}
}

// Set refuses what has no JSON form, or more nesting than /_sim/set takes, rather than panic;
// and changes nothing.
func TestSet_NoJSONForm(t *testing.T) {
	simtest.Turn(t)
	s := tvOn(t)
	before := s.State()
	deep := any("x")
	for range 100_000 {
		deep = []any{deep}
	}
	for _, v := range []any{math.NaN(), math.Inf(-1), make(chan int), func() {}, deep} {
		if err := s.Set(map[string]any{"volume": 7, "x": v}); err == nil {
			t.Errorf("%T was taken", v)
		}
	}
	if after := s.State(); !reflect.DeepEqual(before, after) {
		t.Errorf("it changed:\n%+v\n%+v", before, after)
	}
}

// setMutes that take as long land in the order they were sent, however close together:
// the TV ends as the last one said. Each round waits until both have landed (not a fixed
// sleep, which a busy machine can outlast), with delays long enough that a sleep would fail
func TestSetMute_LandInOrder(t *testing.T) {
	simtest.Turn(t)
	s := tvOn(t)
	c := dial(t, s)
	landed := make(chan struct{}, 2)
	s.mu.Lock()
	s.muteLanded = func() { landed <- struct{}{} }
	s.mu.Unlock()
	s.Set(map[string]any{"mute_delay": 0.05})
	for i := range 20 {
		first := i%2 == 0
		c.Send(request("audio/setMute", `{"mute": `+strconv.FormatBool(first)+`}`))
		c.Send(request("audio/setMute", `{"mute": `+strconv.FormatBool(!first)+`}`))
		hear(t, c, "returnValue")
		hear(t, c, "returnValue")
		for range 2 {
			select {
			case <-landed:
			case <-time.After(10 * time.Second):
				t.Fatalf("round %d: a setMute never landed", i)
			}
		}
		if s.State().Muted == first {
			t.Fatalf("round %d: setMute %v, then %v: the TV ended muted: %v", i, first, !first, first)
		}
	}
}

func TestAudioWritesRefusedUntilReadyAfterWake(t *testing.T) {
	simtest.Turn(t)
	for _, quick := range []bool{false, true} {
		t.Run(strconv.FormatBool(quick), func(t *testing.T) {
			s, err := Start(Options{AudioWakeDelay: 3 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if err := s.Set(map[string]any{"power": "off", "quick_start": quick}); err != nil {
				t.Fatal(err)
			}
			if err := s.Set(map[string]any{"power": "on"}); err != nil {
				t.Fatal(err)
			}
			c := dial(t, s)
			c.Send(request("audio/getVolume", "{}"))
			hear(t, c, `"volume": 12`)
			for _, r := range []string{request("audio/setVolume", `{"volume":20}`), request("audio/volumeUp", "{}"), request("audio/volumeDown", "{}"), request("audio/setMute", `{"mute":true}`)} {
				c.Send(r)
				hear(t, c, "19 Invalid")
			}
			if st := s.State(); st.Volume != 12 || st.Muted {
				t.Errorf("refused writes changed audio: %d %v", st.Volume, st.Muted)
			}
			eventually(t, "audio service ready", func() bool {
				c.Send(request("audio/setVolume", `{"volume":20}`))
				_, err := c.Recv()
				return err == nil && s.State().Volume == 20
			})
		})
	}
}

// #628: an LG in Quick Start+'s Active Standby answers getForegroundAppInfo with no app,
// which beam status says as "?"; woken, the app it had is on screen again.
func TestActiveStandbyHasNoForegroundApp(t *testing.T) {
	simtest.Turn(t)
	s := tvOn(t)
	first := s.State().App
	if err := s.Set(map[string]any{"quick_start": true, "power": "off"}); err != nil {
		t.Fatal(err)
	}
	if power := s.State().Power; power != activeStandby {
		t.Fatalf("off with Quick Start+: %q", power)
	}
	c := dial(t, s)
	ask := request("com.webos.applicationManager/getForegroundAppInfo", "{}")
	c.Send(ask)
	if got := hear(t, c, `"appId"`); !regexp.MustCompile(`"appId": ?""`).MatchString(got) {
		t.Errorf("in Active Standby: %s", got)
	}
	if app := s.State().App; app != first {
		t.Errorf("standby forgot the app: %q", app)
	}
	if err := s.Set(map[string]any{"power": "on"}); err != nil {
		t.Fatal(err)
	}
	c.Send(ask)
	hear(t, c, `"appId": "`+first+`"`)
}

// Volume or mute changed at the TV (its own remote: /_sim/set) reaches getVolume's
// subscribers, as webOS tells them; setting what it already is tells nobody (#617).
func TestSetVolumeTellsVolumeSubscribers(t *testing.T) {
	simtest.Turn(t)
	s := tvOn(t)
	if err := s.Set(map[string]any{"volume": 12, "muted": false}); err != nil {
		t.Fatal(err)
	}
	c := dial(t, s)
	c.Send(`{"id": "v", "type": "subscribe", "uri": "ssap://audio/getVolume"}`)
	hear(t, c, `"muteStatus": false, "volume": 12`)
	for _, step := range []struct {
		set  map[string]any
		hear string
	}{
		{map[string]any{"volume": 30}, `"muteStatus": false, "volume": 30`},
		{map[string]any{"muted": true}, `"muteStatus": true, "volume": 30`},
		{map[string]any{"volume": 30, "muted": true}, ""}, // nothing changed
		{map[string]any{"volume": 31, "muted": false}, `"muteStatus": false, "volume": 31`},
	} {
		if err := s.Set(step.set); err != nil {
			t.Fatal(err)
		}
		if step.hear != "" {
			msg := hear(t, c, step.hear)
			if !strings.Contains(msg, `"id": "v"`) {
				t.Errorf("%v told %q, not to the subscription", step.set, msg)
			}
		}
	}
}

// #632: a real LG tells a getForegroundAppInfo subscriber about Quick Start+'s Active Standby
// both ways (captured 2026-12-21). Into standby, appId "" comes right after the power change;
// woken, the app it had comes first, and the power after it.
func TestActiveStandbyTellsForegroundAppSubscribers(t *testing.T) {
	simtest.Turn(t)
	into := map[string]func(*testing.T, *Sim, *ws.Conn) error{
		"system/turnOff": func(t *testing.T, _ *Sim, c *ws.Conn) error {
			c.Send(request("system/turnOff", "{}"))
			hear(t, c, `"returnValue": true`)
			return nil
		},
		"set off": func(_ *testing.T, s *Sim, _ *ws.Conn) error { return s.Set(map[string]any{"power": "off"}) },
	}
	for name, off := range into {
		t.Run(name, func(t *testing.T) {
			s := tvOn(t)
			first := s.State().App
			if err := s.Set(map[string]any{"quick_start": true}); err != nil {
				t.Fatal(err)
			}
			c := dial(t, s)
			subscribeTo(t, c, "app", foregroundApp)
			subscribeTo(t, c, "power", powerState)
			if err := off(t, s, c); err != nil {
				t.Fatal(err)
			}
			heard(t, c, "power Active (Request Power Off)", "power Active Standby", "app ")
			if err := s.Set(map[string]any{"power": "on"}); err != nil {
				t.Fatal(err)
			}
			heard(t, c, "app "+first, "power Active")
		})
	}
	t.Run("set Active Standby", func(t *testing.T) {
		s := tvOn(t)
		first := s.State().App
		c := dial(t, s)
		subscribeTo(t, c, "app", foregroundApp)
		subscribeTo(t, c, "power", powerState)
		if err := s.Set(map[string]any{"power": activeStandby}); err != nil {
			t.Fatal(err)
		}
		heard(t, c, "power Active Standby", "app ")
		if err := s.Set(map[string]any{"power": active}); err != nil {
			t.Fatal(err)
		}
		heard(t, c, "app "+first, "power Active")
	})
	// A repeat changes nothing, and says nothing
	t.Run("set Active Standby again", func(t *testing.T) {
		s := tvOn(t)
		c := dial(t, s)
		if err := s.Set(map[string]any{"power": activeStandby}); err != nil {
			t.Fatal(err)
		}
		subscribeTo(t, c, "app", foregroundApp)
		subscribeTo(t, c, "power", powerState)
		if err := s.Set(map[string]any{"power": activeStandby}); err != nil {
			t.Fatal(err)
		}
		heard(t, c)
		if power := s.State().Power; power != activeStandby {
			t.Errorf("power %q", power)
		}
	})
	// The screen requests out of standby name the app again too, before the power, as a wake
	// does; no real TV was captured doing this.
	t.Run("screen requests", func(t *testing.T) {
		s := tvOn(t)
		first := s.State().App
		c := dial(t, s)
		subscribeTo(t, c, "app", foregroundApp)
		subscribeTo(t, c, "power", powerState)
		for verb, power := range map[string]string{"turnOnScreen": active, "turnOffScreen": screenOff} {
			if err := s.Set(map[string]any{"power": activeStandby}); err != nil {
				t.Fatal(err)
			}
			heard(t, c, "power Active Standby", "app ")
			c.Send(request("com.webos.service.tvpower/power/"+verb, `{"standbyMode": "active"}`))
			heard(t, c, "app "+first, "power "+power, "reply")
			if err := s.Set(map[string]any{"power": active}); err != nil {
				t.Fatal(err)
			}
			if power == screenOff {
				heard(t, c, "power Active")
			}
		}
		// Out of standby, they say the power only, as before
		c.Send(request("com.webos.service.tvpower/power/turnOffScreen", `{"standbyMode": "active"}`))
		heard(t, c, "power Screen Off", "reply")
	})
}

func subscribeTo(t *testing.T, c *ws.Conn, id, uri string) {
	t.Helper()
	c.Send(`{"id": "` + id + `", "type": "subscribe", "uri": "` + uri + `"}`)
	hear(t, c, `"subscribed"`)
}

// heard reads what subscribers were told, in order, as "app <appId>" or "power <state>", or
// "reply" for the answer to a request; and then that nothing more was said, by a request
// whose answer comes after all that was.
func heard(t *testing.T, c *ws.Conn, want ...string) {
	t.Helper()
	c.Send(`{"id": "nothing more", "type": "request", "uri": "` + powerState + `"}`)
	want = append(want, "nothing more")
	var got []string
	for len(got) == 0 || got[len(got)-1] != "nothing more" {
		msg, err := c.Recv()
		if err != nil {
			t.Fatalf("after %q: %v; want %q", got, err, want)
		}
		var m struct {
			ID      string `json:"id"`
			Payload struct {
				AppID      *string `json:"appId"`
				State      string  `json:"state"`
				Processing string  `json:"processing"`
			} `json:"payload"`
		}
		if err := json.Unmarshal([]byte(msg), &m); err != nil {
			t.Fatalf("%q: %v", msg, err)
		}
		switch p := m.Payload; {
		case m.ID == "r":
			got = append(got, "reply")
		case m.ID == "nothing more":
			got = append(got, m.ID)
		case m.ID == "app" && p.AppID != nil:
			got = append(got, "app "+*p.AppID)
		case m.ID == "power" && p.Processing != "":
			got = append(got, "power "+p.State+" ("+p.Processing+")")
		case m.ID == "power":
			got = append(got, "power "+p.State)
		default:
			got = append(got, msg)
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("heard %q, want %q", got, want)
	}
}

// Taken elsewhere by a Seek as it plays (prev starting a video over, say), the renderer goes on
// as a real LG's did (#645): its clock, and Played, stays where it was taken for SeekBehind, then
// goes on. Without SeekBehind it goes on at once.
func TestARendererTakenElsewhereGoesOnLateAsARealLG(t *testing.T) {
	load := Load{Stopped: 100 * time.Millisecond, Unknown: 100 * time.Millisecond, Running: 100 * time.Millisecond,
		SeekBehind: 1500 * time.Millisecond}
	for _, tc := range []struct {
		name, to, next string
		load           Load
		late           bool
	}{{"to 0:00", "0:00:00", "0:00:01", load, true}, {"to 0:00:20", "0:00:20", "0:00:21", load, true},
		{"not set", "0:00:00", "0:00:01", Load{Stopped: load.Stopped, Unknown: load.Unknown, Running: load.Running}, false}} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Start(Options{DLNA: true, LoadTransition: tc.load})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { s.Close() })
			uri := "http://" + s.Host() + ":9/file/t1/a.mp4?n=1"
			askDMR(t, s, "SetAVTransportURI", "<CurrentURI>"+html.EscapeString(uri)+"</CurrentURI><CurrentURIMetaData>"+
				html.EscapeString(`<res duration="0:00:40.000">`+html.EscapeString(uri)+`</res>`)+"</CurrentURIMetaData>")
			askDMR(t, s, "Play", "<Speed>1</Speed>")
			eventually(t, "its clock at 2 s", func() bool {
				reply, _ := askDMR(t, s, "GetPositionInfo", "")
				return replyField(reply, "RelTime") >= "0:00:02"
			})
			askDMR(t, s, "Seek", "<Unit>REL_TIME</Unit><Target>"+tc.to+"</Target>")
			began := time.Now()
			var on time.Duration // when it first said it had gone on from there
			for on == 0 && time.Since(began) < 4*time.Second {
				reply, _ := askDMR(t, s, "GetTransportInfo", "")
				if state := replyField(reply, "CurrentTransportState"); state != "PLAYING" {
					t.Fatalf("%s after the seek it said %s", time.Since(began), state)
				}
				reply, _ = askDMR(t, s, "GetPositionInfo", "")
				switch at := replyField(reply, "RelTime"); at {
				case tc.to:
				case tc.next:
					on = time.Since(began)
				default:
					t.Fatalf("%s after a seek to %s it said %s", time.Since(began), tc.to, at)
				}
				time.Sleep(50 * time.Millisecond)
			}
			late := on >= load.SeekBehind+time.Second-100*time.Millisecond
			if on == 0 || late != tc.late {
				t.Errorf("taken to %s, it said %s %s after the seek (late: %t, want %t)", tc.to, tc.next, on, late, tc.late)
			}
		})
	}
}

// Resumed, the renderer goes on as a real LG's did (2026-12-22, 3 rounds): it says TRANSITIONING
// at the paused second for Resume, though its clock goes on at once, then PLAYING. Without
// Resume it says PLAYING at once.
func TestARendererResumesAsARealLG(t *testing.T) {
	load := Load{Stopped: 100 * time.Millisecond, Unknown: 100 * time.Millisecond, Running: 100 * time.Millisecond,
		Resume: 500 * time.Millisecond}
	for _, tc := range []struct {
		name string
		load Load
		want []string
	}{{"resume set", load, []string{"TRANSITIONING", "PLAYING"}},
		{"not set", Load{Stopped: load.Stopped, Unknown: load.Unknown, Running: load.Running}, []string{"PLAYING"}}} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Start(Options{DLNA: true, LoadTransition: tc.load})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { s.Close() })
			uri := "http://" + s.Host() + ":9/file/t1/a.mp4?n=1"
			askDMR(t, s, "SetAVTransportURI", "<CurrentURI>"+html.EscapeString(uri)+"</CurrentURI><CurrentURIMetaData>"+
				html.EscapeString(`<res duration="0:00:40.000">`+html.EscapeString(uri)+`</res>`)+"</CurrentURIMetaData>")
			askDMR(t, s, "Play", "<Speed>1</Speed>")
			eventually(t, "its clock at 2 s", func() bool {
				reply, _ := askDMR(t, s, "GetPositionInfo", "")
				return replyField(reply, "RelTime") >= "0:00:02"
			})
			// paused 0.75 s past a whole second: it pauses at the whole second (the clock keeps
			// whole seconds), so it says the paused one through the TRANSITIONING all the same
			eventually(t, "its clock at 3 s", func() bool {
				reply, _ := askDMR(t, s, "GetPositionInfo", "")
				return replyField(reply, "RelTime") >= "0:00:03"
			})
			time.Sleep(750 * time.Millisecond)
			askDMR(t, s, "Pause", "")
			time.Sleep(500 * time.Millisecond)
			reply, _ := askDMR(t, s, "GetPositionInfo", "")
			paused := replyField(reply, "RelTime")
			askDMR(t, s, "Play", "<Speed>1</Speed>")
			began := time.Now()
			var states []string
			var last time.Duration // when it last said TRANSITIONING
			for time.Since(began) < 1100*time.Millisecond {
				reply, _ := askDMR(t, s, "GetTransportInfo", "")
				state := replyField(reply, "CurrentTransportState")
				if len(states) == 0 || states[len(states)-1] != state {
					states = append(states, state)
				}
				if state == "TRANSITIONING" {
					last = time.Since(began)
					if reply, _ := askDMR(t, s, "GetPositionInfo", ""); replyField(reply, "RelTime") != paused {
						t.Errorf("resuming, it said %s, not the paused %s", replyField(reply, "RelTime"), paused)
					}
				}
				time.Sleep(50 * time.Millisecond)
			}
			if !slices.Equal(states, tc.want) || last >= load.Resume+400*time.Millisecond {
				t.Errorf("resumed, it said %q (TRANSITIONING until %s), want %q", states, last, tc.want)
			}
			// its clock went on at once: a second on, 1.1 s after the resume
			if reply, _ := askDMR(t, s, "GetPositionInfo", ""); replyField(reply, "RelTime") <= paused {
				t.Errorf("1.1 s after the resume from %s, it said %s", paused, replyField(reply, "RelTime"))
			}
		})
	}
}

// What goes wrong with a Play (#770): it's refused, never answered, or taken and given up a second later.
func TestARendererWhosePlayGoesWrong(t *testing.T) {
	for fault, status := range map[string]int{PlayRefused: 500, PlayLost: 0, PlayStops: 200} {
		t.Run(fault, func(t *testing.T) {
			simtest.Turn(t)
			s, err := Start(Options{DLNA: true, PlayFault: fault})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { s.Close() })
			askDMR(t, s, "SetAVTransportURI", "<CurrentURI>http://"+s.Host()+":9/file/t1/a.mp4</CurrentURI><CurrentURIMetaData></CurrentURIMetaData>")
			req, err := http.NewRequestWithContext(t.Context(), "POST", "http://"+s.Host()+":1817/dmr/control/AVTransport",
				strings.NewReader("<Speed>1</Speed>"))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("SOAPAction", `"`+simkit.AVTransport+`#Play"`)
			got := 0
			if resp, err := simtest.HTTP.Do(req); err == nil {
				resp.Body.Close()
				got = resp.StatusCode
			}
			if got != status {
				t.Errorf("it answered %d, not %d", got, status)
			}
			if fault == PlayStops {
				if reply, _ := askDMR(t, s, "GetTransportInfo", ""); replyField(reply, "CurrentTransportState") != "PLAYING" {
					t.Error("it didn't start: ", reply)
				}
			}
			eventually(t, "it stopped", func() bool {
				reply, _ := askDMR(t, s, "GetTransportInfo", "")
				return replyField(reply, "CurrentTransportState") == "STOPPED"
			})
		})
	}
}
