package chromecast

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/castv2"
	"github.com/eyadsibai/rimokon/core/internal/shared/jsonv"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
	"github.com/eyadsibai/rimokon/core/internal/shared/textfmt"
)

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
				rimokonlog.LogSafe("chromecast", "DEBUG", "lost the connection to the device, and couldn't connect again", "")
			}
			return
		}
		again.Follow()
		l.set(again, true)
		rimokonlog.LogSafe("chromecast", "DEBUG", "lost the connection to the device, and connected again", "")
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

	// for a clean-up (stop_ours): what we had it play last, and what it was sent since that it hasn't
	// answered, or not with its media session
	ours, sent *castv2.OurMedia
}

// do runs one request: the fields of its reply, if any.
func (s *caster) do(ctx context.Context, req *jsonv.Object) (*jsonv.Object, error) {
	cmd, _ := req.Get("cmd").(string)
	need := map[string]string{"load": "url", "youtube": "video", "seek": "t"}[cmd]
	if need != "" && !req.Has(need) {
		return nil, badRequest{textfmt.Repr(need)}
	}
	c, up := s.link.conn()
	switch cmd {
	case "status":
		return s.status(ctx, c, up), nil
	case "idle_for_move":
		return nil, idleForMove(ctx, c)
	case "move_status", "move_seek", "move_stop":
		uri := jsonv.Str(req.Get("url"))
		if s.ours == nil || s.ours.Content != uri || s.expected != uri {
			return nil, castv2.ErrOtherMedia
		}
		owned, state, at, known, err := s.ours.Observe(ctx, c)
		if err != nil {
			return nil, err
		}
		if cmd == "move_stop" {
			if state != "PLAYING" && jsonv.Str(req.Get("phase")) != "discard" {
				return nil, castv2.ErrOtherMedia
			}
			return nil, owned.Control(ctx, "STOP")
		}
		if cmd == "move_seek" {
			at, err := toFloat(req.Get("t"))
			if err != nil || state != "PLAYING" {
				return nil, castv2.ErrOtherMedia
			}
			return nil, owned.Seek(ctx, at)
		}
		return jsonv.NewObject().Set("state", states[state]).Set("position", tenths(castv2.Number{Value: at})).Set("known", known), nil
	case "load":
		return nil, s.load(ctx, c, req)
	case "youtube":
		if err := playYouTube(ctx, c, jsonv.Str(req.Get("video")), 0); err != nil {
			return nil, err
		}
		s.app, s.expected = castv2.YouTubeApp, ""
		// The app says which media session it plays that in, later (learns)
		st := c.Receiver()
		s.ours, s.sent = nil, &castv2.OurMedia{Transport: st.TransportID, AppSession: st.SessionID, Content: jsonv.Str(req.Get("video"))}
		return nil, nil
	case "play", "pause":
		return nil, media(ctx, c, cmd, func() (string, castv2.Payload, error) { return cmd, nil, nil })
	case "stop":
		err := media(ctx, c, cmd, func() (string, castv2.Payload, error) { return cmd, nil, nil })
		if errors.Is(err, castv2.ErrNoSession) {
			return nil, nil // nothing to stop, now that we've asked
		}
		return nil, err
	case "stop_ours":
		var all []castv2.OurMedia
		for _, o := range []*castv2.OurMedia{s.ours, s.sent} {
			if o != nil {
				all = append(all, *o)
			}
		}
		if st := c.Receiver(); st.AppID == castv2.MediaReceiver || st.AppID == castv2.YouTubeApp {
			for _, content := range given(req) {
				all = append(all, castv2.OurMedia{Transport: st.TransportID, AppSession: st.SessionID, Content: content})
			}
		}
		err := c.StopOurs(ctx, all...)
		if errors.Is(err, castv2.ErrOtherMedia) {
			return jsonv.NewObject().Set("left", true), nil
		}
		if err != nil {
			return nil, mediaFailed(c, "", "stop", "stop", err)
		}
		return nil, nil
	case "others":
		return jsonv.NewObject().Set("others", others(ctx, c, given(req))), nil
	case "seek":
		return nil, media(ctx, c, cmd, func() (string, castv2.Payload, error) {
			t, err := toFloat(req.Get("t"))
			if err != nil {
				return "", nil, err
			}
			t = max(0, t)
			return "seek " + jsonv.FloatRepr(t), castv2.Payload{"currentTime": t, "resumeState": "PLAYBACK_START"}, nil
		})
	case "volume":
		return s.volume(ctx, c, req.Get("level"))
	case "mute":
		on := !req.Has("on") || jsonv.Truthy(req.Get("on"))
		return nil, (&session{host: s.link.host, c: c}).Mute(ctx, on)
	}
	return nil, errors.New("unknown command " + jsonv.Repr(req.Get("cmd")))
}

// given is what a request says this service had the device play, the newest last.
func given(req *jsonv.Object) (contents []string) {
	list, _ := req.Get("given").([]any)
	for _, x := range list {
		contents = append(contents, jsonv.Str(x))
	}
	return contents
}

// othersWait is how long others waits to hear which app is on.
const othersWait = 2 * time.Second

// others is whether what's on the device is known to be another sender's: another app, or a video in the
// media player that isn't one of these. YouTube's app goes on to another video by itself, so there, after
// one of ours, it isn't known.
//
// It asks which app is on: one that has only just been opened may not have been told of.
func others(ctx context.Context, c *castv2.Conn, ours []string) bool {
	ask, enough := context.WithTimeout(ctx, othersWait)
	defer enough()
	st, err := c.GetStatus(ask)
	if err != nil {
		st = c.Receiver() // as the device last said
	}
	switch {
	case st.TransportID == "" || st.AppID == castv2.Backdrop:
		return false
	case st.AppID == castv2.YouTubeApp && len(ours) > 0 && !strings.Contains(ours[len(ours)-1], "/"):
		return false
	case st.AppID != castv2.MediaReceiver:
		return true
	}
	on, err := c.OnMedia(ctx, st)
	if err != nil { // then by what the device last said of its own accord
		ms, _ := c.Media(st.TransportID)
		on = []string{ms.ContentID}
	}
	return slices.ContainsFunc(on, func(content string) bool { return content != "" && !slices.Contains(ours, content) })
}

// status is the device's state, in DLNA's words, as far as it's about what we sent it.
func (s *caster) status(ctx context.Context, c *castv2.Conn, up bool) *jsonv.Object {
	st := c.Receiver()
	out := jsonv.NewObject().Set("connected", up).Set("app", st.DisplayName).Set("app_id", st.AppID).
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
	s.learns(st, ms)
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

// learns is for a video whose media session the app didn't name as it took it: it's the one that a status
// says has it.
func (s *caster) learns(st castv2.ReceiverStatus, ms castv2.MediaStatus) {
	if o := s.sent; o != nil && ms.HasSession && ms.ContentID == o.Content && st.TransportID == o.Transport && st.SessionID == o.AppSession {
		o.Session, o.Known = ms.SessionID, true
		s.ours, s.sent = o, nil
	}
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
		return jsonv.Number(strconv.FormatFloat(n.Value, 'f', 0, 64))
	}
	f, _ := strconv.ParseFloat(strconv.FormatFloat(n.Value, 'f', 1, 64), 64)
	return jsonv.Number(jsonv.FloatRepr(f))
}

// load plays a link on the Default Media Receiver, started if it isn't on.
func (s *caster) load(ctx context.Context, c *castv2.Conn, req *jsonv.Object) error {
	url, _ := req.Get("url").(string)
	if !strings.HasPrefix(url, "http://") {
		return errors.New("only http:// links from this machine are sent")
	}
	v := castv2.Video{URL: url, Mime: "video/mp4", Live: jsonv.Truthy(req.Get("live"))}
	for _, f := range []struct {
		key string
		to  *string
	}{{"mime", &v.Mime}, {"title", &v.Title}, {"subs", &v.Subtitles}} {
		if given := req.Get(f.key); jsonv.Truthy(given) {
			text, ok := given.(string)
			if !ok {
				return badRequest{textfmt.Repr(f.key) + " isn't text"}
			}
			*f.to = text
		}
	}
	if given := req.Get("start"); jsonv.Truthy(given) {
		start, err := toFloat(given)
		if err != nil {
			return badRequest{err.Error()}
		}
		v.Start = start
	}
	idleOnly := jsonv.Truthy(req.Get("idle_only"))
	if idleOnly {
		if err := idleForMove(ctx, c); err != nil {
			return err
		}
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
	if idleOnly && !c.MediaIdle(ctx, st) {
		return castv2.ErrOtherMedia
	}
	s.app, s.expected = castv2.MediaReceiver, url
	ours, err := c.Load(ctx, st, v)
	if s.sent = &ours; ours.Known {
		s.ours, s.sent = &ours, nil
	}
	var te castv2.TimeoutError
	var re castv2.RefusedError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &te):
		return fmt.Errorf("the Cast device didn't answer the video in %vs", seconds(te.After))
	case errors.As(err, &re):
		s.sent = nil // and what was on may still be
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

// refusal is why a media request was refused: the reason given when it's one we know, else the
// answer's type (LOAD_FAILED, ...: one of castv2's own four).
func refusal(re castv2.RefusedError) string {
	if reasons[re.Reason] {
		return re.Reason
	}
	return re.Type
}

// media sends a command for the media session of the app on the device, once it has one
// (waiting mediaWait for it). build says what pychromecast called the request, and its
// extra fields. App refusals report a safe reason.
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
	if err != nil {
		return mediaFailed(c, st.TransportID, cmd, request, err)
	}
	return nil
}

// volume sets the level, when there is one, and says what the volume is.
func (s *caster) volume(ctx context.Context, c *castv2.Conn, want any) (*jsonv.Object, error) {
	if want != nil {
		n, err := toLevel(want)
		if err != nil {
			return nil, badRequest{err.Error()}
		}
		if err := (&session{host: s.link.host, c: c}).SetVolume(ctx, device.VolumeChange{To: n}); err != nil {
			return nil, err
		}
	}
	st := c.Receiver()
	return jsonv.NewObject().Set("volume", level(st)).Set("muted", st.Muted), nil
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
	case jsonv.Number:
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
		if n, ok = textfmt.Int(t); !ok {
			return 0, errors.New("invalid literal for int() with base 10: " + textfmt.Repr(t))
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
	case jsonv.Number:
		f = t.Float()
	case string:
		var ok bool
		if f, ok = textfmt.ParseFloat(t); !ok {
			return 0, errors.New("could not convert string to float: " + textfmt.Repr(t))
		}
	default:
		return 0, errors.New("float() argument must be a string or a real number, not '" + pyType(v) + "'")
	}
	if math.IsInf(f, 0) {
		return 0, errors.New("not a finite number")
	}
	return f, nil
}

// idleForMove differs from the automatic queue check in one respect: a
// cached idle receiver (or an app that won't answer) isn't proof of vacancy.
func idleForMove(ctx context.Context, c *castv2.Conn) error {
	st, err := c.GetStatus(ctx)
	if err != nil {
		return err
	}
	if st.Inactive {
		return errors.New("the Cast device is in standby or its input isn't active")
	}
	if st.AppID == castv2.Backdrop || st.AppID == "" && st.TransportID == "" {
		return nil
	}
	if c.MediaIdle(ctx, st) {
		return nil
	}
	return errors.New("the Cast device is already in use")
}
