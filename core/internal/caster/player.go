package caster

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/dlna"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
)

// queuePlayer plays a queue of videos on one TV at a time.
//
// Its methods, and what it posts, run one at a time on the service's goroutine, which alone
// touches its fields. A video is got ready on a goroutine of its own (attempt), as that can take
// a minute: a TV to wake, a link to look up. What an attempt finds counts only while it's still
// the newest one.
type queuePlayer struct {
	post      func(what string, do func())
	log       func(level, line string)
	crash     func(what string, why any, stack []byte)
	server    *Server
	finder    *finder
	prep      *preparer
	positions *Positions
	library   Library
	queueFile string
	pace      pace
	now       func() time.Time
	nap       func(time.Duration)

	items   []item
	index   int // -1 for none
	state   string
	message string
	tv      tv

	group   *broadcast     // one video on several TVs, instead of the queue; nil for none
	attempt *attempt       // the newest; its video is what the TV has, once it's been sent
	getting sync.WaitGroup // the attempts still at work

	at, length float64 // seconds; length is 0 when unknown
	ahead      float64 // how much of at is only what status counted to, as it was paused: sure is without it (#645)
	mode       string  // direct, stream, or app
	offset     float64 // where in the video a conversion starts
	resumed    int
	pending    float64 // where to jump once it plays, when
	jumps      bool    // it's to
	owes       bool    // a pause came before it plays: to be made once it does (#684)
	subs       bool    // it has subtitles
	waits      bool    // paused before it was got ready: the TV has nothing of it (wait)

	seen            bool // it has played
	idles, unknowns int  // looks in a row that found the TV stopped, or got no answer
	graceEnd        time.Time
	loadGrace       bool // a newly loaded video can prove its position during this grace
	deadline        time.Time
	clock           clockWatch // while starting
	stuck           bool       // its TV's clock stands still as it plays, so at is the stream's own (tick)
	flow            flowClock  // how far the stream can support the local estimate
	ticked          time.Time  // when at was last moved on, for that
	runsFrom        time.Time  // when at was where the TV was, its clock running on (zero: not seen to)
	stand           time.Time  // when an LG's PLAYING after the load was believed, its clock at 0:00 since (standsFor)
	wentOn          time.Time  // the look the TV's clock last moved at, whatever later looks said (zero: not seen to)
	midRun          time.Time  // that look, as an LG says it's loading mid-play, its clock standing: runsFrom is it too (#664)
	held            bool       // a TV clock behind at isn't where it is: paused in such a stand, or it came back behind midRun's count
	heldMid         bool       // held is from midRun's count, not a stand at 0:00: a resume holds on
	goesOn          time.Time  // after a seek a playing TV took, or a resume: when status counts on from, through graceSeek (#645)
	taken           taken      // the seek it's from, if it's from one
	eases           bool       // status counts at easePace, so the TV catches up (#666)
	easesTo         float64    // no further than here
	pausing         pausing
	saved           time.Time
	saveFailed      bool
}

// attempt is one try at playing a video, from getting it ready to the end of it on the TV.
type attempt struct {
	ctx       context.Context
	cancel    context.CancelFunc
	from      int // where it starts; -1 for where it was stopped
	video     *prepared
	sent      *Sent
	base      string
	closeDoor func()
}

const (
	graceLoad, graceSeek = 8 * time.Second, 4 * time.Second // a TV still says what it did before
	startWait, jumpWait  = 60 * time.Second, 45 * time.Second
	looksLost            = 30 // looks with no answer before the TV counts as lost
	looksIdle            = 3  // and looks that find it stopped, before it is
	saveEvery            = 10 * time.Second
)

// NewPlayer is the player for Main: library is Beam's media libraries, nil for none.
func NewPlayer(library Library) func(s *Service, stateDir string) player {
	return func(s *Service, stateDir string) player {
		positions := &Positions{Path: filepath.Join(stateDir, "positions.json")}
		// With DLNA_PORT=0 the server takes a port as it opens; the rest ask it which
		server := &Server{Port: s.port, Log: s.log.line, Debug: os.Getenv("CAST_DEBUG") == "1"}
		return newPlayer(&queuePlayer{
			post: s.Post, log: s.log.line, crash: s.log.crash, positions: positions, library: library,
			server: server,
			finder: newFinder(server.port, s.log.line, server.Debug),
			prep: &preparer{library: library, positions: positions, runtime: s.dir, port: server.port, kind: kindOf, visit: visit, resolve: ResolveLink,
				encoders: &Encoders{Log: func(line string) { s.log.line("INFO", line) }}},
			queueFile: filepath.Join(stateDir, "queue.json"), now: time.Now, nap: time.Sleep,
			pace: pace{look: time.Second, command: 15 * time.Second, models: time.Minute},
		})
	}
}

func newPlayer(p *queuePlayer) *queuePlayer {
	p.state, p.tv.via, p.index = "idle", "dlna", -1
	p.cleanUp() // what a service that was killed left
	p.loadQueue()
	return p
}

// ---------- what clients see ----------

func (p *queuePlayer) current() *item {
	if p.index < 0 || p.index >= len(p.items) {
		return nil
	}
	return &p.items[p.index]
}

func (p *queuePlayer) Status() status {
	if p.group != nil {
		return p.group.status()
	}
	cur := item{}
	if c := p.current(); c != nil {
		cur = *c
	}
	queue := []any{}
	for _, i := range p.items {
		queue = append(queue, py.NewObject().Set("title", i.Title).Set("src", i.Src).Set("kind", i.Kind).Set("duration", i.Duration))
	}
	position := p.at
	if p.state == "playing" && (!p.stand.IsZero() || !p.midRun.IsZero() || !p.goesOn.IsZero()) {
		position = p.where() // watchers are told it as status counts on, a look at a time (#636, #664, #645)
	}
	st := status{Host: p.tv.host, TV: p.tv.name, Via: p.tv.via, State: py.NewObject().
		Set("state", p.state).Set("message", p.message).Set("index", p.index).
		Set("title", cur.Title).Set("src", cur.Src).Set("kind", cur.Kind).
		Set("position", int(position)).Set("duration", int(p.length)).
		Set("mode", p.mode).Set("subtitles", p.subs).Set("resumed_from", p.resumed).
		Set("via", p.tv.via).Set("queue", queue)}
	if p.state == "playing" && !p.runsFrom.IsZero() {
		st.at, st.runs, st.length, st.upTo, st.pace = p.at, p.runsFrom, p.length, p.runsUpTo(), p.runsAt()
	}
	return st
}

// set goes to another state. beam's log has it with the video's kind and its place in the
// queue, never its file, link or title.
func (p *queuePlayer) set(state, message string) {
	if state != p.state {
		rimokonlog.LogSafe("cast", "INFO", state+p.place(), "")
		p.runsFrom, p.stand, p.held = time.Time{}, time.Time{}, false
		p.midRun, p.wentOn, p.goesOn = time.Time{}, time.Time{}, time.Time{}
		p.pausing = pausing{}
	}
	p.state, p.message, p.waits = state, message, false
}

func (p *queuePlayer) place() string {
	if c := p.current(); c != nil {
		return fmt.Sprintf(" (%s, %d of %d)", c.Kind, p.index+1, len(p.items))
	}
	return ""
}

// fail ends this attempt with an error to show. An *Error's message may name the video: the log
// gets its other one.
func (p *queuePlayer) fail(err error) {
	p.halt()
	var named *Error
	if errors.As(err, &named) {
		p.state, p.message = "error", named.Message
		if named.LogMessage != "" {
			rimokonlog.LogSafe("cast", "WARN", "error"+p.place()+": "+named.LogMessage, "")
			return
		}
	} else {
		p.state, p.message = "error", withoutLinks(err.Error()) // it may quote one
	}
	rimokonlog.LogSafe("cast", "WARN", "error"+p.place(), p.message)
}

// ---------- commands ----------

func resting(state string) bool { return !active(state) }

// argument is a command's nth, as text.
func argument(args []any, n int) (string, error) {
	if n >= len(args) {
		return "", refusal("something is missing from that command; see: cast --help")
	}
	if s, ok := args[n].(string); ok {
		return s, nil
	}
	return py.Str(args[n]), nil
}

func (p *queuePlayer) Do(cmd string, args []any, opts *py.Object) error {
	if opts == nil {
		opts = py.NewObject()
	}
	if done, err := p.steer(cmd, args, opts); done {
		return err
	}
	// What starts something playing goes to the TV its command means. Stepping through a queue
	// that's already going (next from the bar or the media keys, which mean the current TV)
	// stays on the queue's own
	var to *py.Object
	if cmd == "play" || cmd == "add" || resting(p.state) {
		to = opts
	}
	switch cmd {
	case "play", "add":
		return p.add(cmd == "play", args, opts)
	case "pause":
		if len(p.items) == 0 {
			return refusal("nothing is playing")
		}
		switch p.state {
		case "playing":
			p.pause()
		case "preparing", "starting": // once it plays: before that a TV takes no pause (#684)
			p.owes = true
		}
	case "resume":
		p.owes = false
		switch {
		case p.waits:
			p.start(p.index, false, nil)
		case p.state == "paused":
			p.tick()
			p.tv.screen.play(30 * time.Second)
			held, pausing := p.held, p.pausing
			p.set("playing", "")
			p.pausing = pausing // for a pause soon after
			now := p.now()
			switch {
			case held && p.heldMid: // it holds there until the TV's clock comes on to it
				p.held = true
			case held: // it goes on from where status said, while the LG's clock stands still
				p.stand = now.Add(-time.Duration((p.at - p.offset) * float64(time.Second)))
				p.goesTo(p.offset)
				p.runsFrom = p.stand
			case !p.stuck: // it plays on from there at once, though for graceSeek what the TV says isn't believed (#645)
				p.at, p.ahead = max(p.at, p.sure()), max(p.ahead, 0) // (it may be paused a second further on than status: #666)
				p.goesOn, p.runsFrom, p.taken = now, now, taken{}
				if p.tv.cast() {
					break
				}
				tv := p.sure()
				if p.pausing.said { // then it's believed as soon as its clock runs on from there
					tv = p.pausing.tv
					p.taken = resumedAt(tv, now)
				}
				at, behind := goesOnFrom(p.at, tv, p.pausing.said, p.tv.lg)
				p.at, p.ahead = at, max(0, at-tv)
				if behind {
					p.ease(tv, at, now, true)
				}
			}
			p.graceEnd = now.Add(graceSeek)
			p.loadGrace, p.clock.sameSince = false, time.Time{}
			if p.stuck {
				p.ticked = now
				p.flow.resumeUntil = now.Add(flowGap)
			}
		case resting(p.state) && len(p.items) > 0:
			p.start(max(0, p.index), false, to)
		}
	case "toggle":
		if p.state == "playing" || (p.state == "preparing" || p.state == "starting") && !p.owes {
			return p.Do("pause", nil, opts)
		}
		return p.Do("resume", nil, opts)
	case "seek":
		where, err := argument(args, 0)
		if err != nil {
			return err
		}
		if len(p.items) == 0 {
			return refusal("nothing is playing")
		}
		return p.seek(where)
	case "next":
		if len(p.items) == 0 {
			return refusal("nothing is playing")
		}
		if p.index+1 < len(p.items) {
			p.savePosition()
			p.start(p.index+1, false, to)
		}
	case "prev":
		if (p.state == "playing" || p.state == "paused") && p.where() > 10 {
			return p.seek("0")
		}
		if p.index > 0 {
			p.savePosition()
			p.start(p.index-1, false, to)
		}
	case "jump":
		n, ok, err := p.numbered(args, 0)
		if err != nil {
			return err
		}
		if ok {
			p.savePosition()
			p.start(n, false, to)
		}
	case "restart":
		if c := p.current(); c != nil {
			p.kept(p.positions.Forget(c.Src))
			p.start(p.index, true, to)
		}
	case "remove":
		n, ok, err := p.numbered(args, 0)
		if err != nil || !ok {
			return err
		}
		p.remove(n)
	case "move":
		from, ok, err := p.numbered(args, 0)
		if err != nil {
			return err
		}
		at, there, err := p.numbered(args, 1)
		if err != nil || !ok || !there {
			return err
		}
		p.move(from, at)
	case "clear":
		p.savePosition()
		p.halt()
		p.items, p.index = nil, -1
		p.forget()
		p.set("idle", "")
		p.saveQueue()
	case "stop":
		p.savePosition()
		p.halt()
		if len(p.items) > 0 {
			p.set("stopped", "")
		} else {
			p.set("idle", "")
		}
	default:
		return refusal("unknown command " + py.Repr(cmd))
	}
	return nil
}

// pause has the TV pause what it plays.
func (p *queuePlayer) pause() {
	p.tick()
	standing, counting := !p.stand.IsZero(), p.counting()
	heard := p.now().After(p.graceEnd) && p.goesOn.IsZero()
	if !p.goesOn.IsZero() { // resumed, and paused again: it may still mean the pause before, but it has been there
		heard = p.pausing.early
	}
	p.tv.screen.pause()
	p.stops() // where status says (#636, #664, #645, #666)
	p.set("paused", "")
	p.pausing = pausing{open: true, early: heard && !standing && !counting && !p.stuck}
	p.held, p.heldMid = standing || counting, counting
	p.graceEnd = p.now().Add(graceSeek)
	p.loadGrace, p.clock.sameSince = false, time.Time{}
}

var relativeRe = regexp.MustCompile(`^[+-][0-9]{1,9}$`)

// forward is whether a seek is by so much forward.
func forward(where string) bool { return relativeRe.MatchString(where) && where[0] == '+' }

// noJump is what a TV did, when it refused one.
const noJump = " didn't take the jump"

func (p *queuePlayer) seek(where string) error {
	if p.state != "playing" && p.state != "paused" && p.state != "starting" {
		return nil
	}
	if p.waits {
		return refusal("that video is waiting to start; resume it first")
	}
	to := p.where()
	if relativeRe.MatchString(where) {
		by, _ := strconv.Atoi(where)
		to += float64(by)
	} else {
		t, ok := dlna.Seconds(where)
		if !ok {
			return refusal("can't read " + py.Repr(where) + " as a time")
		}
		to = float64(t)
	}
	if p.length > 0 {
		to = min(to, p.length-3)
	}
	to = max(0, to)
	switch {
	case p.mode == "stream": // a conversion starts over, from there
		if p.attempt.video.live() { // where the stream is now, which is its start for the TV
			to = 0
		}
		p.goesTo(math.Floor(to)) // where its address has it start, and its subtitles
		p.give(p.attempt)
		p.offset = p.at
		if p.load() {
			p.idles, p.unknowns = 0, 0
			p.set("starting", "Jumping…")
			p.deadline, p.clock, p.stuck = p.now().Add(jumpWait), clockWatch{}, false
		}
	case p.state == "starting": // once it plays: before that a TV takes no seek
		p.at = to
		p.pending, p.jumps = p.at, true
	default: // where it is, until the TV has taken the jump
		if !p.tv.screen.seek(to) { // it goes on as it was, and what the TV says is believed (#782)
			return refusal("the TV" + noJump)
		}
		p.jumped(to)
		p.taken.onward = forward(where)
	}
	return nil
}

// jumped is for a playing or paused TV that has taken a jump.
func (p *queuePlayer) jumped(to float64) {
	now := p.now()
	if p.goesOn.IsZero() {
		p.taken = taken{}
	}
	p.taken = p.taken.takes(to, p.sure(), p.where(), now)
	p.goesTo(to)
	p.runsFrom, p.stand, p.held = time.Time{}, time.Time{}, false
	p.midRun, p.wentOn = time.Time{}, time.Time{}
	p.pausing = pausing{open: true}
	p.clock.from = to - p.offset // the jump there isn't its clock moving
	// it plays on from there, though what the TV says isn't believed until its clock is seen
	// to run from there, or graceSeek is over (#645, #666)
	p.goesOn = now.Add(seekLag(p.tv.lg))
	p.runsFrom = p.goesOn
	p.graceEnd = p.now().Add(graceSeek)
	p.loadGrace, p.clock.sameSince = false, time.Time{}
}

// ---------- the end ----------

func (p *queuePlayer) End() {
	p.endBroadcast(min(endWait, p.pace.command))
	p.savePosition()
	p.halt()
	// ffmpeg and yt-dlp are ended with their attempt; a service that went first would leave them
	done := make(chan struct{})
	go func() {
		p.getting.Wait()
		for converting.Load() > 0 {
			time.Sleep(5 * time.Millisecond)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
	}
	if p.tv.screen != nil {
		p.tv.screen.close()
	}
	p.cleanUp()
}

// cleanUp removes the folders of videos got ready.
func (p *queuePlayer) cleanUp() {
	files, _ := os.ReadDir(p.prep.runtime)
	for _, f := range files {
		if strings.HasPrefix(f.Name(), "item") {
			os.RemoveAll(filepath.Join(p.prep.runtime, f.Name()))
		}
	}
}
