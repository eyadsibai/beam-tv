package musiccast

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
)

// server answers each path under /YamahaExtendedControl/v1/ with replies[path], the bytes
// of a whole HTTP reply (ok makes one), and hangs up. "<hang>" says nothing and waits,
// "<slow>" before an answer sends it 0.3 s late, and "<reset>" at its end breaks the
// connection after it ("<endless>": goes on with spaces for ever). A path that isn't there
// gets {"response_code": 0}.
type server struct {
	port int
	mu   sync.Mutex
	reqs []*http.Request
}

func serve(t *testing.T, replies map[string]string) *server {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &server{port: l.Addr().(*net.TCPAddr).Port}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				req, err := http.ReadRequest(bufio.NewReader(c))
				if err != nil {
					return
				}
				s.mu.Lock()
				s.reqs = append(s.reqs, req)
				s.mu.Unlock()
				out, found := replies[strings.TrimPrefix(req.URL.Path, "/YamahaExtendedControl/v1/")]
				if !found {
					out = ok(`{"response_code": 0}`)
				}
				if out == "<hang>" {
					io.Copy(io.Discard, c)
					return
				}
				if rest, slow := strings.CutPrefix(out, "<slow>"); slow {
					time.Sleep(300 * time.Millisecond)
					out = rest
				}
				out, endless := strings.CutSuffix(out, "<endless>")
				out, reset := strings.CutSuffix(out, "<reset>")
				if io.WriteString(c, out); reset {
					time.Sleep(20 * time.Millisecond)
					c.(*net.TCPConn).SetLinger(0)
				}
				for err := error(nil); endless && err == nil; {
					_, err = io.WriteString(c, strings.Repeat(" ", 4096))
				}
			}()
		}
	}()
	return s
}

func (s *server) said() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []string{}
	for _, r := range s.reqs {
		out = append(out, strings.TrimPrefix(r.RequestURI, "/YamahaExtendedControl/v1/"))
	}
	return out
}

func ok(body string) string {
	return fmt.Sprintf("HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
}

func status(rest string) string { return ok(`{"response_code": 0` + rest + `}`) }

func features(rangeStep string) string {
	return status(`, "zone": [{"id": "other", "range_step": [{"id": "volume", "max": 9000}]}, {"id": "main", "range_step": [{"id": "x"}, {"id": "volume", ` + rangeStep + `}]}]`)
}

func open(t *testing.T, host string, port int, zone string) device.Speaker {
	t.Helper()
	sp, err := device.OpenSpeaker(device.SpeakerConfig{Kind: "musiccast", Name: "study", Host: host,
		Fields: map[string]string{"port": fmt.Sprint(port), "zone": zone}})
	if err != nil {
		t.Fatal(err)
	}
	return sp
}

func wantErr(t *testing.T, err, kind error, text string) {
	t.Helper()
	if !errors.Is(err, kind) || err.Error() != text {
		t.Errorf("got %v\nwant %s (%v)", err, text, kind)
	}
}

func patient(t *testing.T, d time.Duration) {
	was := timeout
	timeout = d
	t.Cleanup(func() { timeout = was })
}

func TestSetup(t *testing.T) {
	ctx := context.Background()
	sp, err := New(device.SpeakerConfig{Kind: "musiccast", Name: "study", Host: "h"})
	if s := sp.(*Speaker); err != nil || s.port != 80 || s.zone != "main" || s.Info() != (device.Info{Kind: "musiccast", Name: "study", Host: "h"}) {
		t.Errorf("%+v, %v", sp, err)
	}
	if _, err := New(device.SpeakerConfig{Fields: map[string]string{"port": "x"}}); err == nil || err.Error() != "not a port: 'x'" {
		t.Errorf("%v", err)
	}
	// each method checks the zone, then the host, before anything is sent
	for _, c := range []struct{ host, zone, want string }{
		{"a/b", "main", "not a host name or IP address: 'a/b'"},
		{"a/b", "zone5", "not a MusicCast zone: 'zone5' (main, zone2, zone3 or zone4)"},
	} {
		sp := open(t, c.host, 1, c.zone)
		_, err1 := sp.Volume(ctx)
		_, err2 := sp.Status(ctx)
		for _, err := range []error{err1, err2, sp.SetVolume(ctx, device.VolumeChange{To: 5}), sp.SetVolume(ctx, device.VolumeChange{Step: 5}), sp.Mute(ctx, true)} {
			wantErr(t, err, device.ErrCantDo, c.want)
		}
	}
}

func TestCommands(t *testing.T) {
	ctx := context.Background()
	set := func(c device.VolumeChange) func(device.Speaker) error {
		return func(s device.Speaker) error { return s.SetVolume(ctx, c) }
	}
	for _, c := range []struct {
		what string
		do   func(device.Speaker) error
		want []string
	}{
		{"set", set(device.VolumeChange{To: 25}), []string{"main/getStatus", "system/getFeatures", "main/setVolume?volume=40"}},
		{"past 100", set(device.VolumeChange{To: 150}), []string{"main/getStatus", "system/getFeatures", "main/setVolume?volume=161"}},
		{"up", set(device.VolumeChange{Step: 5}), []string{"main/getStatus", "system/getFeatures", "main/setVolume?volume=89"}},
		{"down to 0", set(device.VolumeChange{Step: -60}), []string{"main/getStatus", "system/getFeatures", "main/setVolume?volume=0"}},
		{"mute", func(s device.Speaker) error { return s.Mute(ctx, true) }, []string{"main/setMute?enable=true"}},
		{"unmute", func(s device.Speaker) error { return s.Mute(ctx, false) }, []string{"main/setMute?enable=false"}},
	} {
		s := serve(t, map[string]string{"main/getStatus": status(`, "volume": 80`), "system/getFeatures": features(`"min": 0, "max": 161, "step": 1`)})
		if err := c.do(open(t, "127.0.0.1", s.port, "")); err != nil || !reflect.DeepEqual(s.said(), c.want) {
			t.Errorf("%s: %q, %v", c.what, s.said(), err)
		}
	}
	s := serve(t, nil)
	if err := open(t, "127.0.0.1", s.port, "zone2").Mute(ctx, true); err != nil || !reflect.DeepEqual(s.said(), []string{"zone2/setMute?enable=true"}) {
		t.Errorf("%q, %v", s.said(), err)
	}
	if want := fmt.Sprintf("127.0.0.1:%d", s.port); s.reqs[0].Host != want {
		t.Errorf("Host: %q, want %q", s.reqs[0].Host, want)
	}
}

// The numbers are speaker.py's, a half rounding to the even one.
func TestRange(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		rangeStep, status string
		percent           int
		set33             string // what vol 33 sends; "" when there's no range
	}{
		{`"min": 0, "max": 161, "step": 1`, `"volume": 80`, 50, "53"},
		{`"max": 60, "step": 2`, `"volume": 3`, 5, "20"},
		{`"min": -80, "max": 16, "step": 3`, `"volume": -32`, 50, "-47"},
		{`"min": 0, "max": 8`, `"volume": 1`, 12, "3"}, // 12.5
		{`"max": "1_61", "step": 0`, `"volume": 161`, 100, "53"},
		{`"max": 100.9, "step": null`, `"volume": 50, "max_volume": 200`, 25, "66"}, // no step: the max_volume
		{`"max": 100, "step": 1000`, `"volume": 50`, 50, "0"},
		{`"max": 60.9`, `"volume": 30`, 50, "20"},
		{`"max": 7, "step": 5`, `"volume": 7`, 100, "0"},
		{`"max": 2, "step": 3`, `"volume": 2`, 100, "0"},
		{`"min": -5`, `"volume": 50, "max_volume": 100`, 50, "33"}, // no max: the max_volume
		{`"max": 10715086071862673209484250490600018105614048117055336074437503883703510511249361224931983788156958581275946729175531468251871452856923140435984577574698574803934567774824230985421074605062371141877954182153046474983581941267398767559165543946077062914571196477686542167660429831652624386837205668069375`, `"volume": 50, "max_volume": 100`, 0, "3535978403714682325675696411409709008235635671417123639265518867474337882958737447612908252057086168879913644197436650580574643944397617994788458100679968957871432449160194312881688749786088358400602781551851866211371968241602560374112484672528000635403576156686264212676993655309484283917996937707520"}, // 2 to the 1000th, less 1
		{`"max": 10715086071862673209484250490600018105614048117055336074437503883703510511249361224931983788156958581275946729175531468251871452856923140435984577574698574803934567774824230985421074605062371141877954182153046474983581941267398767559165543946077062914571196477686542167660429831652624386837205668069376`, `"volume": 50, "max_volume": 100`, 50, "33"},
		{`"max": 1` + strings.Repeat("0", 400), `"volume": 50, "max_volume": 100`, 50, "33"},
		{`"min": 5, "max": 5`, `"volume": 50, "max_volume": 100`, 50, "33"},
		{`"min": 5`, `"volume": 50, "max_volume": true`, 100, "0"},
		{`"max": 1e999`, `"volume": 50, "max_volume": 100`, 50, "33"},
		{`"max": 100`, `"volume": 500`, 100, "33"},
		{`"max": 100`, `"volume": -5`, 0, "33"},
		{`"min": 5`, `"volume": 50`, 0, ""},
		{`"min": 5`, `"volume": 50, "max_volume": 0`, 0, ""},
		{`"min": 5`, `"volume": 50, "max_volume": 60.0`, 0, ""},
	} {
		s := serve(t, map[string]string{"main/getStatus": status(", " + c.status), "system/getFeatures": features(c.rangeStep)})
		sp := open(t, "127.0.0.1", s.port, "")
		v, err := sp.Volume(ctx)
		set := sp.SetVolume(ctx, device.VolumeChange{To: 33})
		if c.set33 == "" {
			wantErr(t, err, device.ErrBadReply, "127.0.0.1 didn't say its volume range (MusicCast)")
			wantErr(t, set, device.ErrBadReply, "127.0.0.1 didn't say its volume range (MusicCast)")
			continue
		}
		said := s.said()
		if err != nil || v.Level != c.percent || !v.Known || set != nil || said[len(said)-1] != "main/setVolume?volume="+c.set33 {
			t.Errorf("%s, %s: %+v %v, %v %q", c.rangeStep, c.status, v, err, set, said[len(said)-1])
		}
	}
	// a step never goes past either end, even where the steps don't meet it
	for _, c := range []struct {
		rangeStep, volume string
		step              int
		want              string
	}{{`"max": 499, "step": 1000`, "499", 5, "0"}, {`"max": 7, "step": 4`, "7", 5, "7"}, {`"min": 10, "max": 20`, "10", -5, "10"}} {
		s := serve(t, map[string]string{"main/getStatus": status(`, "volume": ` + c.volume), "system/getFeatures": features(c.rangeStep)})
		err := open(t, "127.0.0.1", s.port, "").SetVolume(ctx, device.VolumeChange{Step: c.step})
		if said := s.said(); err != nil || said[len(said)-1] != "main/setVolume?volume="+c.want {
			t.Errorf("%s from %s by %d: %v %q", c.rangeStep, c.volume, c.step, err, said)
		}
	}
	// numbers no float holds: refused, as nothing can be worked out from them
	s := serve(t, map[string]string{"main/getStatus": status(`, "volume": 1, "max_volume": 1` + strings.Repeat("0", 400)), "system/getFeatures": status("")})
	_, err := open(t, "127.0.0.1", s.port, "").Volume(ctx)
	wantErr(t, err, device.ErrBadReply, "127.0.0.1 didn't say its volume range (MusicCast)")
}

// What the first of a command's requests is refused is the answer, and nothing is set.
func TestRefusedOnTheWay(t *testing.T) {
	refused := ok(`{"response_code": 3}`)
	for at, replies := range map[string]map[string]string{
		"main/getStatus":     {"main/getStatus": refused, "system/getFeatures": features(`"max": 100`)},
		"system/getFeatures": {"main/getStatus": status(`, "volume": 5, "max_volume": 9`), "system/getFeatures": refused},
	} {
		for _, c := range []device.VolumeChange{{To: 5}, {Step: 5}} {
			s := serve(t, replies)
			wantErr(t, open(t, "127.0.0.1", s.port, "").SetVolume(context.Background(), c), device.ErrRefused,
				"127.0.0.1 refused "+at+" (MusicCast response_code 3)")
			if said := s.said(); said[len(said)-1] != at {
				t.Errorf("%q", said)
			}
		}
	}
}

func TestOddAnswers(t *testing.T) {
	ctx := context.Background()
	good := features(`"max": 100`)
	for _, c := range []struct{ status, features, want string }{
		{status(""), good, "answered getStatus without a volume (MusicCast)"},
		{status(`, "volume": true`), good, "answered getStatus without a volume (MusicCast)"},
		{status(`, "volume": "5"`), good, "answered getStatus without a volume (MusicCast)"},
		{status(`, "volume": 1` + strings.Repeat("0", 400)), good, "answered getStatus without a volume (MusicCast)"},
		{status(`, "volume": 5`), status(`, "zone": {}`), "answered getFeatures with a zone that isn't a list (MusicCast)"},
		{status(`, "volume": 5`), status(`, "zone": [{"id": "main", "range_step": 5}]`), "answered getFeatures with a range_step that isn't a list (MusicCast)"},
		{status(`, "volume": 5`), status(`, "zone": null`), "didn't say its volume range (MusicCast)"},
		{ok(`{}`), good, "answered something that isn't MusicCast"},
		{ok(`{"response_code": 0.0}`), good, "answered something that isn't MusicCast"},
		{ok(`[]`), good, "answered something that isn't MusicCast"},
		{ok("{\"response_code\": 0, \"a\": \"\xff\"}"), good, "answered something that isn't MusicCast"},
	} {
		s := serve(t, map[string]string{"main/getStatus": c.status, "system/getFeatures": c.features})
		_, err := open(t, "127.0.0.1", s.port, "").Volume(ctx)
		wantErr(t, err, device.ErrBadReply, "127.0.0.1 "+c.want)
	}
}

// What comes back from one request, in the words speaker.py had for it.
func TestHTTP(t *testing.T) {
	body := `{"response_code": 0}`
	odd := "127.0.0.1 answered something that isn't MusicCast"
	cant := "can't reach 127.0.0.1 (MusicCast): "
	tooLong := strings.Repeat(" ", maxReply+1-len(body)) + body
	for _, c := range []struct {
		name, reply string
		kind        error
		want        string
	}{
		{"good", ok(body), nil, ""},
		{"no length", "HTTP/1.1 200 OK\r\n\r\n" + body, nil, ""},
		{"shorter than it said", "HTTP/1.1 200 OK\r\nContent-Length: 900\r\n\r\n" + body, nil, ""},
		{"cut by its length", "HTTP/1.1 200 OK\r\nContent-Length: 9\r\n\r\n" + body, device.ErrBadReply, odd},
		{"at the limit", ok(tooLong[1:]), nil, ""},
		{"past the limit", ok(tooLong), device.ErrBadReply, "127.0.0.1 sent an answer that's too long (MusicCast)"},
		{"404", "HTTP/1.1 404 \x1b[2J\r\n\r\n", device.ErrRefused, "127.0.0.1 answered HTTP 404 (MusicCast)"},
		{"a redirect", "HTTP/1.1 302 Found\r\nLocation: http://127.0.0.1:1/\r\n\r\n", device.ErrRefused, "127.0.0.1 answered HTTP 302 (MusicCast)"},
		{"refused", ok(`{"response_code": 4}`), device.ErrRefused, "127.0.0.1 refused main/setMute (MusicCast response_code 4)"},
		{"true", ok(`{"response_code": true}`), device.ErrRefused, "127.0.0.1 refused main/setMute (MusicCast response_code True)"},
		{"false", ok(`{"response_code": false}`), nil, ""},
		{"hang up", "", device.ErrNoAnswer, cant + "Remote end closed connection without response"},
		{"not HTTP", "ICY \x1b[2J 200\r\n\r\n", device.ErrNoAnswer, cant + "ICY [2J 200"},
		{"not HTTP, long", strings.Repeat("é", 300) + "\r\n", device.ErrNoAnswer, cant + strings.Repeat("Ã©", 100)},
		{"not HTTP, nothing to show", "\x07\r\n\r\n", device.ErrNoAnswer, cant + "BadStatusLine"},
		{"an endless status line", strings.Repeat("x", 70000), device.ErrNoAnswer, cant + "got more than 65536 bytes when reading status line"},
		{"not HTTP, cut off", "garbage", device.ErrNoAnswer, cant + "garbage"},
		{"not HTTP, as long as a line may be", strings.Repeat("x", 65534) + "\r\n", device.ErrNoAnswer, cant + strings.Repeat("x", 200)},
		{"not a status", "HTTP/1.1 abc\r\n\r\n", device.ErrNoAnswer, cant + "HTTP/1.1 abc"},
		// Go's own words here would quote the speaker
		{"a length that isn't one", "HTTP/1.1 200 OK\r\nContent-Length: secret\r\n\r\n" + body, device.ErrBadReply, odd},
		{"an endless header", "HTTP/1.1 200 OK\r\nX: " + strings.Repeat("x", 70000), device.ErrBadReply, odd},
		{"a chunk cut short after a whole answer", "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\nff\r\n" + body, device.ErrBadReply, odd},
		{"a bad header", "HTTP/1.1 200 OK\r\nsecret \x1b[2J\r\n\r\n" + body, device.ErrBadReply, odd},
		{"a chunk cut short", "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\nff\r\n{", device.ErrBadReply, odd},
	} {
		s := serve(t, map[string]string{"main/setMute": c.reply})
		err := open(t, "127.0.0.1", s.port, "").Mute(context.Background(), true)
		if c.kind == nil {
			if err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
		} else if !errors.Is(err, c.kind) || err.Error() != c.want {
			t.Errorf("%s: got %v\nwant %s (%v)", c.name, err, c.want, c.kind)
		}
		if n := len(s.said()); n != 1 {
			t.Errorf("%s: %d requests", c.name, n)
		}
	}
}

func TestNoAnswer(t *testing.T) {
	ctx := context.Background()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	wantErr(t, open(t, "127.0.0.1", port, "").Mute(ctx, true), device.ErrNoAnswer, "can't reach 127.0.0.1 (MusicCast): Connection refused")

	was := dial
	defer func() { dial = was }()
	dial = func(context.Context, string, string) (net.Conn, error) {
		return nil, &net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ETIMEDOUT)}
	}
	wantErr(t, open(t, "127.0.0.1", port, "").Mute(ctx, true), device.ErrNoAnswer, "127.0.0.1 didn't answer in time (MusicCast)")
	dial = was

	// a connection that breaks in the middle of an answer
	s := serve(t, map[string]string{"main/setMute": "HTTP/1.1 200 OK\r\nContent-Length: 900\r\n\r\n{\"response_code\": 0}<reset>"})
	wantErr(t, open(t, "127.0.0.1", s.port, "").Mute(ctx, true), device.ErrNoAnswer, "can't reach 127.0.0.1 (MusicCast): Connection reset by peer")

	// and in the middle of its first line or its headers, which quote the speaker
	for _, cut := range []string{"garbage SECRET", "HTTP/1.1 2", "HTTP/1.1 200 OK\r\nX: SECRET"} {
		s := serve(t, map[string]string{"main/setMute": cut + "<reset>"})
		wantErr(t, open(t, "127.0.0.1", s.port, "").Mute(ctx, true), device.ErrNoAnswer, "can't reach 127.0.0.1 (MusicCast): Connection reset by peer")
	}

	// the deadline is for all the requests together, and for a body that never ends
	patient(t, 150*time.Millisecond)
	for _, hung := range []string{"main/getStatus", "system/getFeatures", "main/setVolume"} {
		replies := map[string]string{"main/getStatus": status(`, "volume": 5`), "system/getFeatures": features(`"max": 100`)}
		replies[hung] = "<hang>"
		s := serve(t, replies)
		wantErr(t, open(t, "127.0.0.1", s.port, "").SetVolume(ctx, device.VolumeChange{To: 5}), device.ErrNoAnswer, "127.0.0.1 didn't answer in time (MusicCast)")
	}
}

// Two answers that are each in time, and together aren't.
func TestOneDeadlineForTheWholeCommand(t *testing.T) {
	patient(t, 500*time.Millisecond)
	s := serve(t, map[string]string{"main/getStatus": "<slow>" + status(`, "volume": 5`), "system/getFeatures": "<slow>" + features(`"max": 100`)})
	_, err := open(t, "127.0.0.1", s.port, "").Volume(context.Background())
	wantErr(t, err, device.ErrNoAnswer, "127.0.0.1 didn't answer in time (MusicCast)")
}

// A reply with no end is given up on at the size limit, not at the deadline.
func TestEndlessReply(t *testing.T) {
	s := serve(t, map[string]string{"main/setMute": "HTTP/1.1 200 OK\r\n\r\n<endless>"})
	start := time.Now()
	wantErr(t, open(t, "127.0.0.1", s.port, "").Mute(context.Background(), true), device.ErrBadReply, "127.0.0.1 sent an answer that's too long (MusicCast)")
	if took := time.Since(start); took > timeout/2 {
		t.Errorf("after %v", took)
	}
}

func TestCancelled(t *testing.T) {
	s := serve(t, map[string]string{"main/setMute": "<hang>"})
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	start := time.Now()
	if err := open(t, "127.0.0.1", s.port, "").Mute(ctx, true); !errors.Is(err, context.Canceled) || err.Error() != "127.0.0.1 didn't answer in time (MusicCast)" || time.Since(start) > 2*time.Second {
		t.Errorf("%v after %v", err, time.Since(start))
	}
}

// Connecting, or looking the speaker's name up, goes no further than the command it was for.
func TestNoDialOutlivesItsCall(t *testing.T) {
	was := dial
	defer func() { dial = was }()
	ended := make(chan struct{})
	dial = func(ctx context.Context, _, _ string) (net.Conn, error) {
		<-ctx.Done()
		close(ended)
		return nil, ctx.Err()
	}
	s := &Speaker{host: "den.local", port: 1, zone: "main"}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	if _, err := s.get(ctx, "main/getStatus"); err == nil {
		t.Error("an answer")
	}
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Error("still connecting")
	}
}

// What dials knows how long the call has, though net/http doesn't tell it.
func TestDialKnowsItsTime(t *testing.T) {
	was := dial
	defer func() { dial = was }()
	var left time.Duration
	dial = func(ctx context.Context, _, _ string) (net.Conn, error) {
		end, _ := ctx.Deadline()
		left = time.Until(end)
		return nil, errors.New("not now")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	(&Speaker{host: "den.local", port: 1, zone: "main"}).get(ctx, "main/getStatus")
	if left <= 2*time.Second || left > 4*time.Second {
		t.Errorf("%v left of 4s", left)
	}
}

func TestNoProxy(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("http_proxy", "http://127.0.0.1:1")
	var dialed []string
	was := dial
	defer func() { dial = was }()
	dial = func(_ context.Context, _, addr string) (net.Conn, error) {
		dialed = append(dialed, addr)
		return nil, errors.New("not now")
	}
	open(t, "192.0.2.1", 80, "").Mute(context.Background(), true)
	if !reflect.DeepEqual(dialed, []string{"192.0.2.1:80"}) {
		t.Errorf("dialled %q", dialed)
	}
}

func TestHostHeader(t *testing.T) {
	for want, c := range map[string]struct {
		host string
		port int
	}{"192.0.2.1": {"192.0.2.1", 80}, "192.0.2.1:81": {"192.0.2.1", 81}, "[fe80::1]": {"fe80::1%eth0", 80}, "[::1]:81": {"::1", 81}} {
		if got := hostHeader(c.host, c.port); got != want {
			t.Errorf("%v: %q, want %q", c, got, want)
		}
	}
}

func TestStatus(t *testing.T) {
	ctx := context.Background()
	s := serve(t, map[string]string{"main/getStatus": status(`, "volume": 50, "mute": true`), "system/getFeatures": features(`"max": 100`)})
	st, err := open(t, "127.0.0.1", s.port, "").Status(ctx)
	if want := (device.SpeakerStatus{Volume: device.Volume{Level: 50, Known: true, Muted: true},
		Answered: device.SpeakerAnswered{Volume: true, Mute: true}}); err != nil || st != want {
		t.Errorf("%+v, %v", st, err)
	}
	s = serve(t, map[string]string{"main/getStatus": status(`, "volume": 50, "mute": 1`), "system/getFeatures": features(`"max": 100`)})
	_, err = open(t, "127.0.0.1", s.port, "").Status(ctx)
	wantErr(t, err, device.ErrBadReply, "127.0.0.1 answered getStatus without its mute (MusicCast)")
}

// The mute and what plays, each asked alone (beam-core speaker).
func TestReads(t *testing.T) {
	ctx := context.Background()
	reader := func(sp device.Speaker) device.SpeakerReader { return sp.(device.SpeakerReader) }
	for _, on := range []bool{true, false} {
		s := serve(t, map[string]string{"main/getStatus": status(fmt.Sprintf(`, "mute": %v`, on))}) // (no volume, nor asked for its range)
		if got, err := reader(open(t, "127.0.0.1", s.port, "")).Muted(ctx); err != nil || got != on {
			t.Errorf("%v, %v", got, err)
		}
	}
	s := serve(t, map[string]string{"main/getStatus": status("")})
	sp := reader(open(t, "127.0.0.1", s.port, ""))
	_, err := sp.Muted(ctx)
	wantErr(t, err, device.ErrBadReply, "127.0.0.1 answered getStatus without its mute (MusicCast)")
	s = serve(t, map[string]string{"main/getStatus": "not json"})
	_, err = reader(open(t, "127.0.0.1", s.port, "")).Muted(ctx)
	if !errors.Is(err, device.ErrNoAnswer) {
		t.Errorf("a reply that isn't HTTP: %v", err)
	}
	// what plays is never known, so nothing is asked: no one need be there
	if got, err := reader(open(t, "127.0.0.1", 1, "")).Playback(ctx); got != "" || err != nil {
		t.Errorf("%q, %v", got, err)
	}
	sp = reader(open(t, "127.0.0.1", 1, "nowhere"))
	_, mErr := sp.Muted(ctx)
	_, pErr := sp.Playback(ctx)
	if !errors.Is(mErr, device.ErrCantDo) || !errors.Is(pErr, device.ErrCantDo) {
		t.Errorf("a bad zone: %v, %v", mErr, pErr)
	}
}
