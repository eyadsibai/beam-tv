package caster

import (
	"context"
	"errors"
	"fmt"
	"math"
	"runtime/debug"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/route"
)

// member is a TV in a broadcast, and the goroutine (run) that alone talks to it.
type member struct {
	g                     *broadcast
	name, kind, host, via string

	tv        tv
	base      string
	closeDoor func()
	own       *Sent // a conversion of its own, for one that came late
	asked     memberAsked
	heard     heard

	wake  chan struct{}
	known chan struct{} // closed once it has answered, or won't

	// under the broadcast's lock
	state, message string // connecting, starting, playing, paused; finished, stopped or error
	on             memberOn
	pos            memberPosition
	order          memberOrder
	device         memberDevice
	part           memberPart
}

// memberAsked is what's asked of the TV that it hasn't done yet. Its goroutine alone has it.
type memberAsked struct {
	pending float64 // where to jump once it plays; 0 for nowhere
	owes    bool    // it's to be paused, or to go on, once it plays
	pauses  int     // the broadcast's, when it last looked
}

// memberOn is how the TV has the video, since it was last handed it (load).
type memberOn struct {
	mode   string  // direct, stream, app (a Cast device's YouTube app) or tvapp (a TV's own)
	offset float64 // where in the video its conversion starts
	length float64 // seconds; 0 when unknown
	keeps  float64 // where the broadcast was to resume from, but the TV didn't take it there (as queueOn's)
}

// memberOrder is what the broadcast's commands want of the TV, and how far it has got with that.
type memberOrder struct {
	jump        bool // to g.from
	jumping     bool // it's on its way there
	refusedJump bool // the TV didn't take the last one
	turn        int  // the last command it has done
}

// memberDevice is what the TV said it is, once (answer).
type memberDevice struct {
	model    string
	ips      []string
	answered bool
}

// memberPart is how far the TV has come in the broadcast.
type memberPart struct {
	handed    bool // it was given the video, or its YouTube app was: a stop goes to it
	following bool
	left      bool
}

func (m *member) cast() bool  { return m.via == "chromecast" }
func (m *member) lg() bool    { return !m.cast() && device.About(m.kind).LatePlayer }
func (m *member) going() bool { return m.state == "playing" || m.state == "paused" }

// now is its state for clients: once the broadcast is stopped it's stopped, even if it takes its
// TV a while. The lock is held.
func (m *member) now() (state, message string) {
	if m.g.ctx.Err() != nil && !ended(m.state) {
		return "stopped", ""
	}
	return m.state, m.message
}

// jumps says whether it's to be taken elsewhere: what it's doing now is of no account then.
func (m *member) jumps() bool {
	m.g.mu.Lock()
	defer m.g.mu.Unlock()
	return m.order.jump && m.g.ctx.Err() == nil
}

func (m *member) poke() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// do changes what others read of it, and tells them.
func (m *member) do(change func()) {
	same := func() bool {
		m.g.mu.Lock()
		defer m.g.mu.Unlock()
		state, message := m.state, m.message
		change()
		return state == m.state && message == m.message
	}()
	if !same {
		m.g.changed()
	}
	select {
	case m.g.took <- struct{}{}:
	default:
	}
}

func (m *member) set(state, message string) { m.do(func() { m.state, m.message = state, message }) }
func (m *member) note(message string)       { m.do(func() { m.message = message }) }

// fail ends it here with an error: the status has why. The log has the TV and what kind of
// failure, as the message may name the video.
func (m *member) fail(err error, what string) {
	if m.g.ctx.Err() != nil {
		return
	}
	message := ""
	var named *Error
	if errors.As(err, &named) {
		message = named.Message
		if named.LogMessage != "" {
			what = named.LogMessage
		}
	} else {
		message = withoutLinks(err.Error())
	}
	m.g.log("WARN", fmt.Sprintf("broadcast: %s (%s): %s; cast status has why", m.name, m.kind, what))
	m.set("error", strings.Join(strings.Fields(message), " "))
}

// ---------- its goroutine ----------

func (m *member) run() {
	defer m.leave()
	defer func() {
		if r := recover(); r != nil {
			m.g.crash("broadcast", r, debug.Stack())
			m.giveUp()
			m.set("error", "something went wrong in Rimokon; see: rimokon logs")
		}
	}()
	if err := m.begin(); err != nil {
		m.fail(err, "failed")
		return
	}
	m.do(func() { m.part.following = true })
	tick := time.NewTicker(m.g.pace.look)
	defer tick.Stop()
	for !ended(m.state) && m.g.ctx.Err() == nil {
		if err := m.catchUp(); err != nil {
			m.fail(err, "failed")
			return
		}
		select {
		case <-m.g.ctx.Done():
		case <-m.wake:
		case <-tick.C:
			if m.on.mode != "tvapp" {
				m.look()
			}
		}
	}
}

// giveUp stops the TV after a fault, which may well happen again.
func (m *member) giveUp() {
	defer func() { recover() }()
	if m.part.handed && !ended(m.state) {
		m.tv.screen.stopOurs()
	}
}

// leave is its end: the TV is stopped when the broadcast was (one that finished, failed or was
// stopped from its remote may be doing something else by now).
func (m *member) leave() {
	switch {
	case !m.part.handed || ended(m.state):
	case m.g.unasked:
		m.tv.screen.stopOurs()
	default:
		m.tv.screen.stop()
	}
	if m.tv.screen != nil {
		m.tv.screen.close()
	}
	if m.closeDoor != nil {
		m.closeDoor()
	}
	if m.own != nil {
		m.own.Back()
	}
	m.answer("", nil, false)
	m.do(func() {
		if m.part.left = true; !ended(m.state) {
			m.state, m.message = "stopped", ""
		}
	})
	m.g.changed() // the last to leave
}

// answer says, once, what the TV is, for what's made for all of them.
func (m *member) answer(model string, ips []string, answered bool) {
	select {
	case <-m.known:
		return
	default:
	}
	m.do(func() {
		if m.device.model, m.device.answered = model, answered; answered {
			m.device.ips = ips
		}
	})
	close(m.known)
}

// hold waits while the broadcast is paused, rather than start the TV.
func (m *member) hold() error {
	for {
		paused := false
		m.do(func() {
			if paused = m.g.paused; paused {
				m.message = "Waiting: the broadcast is paused"
			}
		})
		if !paused || m.g.ctx.Err() != nil {
			return m.g.ctx.Err()
		}
		select {
		case <-m.wake:
		case <-m.g.ctx.Done():
		}
	}
}

// begin hands the TV the video, once there's a TV and a video.
func (m *member) begin() error {
	// Recheck only this receiver. The prepared video belongs to everyone.
	if remoteReceiver(m.name, m.host) {
		return route.ErrMedia
	}

	g := m.g
	if g.video != "" && !m.cast() && device.About(m.kind).YouTube {
		m.note("Opening YouTube…")
		if err := m.hold(); err != nil {
			return err
		}
		m.tv.screen = g.finder.turns.screen(m.host, ownApp{name: m.name, beam: g.finder.beam})
		m.tv.screen.load(handed{})
		m.do(func() { m.part.handed, m.on.mode = true, "tvapp" })
		took := g.finder.beam(g.ctx, m.name, g.item.Src+"\n", 90*time.Second, "tv", "youtube", "--stdin")
		if g.ctx.Err() != nil {
			return g.ctx.Err()
		}
		if took {
			m.asked.owes = true
			m.set("playing", "In its YouTube app")
			return nil
		}
		g.log("INFO", "broadcast: "+m.name+": its YouTube app didn't take the video; casting it instead")
		m.tv.screen = nil
		m.do(func() { m.part.handed, m.on.mode = false, "" })
	}
	// No TV is woken for a link that can't be fetched, but a Cast device's YouTube app may take it
	if g.item.Kind == "url" && (g.video == "" || !m.cast()) {
		m.note("Looking up the link…")
		if _, err := g.link(); err != nil {
			return err
		}
	}
	t, err := g.finder.find(g.ctx, m.tv, m.note)
	if err != nil {
		return err
	}
	m.tv = *t
	m.answer(t.model, t.addresses, true)
	if g.video != "" && m.cast() {
		if err := m.hold(); err != nil {
			return err
		}
		m.do(func() {
			m.part.handed, m.on.mode, m.order.jump, m.asked.pending = true, "app", false, g.from
			m.pos.at, m.pos.seen = g.from, g.now()
		})
		if err = t.screen.load(handed{app: g.video, until: g.ctx}); g.ctx.Err() != nil {
			return g.ctx.Err()
		}
		if err == nil {
			m.starting()
			return nil
		}
		m.do(func() { m.part.handed, m.on.mode = false, "" })
	}
	if _, err := g.ready(m.cast(), m.note); err != nil {
		return err
	}
	if m.base, m.closeDoor, err = g.server.openFor(m.name, m.host, t.facing, t.addresses); err != nil {
		return err
	}
	if err := m.hold(); err != nil {
		return err
	}
	return m.load(true)
}

// doubts has what the TV says of its place not believed for graceSeek, after a seek, a pause or a resume.
func (m *member) doubts() { m.heard.doubts(m.g.now().Add(graceSeek)) }

func (m *member) starting() {
	m.heard.idles, m.heard.unknowns = 0, 0
	m.heard.starts(m.g.now().Add(startWait))
	m.heard.loaded(m.g.now())
	m.do(func() {
		m.pos.stopsCounting()
		m.pos.flow, m.heard.wentOn = flowClock{}, time.Time{}
		m.state, m.message = "starting", "Starting on the TV…"
	})
}

// load hands the TV the video, from where the broadcast is taken to. joining is for the first
// time: a TV that comes when the others are well under way starts where the leader is, with a
// conversion of its own, as the shared one is past its start.
func (m *member) load(joining bool) error {
	g, late := m.g, ""
	var h handed
	old := m.own
	m.do(func() {
		f := g.formats[m.cast()]
		v, sent, at := f.video, f.sent, g.from
		m.own, m.order.jump = nil, false
		if lead := g.leader(); joining && lead != nil && lead != m && lead.going() && !(v.convert != nil && v.convert.Live) &&
			g.where(lead)-at >= 5 {
			at = math.Floor(g.where(lead))
			late = fmt.Sprintf("broadcast: %s joins late, at %s, where %s is", m.name, clock(at), lead.name)
			if v.convert != nil {
				sent = &Sent{Convert: v.convert, Subs: v.subs, Cast: m.cast()}
				g.server.Send(sent)
				m.own = sent
			}
		}
		m.part.handed = true // no load takes that back: only a YouTube app that refused has nothing to be stopped (begin)
		m.pos.goesTo(at, g.now())
		m.on, m.asked.pending = memberOn{mode: "direct", length: v.length}, at
		h = handed{title: g.title, seekable: true, until: g.ctx, token: sent.token}
		if v.convert != nil {
			m.on.mode, m.on.offset, m.asked.pending = "stream", at, 0
			h.url, h.mime, h.seekable, h.live = m.base+sent.StreamPath(int(at), 0), v.convert.mime(), false, v.convert.Live
		} else {
			h.url, h.mime = m.base+sent.FilePath(), MIME(v.file)
		}
		if v.subs != "" {
			ext := "srt"
			if m.cast() {
				ext = "vtt"
			}
			h.subs = m.base + sent.SubsPath(ext, m.on.offset)
		}
		if m.cast() { // it can start further in by itself
			h.start, m.asked.pending = m.asked.pending, 0
		}
	})
	if old != nil {
		old.Back()
	}
	if late != "" {
		g.log("INFO", late)
	}
	again := m.tv.late
	m.tv.late = false
	if err := m.tv.screen.load(h); err != nil {
		if m.jumps() { // what it was handed is gone already
			return m.load(false)
		}
		var no *notTaken
		if again && errors.As(err, &no) { // as queuePlayer.loadAgain: once more, after a moment
			g.log("WARN", "broadcast: "+m.name+"'s player has only just come up and didn't take the video ("+no.why+"); giving it once more")
			m.set("starting", "Starting on the TV…")
			if !pause(g.ctx, g.finder.settle) {
				return g.ctx.Err()
			}
			if err := m.hold(); err != nil {
				return err
			}
			return m.load(joining)
		}
		if m.cast() {
			err = errors.New("The Cast device refused the video: " + err.Error())
		}
		return err
	}
	m.starting()
	return nil
}

// catchUp does what the commands since it last looked ask of this TV.
func (m *member) catchUp() error {
	g := m.g
	g.mu.Lock()
	turn, paused, to := g.turn, g.paused, g.from
	jump, pauses := m.order.jump, g.pauses
	m.order.jump, m.order.jumping = false, jump
	g.mu.Unlock()
	if pauses != m.asked.pauses { // a jump leaves one that was paused from its own remote as it is
		m.asked.owes, m.asked.pauses = true, pauses
	}
	switch {
	case !jump || m.on.mode == "tvapp":
	case m.on.mode == "stream": // the conversion that starts there
		if err := m.load(false); err != nil {
			return err
		}
	case m.state == "starting" && m.cast() && m.on.mode == "direct": // it was told where to start
		if err := m.load(false); err != nil {
			return err
		}
	case m.state == "starting": // once it plays: before that a TV takes no seek
		m.asked.pending = to
		m.moved(to)
	default:
		if m.tv.screen.seek(to) {
			m.jumped(to)
		} else { // it goes on as it was, and what the TV says is believed (#782)
			m.do(func() { m.order.refusedJump = true })
		}
	}
	if m.asked.owes && m.going() {
		m.asked.owes = false
		if paused && m.state == "playing" {
			settled := g.now().After(m.heard.graceEnd)
			m.tv.screen.pause()
			m.doubts()
			m.do(func() {
				standing, counting := !m.pos.stand.IsZero(), !m.pos.midRun.IsZero() || m.pos.held // (it holds where the count came to)
				heard := settled && m.pos.goesOn.IsZero()
				if !m.pos.goesOn.IsZero() { // as for the queue's player
					heard = m.pos.pausing.early
				}
				m.pos.pausing = pausing{open: true, early: heard && !standing && !counting && !m.heard.stuck}
				at, sure, where := m.shown(), m.sure(), m.where()
				if !standing && !counting && m.pos.goesOn.IsZero() && m.pos.eased.IsZero() { // it stays there; the TV has said only its last second (#666)
					at = max(at, where)
				}
				m.pos.stopsCounting()
				m.pos.at, m.pos.ahead, m.pos.on, m.pos.seen, m.pos.held, m.pos.heldMid = at, at-sure, where-sure, g.now(), standing || counting, counting
			})
			m.do(func() {
				if m.state = "paused"; !saysHeldJump(m.message) {
					m.message = ""
				}
			})
		} else if !paused && m.state == "paused" {
			m.tv.screen.play(30 * time.Second)
			m.do(func() {
				now := g.now()
				m.doubts()
				m.pos.seen, m.heard.wentOn = now, time.Time{}
				if m.pos.held && !m.pos.heldMid { // it goes on from where it was said to be, while the LG's clock stands:
					// as if the stand had begun so long before, so it ends standsFor after that
					m.pos.stand, m.pos.held = now.Add(-time.Duration((m.pos.at-m.on.offset)*float64(time.Second))), false
				} else if !m.pos.held && !m.heard.stuck { // it plays on from there at once, though for graceSeek what the TV says isn't believed (#645)
					m.pos.goesOn, m.pos.taken = now, taken{}
					m.pos.at, m.pos.ahead = max(m.pos.at, m.sure()), max(m.pos.ahead, 0) // (as for the queue's player: #666)
					if !m.cast() {
						tv := m.sure()
						if m.pos.pausing.said {
							tv, m.pos.on = m.pos.pausing.tv, 0
							m.pos.taken = resumedAt(tv, now)
						}
						at, behind := goesOnFrom(m.pos.at, tv, m.pos.pausing.said, m.lg())
						m.pos.at, m.pos.ahead = at, max(0, at-tv)
						if behind {
							m.ease(tv, at, now, true)
						}
					}
				}
				if m.heard.stuck {
					m.pos.flow.resumeUntil = now.Add(flowGap)
				}
				m.state, m.message = "playing", ""
			})
		}
	}
	m.do(func() { m.order.turn, m.order.jumping = turn, false })
	return nil
}

// jumped is for a TV that has taken a jump, as the queue's player's.
func (m *member) jumped(to float64) {
	g := m.g
	now := g.now()
	if m.pos.goesOn.IsZero() {
		m.pos.taken = taken{}
	}
	m.do(func() { m.on.keeps, m.pos.taken = 0, m.pos.taken.takes(to, m.sure(), max(m.where(), m.shown()), now) })
	m.moved(to)
	m.heard.clock.from = to - m.on.offset // the jump there isn't its clock moving
	// it plays on from there, though what the TV says isn't believed until its clock is seen
	// to run from there, or graceSeek is over (#645, #666)
	m.do(func() { m.pos.goesOn = now.Add(seekLag(m.lg())) })
	m.doubts()
}

// ---------- a TV's own app ----------

// ownApp is a TV's own YouTube app, which beam opens and steers. What it's doing isn't known.
type ownApp struct {
	name string
	beam func(ctx context.Context, name, stdin string, wait time.Duration, args ...string) bool
}

func (a ownApp) tell(word string) {
	a.beam(context.Background(), a.name, "", 20*time.Second, "tv", word)
}

func (a ownApp) load(handed) error               { return nil }
func (a ownApp) stop()                           { a.tell("stop") }
func (a ownApp) stopOurs()                       { a.stop() }
func (a ownApp) others() bool                    { return false }
func (a ownApp) pause()                          { a.tell("pause") }
func (a ownApp) play(time.Duration)              { a.tell("play") }
func (a ownApp) played() toPlay                  { return toPlay{} }
func (a ownApp) seek(float64) bool               { return false }
func (a ownApp) look() looked                    { return looked{state: "?"} }
func (a ownApp) place() (float64, bool, float64) { return 0, false, 0 }
func (a ownApp) answers(context.Context) bool    { return true }
func (a ownApp) close()                          {}
