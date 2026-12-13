package chromecast

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/beamlog"
	"github.com/eyadsibai/beam-tv/core/internal/shared/castv2"
)

const pipeUsage = `usage: beam-core chromecast-pipe <host>

One connection to a Google Cast device, driven by JSON lines on stdin, for cast (the queue's
player). It prints {"ready": true, "name": ..., "model": ...} once connected, then one reply a
line, and exits when stdin closes. Not a command to run by hand: beam cast runs it.
`

// PipeMain is beam-core chromecast-pipe <host>, chromecast.py pipe in Go: what cast sends
// videos to a Google Cast device through. One JSON object a line in:
//
//	{"id": 1, "cmd": "load", "url": ..., "mime": ..., "title": ..., "subs": <vtt url>, "start": secs, "live": bool}
//	{"id": 2, "cmd": "status"}  -> {"id": 2, "ok": true, "state": "PLAYING", "position": ..., ...}
//	play, pause, stop; seek {"t": secs}; volume {"level": 0-100}; mute {"on": bool}; youtube {"video": id}
//
// and one out for each, in order, written as Python's json.dumps writes it.
func PipeMain(args []string) int {
	if len(args) != 1 || args[0] == "-h" || args[0] == "--help" {
		if len(args) == 1 {
			fmt.Print(pipeUsage)
			return 0
		}
		fmt.Fprint(os.Stderr, pipeUsage)
		return 2
	}
	beamlog.LogSafe("chromecast", "DEBUG", "started: pipe", "")
	// Whoever reads stdout went away: the write fails, and the device gets its goodbye
	signal.Ignore(syscall.SIGPIPE)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return pipe(ctx, args[0], os.Stdin, os.Stdout)
}

// pipe serves requests from in until it ends (or ctx does, on Ctrl-C).
func pipe(ctx context.Context, host string, in io.Reader, out io.Writer) int {
	say := func(o *py.Object) bool {
		_, err := io.WriteString(out, py.Dumps(o, true)+"\n")
		return err == nil
	}
	info := make(chan castv2.Info, 1)
	asking, enough := context.WithCancel(ctx)
	defer enough()
	go func() {
		i, _ := castv2.DeviceInfo(asking, host)
		if i.Model == "Unknown model name" {
			i.Model = ""
		}
		info <- i
	}()
	l, err := connectLink(ctx, host)
	if err != nil {
		enough()
		<-info
		if ctx.Err() != nil {
			return 130
		}
		// chromecast.py's words, whatever went wrong (refused, silent, dropped)
		say(py.NewObject().Set("ready", false).Set("error", "can't reach the Cast device at "+host))
		return 1
	}
	defer l.close()
	who := <-info
	s := &caster{link: l, name: who.Name}
	if !say(py.NewObject().Set("ready", true).Set("name", who.Name).Set("model", who.Model)) {
		return 0
	}
	lines := make(chan []byte)
	go func() {
		defer close(lines)
		r := bufio.NewReader(in)
		for {
			line, err := r.ReadBytes('\n')
			if len(line) > 0 {
				select {
				case lines <- line:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	for {
		var line []byte
		var more bool
		select {
		case line, more = <-lines:
		case <-ctx.Done():
		}
		if !more {
			return 0
		}
		if py.Strip(string(line)) == "" {
			continue
		}
		reply := make(chan *py.Object, 1)
		go func() { reply <- s.reply(ctx, line) }()
		select {
		case r := <-reply:
			if !say(r) {
				return 0
			}
		case <-ctx.Done():
			return 0
		}
	}
}

// goodbye is how long leaving the device may take (chromecast.py's disconnect(timeout=2);
// tests change it).
var goodbye = 2 * time.Second

// link is the pipe's connection to the device. When it's lost, it's made again, once, as
// pychromecast did for chromecast.py (tries=1); if that fails, the device is gone for good.
// A device that takes the connection and says nothing is still there, so it's tried again
// until it speaks.
type link struct {
	host string

	mu     sync.Mutex
	c      *castv2.Conn // the last one there was, open or not
	up     bool
	cancel context.CancelFunc
	kept   chan struct{} // closed once keep has ended
}

func connectLink(ctx context.Context, host string) (*link, error) {
	c, err := castv2.Dial(ctx, host)
	if err != nil {
		return nil, err
	}
	c.Follow()
	ctx, cancel := context.WithCancel(ctx)
	l := &link{host: host, c: c, up: true, cancel: cancel, kept: make(chan struct{})}
	go l.keep(ctx)
	return l, nil
}

// steady is how long a connection must have lasted to be made again at once; after a
// shorter one, keep waits that long first (tests change it).
var steady = time.Second

// again makes the connection again, for as long as the device takes it without saying its
// status. An error is a device that can't be connected to, or ctx's end.
func (l *link) again(ctx context.Context) (*castv2.Conn, error) {
	for {
		c, err := castv2.Dial(ctx, l.host)
		if !errors.As(err, new(castv2.NoStatusError)) {
			return c, err
		}
		if err := pause(ctx, steady); err != nil {
			return nil, err
		}
	}
}

// pause waits d, or for ctx's end: its error.
func pause(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// keep makes the connection again each time it's lost, until it can't (or ctx ends).
func (l *link) keep(ctx context.Context) {
	defer close(l.kept)
	for {
		c, _ := l.conn()
		since := time.Now()
		select {
		case <-c.Done():
		case <-ctx.Done():
			return
		}
		l.set(c, false)
		if time.Since(since) < steady {
			if pause(ctx, steady) != nil {
				return
			}
		}
		again, err := l.again(ctx)
		if err != nil {
			if ctx.Err() == nil {
				beamlog.LogSafe("chromecast", "DEBUG", "lost the connection to the device, and couldn't connect again", "")
			}
			return
		}
		again.Follow()
		l.set(again, true)
		beamlog.LogSafe("chromecast", "DEBUG", "lost the connection to the device, and connected again", "")
	}
}

func (l *link) set(c *castv2.Conn, up bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.c, l.up = c, up
}

// conn is the connection now, and whether it's up. One that isn't still has the device's
// last status, and fails every request at once.
func (l *link) conn() (*castv2.Conn, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.c, l.up
}

// close leaves the device, within goodbye.
func (l *link) close() {
	l.cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-l.kept // from now on the connection is the last one
		c, _ := l.conn()
		c.Close()
	}()
	select {
	case <-done:
	case <-time.After(goodbye):
	}
}

// badRequest is a request the pipe can't read: "bad request (<why>)".
type badRequest struct{ why string }

func (e badRequest) Error() string { return "bad request (" + e.why + ")" }

// The Cast player's states as the DLNA ones cast follows.
var states = map[string]string{"PLAYING": "PLAYING", "PAUSED": "PAUSED_PLAYBACK", "BUFFERING": "TRANSITIONING",
	"IDLE": "STOPPED"}

// refresh is how long a status may rest on what the device said of its own accord (tests
// change it).
var refresh = 5 * time.Second

// caster is chromecast.py's Session: one device, for the life of the pipe.
type caster struct {
	link     *link
	name     string
	expected string    // what we loaded, "" for nothing: another sender's media isn't ours to follow
	app      string    // the app we started (the receiver, or YouTube)
	asked    time.Time // when status last asked the app
}

// reply is the answer to one line.
func (s *caster) reply(ctx context.Context, line []byte) *py.Object {
	var req *py.Object
	if utf8.Valid(line) {
		v, err := py.Load(line)
		if err == nil {
			req = py.AsObject(v)
		}
	}
	if req == nil {
		return py.NewObject().Set("error", "bad request")
	}
	out := py.NewObject().Set("id", req.Get("id"))
	fields, err := s.do(ctx, req)
	if err != nil {
		return out.Set("error", err.Error())
	}
	out.Set("ok", true)
	if fields != nil {
		for _, k := range fields.Keys {
			out.Set(k, fields.Vals[k])
		}
	}
	return out
}

// do runs one request: the fields of its reply, if any.
func (s *caster) do(ctx context.Context, req *py.Object) (*py.Object, error) {
	cmd, _ := req.Get("cmd").(string)
	need := map[string]string{"load": "url", "youtube": "video", "seek": "t"}[cmd]
	if need != "" && !req.Has(need) {
		return nil, badRequest{py.Repr(need)}
	}
	c, up := s.link.conn()
	switch cmd {
	case "status":
		return s.status(ctx, c, up), nil
	case "load":
		return nil, s.load(ctx, c, req)
	case "youtube":
		if err := playYouTube(ctx, c, py.Str(req.Get("video"))); err != nil {
			return nil, err
		}
		s.app, s.expected = castv2.YouTubeApp, ""
		return nil, nil
	case "play", "pause":
		return nil, media(ctx, c, cmd, func() (string, castv2.Payload, error) { return cmd, nil, nil })
	case "stop":
		err := media(ctx, c, cmd, func() (string, castv2.Payload, error) { return cmd, nil, nil })
		if errors.Is(err, castv2.ErrNoSession) {
			return nil, nil // nothing to stop, now that we've asked
		}
		return nil, err
	case "seek":
		return nil, media(ctx, c, cmd, func() (string, castv2.Payload, error) {
			t, err := toFloat(req.Get("t"))
			if err != nil {
				return "", nil, err
			}
			t = max(0, t)
			return "seek " + py.FloatRepr(t), castv2.Payload{"currentTime": t, "resumeState": "PLAYBACK_START"}, nil
		})
	case "volume":
		return s.volume(ctx, c, req.Get("level"))
	case "mute":
		on := !req.Has("on") || py.Truthy(req.Get("on"))
		return nil, setMuted(ctx, c, on)
	}
	return nil, errors.New("unknown command " + py.ValueRepr(req.Get("cmd")))
}

// status is the device's state, in DLNA's words, as far as it's about what we sent it.
func (s *caster) status(ctx context.Context, c *castv2.Conn, up bool) *py.Object {
	st := c.Receiver()
	out := py.NewObject().Set("connected", up).Set("app", st.DisplayName).Set("app_id", st.AppID).
		Set("volume", level(st)).Set("muted", st.Muted).Set("name", s.name)
	if !up {
		return out.Set("state", "?").Set("position", 0).Set("duration", 0).Set("idle_reason", nil)
	}
	// The device says its changes itself (Follow); ask now and then all the same, with no wait
	if plays(st) && time.Since(s.asked) > refresh {
		s.asked = time.Now()
		c.AskMedia(ctx, st.TransportID)
	}
	ms, _ := c.Media(st.TransportID)
	state, known := states[ms.PlayerState]
	if !known { // no media session (yet)
		state = "STOPPED"
		if s.app != "" && st.AppID == s.app {
			state = "TRANSITIONING"
		}
	}
	foreign := false
	switch {
	case s.app != "" && st.AppID != s.app: // another app took over the device, or none is on it
		state, foreign = "STOPPED", true
	case s.expected != "" && ms.ContentID != "" && ms.ContentID != s.expected: // another sender cast something else
		state, foreign = "STOPPED", true
	}
	pos := ms.CurrentTime
	if state == "PLAYING" {
		pos = castv2.Number{Value: pos.Value + ms.PlaybackRate*time.Since(ms.Updated).Seconds()}
	}
	// Why it stopped, only for what we loaded: someone else's video finishing isn't ours finishing
	var idle any
	if state == "STOPPED" && !foreign && ms.IdleReason != "" {
		idle = ms.IdleReason
	}
	return out.Set("state", state).Set("position", tenths(pos)).Set("duration", tenths(ms.Duration)).
		Set("idle_reason", idle).Set("content", ms.ContentID).
		// another app (not the backdrop) took over: not our video ending
		Set("other_app", foreign && st.AppID != "" && st.AppID != castv2.Backdrop)
}

// plays says whether the app on the device speaks the media namespace.
func plays(st castv2.ReceiverStatus) bool {
	return st.TransportID != "" && st.HasNamespace(castv2.NSMedia)
}

// tenths is round(n or 0, 1), as Python prints it: a whole number as it is.
func tenths(n castv2.Number) any {
	if n.Value == 0 {
		return 0
	}
	if n.Whole {
		return py.Number(strconv.FormatFloat(n.Value, 'f', 0, 64))
	}
	f, _ := strconv.ParseFloat(strconv.FormatFloat(n.Value, 'f', 1, 64), 64)
	return py.Number(py.FloatRepr(f))
}

// load plays a link on the Default Media Receiver, started if it isn't on.
func (s *caster) load(ctx context.Context, c *castv2.Conn, req *py.Object) error {
	url, _ := req.Get("url").(string)
	if !strings.HasPrefix(url, "http://") {
		return errors.New("only http:// links from this machine are sent")
	}
	v := castv2.Video{URL: url, Mime: "video/mp4", Live: py.Truthy(req.Get("live"))}
	for _, f := range []struct {
		key string
		to  *string
	}{{"mime", &v.Mime}, {"title", &v.Title}, {"subs", &v.Subtitles}} {
		if given := req.Get(f.key); py.Truthy(given) {
			text, ok := given.(string)
			if !ok {
				return badRequest{py.Repr(f.key) + " isn't text"}
			}
			*f.to = text
		}
	}
	if given := req.Get("start"); py.Truthy(given) {
		start, err := toFloat(given)
		if err != nil {
			return badRequest{err.Error()}
		}
		v.Start = start
	}
	st, err := c.Launch(ctx, castv2.MediaReceiver)
	if err != nil {
		request := "start app " + castv2.MediaReceiver
		reason := why(request, err)
		if errors.As(err, new(castv2.RefusedError)) {
			reason = "Failed to execute " + request + "."
		}
		return fmt.Errorf("the Cast device didn't open its media player (%s)", reason)
	}
	s.app, s.expected = castv2.MediaReceiver, url
	err = c.Load(ctx, st.TransportID, v)
	var te castv2.TimeoutError
	var re castv2.RefusedError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &te):
		return fmt.Errorf("the Cast device didn't answer the video in %vs", seconds(te.After))
	case errors.As(err, &re):
		return fmt.Errorf("the Cast device refused the video (%s)", refusal(re))
	}
	return fmt.Errorf("the Cast device didn't take the video (%s)", why("load", err))
}

// The reasons Google documents for a refused media request. Any other reason is the
// device's own text, which is never said (DRIVERS.md).
var reasons = map[string]bool{"INVALID_COMMAND": true, "INVALID_PARAMS": true, "INVALID_MEDIA_SESSION_ID": true,
	"DUPLICATE_REQUEST_ID": true, "SKIP_LIMIT_REACHED": true, "NOT_SUPPORTED": true, "LANGUAGE_NOT_SUPPORTED": true,
	"END_OF_QUEUE": true, "APP_ERROR": true, "AUTHENTICATION_EXPIRED": true, "PREMIUM_ACCOUNT_REQUIRED": true,
	"CONCURRENT_STREAM_LIMIT": true, "PARENTAL_CONTROL_RESTRICTED": true, "NOT_AVAILABLE_IN_REGION": true,
	"CONTENT_ALREADY_PLAYING": true, "INVALID_REQUEST": true, "GENERIC_LOAD_ERROR": true}

// refusal is why a load was refused: the reason given when it's one we know, else the
// answer's type (LOAD_FAILED, ...: one of castv2's own four).
func refusal(re castv2.RefusedError) string {
	if reasons[re.Reason] {
		return re.Reason
	}
	return re.Type
}

// media sends a command for the media session of the app on the device, once it has one
// (waiting mediaWait for it). build says what pychromecast called the request, and its
// extra fields. An app's refusal passes, as it did.
func media(ctx context.Context, c *castv2.Conn, cmd string, build func() (string, castv2.Payload, error)) error {
	st := c.Receiver()
	if ms, _ := c.Media(st.TransportID); !ms.HasSession && plays(st) {
		c.AwaitMediaSession(ctx, st.TransportID, mediaWait)
	}
	request, extra, err := build()
	if err != nil {
		return fmt.Errorf("the Cast device didn't %s (%w)", cmd, err)
	}
	_, err = c.MediaCommand(ctx, st.TransportID, strings.ToUpper(cmd), extra)
	if errors.Is(err, castv2.ErrNoSession) && c.Err() != nil { // it can't know of one
		err = castv2.ErrClosed
	}
	if err != nil && !errors.As(err, new(castv2.RefusedError)) {
		return failed(cmd, request, err)
	}
	return nil
}

// volume sets the level, when there is one, and says what the volume is.
func (s *caster) volume(ctx context.Context, c *castv2.Conn, want any) (*py.Object, error) {
	if want != nil {
		n, err := toLevel(want)
		if err != nil {
			return nil, fmt.Errorf("the Cast device didn't change its volume (%w)", err)
		}
		if err := setVolume(ctx, c, n); err != nil {
			return nil, err
		}
	}
	st := c.Receiver()
	return py.NewObject().Set("volume", level(st)).Set("muted", st.Muted), nil
}

// pyType is type(v).__name__ for a JSON value that isn't a number or a string.
func pyType(v any) string {
	switch v.(type) {
	case nil:
		return "NoneType"
	case []any:
		return "list"
	}
	return "dict"
}

// toLevel is int(v), held to 0-100, with Python's words for what isn't one.
func toLevel(v any) (int, error) {
	var n *big.Int
	switch t := v.(type) {
	case bool:
		if t {
			return 1, nil
		}
		return 0, nil
	case py.Number:
		if !t.IsFloat() {
			n, _ = new(big.Int).SetString(string(t), 10)
			break
		}
		f := t.Float()
		if math.IsInf(f, 0) {
			return 0, errors.New("cannot convert float infinity to integer")
		}
		return int(max(0, min(100, f))), nil
	case string:
		var ok bool
		if n, ok = py.Int(t); !ok {
			return 0, errors.New("invalid literal for int() with base 10: " + py.Repr(t))
		}
	default:
		return 0, errors.New("int() argument must be a string, a bytes-like object or a real number, not '" + pyType(v) + "'")
	}
	if n.Sign() < 0 {
		return 0, nil
	}
	if n.Cmp(big.NewInt(100)) > 0 {
		return 100, nil
	}
	return int(n.Int64()), nil
}

// toFloat is float(v), with Python's words for what isn't one. A number JSON can't carry
// to the device (infinity) isn't one either.
func toFloat(v any) (float64, error) {
	var f float64
	switch t := v.(type) {
	case bool:
		if t {
			f = 1
		}
	case py.Number:
		f = t.Float()
	case string:
		var ok bool
		if f, ok = py.ParseFloat(t); !ok {
			return 0, errors.New("could not convert string to float: " + py.Repr(t))
		}
	default:
		return 0, errors.New("float() argument must be a string or a real number, not '" + pyType(v) + "'")
	}
	if math.IsInf(f, 0) {
		return 0, errors.New("not a finite number")
	}
	return f, nil
}
