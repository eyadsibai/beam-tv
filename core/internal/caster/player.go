package caster

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/dlna"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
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

// ---------- the queue's file ----------

func (p *queuePlayer) loadQueue() {
	data, err := os.ReadFile(p.queueFile)
	if err != nil {
		return
	}
	v, err := py.LoadText(data)
	if err != nil {
		return
	}
	o := py.AsObject(v)
	list, _ := o.Get("items").([]any)
	for _, x := range list {
		i := py.AsObject(x)
		src := text(i.Get("src"))
		if src == "" {
			continue
		}
		it := item{Src: src, Kind: text(i.Get("kind")), Title: text(i.Get("title")), Server: text(i.Get("server")),
			Transcode: py.Truthy(i.Get("transcode")), Subs: !i.Has("subs") || py.Truthy(i.Get("subs")), Duration: int(number(i.Get("duration")))}
		if it.Kind != "url" && it.Kind != "library" {
			it.Kind = "file"
		}
		if isLibrary(src) { // queued by a cast from before libraries, which took them for files
			it.Kind = "library"
		}
		p.items = append(p.items, it)
	}
	if o.Has("index") {
		p.index = max(-1, min(int(number(o.Get("index"))), len(p.items)-1))
	}
}

func (p *queuePlayer) saveQueue() {
	items := []any{}
	for _, i := range p.items {
		o := py.NewObject().Set("src", i.Src).Set("kind", i.Kind).Set("title", i.Title).Set("transcode", i.Transcode).
			Set("subs", i.Subs).Set("duration", i.Duration)
		if i.Server != "" {
			o.Set("server", i.Server)
		}
		items = append(items, o)
	}
	p.kept(config.WritePrivate(p.queueFile, []byte(py.Dumps(py.NewObject().Set("items", items).Set("index", p.index), true))))
}

// kept logs, once, that the queue or a position couldn't be written: the video goes on.
func (p *queuePlayer) kept(err error) {
	if err != nil && !p.saveFailed {
		p.log("WARN", "can't keep the queue and where videos were stopped: "+err.Error())
	}
	p.saveFailed = err != nil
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

// where is where it is now, as status says: where the TV last said, run on while it plays and
// the TV is slow to say again (#629), while an LG's clock stands at 0:00 after a load (#636), or
// from where a seek took it or a resume went on, through graceSeek (#645). Where a seek by so
// much, or prev, goes from; a pause too, in such a stand or grace.
func (p *queuePlayer) where() float64 {
	if p.state != "playing" || p.runsFrom.IsZero() {
		return p.at
	}
	return runsOn(p.at, p.runsFrom, p.length, p.now(), p.runsUpTo(), p.runsAt())
}

// goesTo is for a place the TV said, or was taken to: nothing of it is status's own count.
func (p *queuePlayer) goesTo(at float64) { p.at, p.ahead, p.eases = at, 0, false }

// sure is where the TV last said it was, or was taken to, without what status has counted on to
// since: that's to show. What's kept to resume from, and whether the video is over, go by this.
func (p *queuePlayer) sure() float64 { return p.at - p.ahead }

// runsUpTo is how far status runs on from runsFrom: from an LG's first PLAYING, its clock
// standing, standsFor; from a seek or resume, seekRunsFor; runOn from any other.
func (p *queuePlayer) runsUpTo() time.Duration {
	switch {
	case !p.stand.IsZero():
		return standsFor
	case !p.midRun.IsZero(): // from its last moving look, however far on status was
		return max(1, runOn-time.Duration(p.ahead*float64(time.Second)))
	case p.eases:
		return easesFor(p.at, p.easesTo)
	case !p.goesOn.IsZero():
		return seekRunsFor
	}
	return runOn
}

// runsAt is how fast it runs on.
func (p *queuePlayer) runsAt() float64 {
	if p.eases {
		return easePace
	}
	return 1
}

// ease has status, come to shown by then, count on slowly until the TV is there too. What's kept is
// still where the TV was said to be.
func (p *queuePlayer) ease(sure, shown float64, read time.Time, runs bool) {
	p.at, p.ahead, p.runsFrom = shown, shown-sure, read
	p.eases, p.easesTo = true, easesTo(sure, runs)
}

// standing is whether status still counts on from the LG's first PLAYING after the load (stand):
// while it says PLAYING with its clock at 0:00, or not saying where it is, up to standsFor. Once
// its clock moves, or it says otherwise, or that's past, it goes by the TV's clock again.
func (p *queuePlayer) standing(l looked, at float64, known bool, now time.Time) bool {
	if p.stand.IsZero() {
		return false
	}
	if l.state != "PLAYING" || known && at >= 1 || p.stuck || now.Sub(p.stand) > standsFor {
		p.stand = time.Time{}
		return false
	}
	return true
}

// stops has status count no further, and stay where it came to: the TV hasn't said it's there.
func (p *queuePlayer) stops() {
	was := p.at
	p.at = p.where()
	p.ahead += p.at - was
	p.runsFrom, p.eases = time.Time{}, false
}

// runs is for a look the TV's clock moved at: status runs on from there.
func (p *queuePlayer) runs(from time.Time) { p.runsFrom, p.wentOn = from, from }

// midStands is whether an LG plays on as it says it's loading mid-play, its clock standing where
// it last moved: then status runs on from the look it moved at, up to runOn, and goes on so
// through a look that doesn't say where it is. The real LG said
// LG_TRANSITIONING so, its clock at 0:03 for 5 s, then 0:08 (2026-12-22, twice in one run), 3 s
// into a video it had just loaded: so in the load's grace too, once its clock was seen to move.
func (p *queuePlayer) midStands(l looked, known bool, at float64, now time.Time) bool {
	if !p.midRun.IsZero() {
		return !known || loading(l.state) && p.offset+at == p.sure()
	}
	if !p.tv.lg || p.state != "playing" || !loading(l.state) || !known || p.offset+at != p.sure() || p.stuck || p.held ||
		!p.stand.IsZero() || p.wentOn.IsZero() || now.Sub(p.wentOn) > runOn { // (one that stood longer than that had stopped)
		return false
	}
	shown := p.where()
	p.midRun, p.runsFrom = p.wentOn, p.wentOn
	p.goesTo(p.offset + at)
	if lead := shown - p.at; shown > p.where() { // it stays there until the count has come to it (#666)
		p.at, p.ahead, p.runsFrom = shown, lead, p.wentOn.Add(time.Duration(lead*float64(time.Second)))
	}
	return true
}

// counting is whether status is at midRun's count, or holds where that came to: a pause stays there.
func (p *queuePlayer) counting() bool { return !p.midRun.IsZero() || p.state == "playing" && p.held }

// holds is whether status stays at where midRun's count came to, the TV's clock at tv: while that's
// more than a second behind, so status doesn't step back, but no further than the count can have
// gone ahead of it. Any further and the TV was taken elsewhere: what it says goes.
func holds(count, tv float64) bool {
	behind := count - tv
	return behind > 1 && behind <= runOn.Seconds()+0.001 // (for rounding)
}

// cameBack is whether status holds where midRun's count came to, now that the count is over.
func (p *queuePlayer) cameBack(at float64) bool {
	if p.midRun.IsZero() {
		return false
	}
	counted := p.where()
	if !holds(counted, p.offset+at) {
		return false
	}
	p.at, p.ahead, p.held, p.heldMid = counted, counted-(p.offset+at), true, true
	return true
}

// follows has status go by a TV that plays and says it's at tv as read, its clock moved since the
// last look or standing, status having come to shown by then. A DLNA TV says so in whole seconds, so
// it's up to a second further on (#666). A count that's come some way into that second goes on from
// there: the TV was at tv that long before. One that has come to the next second goes on slowly
// (easePace), until the TV is there. Any further off, the TV isn't where status thought: what it
// says goes.
func (p *queuePlayer) follows(tv, shown float64, read time.Time, moved bool) {
	eased := p.eases
	p.goesTo(tv)
	ahead := shown - tv
	if eased && !moved && ahead < 3 {
		ahead = min(ahead, 1.99) // its clock stopped: back to the second after it
	}
	if ahead <= 0 || ahead >= 2 || p.tv.cast() { // (a Cast device says to the millisecond)
		ahead = 0
	}
	if moved {
		p.runs(read)
	}
	switch {
	case ahead >= 1:
		p.ease(tv, tv+ahead, read, moved)
	case moved || ahead > 0:
		p.runsFrom = read.Add(-time.Duration(ahead * float64(time.Second)))
	}
}

// stays is whether a paused status stays at shown, the TV paused at tv: in the same second or one
// next to it, which is as near as whole seconds tell (#666).
func stays(shown, tv float64) bool { return math.Abs(math.Floor(shown)-math.Floor(tv)) <= 1 }

// pausing is how a paused status comes to the TV's own second (#666). That's final once the TV
// itself says it's paused: if it's one ahead of where status was, status goes to it, once, and never
// back a second. Usually that's a look after the pause, in its grace. But soon after a load or a
// seek a TV may still say its old place, which can't be told from the new; and an LG's clock that
// stands isn't where it is. Then, and for anything further off, status waits for the grace to end.
type pausing struct {
	open  bool // status may still go on to the TV's second
	early bool // and as soon as the TV says it's paused

	said bool    // the TV has said where it's paused
	tv   float64 // there
}

// at is where status goes from shown, a TV that's paused saying tv, over: the pause's grace is; and
// whether what the TV says goes, for what's kept.
func (w *pausing) at(shown, tv float64, over bool) (at float64, goes bool) {
	on := math.Floor(tv) - math.Floor(shown)
	w.said, w.tv = true, tv
	move := w.open && on == 1 || over && !stays(shown, tv)
	if over || move {
		w.open = false
	}
	if move {
		return tv, true
	}
	return shown, over || on == 0
}

// settles has a paused status go by a TV that says it's paused at tv, over: the pause's grace is.
func (p *queuePlayer) settles(tv float64, over bool) {
	at, goes := p.pausing.at(p.at, tv, over)
	if goes {
		p.at, p.ahead = at, at-tv
	}
}

// halfway is the time between two: when a TV that took from asked to answered to say where it
// was most likely was there.
func halfway(asked, answered time.Time) time.Time { return asked.Add(answered.Sub(asked) / 2) }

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

// numbered is a video's place in the queue, from a number counted from 1; ok is false when
// there's no such place.
func (p *queuePlayer) numbered(args []any, n int) (at int, ok bool, err error) {
	s, err := argument(args, n)
	if err != nil {
		return 0, false, err
	}
	at, err = strconv.Atoi(py.Strip(s))
	if errors.Is(err, strconv.ErrRange) {
		return 0, false, nil
	} else if err != nil {
		return 0, false, refusal("can't read " + py.Repr(s) + " as a video's number; cast status lists them")
	}
	return at - 1, at >= 1 && at <= len(p.items), nil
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

func (p *queuePlayer) add(instead bool, args []any, opts *py.Object) error {
	var items []item
	for i := range args {
		src, err := argument(args, i)
		if err != nil {
			return err
		}
		items = append(items, p.newItem(src, opts))
	}
	if len(items) == 0 {
		return refusal("there's nothing to play")
	}
	if !instead && len(p.items) > 0 {
		first := len(p.items)
		p.items = append(p.items, items...)
		if resting(p.state) {
			p.start(first, false, opts)
		}
		p.saveQueue()
		return nil
	}
	start := int(number(opts.Get("start")))
	if start < 0 || start >= len(items) {
		return refusal(fmt.Sprintf("there's no video %d to start with", start+1))
	}
	if instead {
		p.savePosition()
	}
	p.items, p.index = items, -1
	p.start(start, false, opts)
	return nil
}

func (p *queuePlayer) newItem(src string, opts *py.Object) item {
	it := item{Src: src, Kind: "file", Title: src[strings.LastIndexByte(src, '/')+1:],
		Transcode: py.Truthy(opts.Get("transcode")), Subs: !py.Truthy(opts.Get("no_subs"))}
	switch {
	case isLibrary(src):
		it.Kind, it.Title = "library", src
		if t := text(py.AsObject(opts.Get("titles")).Get(src)); t != "" {
			it.Title = t
		}
		if p.library != nil {
			it.Server, _ = p.library.Server(src) // which one: "" isn't checked later
		}
	case IsURL(src):
		it.Kind, it.Title = "url", LinkTitle(src)
	}
	return it
}

func (p *queuePlayer) remove(n int) {
	current, was := n == p.index, active(p.state)
	if current {
		p.savePosition()
		p.halt()
	}
	p.items = slices.Delete(p.items, n, n+1)
	switch {
	case n < p.index:
		p.index--
	case current && p.waits && n < len(p.items):
		p.wait(n)
	case current && was && n < len(p.items):
		p.start(n, false, nil)
	case current:
		p.index = min(n, len(p.items)-1)
		p.forget()
		p.set("idle", "")
	}
	p.saveQueue()
}

func (p *queuePlayer) move(from, to int) {
	it := p.items[from]
	p.items = slices.Insert(slices.Delete(p.items, from, from+1), to, it)
	switch { // the one that plays goes on being it
	case p.index == from:
		p.index = to
	case from < p.index && to >= p.index:
		p.index--
	case from > p.index && to <= p.index && p.index >= 0:
		p.index++
	}
	p.saveQueue()
}

// ---------- starting a video ----------

// forget is what was known of the video that was last on.
func (p *queuePlayer) forget() {
	p.goesTo(0)
	p.length, p.mode, p.offset, p.resumed, p.pending = 0, "", 0, 0, 0
	p.jumps, p.subs, p.seen, p.idles, p.unknowns = false, false, false, 0, 0
}

// halt stops the TV, and getting ready or sending whatever we were.
func (p *queuePlayer) halt() {
	if p.attempt != nil && (p.state == "starting" || p.state == "playing" || p.state == "paused") {
		p.tv.screen.stop()
	}
	p.takeBack()
}

// takeBack ends the attempt: the TV can fetch nothing more of it.
func (p *queuePlayer) takeBack() {
	a := p.attempt
	if a == nil {
		return
	}
	p.attempt = nil
	a.cancel()
	if a.sent != nil {
		a.sent.Back()
	}
	if a.closeDoor != nil {
		a.closeDoor()
	}
	p.server.ForgetRelays()
	if a.video != nil {
		os.RemoveAll(a.video.dir)
	}
}

// start plays a video of the queue. to is a command's options, which name the TV it means (its
// address, its name for beam, and the way videos reach it); nil stays on the queue's.
func (p *queuePlayer) start(n int, fromStart bool, to *py.Object) {
	p.halt()
	p.owes = false
	if host := text(to.Get("host")); host != "" {
		via := "dlna"
		if text(to.Get("via")) == "chromecast" {
			via = "chromecast"
		}
		if host != p.tv.host || via != p.tv.via {
			how := ""
			if via == "chromecast" {
				how = " (Google Cast)"
			}
			p.log("INFO", "switching to the TV at "+host+how)
			p.leave(p.tv.screen)
			// Nothing learned about the old one carries over: its addresses mustn't fetch from us
			p.tv = tv{name: text(to.Get("tv")), host: host, via: via}
		}
	}
	p.index = n
	from := -1
	if fromStart {
		from = 0
	}
	p.getReady("Getting ready…", p.items[n], from)
	p.saveQueue()
}

// leave closes a TV's player that's no longer ours, without waiting for it.
func (p *queuePlayer) leave(s screen) {
	if s != nil {
		go s.close()
	}
}

// getReady starts an attempt at the current video, in place of the one before; from is where it
// starts, -1 for where it was stopped.
func (p *queuePlayer) getReady(message string, it item, from int) {
	p.takeBack()
	p.forget()
	p.set("preparing", message)
	a := &attempt{from: from}
	a.ctx, a.cancel = context.WithCancel(context.Background())
	p.attempt = a
	was := p.tv
	p.getting.Add(1)
	go func() {
		defer p.getting.Done()
		p.ready(a, was, it)
	}()
}

// ready gets a video ready, away from the service's goroutine, and posts what came of it.
func (p *queuePlayer) ready(a *attempt, was tv, it item) {
	post := func(do func()) {
		p.post("prepare", func() {
			if p.attempt == a {
				do()
			}
		})
	}
	note := func(message string) { post(func() { p.message = message }) }
	failed := func(err error) {
		if a.ctx.Err() == nil { // else a newer command took over, and reports for itself
			post(func() { p.fail(err) })
		}
	}
	defer func() { // a fault in one video's getting ready doesn't take the service with it
		if r := recover(); r != nil {
			p.crash("prepare", r, debug.Stack())
			failed(errors.New("something went wrong in Rimokon; see: rimokon logs"))
		}
	}()
	if was.host == "" { // the client didn't say: it's older, or found no TV
		name, host, err := tvTarget(a.ctx)
		if err != nil {
			failed(fmt.Errorf("can't find the TV%w", err))
			return
		}
		was = tv{name: name, host: host, via: (&command{stderr: os.Stderr}).via(name)}
	}
	var link *found
	if it.Kind == "url" && !forApp(it, was.cast()) {
		var err error
		note("Looking up the link…")
		if link, err = p.prep.lookUp(a.ctx, it.Src); err != nil {
			failed(err)
			return
		}
	}
	t, err := p.finder.find(a.ctx, was, note)
	if err != nil {
		failed(err)
		return
	}
	p.post("prepare", func() {
		if p.attempt != a { // a newer command, maybe for another TV
			if t.screen != p.tv.screen && t.screen != was.screen {
				p.leave(t.screen)
			}
			return
		}
		if t.screen != p.tv.screen {
			p.leave(p.tv.screen)
		}
		p.tv = *t
	})
	v, err := p.prep.prepare(a.ctx, it, link, t, a.from, note)
	if err != nil {
		failed(err)
		return
	}
	p.finder.turns.free(a.ctx, t.host) // here, as the service's goroutine would do nothing else meanwhile
	p.post("prepare", func() {
		if p.attempt != a {
			os.RemoveAll(v.dir)
			return
		}
		a.video = v
		p.send(a)
	})
}

// send gives the TV the video that's ready.
func (p *queuePlayer) send(a *attempt) {
	v, it := a.video, p.current()
	if v.title != "" {
		it.Title = v.title
	}
	it.Duration, p.length = int(v.length), v.length
	p.goesTo(float64(v.resume))
	p.resumed, p.subs = v.resume, v.subs != ""
	switch {
	case v.app != "":
		p.mode = "app"
	case v.convert != nil:
		p.mode, p.offset = "stream", float64(v.resume)
	default:
		p.mode = "direct"
	}
	if v.convert == nil {
		p.pending, p.jumps = float64(v.resume), v.resume > 0
	}
	p.saveQueue()
	if err := p.serve(a); err != nil {
		p.fail(err)
		return
	}
	if p.load() {
		p.set("starting", "Starting on the TV…")
		p.deadline, p.clock, p.stuck = p.now().Add(startWait), clockWatch{}, false
	}
}

// serve makes the video fetchable, for this TV alone.
func (p *queuePlayer) serve(a *attempt) (err error) {
	v := a.video
	if v.app != "" || v.remote != "" && v.subs == "" {
		return nil // the TV needs nothing from here
	}
	if a.base, a.closeDoor, err = p.server.Open(p.tv.facing, p.tv.addresses); err != nil {
		return err
	}
	if v.convert != nil && v.media != nil {
		if v.convert.Inputs, err = p.server.Relay(v.media, v.page); err != nil {
			return err
		}
	}
	p.give(a)
	return nil
}

// give puts the video at a new address, in place of the one it had: an old one's conversion
// ends, and can't be taken for this one's.
func (p *queuePlayer) give(a *attempt) {
	if a.sent != nil {
		a.sent.Back()
	}
	a.sent = &Sent{File: a.video.file, Convert: a.video.convert, Subs: a.video.subs, Cast: p.tv.cast()}
	p.server.Send(a.sent)
}

// load hands the TV the video. When it doesn't take it, that has been dealt with, and false
// comes back.
func (p *queuePlayer) load() bool {
	a, c := p.attempt, p.current()
	v := a.video
	h := handed{title: c.Title, app: v.app}
	switch {
	case v.app != "":
	case v.remote != "":
		h.url, h.mime, h.seekable = v.remote, v.mime, true
	case v.convert != nil:
		h.url, h.mime, h.live = a.base+a.sent.StreamPath(int(p.offset), p.now().Nanosecond()), v.convert.mime(), v.convert.Live
	default:
		h.url, h.mime, h.seekable = a.base+a.sent.FilePath(), MIME(v.file), true
	}
	if v.subs != "" {
		ext := "srt"
		if p.tv.cast() {
			ext = "vtt"
		}
		h.subs = a.base + a.sent.SubsPath(ext, p.offset)
	}
	if p.tv.cast() && p.mode == "direct" { // it can start further in by itself
		h.start, p.jumps = p.pending, false
	}
	err := p.tv.screen.load(h)
	switch {
	case err == nil:
		p.graceEnd = p.now().Add(graceLoad)
		p.loadGrace = true
		return true
	case v.app != "": // its YouTube app didn't take it: as any other link, then
		again := *c
		again.noApp = true
		p.getReady("Streaming the link instead…", again, int(p.at))
	case p.tv.cast() && p.inHD():
	case p.tv.cast():
		p.fail(errors.New("The Cast device refused the video: " + err.Error()))
	default:
		p.fail(err)
	}
	return false
}

// inHD is for a video that went to a Cast device as it is, above 1080p, and didn't play: it's
// converted to 1080p, now and from now on. False when that isn't why.
func (p *queuePlayer) inHD() bool {
	a, c, at := p.attempt, p.current(), int(p.at)
	if c.hd || !a.video.uhd {
		return false
	}
	p.log("INFO", "the Cast device didn't play it above 1080p; converting it to 1080p")
	c.hd = true
	p.halt()
	p.getReady("Converting it to 1080p for this Cast device…", *c, at)
	return true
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

func (p *queuePlayer) savePosition() {
	c := p.current()
	if c == nil || !p.seen || p.state != "playing" && p.state != "paused" || !p.positionTrusted() {
		return
	}
	if at := p.sure(); p.length > 0 && at > p.length-resumeTail {
		p.kept(p.positions.Forget(c.Src))
	} else {
		p.kept(p.positions.Remember(c.Src, at, p.length))
	}
}

// ---------- following the TV ----------

func (p *queuePlayer) Poll() {
	if p.group != nil { // each of its TVs is followed by itself
		p.group.tick()
		return
	}
	if p.state != "starting" && p.state != "playing" && p.state != "paused" || p.waits {
		return
	}
	now := p.now()
	if p.state != "starting" {
		p.tick()
	}
	l := p.tv.screen.look()
	from, upTo, pace, paused := p.runsFrom, p.runsUpTo(), p.runsAt(), p.state == "paused" // what status counts on from until this look
	switch {
	case l.state == "?" && (!p.stand.IsZero() || !p.midRun.IsZero() || !p.goesOn.IsZero()): // as an LG's clock stands, or after a seek or resume, status counts on still (#636, #664, #645)
	case l.state == "?":
		p.stops()
	case l.state == "STOPPED" || l.state == "NO_MEDIA_PRESENT":
		p.runsFrom, p.stand = time.Time{}, time.Time{} // and it goes by the TV's clock again
		p.midRun, p.wentOn = time.Time{}, time.Time{}
	case l.state == "PAUSED_PLAYBACK" && (!p.stand.IsZero() || !p.goesOn.IsZero()) && !now.After(p.graceEnd):
		// as a TV still says what it did before a resume or seek: once settled, a pause ends the count
	case l.state == "PAUSED_PLAYBACK" && !p.midRun.IsZero(): // once settled, it's paused where status said
	case l.state == "PAUSED_PLAYBACK":
		if !p.stand.IsZero() || !now.After(p.graceEnd) { // from its own remote: where status said (#645); a pause the load grace defers, too
			p.stops()
		}
		p.runsFrom = time.Time{}
	}
	if l.state == "?" {
		p.clock.sameSince = time.Time{}
		if p.unknowns++; p.unknowns > looksLost || l.gone {
			p.savePosition()
			p.halt()
			p.set("stopped", "Lost the TV")
		}
		return
	}
	p.unknowns = 0
	if p.state == "starting" {
		p.pollStart(l)
		if p.owes && p.state == "playing" {
			p.owes = false
			p.pause()
		}
		return
	}
	settled := now.After(p.graceEnd)
	switch {
	case l.state == "PLAYING" || l.state == "PAUSED_PLAYBACK" || loading(l.state):
		p.idles = 0
		if !settled && p.pausing.early && l.state == "PAUSED_PLAYBACK" && p.state == "paused" {
			if at, known, _ := p.tv.screen.place(); known {
				p.settles(p.offset+at, false)
			}
			break
		}
		early := !settled && !p.goesOn.IsZero() && l.state == "PLAYING" && p.state == "playing" && !p.stuck
		if !settled && !early && !(p.loadGrace && (l.state == "PLAYING" || loading(l.state))) {
			break
		}
		if settled {
			p.loadGrace = false
			if l.state == "PLAYING" && p.state == "paused" {
				p.set("playing", "")
			} else if l.state == "PAUSED_PLAYBACK" && p.state == "playing" {
				standing, counted, counting := !p.stand.IsZero(), p.where(), p.counting()
				p.set("paused", "")
				p.held, p.heldMid = standing, false // as a pause from beam: its clock at 0:00 isn't where it is
				if counting {                       // it stays where status said, until the TV's clock comes on to it (#664)
					p.at, p.ahead, p.held, p.heldMid = counted, p.ahead+counted-p.at, true, true
				}
			}
		}
		asked := p.now()
		at, known, length := p.tv.screen.place()
		now = p.now()
		if known && p.stuck && at-p.clock.from >= 2 {
			p.stuck = false // its clock runs after all
		}
		read := halfway(asked, now)
		if early {
			if !known {
				break
			}
			runs, waits := p.taken.says(p.offset+at, read)
			if shown := runsOn(p.at, from, p.length, read, upTo, pace); waits && !from.IsZero() && math.Floor(shown) > math.Floor(p.sure()) {
				p.ease(p.sure(), shown, read, true)
			}
			if !runs {
				break
			}
			if to, ok := p.taken.further(p.length); ok && p.tv.screen.seek(to) {
				p.log("INFO", "the TV landed before where it was; on to "+clock(to))
				p.goesTo(p.offset + at) // that's its old place now
				p.runsFrom, p.goesOn = time.Time{}, time.Time{}
				p.jumped(to)
				break
			}
			settled, p.graceEnd = true, time.Time{} // it's at the new place: it's followed from here, as in normal play
		}
		follow := settled
		if p.midStands(l, known, at, now) {
			p.clock.sameSince = time.Time{} // (the count has this time already: a stall starts after it)
			break
		}
		back := p.cameBack(at)
		p.midRun = time.Time{}
		if known || p.goesOn.IsZero() { // what it says goes again; with no position said, a seek's or resume's count goes on, as for a broadcast (#645)
			if !known && !from.IsZero() && !p.held { // status stays where it came to (held, it does already)
				shown := runsOn(p.at, from, p.length, read, upTo, pace)
				p.at, p.ahead, p.eases = shown, p.ahead+shown-p.at, false
			}
			p.runsFrom, p.goesOn = time.Time{}, time.Time{}
		}
		if back {
			break
		}
		if p.held && known && (p.offset+at >= p.at-1 || p.heldMid && !holds(p.at, p.offset+at)) {
			p.held = false // the TV's clock has come on to where status said, or was taken elsewhere
		}
		if known && !p.stuck {
			tv, shown := p.offset+at, runsOn(p.at, from, p.length, read, upTo, pace)
			if from.IsZero() {
				shown = p.at
			}
			if p.clock.have && at < p.clock.from {
				p.wentOn = time.Time{} // taken back: it isn't seen to run on from there yet
			}
			advanced := p.clock.observe(at, now)
			// Before the load grace expires, a clock advancing near the new
			// video's start is evidence of new playback, even while the TV
			// reports a transition. A stale position
			// far into the previous video isn't.
			if !settled && advanced {
				elapsed := now.Sub(p.graceEnd.Add(-graceLoad)).Seconds()
				follow = at <= max(0, p.at-p.offset)+elapsed+1
			}
			again := !from.IsZero() && tv == p.sure() // the second it said before
			switch {
			case p.held || !follow && !again: // (paused in a stand, a TV clock still at 0:00 isn't where it is: #636)
			case p.state != "paused":
				p.follows(tv, shown, read, advanced)
			case paused:
				p.settles(tv, true)
			default: // just now, on its own remote
				p.goesTo(tv)
				p.pausing.said, p.pausing.tv = true, tv
				if shown > tv && stays(shown, tv) {
					p.at, p.ahead = shown, shown-tv
				}
			}
			if p.held && p.ahead > 0 { // status stands there still; the TV has said where it is
				p.ahead = p.at - (p.offset + at)
			}
		}
		if p.standing(l, at, known, now) { // its clock stands at 0:00 after the load, as it plays
			p.goesTo(p.offset)
			p.runsFrom = p.stand
		}
		if settled && length > 0 && p.mode != "stream" {
			p.length = length
		}
		if l.state != "PLAYING" || p.state != "playing" || !known {
			p.clock.sameSince = time.Time{}
		} else if settled && !p.stuck && p.mode == "stream" && p.stand.IsZero() { // (a stand counts on by itself)
			fetched := p.fetched()
			if elapsed, ok := p.clock.stalled(now, fetched); ok {
				p.stuck, p.ticked, p.runsFrom, p.held = true, now, time.Time{}, false
				p.flow = flowClock{until: fetched.Last.Add(flowGap)}
				p.at, p.ahead = max(p.at, p.sure()+elapsed.Seconds()), 0
				if p.length > 0 {
					p.at = min(p.at, p.length)
				}
			}
		}
	case l.state == "STOPPED" || l.state == "NO_MEDIA_PRESENT":
		if !settled {
			return
		}
		if p.idles++; p.idles >= looksIdle {
			p.over(l)
		}
		return
	}
	if now.Sub(p.saved) > saveEvery {
		p.saved = now
		p.savePosition()
	}
}

func (p *queuePlayer) pollStart(l looked) {
	stopped := p.tv.cast() && l.state == "STOPPED"
	looked := p.now()
	since := looked.Sub(p.graceEnd.Add(-graceLoad)).Seconds()
	var at float64
	var known bool
	read := looked
	if l.state == "PLAYING" {
		at, known, _ = p.tv.screen.place()
		read = halfway(looked, p.now())
	}
	plays := p.clock.news(l, at, known, p.tv.lg, looked, since)
	if !plays && loading(l.state) { // movesOn asks where it is: halfway through its answer, too
		plays = p.clock.movesOn(p.tv.screen, l)
		read = halfway(looked, p.now())
	}
	if p.server.Debug {
		p.clock.note(l, p.log)
	}
	fetched := p.fetched()
	now := p.now()
	flows := !plays && loading(l.state) && fetched.flowing(now)
	switch {
	case flows: // it plays, though its clock stands still: where it is goes by the stream
		p.set("playing", "")
		p.seen, p.stuck, p.ticked = true, true, now
		p.flow = flowClock{until: fetched.Last.Add(flowGap)}
		p.at = p.offset + now.Sub(fetched.First).Seconds()
		if p.server.Debug {
			p.log("INFO", "starting: the TV fetches the stream as it plays it, so it plays")
		}
	case plays:
		p.set("playing", "")
		p.seen = true
		if p.clock.have && !p.jumps { // where its clock is now
			p.at = p.offset + p.clock.from
			if p.clock.ran && l.state != "PLAYING" { // (a PLAYING's is below)
				p.runs(read)
			}
		}
		if p.jumps {
			to := p.pending
			p.jumps = false
			for try := 0; try < 3 && !p.tv.screen.seek(to); try++ {
				p.nap(time.Second)
			}
			p.at = to
			p.clock.from = to - p.offset // as for a seek
			p.graceEnd = p.now().Add(graceSeek)
			p.loadGrace, p.clock.sameSince = false, time.Time{}
		} else if l.state == "PLAYING" && p.clock.known {
			// Where it is, unless that's further than the time since the load: the clock of
			// the video before
			p.clock.observe(p.clock.at, p.now())
			if p.clock.at <= since+1 {
				p.at = p.offset + p.clock.at
				if p.clock.ran {
					p.runs(read)
				} else if from := p.clock.stands(); p.tv.lg && !from.IsZero() {
					p.stand, p.runsFrom = from, from // it plays from when it said so, though its clock stands (#636)
				}
			}
		}
	case p.refused() != nil:
		p.fail(p.refused())
	case stopped && l.why == "ERROR":
		if !p.inHD() {
			p.fail(errors.New("The Cast device couldn't play the video"))
		}
	case stopped && l.why == "FINISHED" && p.mode != "app" && now.After(p.graceEnd):
		p.finished() // a short one, over between two looks: it's what we loaded
	case now.After(p.deadline) && p.server.Refused() != nil:
		p.fail(p.server.Refused())
	case now.After(p.deadline) && fetched.Bytes > 0: // so it isn't the firewall
		p.fail(errors.New("The TV fetched the start of the video but didn't play it"))
	case now.After(p.deadline):
		p.fail(errors.New("The TV didn't start playing. If it never fetched the video, run: rimokon firewall"))
	}
}

// fetched is what the TV has fetched of the conversion it was given (nothing when it was given a
// file, which it fetches in parts as it likes).
func (p *queuePlayer) fetched() Fetch {
	if a := p.attempt; p.mode == "stream" && a != nil && a.sent != nil {
		return a.sent.Fetched()
	}
	return Fetch{}
}

// Only recent flow supports using a local estimate for a checkpoint or completion.
func (p *queuePlayer) positionTrusted() bool {
	return !p.stuck || p.flow.recent(p.now())
}

// tick moves on where a TV whose clock stands still is, by how long it has played since.
func (p *queuePlayer) tick() {
	if !p.stuck {
		p.ticked = p.now()
		return
	}
	fetched := p.fetched()
	now := p.now()
	played := p.flow.observe(fetched, p.ticked, now)
	if p.state == "playing" {
		p.at += played.Seconds()
		if p.length > 0 {
			p.at = min(p.at, p.length)
		}
	}
	p.ticked = now
}

// flowClock limits the local estimate to sustained reads and a short buffering grace period.
type flowClock struct {
	until       time.Time // current evidence for checkpoints, sync and completion
	resumeUntil time.Time // a short display grace when playback is explicitly resumed
}

func (c flowClock) recent(now time.Time) bool { return !now.After(c.until) }

func (c flowClock) estimateUntil() time.Time {
	if c.resumeUntil.After(c.until) {
		return c.resumeUntil
	}
	return c.until
}

func (c flowClock) elapsed(from, now time.Time) time.Duration {
	if until := c.estimateUntil(); now.After(until) {
		now = until
	}
	return max(0, now.Sub(from))
}

func (c *flowClock) observe(fetched Fetch, from, now time.Time) time.Duration {
	until := fetched.Last.Add(flowGap)
	if fetched.Last.IsZero() || !until.After(c.until) {
		return c.elapsed(from, now)
	}
	var beforeGap time.Duration
	if fetched.First.After(c.estimateUntil()) {
		// Credit the tail of the old run and the new run separately.
		beforeGap = c.elapsed(from, now)
		if fetched.First.After(from) {
			from = fetched.First
		}
	}
	c.until = until
	return beforeGap + c.elapsed(from, now)
}

// refused is why ffmpeg gave up on a link: some of its media is at an address the relay doesn't
// fetch from. nil when that isn't why, or it went on without.
func (p *queuePlayer) refused() *Error {
	if a := p.attempt; a != nil && a.sent != nil && a.sent.Failed() {
		return p.server.Refused()
	}
	return nil
}

// over is for a TV that has stopped: at the end of the video, or because somebody stopped it or
// another app took over.
func (p *queuePlayer) over(l looked) {
	nearEnd := p.length > 0 && p.sure() >= p.length-30 && p.positionTrusted()
	// A DLNA TV doesn't say which: near the end, or with all of a conversion sent, it's the end
	ended := nearEnd || p.mode == "stream" && p.attempt.sent.Done()
	if p.tv.cast() { // a Cast device does, but for its YouTube app, which may not
		ended = l.why == "FINISHED" || l.why == "" && p.mode == "app" && nearEnd && !l.taken
	}
	why := p.refused() // a refusal near the end isn't the end either, as in a broadcast
	if ended && why == nil {
		p.finished()
		return
	}
	p.savePosition()
	p.takeBack()
	if why != nil {
		p.fail(why)
		return
	}
	if p.tv.cast() && l.why == "ERROR" {
		p.fail(errors.New("The Cast device stopped playing the video"))
		return
	}
	p.set("stopped", "Stopped on the TV")
}

// finished is a video seen to its end: on to the next.
func (p *queuePlayer) finished() {
	p.kept(p.positions.Forget(p.current().Src))
	switch {
	case p.index+1 >= len(p.items):
		p.takeBack()
		p.set("idle", "Finished")
	case p.owes: // a pause came before it was seen to play: whoever asked expects no more to play (#721)
		p.wait(p.index + 1)
	default:
		p.start(p.index+1, false, nil)
	}
}

// wait stops the queue at a video that hasn't been got ready, paused, until it's played.
func (p *queuePlayer) wait(n int) {
	p.takeBack()
	p.forget()
	p.index = n
	p.set("paused", "")
	p.waits = true
	p.saveQueue()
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
