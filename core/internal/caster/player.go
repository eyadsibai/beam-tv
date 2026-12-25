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

	"github.com/eyadsibai/rimokon/core/internal/caster/recent"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/dlna"
	"github.com/eyadsibai/rimokon/core/internal/shared/places"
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

	history *recent.Session
	items   []item
	index   int // -1 for none
	state   string
	message string
	note    string // for whoever gave the command (Note)
	tv      tv     // with a name and no address, one that a queue from its file waits for: ready looks that up

	group   *broadcast     // one video on several TVs, instead of the queue; nil for none
	attempt *attempt       // the newest; its video is what the TV has, once it's been sent
	getting sync.WaitGroup // the attempts still at work

	on          queueOn
	asked       queueAsked
	heard       heard
	pos         queuePosition
	interrupted bool         // restarted after a move: keep warning until another confirmed play
	unconfirmed *queuePlayer // second load after an uncertain stop
	keepRelays  []string     // links of the other load during a handoff
	saves       queueSaves
}

// queueOn is how the TV has the video that's on. A video that's got ready starts it over (forget).
type queueOn struct {
	mode    string       // direct, stream, or app
	offset  float64      // where in the video a conversion starts
	length  float64      // seconds; 0 when unknown
	resumed int          // where it was started from, seconds
	keeps   int          // where it was to be, but the TV didn't take it there: that stays saved until it has come so far (#782)
	subs    bool         // it has subtitles
	of      places.Media // which video it is
	notice  string       // why its place wasn't gone on from, until the next command
	played  bool         // it has played
}

// queueAsked is what commands asked for that the TV hasn't done yet.
type queueAsked struct {
	pending float64 // where to jump once it plays, when
	jumps   bool    // it's to; until another video is got ready (forget)
	owes    bool    // a pause came before it plays: to be made once it does (#684), unless it's started again or resumed
	paused  bool    // a pause was made here, and holds: not one that only the TV said, by itself or from its own remote (#787)
	waits   bool    // paused before it was got ready: the TV has nothing of it (wait), until another state (set)
}

// queueSaves is of the queue and of where videos were stopped, whichever video is on.
type queueSaves struct {
	last   time.Time
	failed bool // so that's logged once
	behind bool // the queue's file hasn't the latest of it: that couldn't be written
}

// attempt is one try at playing a video, from getting it ready to the end of it on the TV.
type attempt struct {
	fileAtLoad os.FileInfo // pin the file version, not just a reusable pathname
	uri        string      // exact receiver identity, including the private load token
	ctx        context.Context
	cancel     context.CancelFunc
	from       int // where it starts; -1 for where it was stopped
	video      *prepared
	sent       *Sent
	base       string
	closeDoor  func()
	again      bool // the TV didn't take it, has nothing of it, and gets it once more soon
	unasked    bool // the queue goes on to it by itself: it doesn't replace another sender's video (#823)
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
			prep: &preparer{library: library, positions: positions, runtime: s.dir, port: server.port, kind: kindOf, visit: visit, resolve: ResolveLink, sound: ResolveSound,
				encoders: &Encoders{Log: func(line string) { s.log.line("INFO", line) }}},
			queueFile: queueIn(stateDir), now: time.Now, nap: time.Sleep,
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
	position := p.pos.at
	if p.state == "playing" && (!p.pos.stand.IsZero() || !p.pos.midRun.IsZero() || !p.pos.goesOn.IsZero()) {
		position = p.where() // watchers are told it as status counts on, a look at a time (#636, #664, #645)
	}
	st := status{attempt: p.attempt, Host: p.tv.host, TV: p.tv.name, Via: p.tv.via, waits: p.asked.waits && !p.saves.behind, State: py.NewObject().
		Set("state", p.state).Set("message", p.message).Set("waiting", p.asked.waits).Set("index", p.index).
		Set("title", cur.Title).Set("src", cur.Src).Set("kind", cur.Kind).
		Set("position", int(position)).Set("duration", int(p.on.length)).
		Set("mode", p.on.mode).Set("subtitles", p.on.subs).Set("resumed_from", p.on.resumed).
		Set("via", p.tv.via).Set("queue", queue)}
	if p.tv.name != "" && cur.Src != "" { // which TV has it: a remote can be for another
		st.State.Set("tv", p.tv.name)
	}
	if p.attempt != nil && p.attempt.video.live() {
		st.State.Set("live", true)
	}
	if p.on.subs || cur.delay != 0 {
		var loaded subtitleOffset
		if p.attempt != nil && p.attempt.sent != nil {
			loaded = p.attempt.sent.delay
		}
		st.State.Set("subtitle_offset_ms", py.Number(strconv.FormatInt(int64(cur.delay), 10))).Set("subtitle_offset_pending", cur.delay != loaded)
	}
	if p.state == "playing" && !p.pos.runsFrom.IsZero() {
		st.at, st.runs, st.length, st.upTo, st.pace = p.pos.at, p.pos.runsFrom, p.on.length, p.runsUpTo(), p.runsAt()
	}
	return st
}

// set goes to another state. beam's log has it with the video's kind and its place in the
// queue, never its file, link or title.
func (p *queuePlayer) set(state, message string) {
	if state != p.state {
		rimokonlog.LogSafe("cast", "INFO", state+p.place(), "")
		p.pos.stopsCounting()
		p.heard.wentOn = time.Time{}
	}
	p.state, p.message, p.asked.paused, p.asked.waits = state, message, false, false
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
	p.letGo()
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
	if p.unconfirmed != nil && cmd != "stop" {
		return refusal("check both TVs; use rimokon cast stop before resuming")
	}
	if opts == nil {
		opts = py.NewObject()
	}
	if saysHeldJump(p.message) {
		p.message = ""
		p.on.notice = ""
	}
	if done, err := p.steer(cmd, args, opts); done {
		return err
	}
	// What starts something playing goes to the TV its command means. Stepping through a queue
	// that's already going (next from the bar or the media keys, which mean the current TV)
	// stays on the queue's own
	var to *py.Object
	if cmd == "play" || cmd == "add" || resting(p.state) || p.tvGone() {
		to = opts
	}
	switch cmd {
	case "sub-offset":
		it := p.current()
		if it == nil || !p.on.subs || p.attempt == nil || p.attempt.sent == nil {
			return refusal("the current video has no subtitles to adjust")
		}
		if len(args) != 1 {
			return refusal("use cast sub-offset with signed seconds or reset")
		}
		word, err := argument(args, 0)
		if err != nil {
			return err
		}
		delay, err := it.delay.adjusted(word)
		if err != nil {
			return refusal(err.Error())
		}
		it.delay = delay
		p.saveQueue()
		return nil
	case "play", "add":
		return p.add(cmd == "play", args, opts)
	case "pause":
		if len(p.items) == 0 {
			return refusal("nothing is playing")
		}
		switch p.state {
		case "playing":
			p.pause()
		case "paused": // perhaps only the TV said so
			p.asked.paused = true
		case "preparing", "starting": // once it plays: before that a TV takes no pause (#684)
			p.asked.owes = true
		}
	case "resume":
		p.asked.owes = false
		switch {
		case p.asked.waits:
			p.start(p.index, false, to)
		case p.state == "paused":
			p.tick()
			p.tv.screen.play(30 * time.Second)
			held, pausing := p.pos.held, p.pos.pausing
			p.set("playing", "")
			p.pos.pausing = pausing // for a pause soon after
			now := p.now()
			switch {
			case held && p.pos.heldMid: // it holds there until the TV's clock comes on to it
				p.pos.held = true
			case held: // it goes on from where status said, while the LG's clock stands still
				p.pos.stand = now.Add(-time.Duration((p.pos.at - p.on.offset) * float64(time.Second)))
				p.pos.goesTo(p.on.offset)
				p.pos.runsFrom = p.pos.stand
			case !p.heard.stuck: // it plays on from there at once, though for graceSeek what the TV says isn't believed (#645)
				p.pos.at, p.pos.ahead = max(p.pos.at, p.sure()), max(p.pos.ahead, 0) // (it may be paused a second further on than status: #666)
				p.pos.goesOn, p.pos.runsFrom, p.pos.taken = now, now, taken{}
				if p.tv.cast() {
					break
				}
				tv := p.sure()
				if p.pos.pausing.said { // then it's believed as soon as its clock runs on from there
					tv = p.pos.pausing.tv
					p.pos.taken = resumedAt(tv, now)
				}
				at, behind := goesOnFrom(p.pos.at, tv, p.pos.pausing.said, p.tv.lg)
				p.pos.at, p.pos.ahead = at, max(0, at-tv)
				if behind {
					p.ease(tv, at, now, true)
				}
			}
			p.heard.doubts(now.Add(graceSeek))
			if p.heard.stuck {
				p.pos.ticked = now
				p.pos.flow.resumeUntil = now.Add(flowGap)
			}
		case resting(p.state) && len(p.items) > 0:
			p.start(max(0, p.index), false, to)
		}
	case "toggle":
		if p.state == "playing" || (p.state == "preparing" || p.state == "starting") && !p.asked.owes {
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
		if (p.state == "playing" || p.state == "paused") && p.where() > 10 && !(p.attempt != nil && p.attempt.video.onlyNow()) {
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
		waited := p.asked.waits
		p.savePosition()
		p.halt()
		if len(p.items) > 0 {
			p.set("stopped", "")
		} else {
			p.set("idle", "")
		}
		if waited { // its file says so
			p.saveQueue()
		}
	default:
		return refusal("unknown command " + py.Repr(cmd))
	}
	return nil
}

// pause has the TV pause what it plays.
func (p *queuePlayer) pause() {
	p.tick()
	standing, counting := !p.pos.stand.IsZero(), p.counting()
	heard := p.now().After(p.heard.graceEnd) && p.pos.goesOn.IsZero()
	if !p.pos.goesOn.IsZero() { // resumed, and paused again: it may still mean the pause before, but it has been there
		heard = p.pos.pausing.early
	}
	p.tv.screen.pause()
	p.stops() // where status says (#636, #664, #645, #666)
	p.set("paused", p.message)
	p.asked.paused = true
	p.pos.pausing = pausing{open: true, early: heard && !standing && !counting && !p.heard.stuck}
	p.pos.held, p.pos.heldMid = standing || counting, counting
	p.heard.doubts(p.now().Add(graceSeek))
}

var relativeRe = regexp.MustCompile(`^[+-][0-9]{1,9}$`)

// forward is whether a seek is by so much forward.
func forward(where string) bool { return relativeRe.MatchString(where) && where[0] == '+' }

// noJump is what a TV did, when it refused one.
const noJump = " didn't take the jump"

// heldJump begins what status says of a jump that waited until the video plays, or of the place to resume
// from, when the TV refused it then. It's said until the next command, or the end of the video (#782).
const heldJump = "The TV" + noJump + " to "

// lostPlace begins what it says, for as long, of a place that a file isn't gone on from.
const lostPlace = "The file isn't the one that was stopped at "

func saysHeldJump(message string) bool {
	return strings.HasPrefix(message, heldJump) || strings.HasPrefix(message, lostPlace)
}

func (p *queuePlayer) seek(where string) error {
	if p.state == "idle" { // a queue from its file, say: no service has played it
		return refusal("nothing is playing")
	}
	if p.state != "playing" && p.state != "paused" && p.state != "starting" {
		return nil
	}
	if p.asked.waits {
		return refusal("that video is waiting to start; resume it first")
	}
	if p.attempt != nil && p.attempt.video.onlyNow() {
		return refusal(noJumpLive)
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
	if p.on.length > 0 {
		to = min(to, p.on.length-3)
	}
	to = max(0, to)
	switch {
	case p.on.mode == "stream": // a conversion starts over, from there
		if p.attempt.video.live() { // where the stream is now, which is its start for the TV
			to = 0
		}
		p.pos.goesTo(math.Floor(to)) // where its address has it start, and its subtitles
		p.give(p.attempt)
		p.on.offset = p.pos.at
		if p.attempt.again { // it starts from there then
			return nil
		}
		if p.load() {
			p.heard.idles, p.heard.unknowns = 0, 0
			p.set("starting", "Jumping…")
			p.heard.starts(p.now().Add(jumpWait))
		}
	case p.state == "starting": // once it plays: before that a TV takes no seek
		p.pos.at = to
		p.asked.pending, p.asked.jumps = p.pos.at, true
	default: // where it is, until the TV has taken the jump
		if !p.tv.screen.seek(to) { // it goes on as it was, and what the TV says is believed (#782)
			return refusal("the TV" + noJump)
		}
		p.jumped(to)
		p.pos.taken.onward = forward(where)
	}
	return nil
}

// jumped is for a playing or paused TV that has taken a jump.
func (p *queuePlayer) jumped(to float64) {
	now := p.now()
	p.on.keeps = 0
	if p.pos.goesOn.IsZero() {
		p.pos.taken = taken{}
	}
	p.pos.taken = p.pos.taken.takes(to, p.sure(), p.where(), now)
	p.pos.goesTo(to)
	p.pos.stopsCounting()
	p.pos.pausing.open = true
	p.heard.wentOn = time.Time{}
	p.heard.clock.from = to - p.on.offset // the jump there isn't its clock moving
	// it plays on from there, though what the TV says isn't believed until its clock is seen
	// to run from there, or graceSeek is over (#645, #666)
	p.pos.goesOn = now.Add(seekLag(p.tv.lg))
	p.pos.runsFrom = p.pos.goesOn
	p.heard.doubts(p.now().Add(graceSeek))
}

// ---------- the end ----------

func (p *queuePlayer) End() {
	if g := p.group; g != nil && g.ctx.Err() == nil { // one that was stopped before may still be at it
		g.unasked = true
	}
	p.endBroadcast(min(endWait, p.pace.command))
	p.savePosition()
	p.catchUp()
	p.letGo()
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
