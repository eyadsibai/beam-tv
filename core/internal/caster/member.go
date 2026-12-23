package caster

import (
	"context"
	"errors"
	"fmt"
	"math"
	"runtime/debug"
	"strings"
	"time"
)

// member is a TV in a broadcast, and the goroutine (run) that alone talks to it.
type member struct {
	g                     *broadcast
	name, kind, host, via string

	tv        tv
	base      string
	closeDoor func()
	own       *Sent // a conversion of its own, for one that came late
	pending   float64
	owes      bool // it's to be paused, or to go on, once it plays
	pauses    int  // the broadcast's, when it last looked
	deadline  time.Time
	clock     clockWatch // while starting
	stuck     bool       // its clock stands still as it plays: where it is goes by the time (where)
	graceEnd  time.Time
	loadGrace bool // graceEnd is a load's: its clock may be followed before it (#719)
	idles     int
	unknowns  int

	wake  chan struct{}
	known chan struct{} // closed once it has answered, or won't

	// under the broadcast's lock
	state, message string // connecting, starting, playing, paused; finished, stopped or error
	mode           string // direct, stream, app (a Cast device's YouTube app) or tvapp (a TV's own)
	at, length     float64
	offset         float64   // where in the video its conversion starts
	ahead          float64   // how much of at is only what status counted to, as it was paused: sure is without it (#645)
	on             float64   // how much further than sure it had played on to when beam paused it, for others to be taken to (#666)
	seen           time.Time // when it was at `at`
	stand          time.Time // when an LG's PLAYING after the load was believed, its clock at 0:00 since (standsFor); from a resume, as if then
	wentOn         time.Time // the look the TV's clock last moved at, whatever later looks said (zero: not seen to)
	midRun         time.Time // that look, as an LG says it's loading mid-play, its clock standing: seen is it too (#664)
	held           bool      // a TV clock behind at isn't where it is: paused in such a stand, or it came back behind midRun's count
	heldMid        bool      // held is from midRun's count, not a stand at 0:00: a resume holds on
	goesOn         time.Time // after a seek it took as it played, or a resume: when it counts on from, through graceSeek (#645)
	taken          taken     // the seek it's from, if it's from one
	eased          time.Time // when it counts on from at easePace, so the TV catches up (#666)
	easesTo        float64   // no further than here
	pausing        pausing   // how it comes to the TV's second, paused (#666)
	flow           flowClock // zero when position comes from the TV clock
	model          string
	ips            []string
	answered       bool
	handed         bool // it was given the video, or its YouTube app was: a stop goes to it
	following      bool
	jump           bool // to g.from
	jumping        bool // it's on its way there
	refusedJump    bool // the TV didn't take the last one
	turn           int
	left           bool
}

func (m *member) cast() bool  { return m.via == "chromecast" }
func (m *member) lg() bool    { return !m.cast() && m.kind == "lg" }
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
	return m.jump && m.g.ctx.Err() == nil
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
	m.do(func() { m.following = true })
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
			if m.mode != "tvapp" {
				m.look()
			}
		}
	}
}

// giveUp stops the TV after a fault, which may well happen again.
func (m *member) giveUp() {
	defer func() { recover() }()
	if m.handed && !ended(m.state) {
		m.tv.screen.stop()
	}
}

// leave is its end: the TV is stopped when the broadcast was (one that finished, failed or was
// stopped from its remote may be doing something else by now).
func (m *member) leave() {
	if m.handed && !ended(m.state) {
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
		if m.left = true; !ended(m.state) {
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
		if m.model, m.answered = model, answered; answered {
			m.ips = ips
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
	g := m.g
	if g.video != "" && !m.cast() && (m.kind == "lg" || m.kind == "samsung") {
		m.note("Opening YouTube…")
		if err := m.hold(); err != nil {
			return err
		}
		m.tv.screen = g.finder.turns.screen(m.host, ownApp{name: m.name, beam: g.finder.beam})
		m.tv.screen.load(handed{})
		m.do(func() { m.handed, m.mode = true, "tvapp" })
		took := g.finder.beam(g.ctx, m.name, g.item.Src+"\n", 90*time.Second, "tv", "youtube", "--stdin")
		if g.ctx.Err() != nil {
			return g.ctx.Err()
		}
		if took {
			m.owes = true
			m.set("playing", "In its YouTube app")
			return nil
		}
		g.log("INFO", "broadcast: "+m.name+": its YouTube app didn't take the video; casting it instead")
		m.tv.screen = nil
		m.do(func() { m.handed, m.mode = false, "" })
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
			m.handed, m.mode, m.jump, m.pending = true, "app", false, g.from
			m.at, m.seen = g.from, g.now()
		})
		if err = t.screen.load(handed{app: g.video, until: g.ctx}); g.ctx.Err() != nil {
			return g.ctx.Err()
		}
		if err == nil {
			m.starting()
			return nil
		}
		m.do(func() { m.handed, m.mode = false, "" })
	}
	if _, err := g.ready(m.cast(), m.note); err != nil {
		return err
	}
	if m.base, m.closeDoor, err = g.server.Open(t.facing, t.addresses); err != nil {
		return err
	}
	if err := m.hold(); err != nil {
		return err
	}
	return m.load(true)
}

// doubts has what the TV says of its place not believed for graceSeek, after a seek, a pause or a resume.
func (m *member) doubts() { m.graceEnd, m.loadGrace = m.g.now().Add(graceSeek), false }

func (m *member) starting() {
	m.idles, m.unknowns = 0, 0
	m.deadline, m.graceEnd, m.clock, m.stuck = m.g.now().Add(startWait), m.g.now().Add(graceLoad), clockWatch{}, false
	m.loadGrace = true
	m.do(func() {
		m.flow, m.stand, m.held = flowClock{}, time.Time{}, false
		m.midRun, m.wentOn, m.goesOn = time.Time{}, time.Time{}, time.Time{}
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
		m.own, m.jump = nil, false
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
		m.handed, m.at, m.ahead, m.on, m.seen, m.length = true, at, 0, 0, g.now(), v.length
		m.eased = time.Time{}
		m.mode, m.offset, m.pending = "direct", 0, at
		h = handed{title: g.title, seekable: true, until: g.ctx}
		if v.convert != nil {
			m.mode, m.offset, m.pending = "stream", at, 0
			h.url, h.mime, h.seekable, h.live = m.base+sent.StreamPath(int(at), 0), v.convert.mime(), false, v.convert.Live
		} else {
			h.url, h.mime = m.base+sent.FilePath(), MIME(v.file)
		}
		if v.subs != "" {
			ext := "srt"
			if m.cast() {
				ext = "vtt"
			}
			h.subs = m.base + sent.SubsPath(ext, m.offset)
		}
		if m.cast() { // it can start further in by itself
			h.start, m.pending = m.pending, 0
		}
	})
	if old != nil {
		old.Back()
	}
	if late != "" {
		g.log("INFO", late)
	}
	if err := m.tv.screen.load(h); err != nil {
		if m.jumps() { // what it was handed is gone already
			return m.load(false)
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
	jump, pauses := m.jump, g.pauses
	m.jump, m.jumping = false, jump
	g.mu.Unlock()
	if pauses != m.pauses { // a jump leaves one that was paused from its own remote as it is
		m.owes, m.pauses = true, pauses
	}
	switch {
	case !jump || m.mode == "tvapp":
	case m.mode == "stream": // the conversion that starts there
		if err := m.load(false); err != nil {
			return err
		}
	case m.state == "starting" && m.cast() && m.mode == "direct": // it was told where to start
		if err := m.load(false); err != nil {
			return err
		}
	case m.state == "starting": // once it plays: before that a TV takes no seek
		m.pending = to
		m.moved(to)
	default:
		if m.tv.screen.seek(to) {
			m.jumped(to)
		} else { // it goes on as it was, and what the TV says is believed (#782)
			m.do(func() { m.refusedJump = true })
		}
	}
	if m.owes && m.going() {
		m.owes = false
		if paused && m.state == "playing" {
			settled := g.now().After(m.graceEnd)
			m.tv.screen.pause()
			m.doubts()
			m.clock.sameSince = time.Time{}
			m.do(func() {
				standing, counting := !m.stand.IsZero(), !m.midRun.IsZero() || m.held // (it holds where the count came to)
				heard := settled && m.goesOn.IsZero()
				if !m.goesOn.IsZero() { // as for the queue's player
					heard = m.pausing.early
				}
				m.pausing = pausing{open: true, early: heard && !standing && !counting && !m.stuck}
				at, sure, where := m.shown(), m.sure(), m.where()
				if !standing && !counting && m.goesOn.IsZero() && m.eased.IsZero() { // it stays there; the TV has said only its last second (#666)
					at = where
				}
				m.at, m.ahead, m.on, m.seen, m.held, m.heldMid = at, at-sure, where-sure, g.now(), standing || counting, counting
				m.stand, m.midRun, m.goesOn, m.eased = time.Time{}, time.Time{}, time.Time{}, time.Time{}
			})
			m.set("paused", "")
		} else if !paused && m.state == "paused" {
			m.tv.screen.play(30 * time.Second)
			m.clock.sameSince = time.Time{}
			m.do(func() {
				now := g.now()
				m.doubts()
				m.seen, m.wentOn = now, time.Time{}
				if m.held && !m.heldMid { // it goes on from where it was said to be, while the LG's clock stands:
					// as if the stand had begun so long before, so it ends standsFor after that
					m.stand, m.held = now.Add(-time.Duration((m.at-m.offset)*float64(time.Second))), false
				} else if !m.held && !m.stuck { // it plays on from there at once, though for graceSeek what the TV says isn't believed (#645)
					m.goesOn, m.taken = now, taken{}
					m.at, m.ahead = max(m.at, m.sure()), max(m.ahead, 0) // (as for the queue's player: #666)
					if !m.cast() {
						tv := m.sure()
						if m.pausing.said {
							tv, m.on = m.pausing.tv, 0
							m.taken = resumedAt(tv, now)
						}
						at, behind := goesOnFrom(m.at, tv, m.pausing.said, m.lg())
						m.at, m.ahead = at, max(0, at-tv)
						if behind {
							m.ease(tv, at, now, true)
						}
					}
				}
				if m.stuck {
					m.flow.resumeUntil = now.Add(flowGap)
				}
				m.state, m.message = "playing", ""
			})
		}
	}
	m.do(func() { m.turn, m.jumping = turn, false })
	return nil
}

// jumped is for a TV that has taken a jump, as the queue's player's.
func (m *member) jumped(to float64) {
	g := m.g
	now := g.now()
	if m.goesOn.IsZero() {
		m.taken = taken{}
	}
	m.do(func() { m.taken = m.taken.takes(to, m.sure(), max(m.where(), m.shown()), now) })
	m.moved(to)
	m.clock.from = to - m.offset // the jump there isn't its clock moving
	// it plays on from there, though what the TV says isn't believed until its clock is seen
	// to run from there, or graceSeek is over (#645, #666)
	m.do(func() { m.goesOn = now.Add(seekLag(m.lg())) })
	m.doubts()
	m.clock.sameSince = time.Time{}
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
func (a ownApp) pause()                          { a.tell("pause") }
func (a ownApp) play(time.Duration)              { a.tell("play") }
func (a ownApp) seek(float64) bool               { return false }
func (a ownApp) look() looked                    { return looked{state: "?"} }
func (a ownApp) place() (float64, bool, float64) { return 0, false, 0 }
func (a ownApp) answers(context.Context) bool    { return true }
func (a ownApp) close()                          {}
