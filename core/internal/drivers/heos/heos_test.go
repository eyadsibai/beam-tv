package heos

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/drivers/speakerutil"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

// server is a HEOS CLI that answers each command with replies[name], as it is; a command
// not there gets a plain success. "" says nothing, and "<close>" at an answer's end hangs
// up after it.
type server struct {
	port  int
	mu    sync.Mutex
	calls []string
	conns int
}

func serve(t *testing.T, replies map[string]string) *server {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return serveListener(t, l, replies)
}

func serveListener(t *testing.T, l net.Listener, replies map[string]string) *server {
	t.Helper()
	s := &server{port: l.Addr().(*net.TCPAddr).Port}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			s.mu.Lock()
			s.conns++
			s.mu.Unlock()
			go s.answer(c, replies)
		}
	}()
	return s
}

func (s *server) answer(c net.Conn, replies map[string]string) {
	defer c.Close()
	in := bufio.NewReader(c)
	for {
		line, err := in.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimSuffix(strings.TrimPrefix(line, "heos://player/"), "\r\n")
		s.mu.Lock()
		s.calls = append(s.calls, line)
		s.mu.Unlock()
		name, _, _ := strings.Cut(line, "?")
		out, ok := replies[name]
		if !ok {
			out = reply(name, "")
		}
		out, hangUp := strings.CutSuffix(out, "<close>")
		if c.Write([]byte(out)); hangUp {
			return
		}
	}
}

func (s *server) said() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.calls...)
}

func reply(name, message string) string {
	m, _ := json.Marshal(message)
	return fmt.Sprintf(`{"heos": {"command": "player/%s", "result": "success", "message": %s}}`+"\r\n", name, m)
}

func refusal(name, message string) string {
	return strings.Replace(reply(name, message), "success", "fail", 1)
}

func players(list string) string {
	return `{"heos": {"command": "player/get_players", "result": "success", "message": ""}, "payload": ` + list + "}\r\n"
}

func open(t *testing.T, host string, port int, fields ...string) device.Speaker {
	t.Helper()
	f := map[string]string{"port": fmt.Sprint(port)}
	for i := 0; i+1 < len(fields); i += 2 {
		f[fields[i]] = fields[i+1]
	}
	sp, err := device.OpenSpeaker(device.SpeakerConfig{Kind: "heos", Name: "den", Host: host, Fields: f})
	if err != nil {
		t.Fatal(err)
	}
	return sp
}

// patient gives the driver a deadline of d for this test.
func patient(t *testing.T, d time.Duration) {
	was := timeout
	timeout = d
	t.Cleanup(func() { timeout = was })
}

func wantErr(t *testing.T, err, kind error, text string) {
	t.Helper()
	if !errors.Is(err, kind) || err.Error() != text {
		t.Errorf("got %v\nwant %s (%v)", err, text, kind)
	}
}

func TestSetup(t *testing.T) {
	sp := open(t, "den.local", 1256, "pid", "-5").(*Speaker)
	if sp.Info() != (device.Info{Kind: "heos", Name: "den", Host: "den.local"}) || sp.port != 1256 || sp.pid != "-5" {
		t.Errorf("%+v", sp)
	}
	if sp, _ := New(device.SpeakerConfig{Host: "h"}); sp.(*Speaker).port != 1255 {
		t.Errorf("%+v", sp)
	}
	for field, bad := range map[string][]string{"port": {"x", "0", "65536"}, "pid": {"x", "1.5", "--1", "1234567890123", "+1", "1\n"}} {
		for _, v := range bad {
			if _, err := New(device.SpeakerConfig{Host: "h", Fields: map[string]string{field: v}}); err == nil ||
				!strings.HasPrefix(err.Error(), map[string]string{"port": "not a port: ", "pid": "not a HEOS player id: "}[field]) {
				t.Errorf("%s=%q: %v", field, v, err)
			}
		}
	}
	_, err := open(t, "a/b", 1).Volume(context.Background())
	wantErr(t, err, device.ErrCantDo, "not a host name or IP address: 'a/b'")
}

func TestCommands(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		what string
		do   func(device.Speaker) error
		want []string
	}{
		{"set", func(s device.Speaker) error { return s.SetVolume(ctx, device.VolumeChange{To: 25}) }, []string{"set_volume?pid=-5&level=25"}},
		{"past 100", func(s device.Speaker) error { return s.SetVolume(ctx, device.VolumeChange{To: 150}) }, []string{"set_volume?pid=-5&level=100"}},
		{"below 0", func(s device.Speaker) error { return s.SetVolume(ctx, device.VolumeChange{To: -1}) }, []string{"set_volume?pid=-5&level=0"}},
		{"up", func(s device.Speaker) error { return s.SetVolume(ctx, device.VolumeChange{Step: 5}) }, []string{"volume_up?pid=-5&step=5"}},
		{"up 1", func(s device.Speaker) error { return s.SetVolume(ctx, device.VolumeChange{Step: 1}) }, []string{"volume_up?pid=-5&step=1"}},
		{"down 10", func(s device.Speaker) error { return s.SetVolume(ctx, device.VolumeChange{Step: -10}) }, []string{"volume_down?pid=-5&step=10"}},
		{"up 11", func(s device.Speaker) error { return s.SetVolume(ctx, device.VolumeChange{Step: 11}) }, []string{"get_volume?pid=-5", "set_volume?pid=-5&level=41"}},
		{"down 40", func(s device.Speaker) error { return s.SetVolume(ctx, device.VolumeChange{Step: -40}) }, []string{"get_volume?pid=-5", "set_volume?pid=-5&level=0"}},
		{"mute", func(s device.Speaker) error { return s.Mute(ctx, true) }, []string{"set_mute?pid=-5&state=on"}},
		{"unmute", func(s device.Speaker) error { return s.Mute(ctx, false) }, []string{"set_mute?pid=-5&state=off"}},
	} {
		s := serve(t, map[string]string{"get_volume": reply("get_volume", "pid=-5&level=30")})
		if err := c.do(open(t, "127.0.0.1", s.port, "pid", "-5")); err != nil || !reflect.DeepEqual(s.said(), c.want) {
			t.Errorf("%s: %q, %v", c.what, s.said(), err)
		}
	}
}

func TestLevel(t *testing.T) {
	for message, want := range map[string]string{"pid=5&level=0": "0", "level= 4_2 ": "42", "level=٤٢": "42", "level=%34%32": "42",
		"level=100": "100", "x&level=1&level=2": "2",
		"level=101": "127.0.0.1 answered a volume out of range: 101", "level=-1": "127.0.0.1 answered a volume out of range: -1",
		"level=1.5": "127.0.0.1 answered get_volume without a volume", "pid=5": "127.0.0.1 answered get_volume without a volume"} {
		s := serve(t, map[string]string{"get_volume": reply("get_volume", message)})
		v, err := open(t, "127.0.0.1", s.port, "pid", "5").Volume(context.Background())
		if err != nil {
			wantErr(t, err, device.ErrBadReply, want)
		} else if !v.Known || fmt.Sprint(v.Level) != want {
			t.Errorf("%q: %+v, want %s", message, v, want)
		}
	}
}

func TestPlayer(t *testing.T) {
	for list, want := range map[string]string{
		`[{"pid": 1, "ip": "192.0.2.1"}, {"pid": -2, "ip": "127.0.0.1"}]`: "-2",
		`[{"pid": "3"}]`:                    "3",
		`[{"pid": "x"}, 5, {}, {"pid": 4}]`: "4",
		`[{"pid": 1, "ip": "127.0.0.1"}, {"pid": 2, "ip": "127.0.0.1"}]`:                          "several HEOS players and none at 127.0.0.1:  (pid=1),  (pid=2); set pid = \"<id>\" in its [speaker.<name>] table",
		`[{"pid": 1, "name": "A\u001b[2J\nB"}, {"pid": 2, "name": null}]`:                         "several HEOS players and none at 127.0.0.1: A[2J B (pid=1), (pid=2); set pid = \"<id>\" in its [speaker.<name>] table",
		`[{"pid": 1, "name": "A", "ip": ["127.0.0.1"]}, {"pid": 2, "name": "B", "ip": {"a": 1}}]`: "several HEOS players and none at 127.0.0.1: A (pid=1), B (pid=2); set pid = \"<id>\" in its [speaker.<name>] table",
		`[]`:   "127.0.0.1 has no HEOS players",
		`null`: "127.0.0.1 answered get_players with no list of players",
		`{}`:   "127.0.0.1 answered get_players with no list of players",
	} {
		s := serve(t, map[string]string{"get_players": players(list)})
		err := open(t, "127.0.0.1", s.port).Mute(context.Background(), true)
		if err != nil {
			if strings.Join(strings.Fields(err.Error()), " ") != strings.Join(strings.Fields(want), " ") || len(s.said()) != 1 {
				t.Errorf("%s: %v (%q), want %s", list, err, s.said(), want)
			}
		} else if calls := s.said(); len(calls) != 2 || calls[1] != "set_mute?pid="+want+"&state=on" {
			t.Errorf("%s: %q, want %s", list, calls, want)
		}
	}
}

// A host name is in no player's ip: the address it led to is.
func TestPlayerByTheAddressReached(t *testing.T) {
	was := dial
	defer func() { dial = was }()
	dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		_, port, _ := net.SplitHostPort(addr)
		return was(ctx, network, "127.0.0.1:"+port)
	}
	for host, want := range map[string]string{"den.local": "set_mute?pid=2&state=on", "192.0.2.3": "set_mute?pid=3&state=on"} {
		s := serve(t, map[string]string{"get_players": players(`[{"pid": 1, "ip": "192.0.2.1"}, {"pid": 2, "ip": "127.0.0.1"}]`)})
		if host == "192.0.2.3" { // the address set up is in a player's ip, though another was reached
			s = serve(t, map[string]string{"get_players": players(`[{"pid": 1, "ip": "192.0.2.1"}, {"pid": 3, "ip": "192.0.2.3"}]`)})
		}
		if err := open(t, host, s.port).Mute(context.Background(), true); err != nil || len(s.said()) != 2 || s.said()[1] != want {
			t.Errorf("%s: %q, %v", host, s.said(), err)
		}
	}
}

func TestReplies(t *testing.T) {
	good := reply("get_volume", "level=33")
	odd := "127.0.0.1 answered something that isn't HEOS"
	for before, want := range map[string]string{
		"":             "",
		"\r\n \t\r\n":  "",
		"\xef\xbb\xbf": "",
		`{"heos": {"command": "event/player_volume_changed", "message": "level=5"}}` + "\r\n":          "",
		`{"heos": {"command": "player/get_mute", "result": "success", "message": "level=5"}}` + "\r\n": "",
		`{"heos": {"command": " player/ get_volume ", "message": "command under process"}}` + "\r\n":   "",
		"[1]\r\n": odd, "{}\r\n": odd, `{"heos": []}` + "\r\n": odd, "<html>\r\n": odd, "\xff\r\n": odd,
	} {
		s := serve(t, map[string]string{"get_volume": before + good})
		v, err := open(t, "127.0.0.1", s.port, "pid", "5").Volume(context.Background())
		if want == "" && (err != nil || v.Level != 33) {
			t.Errorf("after %q: %+v, %v", before, v, err)
		} else if want != "" {
			wantErr(t, err, device.ErrBadReply, want)
		}
	}
}

// Values are encoded as the spec says (3.1), and read back so.
func TestEncoding(t *testing.T) {
	if got := quote.Replace("a&b=c%"); got != "a%26b%3Dc%25" {
		t.Error(got)
	}
	if got := messageFields("pid=1&text=x%26y"); !reflect.DeepEqual(got, map[string]string{"pid": "1", "text": "x&y"}) {
		t.Error(got)
	}
}

func TestRefused(t *testing.T) {
	for message, why := range map[string]string{"eid=2&text=ID Not Valid": "ID Not Valid", "text=a%26b\x1b[2J\nc": "a&b[2J c", "eid=7": "error 7",
		"no reason": "no reason", "": "it failed", "text=\x07": "it failed", "text=" + strings.Repeat("é", 250): strings.Repeat("é", 200)} {
		s := serve(t, map[string]string{"set_mute": refusal("set_mute", message)})
		wantErr(t, open(t, "127.0.0.1", s.port, "pid", "5").Mute(context.Background(), true), device.ErrRefused,
			"127.0.0.1 refused player/set_mute: "+why)
	}
}

func TestTooLong(t *testing.T) {
	for _, c := range []struct {
		size int
		end  string
		ok   bool
	}{{maxReply, "\r\n", true}, {maxReply + 1, "\r\n", false}, {maxReply + 70000, "", false}} {
		good := strings.TrimSuffix(reply("get_volume", "level=3"), "\r\n")
		s := serve(t, map[string]string{"get_volume": strings.Repeat(" ", c.size-len(good)) + good + c.end})
		_, err := open(t, "127.0.0.1", s.port, "pid", "5").Volume(context.Background())
		if c.ok != (err == nil) {
			t.Errorf("%d bytes: %v", c.size, err)
		}
		if !c.ok {
			wantErr(t, err, device.ErrBadReply, "127.0.0.1 sent an answer that's too long (HEOS)")
		}
	}
}

func TestNoAnswer(t *testing.T) {
	ctx := context.Background()
	s := serve(t, map[string]string{"get_volume": `{"heos": <close>`})
	_, err := open(t, "127.0.0.1", s.port, "pid", "5").Volume(ctx)
	wantErr(t, err, device.ErrNoAnswer, "127.0.0.1 closed the connection (HEOS)")

	patient(t, 100*time.Millisecond)
	s = serve(t, map[string]string{"get_volume": ""})
	_, err = open(t, "127.0.0.1", s.port, "pid", "5").Volume(ctx)
	wantErr(t, err, device.ErrNoAnswer, "127.0.0.1 didn't answer in time (HEOS)")

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	_, err = open(t, "127.0.0.1", port).Volume(ctx)
	wantErr(t, err, device.ErrUnreachable, fmt.Sprintf("can't reach 127.0.0.1 (HEOS, port %d): Connection refused", port))
}

// brokenConn fails each read and write with its errors (none: it works, and reads nothing).
type brokenConn struct {
	net.Conn
	read, write error
}

func (c brokenConn) Read([]byte) (int, error)    { return 0, c.read }
func (c brokenConn) Write(b []byte) (int, error) { return len(b), c.write }
func (c brokenConn) Close() error                { return nil }
func (c brokenConn) SetDeadline(time.Time) error { return nil }
func (c brokenConn) RemoteAddr() net.Addr        { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }

func TestABrokenConnection(t *testing.T) {
	was := dial
	defer func() { dial = was }()
	reset := &net.OpError{Op: "read", Err: os.NewSyscallError("read", syscall.ECONNRESET)}
	timedOut := &net.OpError{Op: "read", Err: os.NewSyscallError("read", syscall.ETIMEDOUT)}
	for _, c := range []struct {
		conn brokenConn
		want string
	}{
		{brokenConn{read: reset}, "lost 127.0.0.1 (HEOS): Connection reset by peer"},
		{brokenConn{write: reset, read: timedOut}, "lost 127.0.0.1 (HEOS): Connection reset by peer"},
		{brokenConn{read: timedOut}, "127.0.0.1 didn't answer in time (HEOS)"},
		{brokenConn{read: errors.New("some reason")}, "lost 127.0.0.1 (HEOS): some reason"},
	} {
		dial = func(context.Context, string, string) (net.Conn, error) { return c.conn, nil }
		wantErr(t, open(t, "127.0.0.1", 1255).Mute(context.Background(), true), device.ErrNoAnswer, c.want)
	}
	dial = func(context.Context, string, string) (net.Conn, error) { return nil, timedOut }
	wantErr(t, open(t, "127.0.0.1", 1255).Mute(context.Background(), true), device.ErrNoAnswer, "127.0.0.1 didn't answer (HEOS, port 1255)")
}

// What the first of a command's requests is refused is the answer, and nothing else is sent.
func TestRefusedOnTheWay(t *testing.T) {
	ctx := context.Background()
	s := serve(t, map[string]string{"get_players": refusal("get_players", "text=no"), "get_volume": refusal("get_volume", "text=no")})
	wantErr(t, open(t, "127.0.0.1", s.port).Mute(ctx, true), device.ErrRefused, "127.0.0.1 refused player/get_players: no")
	wantErr(t, open(t, "127.0.0.1", s.port, "pid", "5").SetVolume(ctx, device.VolumeChange{Step: 20}), device.ErrRefused, "127.0.0.1 refused player/get_volume: no")
	if len(s.said()) != 2 {
		t.Errorf("%q", s.said())
	}
	// and a refusal that says nothing at all
	s = serve(t, map[string]string{"set_mute": `{"heos": {"command": "player/set_mute", "result": "fail"}}` + "\r\n"})
	wantErr(t, open(t, "127.0.0.1", s.port, "pid", "5").Mute(ctx, true), device.ErrRefused, "127.0.0.1 refused player/set_mute: it failed")
}

// An address that never answers, or a name whose lookup hangs, is "didn't answer".
func TestConnectingIsHeldToTheDeadline(t *testing.T) {
	was := dial
	defer func() { dial = was }()
	for _, hangs := range []error{context.DeadlineExceeded, &net.DNSError{Err: "i/o timeout", IsTimeout: true}} {
		dial = speakerutil.Dial(func(ctx context.Context, _, _ string) (net.Conn, error) { <-ctx.Done(); return nil, hangs })
		patient(t, 50*time.Millisecond)
		_, err := open(t, "192.0.2.1", 1255).Volume(context.Background())
		wantErr(t, err, device.ErrNoAnswer, "192.0.2.1 didn't answer (HEOS, port 1255)")
	}
}

// Cancelling ends a command at once, whatever it's waiting for.
func TestCancelled(t *testing.T) {
	s := serve(t, map[string]string{"get_volume": ""})
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	start := time.Now()
	_, err := open(t, "127.0.0.1", s.port, "pid", "5").Volume(ctx)
	if !errors.Is(err, context.Canceled) || time.Since(start) > 2*time.Second {
		t.Errorf("%v after %v", err, time.Since(start))
	}
}

func TestStatus(t *testing.T) {
	ctx := context.Background()
	good := map[string]string{"get_volume": reply("get_volume", "level=30"), "get_mute": reply("get_mute", "state=on"),
		"get_play_state": reply("get_play_state", "state=pause")}
	s := serve(t, good)
	st, err := open(t, "127.0.0.1", s.port, "pid", "5").Status(ctx)
	if want := (device.SpeakerStatus{Volume: device.Volume{Level: 30, Known: true, Muted: true}, Playback: "PAUSED_PLAYBACK",
		Answered: device.SpeakerAnswered{Volume: true, Mute: true, Playback: true}}); err != nil || st != want || s.conns != 1 {
		t.Errorf("%+v, %v, %d connections", st, err, s.conns)
	}
	s = serve(t, map[string]string{"get_volume": reply("get_volume", "level=30"), "get_mute": refusal("get_mute", "text=no")})
	_, err = open(t, "127.0.0.1", s.port, "pid", "5").Status(ctx)
	wantErr(t, err, device.ErrRefused, "127.0.0.1 refused player/get_mute: no")
	// any part that fails fails it all
	for name, message := range map[string]string{"get_mute": "state=maybe", "get_volume": "", "get_play_state": ""} {
		bad := map[string]string{}
		for k, v := range good {
			bad[k] = v
		}
		if bad[name] = reply(name, message); name == "get_play_state" {
			bad[name] = refusal(name, message)
		}
		s := serve(t, bad)
		if st, err := open(t, "127.0.0.1", s.port, "pid", "5").Status(ctx); err == nil || st != (device.SpeakerStatus{}) {
			t.Errorf("%s: %+v, %v", name, st, err)
		}
	}
	for state, want := range map[string]string{"play": "PLAYING", "stop": "STOPPED", "odd": ""} {
		good["get_play_state"] = reply("get_play_state", "state="+state)
		good["get_mute"] = reply("get_mute", "state=off")
		s := serve(t, good)
		if st, err := open(t, "127.0.0.1", s.port, "pid", "5").Status(ctx); err != nil || st.Playback != want || st.Volume.Muted {
			t.Errorf("%s: %+v, %v", state, st, err)
		}
	}
}

func TestVolumePolicyHEOSWaitUsesOperationDeadline(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	if err := os.MkdirAll(config.ConfigDir(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.ConfigFile(), []byte(`[speaker.den]
kind="heos"
host="127.0.0.1"
[volume_limits]
timezone="UTC"
[volume_limits.speaker.den]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
`), 0600); err != nil {
		t.Fatal(err)
	}
	server := serve(t, nil)
	sp := open(t, "127.0.0.1", server.port, "pid", "1")
	patient(t, 100*time.Millisecond)
	unlock, err := config.LockState(context.Background(), (device.AudioTarget{Output: "speaker", Info: device.Info{Kind: "heos"}, Channel: "1"}).PolicyLockNames(t.Context())[0])
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	for _, op := range []func(context.Context) error{func(ctx context.Context) error { return sp.SetVolume(ctx, device.VolumeChange{To: 20}) }, func(ctx context.Context) error { return sp.Mute(ctx, true) }} {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- op(ctx) }()
		select {
		case err := <-done:
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("want HEOS operation timeout: %v", err)
			}
		case <-time.After(time.Second):
			cancel()
			<-done
			t.Error("HEOS policy wait outlived operation timeout")
		}
		cancel()
	}
	if len(server.said()) != 0 {
		t.Fatalf("expired command sent %v", server.said())
	}
}

type countingWriteConn struct {
	net.Conn
	writes int
}

func (c *countingWriteConn) Write([]byte) (int, error) { c.writes++; return 0, io.ErrClosedPipe }
func TestVolumePolicyHEOSDoesNotWriteAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	nc := &countingWriteConn{}
	c := &conn{ctx: ctx, net: nc, host: "127.0.0.1"}
	_, _, err := c.command("player/set_mute", "pid", "1", "state", "on")
	if nc.writes != 0 || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled operation wrote %d times, err %v", nc.writes, err)
	}
}

func TestVolumePolicyHEOSControlsSamePIDThroughAnotherController(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	if err := os.MkdirAll(config.ConfigDir(), 0700); err != nil {
		t.Fatal(err)
	}
	replies := map[string]string{"get_volume": reply("get_volume", "pid=123&level=40")}
	// HEOS controllers can both address a player by its PID. The target
	// address is the controller's, not necessarily that player's address.
	den := serve(t, replies)
	aliasHost := "::1"
	l, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		aliasHost = "127.0.0.2"
		l, err = net.Listen("tcp4", "127.0.0.2:0")
	}
	if err != nil {
		t.Skip("needs a second loopback address")
	}
	alias := serveListener(t, l, replies)
	settings := fmt.Sprintf(`[speaker.den]
kind="heos"
host="127.0.0.1"
port=%d
pid="123"
[speaker.alias]
kind="heos"
host=%q
port=%d
pid="123"
[volume_limits]
timezone="UTC"
[volume_limits.speaker.den]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
`, den.port, aliasHost, alias.port)
	if err := os.WriteFile(config.ConfigFile(), []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	controller := open(t, aliasHost, alias.port, "pid", "123")
	if err := controller.SetVolume(ctx, device.VolumeChange{To: 80}); !errors.Is(err, device.ErrVolumePolicy) {
		t.Errorf("same player volume through alias: %v", err)
	}
	if err := controller.Mute(ctx, false); !errors.Is(err, device.ErrVolumePolicy) {
		t.Errorf("same player unmute through alias: %v", err)
	}
	if got := alias.said(); !reflect.DeepEqual(got, []string{"get_volume?pid=123"}) {
		t.Errorf("unsafe commands reached the second controller: %v", got)
	}
	if err := controller.SetVolume(ctx, device.VolumeChange{Step: -5}); err != nil {
		t.Errorf("safe down: %v", err)
	}
	if err := controller.Mute(ctx, true); err != nil {
		t.Errorf("safe mute: %v", err)
	}
	other := open(t, aliasHost, alias.port, "pid", "124")
	if err := other.SetVolume(ctx, device.VolumeChange{To: 80}); err != nil {
		t.Errorf("other confirmed player: %v", err)
	}
	if want := []string{"get_volume?pid=123", "volume_down?pid=123&step=5", "set_mute?pid=123&state=on", "set_volume?pid=124&level=80"}; !reflect.DeepEqual(alias.said(), want) {
		t.Errorf("second controller commands: %v, want %v", alias.said(), want)
	}
	if got := den.said(); len(got) != 0 {
		t.Errorf("sent commands to unselected controller: %v", got)
	}
}

func TestVolumePolicyHEOSLargeStepNeedsLock(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	if err := os.MkdirAll(config.ConfigDir(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.ConfigFile(), []byte(`[speaker.den]
kind="heos"
host="127.0.0.1"
pid="1"
[volume_limits]
timezone="UTC"
[volume_limits.speaker.den]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(config.StateDir(), (device.AudioTarget{Output: "speaker", Info: device.Info{Kind: "heos"}, Channel: "1"}).PolicyLockNames(t.Context())[0]), 0700); err != nil {
		t.Fatal(err)
	}
	srv := serve(t, map[string]string{"get_volume": reply("get_volume", "pid=1&level=50")})
	sp := open(t, "127.0.0.1", srv.port, "pid", "1")
	if err := sp.SetVolume(t.Context(), device.VolumeChange{Step: -5}); err != nil {
		t.Fatal(err)
	}
	if err := sp.SetVolume(t.Context(), device.VolumeChange{Step: -20}); !errors.Is(err, device.ErrVolumePolicy) {
		t.Errorf("large read/absolute decrement: %v", err)
	}
	if got := srv.said(); !reflect.DeepEqual(got, []string{"volume_down?pid=1&step=5"}) {
		t.Errorf("wire commands: %v", got)
	}
}
