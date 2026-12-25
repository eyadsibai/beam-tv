package caster

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

// With no service we reserve its lock as test-screen does. With a service,
// only its action goroutine can interrupt playback. Never start, replace or
// quit a service to show a message.
type messageSlot struct {
	dir, token string
	target     MessageTarget
	over, film bool
}

const (
	messageCheck   = "message-check"
	messageHold    = "message-hold"
	messageReturn  = "message-return"
	messageTimeout = "message-timeout"
)

var errMessageResume = errors.New("couldn't resume the film; it is paused at its place. Try rimokon cast resume")

func reserveMessage(dir string, t MessageTarget, over bool) (*messageSlot, func(), error) {
	slot := &messageSlot{dir: dir, target: t, over: over}
	unlock, err := (&Service{dir: dir}).claim(0)
	if err == nil {
		noteForeground(dir)
		return slot, unlock, nil
	}
	if !errors.Is(err, errAnother) {
		return nil, nil, errors.New("another casting session is using the TV")
	}
	slot.token = secret(18)
	if _, err := slot.send(messageCheck, false); err != nil {
		return nil, nil, err
	}
	return slot, func() {}, nil
}

func (m *messageSlot) send(cmd string, resume bool) (*py.Object, error) {
	c, err := connect(m.dir, time.Second)
	if err != nil || c == nil {
		return nil, errors.New("lost the caster connection")
	}
	end := time.Now().Add(20 * time.Second)
	c.SetDeadline(end)
	opts := py.NewObject().Set("name", m.target.Name).Set("host", m.target.Host).Set("cast", m.target.Cast).Set("over", m.over).Set("token", m.token).Set("resume", resume).Set("by", int(end.UnixMilli()))
	reply, err := ask(c, request(cmd, nil, opts))
	if err != nil || !py.Truthy(reply.Get("ok")) {
		if problem := text(reply.Get("error")); strings.HasPrefix(problem, "message: ") {
			return nil, errors.New(strings.TrimPrefix(problem, "message: "))
		}
		return nil, errors.New("the caster didn't confirm the request; check rimokon cast status")
	}
	return py.AsObject(reply.Get("state")), nil
}

func (m *messageSlot) begin() error {
	if m.token == "" {
		return nil
	}
	st, err := m.send(messageHold, false)
	if err != nil {
		return err
	}
	m.film = st.Get("waiting") == true
	return nil
}

func (m *messageSlot) finish(resume bool) error {
	if m.token == "" {
		return nil
	}
	st, err := m.send(messageReturn, resume)
	if err != nil {
		return err
	}
	if !resume || !m.film {
		return nil
	}
	end := time.Now().Add(60 * time.Second)
	for text(st.Get("state")) == "preparing" || text(st.Get("state")) == "starting" {
		if time.Now().After(end) {
			if _, err = m.send(messageTimeout, false); err != nil {
				return err
			}
			return errMessageResume
		}
		time.Sleep(200 * time.Millisecond)
		st, err = m.send("status", false)
		if err != nil {
			return err
		}
	}
	if text(st.Get("message")) == errMessageResume.Error() {
		return errMessageResume
	}
	return nil
}

// Rendering can take seconds. A second play of even the very same file
// must not inherit permission to interrupt the first one.
type checkedFilm struct {
	token   string
	attempt *attempt
}

// A hold belongs to exactly one request.
type heldFilm struct {
	name              string
	token             string
	on                queueOn
	at                float64
	playing, resuming bool
}

func (s *Service) filmCommand(cmd string, o *py.Object) error {
	p, ok := s.player.(*queuePlayer)
	if !ok || text(o.Get("token")) == "" || float64(time.Now().UnixMilli()) >= number(o.Get("by")) {
		return refusal("message: can't reach the current caster in time")
	}
	id := text(o.Get("token"))
	if cmd == messageReturn || cmd == messageTimeout {
		f := s.film
		if f == nil || f.token != id {
			return nil
		}
		if cmd == messageTimeout {
			if f.resuming {
				s.filmFailed(p)
			}
			return nil
		}
		if f.resuming {
			return nil
		}
		if !f.playing || o.Get("resume") != true {
			s.film = nil
			return nil
		}
		f.resuming = true
		// getReady takes a copy of the item during this command. A later
		// manual resume may wake the TV even if this automatic one fails.
		it := p.current()
		it.afterMessage = f.resuming
		defer func() { it.afterMessage = false }()
		if err := p.Do("resume", nil, nil); err != nil {
			s.filmFailed(p)
			return refusal("message: " + errMessageResume.Error())
		}
		return nil
	}
	if cmd == messageHold {
		checked := s.checked
		s.checked = checkedFilm{}
		if checked.token != id || checked.attempt != p.attempt {
			return refusal("message: playback changed while preparing the message; leaving the TV alone")
		}
	} else {
		s.checked = checkedFilm{token: id, attempt: p.attempt}
	}
	if st := p.Status(); !active(st.doing()) {
		// Even an idle service may get a new play command while the
		// message has its port. Give it a way to end this message first.
		if cmd == messageHold {
			s.film = &heldFilm{name: text(o.Get("name")), token: id}
		}
		return nil
	}
	if p.group != nil {
		return refusal("message: a broadcast is playing; --over would interrupt the other TVs. End the broadcast first")
	}
	if p.tv.host != text(o.Get("host")) || p.tv.cast() != (o.Get("cast") == true) {
		return refusal("message: a film is playing on another TV; a message can't be shown until it has ended")
	}
	if o.Get("over") != true {
		return refusal("message: a cast is active; use --over to pause it while showing the message")
	}
	if p.state != "playing" && p.state != "paused" || p.attempt == nil || p.attempt.video == nil || p.attempt.video.live() || p.on.mode == "app" || !p.positionTrusted() {
		return refusal("message: wait for a film that can be resumed before using --over")
	}
	if cmd == messageCheck {
		return nil
	}
	if !p.stillOurFilm() {
		return refusal("message: couldn't confirm the film on the TV; leaving it alone")
	}
	playing := p.state == "playing"
	if err := p.Do("pause", nil, nil); err != nil {
		return err
	}
	if now := p.tv.screen.look(); now.taken || now.state != "PAUSED_PLAYBACK" {
		if !now.taken && now.state == "PLAYING" {
			p.set("playing", "")
		}
		return refusal("message: the TV didn't confirm the pause; leaving the film alone")
	}
	// Save the confirmed place, just as stop does. The TV is about to
	// receive another load, so its position no longer belongs to the film.
	p.savePosition()
	s.film = &heldFilm{name: text(o.Get("name")), token: id, playing: playing, on: p.on, at: p.sure()}
	p.takeBack()
	p.asked.waits = true
	p.saveQueue()
	return nil
}

func (p *queuePlayer) stillOurFilm() bool {
	screen := p.tv.screen
	if t, ok := screen.(*inTurn); ok {
		screen = t.screen
	}
	if d, ok := screen.(*dlnaScreen); ok {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		uri, err := d.p.MediaURI(ctx)
		if err != nil || uri == "" {
			return false
		}
		a := p.attempt
		if a.video.remote != "" {
			return uri == a.video.remote
		}
		if a.sent == nil {
			return false
		}
		if a.sent.Convert != nil {
			return strings.HasPrefix(uri, a.base+"/stream/"+a.sent.token+"/")
		}
		return uri == a.base+a.sent.FilePath()
	}
	// Cast's status checks the expected receiver and content ID.
	l := screen.look()
	return !l.taken && (l.state == "PLAYING" || l.state == "PAUSED_PLAYBACK")
}

func (s *Service) filmFailed(p *queuePlayer) {
	f := s.film
	s.film = nil
	p.takeBack()
	p.set("paused", errMessageResume.Error())
	p.on = f.on
	p.pos.goesTo(f.at)
	p.asked.waits = true
	p.saveQueue()
}

// Called only on the service's action goroutine, before a status goes out.
func (s *Service) checkFilm() {
	if s.checked.attempt != nil {
		if p, ok := s.player.(*queuePlayer); !ok || s.checked.attempt != p.attempt {
			s.checked = checkedFilm{}
		}
	}
	if s.film == nil || !s.film.resuming {
		return
	}
	p := s.player.(*queuePlayer)
	switch p.state {
	case "error", "stopped", "finished":
		s.filmFailed(p)
	case "playing":
		s.film = nil
	}
}
