package caster

import (
	"context"
	"crypto/rand"
	"errors"
	"net"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/runtime"
)

const (
	watchCast   = "watch-cast"
	controlCast = "control-observed-cast"
)

// Playback is the reduced view of one active movie. Its opaque handle
// belongs to this player and item and never goes to the broker.
type Playback struct {
	State              string
	Position, Duration int
	handle             string
}

var noPlayback = errors.New("cast changed or unavailable")

func WatchCast(ctx context.Context, tv, host string) (Playback, bool) {
	if tv == "" || host == "" {
		return Playback{}, false
	}
	reply, err := localControl(ctx, watchCast, py.NewObject().Set("tv", tv).Set("host", host))
	if err != nil || text(reply.Get("handle")) == "" {
		return Playback{}, false
	}
	return Playback{State: text(reply.Get("playing")), Position: int(number(reply.Get("position"))), Duration: int(number(reply.Get("duration"))), handle: text(reply.Get("handle"))}, true
}

func (p Playback) Control(ctx context.Context, action string) error {
	if p.handle == "" || !permittedPlayerAction(action, p.State) {
		return noPlayback
	}
	_, err := localControl(ctx, controlCast, py.NewObject().Set("handle", p.handle).Set("verb", action))
	return err
}

func localControl(ctx context.Context, cmd string, opts *py.Object) (*py.Object, error) {
	dir, err := runtime.Find("cast")
	if err != nil || dir == "" || ctx.Err() != nil { // "" is no folder yet, and not this one
		return nil, noPlayback
	}
	deadline := time.Now().Add(time.Second)
	if end, ok := ctx.Deadline(); ok && end.Before(deadline) {
		deadline = end
	}
	c, err := (&net.Dialer{Deadline: deadline}).DialContext(ctx, "unix", socketIn(dir))
	if err != nil {
		return nil, noPlayback
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	if err := c.SetDeadline(deadline); err != nil {
		return nil, noPlayback
	}
	opts.Set("expires", int(deadline.UnixMilli()))
	reply, err := ask(c.(*net.UnixConn), request(cmd, nil, opts))
	if err != nil || reply == nil || reply.Get("ok") != true {
		return nil, noPlayback
	}
	return reply, nil
}

func controllable(st *status) bool {
	return st != nil && (st.doing() == "playing" || st.doing() == "paused") && st.Host != "" && st.TV != "" && !py.Truthy(st.State.Get("group")) && !py.Truthy(st.State.Get("waiting"))
}

// Mark a replacement inside the service loop. This includes a new
// playback attempt of the same file at the same queue index.
func (s *Service) markPlayback(st *status) {
	if !controllable(st) {
		return
	}
	old := s.last.Load()
	if controllable(old) && old.TV == st.TV && old.Host == st.Host && old.attempt == st.attempt && number(old.State.Get("index")) == number(st.State.Get("index")) && text(old.State.Get("src")) == text(st.State.Get("src")) {
		st.handle = old.handle
	} else {
		st.handle = rand.Text()
	}
}

func playbackSummary(st *status, opts *py.Object) *py.Object {
	out := py.NewObject()
	if opts == nil || !controllable(st) || opts.Get("tv") != st.TV || opts.Get("host") != st.Host {
		return out.Set("ok", false)
	}
	state := st.as(time.Now())
	return out.Set("ok", true).Set("handle", st.handle).Set("playing", st.doing()).Set("position", state.Get("position")).Set("duration", state.Get("duration"))
}

func permittedPlayerAction(verb, state string) bool {
	return verb == "pause" && state == "playing" || verb == "resume" && state == "paused" || verb == "stop" && (state == "playing" || state == "paused")
}

// Revalidate inside the player's action loop, after any earlier commands.
// No expired request can drain from the queue into a later film.
func (s *Service) controlObserved(opts *py.Object) error {
	st := s.last.Load()
	verb := text(opts.Get("verb"))
	until := number(opts.Get("expires"))
	if !controllable(st) || s.film != nil || st.handle == "" || text(opts.Get("handle")) != st.handle || !permittedPlayerAction(verb, st.doing()) || until <= float64(time.Now().UnixMilli()) {
		return refusal(noPlayback.Error())
	}
	return s.do(verb, nil, py.NewObject())
}
