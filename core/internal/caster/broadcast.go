package caster

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/dlna"
	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/beamlog"
)

// broadcast is one video on several TVs at once, of any make.
//
// Commands don't call the TVs. They say here what all of them should be doing (playing or paused,
// and from where), and each TV's own goroutine (member) brings its TV in line with that, so the
// newest command wins and a slow, off or lost TV holds up no other. A stop is for good: what's
// stopped starts again as another broadcast.
//
// The video is got ready once for DLNA and once for Google Cast, whichever the TVs need, and
// converted once for each too (sharing). A YouTube link opens in the YouTube app of a TV that
// has one. Each TV buffers on its own, so they drift a second or two apart (resync).
type broadcast struct {
	item    item
	to      *py.Object // the options it was started with, to start it again
	video   string     // the YouTube video it is, when a TV's own app may have it
	skipped []any
	members []*member // in the order they were named, which is who leads

	server    *Server
	finder    *finder
	prep      *preparer
	link      func() (*found, error) // what's at it, looked up once for all; nothing for a file
	positions *Positions
	log       func(level, line string)
	crash     func(what string, why any, stack []byte)
	changed   func() // told when a TV's state is another
	kept      func(error)
	now       func() time.Time
	pace      pace

	ctx     context.Context // done once it's stopped
	cancel  context.CancelFunc
	formats map[bool]*format // for Google Cast, and for DLNA

	mu     sync.Mutex
	title  string
	length float64
	from   float64 // where a TV that's handed the video now starts
	onward bool    // the last seek is by so much forward (taken)
	paused bool
	pauses int // how often it was paused, or went on
	turn   int // of the commands: a member has its own, which says how far it has got

	took chan struct{} // a member has got further

	// the service's goroutine alone has these
	began           int
	state           string
	saved           time.Time
	seen, forgotten bool
	released        bool
}

// pace is how often, and how long, a broadcast waits.
type pace struct {
	look    time.Duration // between looks at a TV
	command time.Duration // for every TV to take a command
	models  time.Duration // for the Cast devices to say what they are
}

// format is the video as the TVs that are reached one way play it.
type format struct {
	once  sync.Once
	err   error
	video *prepared
	sent  *Sent // under the broadcast's lock: a jump in a conversion makes another
}

func ended(state string) bool { return state == "finished" || state == "stopped" || state == "error" }

// newBroadcast is of one video, on the TVs in to (its group, and those skipped).
func (p *queuePlayer) newBroadcast(it item, to *py.Object, fromStart bool) *broadcast {
	g := &broadcast{item: it, to: to, title: it.Title, server: p.server, finder: p.finder, prep: p.prep, positions: p.positions, log: p.log,
		crash: p.crash, kept: p.kept, now: p.now, pace: p.pace, formats: map[bool]*format{false: {}, true: {}}, took: make(chan struct{}, 1)}
	g.ctx, g.cancel = context.WithCancel(context.Background())
	g.changed = func() {
		p.post("broadcast", func() {
			if p.group == g {
				g.tick()
			}
		})
	}
	if it.Kind == "url" && !it.Transcode {
		g.video = youtubeVideo(it.Src)
	}
	if !fromStart {
		g.began = p.prep.resumeAt(it)
	}
	g.from = float64(g.began)
	// Both formats are made from one look at the link
	g.link = sync.OnceValues(func() (*found, error) {
		if it.Kind != "url" {
			return nil, nil
		}
		return g.prep.lookUp(g.ctx, it.Src)
	})
	for _, x := range listed(to.Get("group")) {
		o := py.AsObject(x)
		via := "dlna"
		if text(o.Get("via")) == "chromecast" {
			via = "chromecast"
		}
		m := &member{g: g, name: text(o.Get("name")), kind: text(o.Get("kind")), host: text(o.Get("host")), via: via,
			state: "connecting", message: "Connecting…", wake: make(chan struct{}, 1), known: make(chan struct{})}
		if m.host == "" {
			continue
		}
		m.ips = []string{m.host}
		m.tv = tv{name: m.name, host: m.host, via: via}
		g.members = append(g.members, m)
	}
	for _, x := range listed(to.Get("skipped")) {
		o := py.AsObject(x)
		g.skipped = append(g.skipped, row(text(o.Get("name")), text(o.Get("kind")), "", "skipped", text(o.Get("why")), "", 0, 0))
	}
	return g
}

func listed(v any) []any { l, _ := v.([]any); return l }

func (g *broadcast) start() {
	g.tick()
	for _, m := range g.members {
		go m.run()
	}
}

// ---------- the video, once for each format ----------

// ready is the video for the TVs reached this way. The first that asks gets it ready.
func (g *broadcast) ready(cast bool, note func(string)) (*format, error) {
	f := g.formats[cast]
	f.once.Do(func() {
		f.err = errors.New("something went wrong in Beam; see: beam logs") // unless it gets to the end of this
		f.err = g.make(f, cast, note)
	})
	if g.ctx.Err() != nil {
		return nil, g.ctx.Err()
	}
	return f, f.err
}

func (g *broadcast) make(f *format, cast bool, note func(string)) error {
	target := Target{Cast: cast}
	if cast { // what every one of them plays, as their models say: those that answer soon enough
		soon, cancel := context.WithTimeout(g.ctx, g.pace.models)
		defer cancel()
		for _, m := range g.members {
			if !m.cast() {
				continue
			}
			select {
			case <-m.known:
			case <-soon.Done():
			}
			g.mu.Lock()
			if m.answered {
				target = target.And(CastTarget(m.model, m.kind))
			}
			g.mu.Unlock()
		}
	}
	link, err := g.link()
	if err != nil {
		return err
	}
	v, err := g.prep.prepareFor(g.ctx, g.item, link, target, g.began, false, note)
	if err != nil {
		return err
	}
	if v.convert != nil && v.media != nil {
		if v.convert.Inputs, err = g.server.Relay(v.media, v.page); err != nil {
			os.RemoveAll(v.dir)
			return err
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ctx.Err() != nil {
		os.RemoveAll(v.dir)
		return g.ctx.Err()
	}
	f.video, g.length = v, max(g.length, v.length)
	if v.title != "" {
		g.title = v.title
	}
	if v.live() {
		g.from = 0
	}
	g.send(f, cast)
	return nil
}

// send makes a format fetchable from g.from, at a new address in place of the one it had. A
// conversion starts on a whole second. The lock is held.
func (g *broadcast) send(f *format, cast bool) {
	s := &Sent{File: f.video.file, Convert: f.video.convert, Subs: f.video.subs, Cast: cast}
	if s.Convert != nil {
		g.from = math.Floor(g.from) // where its address has it start, and its subtitles
		var expect [][]string
		for _, m := range g.members {
			if m.cast() == cast && !ended(m.state) {
				expect = append(expect, m.ips)
			}
		}
		s.Shared = share(s.Convert, g.server, g.from, expect, g.log)
		s.Shared.pause(g.paused)
	}
	g.server.Send(s)
	if f.sent != nil {
		f.sent.Back()
	}
	f.sent = s
}

// ---------- what clients see ----------

// leader is the first TV playing or paused with a usable position, else the first that's
// starting. A TV in its own app doesn't report its position. The lock is held.
func (g *broadcast) leader() *member {
	now := g.now()
	for _, going := range []bool{true, false} {
		for _, m := range g.members {
			if m.mode != "tvapp" && (going && m.going() && m.positionTrusted(now) || !going && m.state == "starting") {
				return m
			}
		}
	}
	return nil
}

// overall is the whole broadcast's state, in the queue's words. The lock is held.
func (g *broadcast) overall() (state, message string) {
	errs, has := 0, map[string]bool{}
	for _, m := range g.members {
		state, _ := m.now()
		has[state] = true
		if state == "error" {
			errs++
		}
	}
	switch {
	case has["playing"]:
		return "playing", ""
	case has["paused"]:
		return "paused", ""
	case has["starting"]:
		return "starting", "Starting on the TVs…"
	case has["connecting"]:
		return "preparing", "Getting ready…"
	case has["finished"]:
		return "idle", "Finished"
	case errs == len(g.members):
		return "error", "No TV could play it: " + g.members[0].message
	}
	return "stopped", ""
}

func row(name, kind, via, state, message, mode string, at, length float64) *py.Object {
	return py.NewObject().Set("name", name).Set("kind", kind).Set("via", via).Set("state", state).Set("message", message).
		Set("mode", mode).Set("position", int(at)).Set("duration", int(length))
}

func (g *broadcast) status() status {
	g.mu.Lock()
	defer g.mu.Unlock()
	state, message := g.overall()
	lead, leads := g.leader(), ""
	if lead != nil {
		leads = lead.name
	} else {
		lead = g.members[0]
	}
	rows := []any{}
	for _, m := range g.members {
		state, message := m.now()
		rows = append(rows, row(m.name, m.kind, m.via, state, message, m.mode, m.shown(), m.length))
	}
	length := g.length
	if length == 0 {
		length = lead.length
	}
	subs := false
	for _, f := range g.formats {
		subs = subs || f.sent != nil && f.sent.Subs != ""
	}
	return status{Host: lead.host, TV: lead.name, Via: lead.via, State: py.NewObject().
		Set("state", state).Set("message", message).Set("index", 0).
		Set("title", g.title).Set("src", g.item.Src).Set("kind", g.item.Kind).
		Set("position", int(lead.shown())).Set("duration", int(length)).
		Set("mode", lead.mode).Set("subtitles", subs).Set("resumed_from", g.began).Set("via", lead.via).
		Set("queue", []any{py.NewObject().Set("title", g.title).Set("src", g.item.Src).Set("kind", g.item.Kind).Set("duration", int(length))}).
		Set("group", append(rows, g.skipped...)).Set("leader", leads)}
}

// tick is the service's look at it: what it logs, and where the video is, remembered as the
// queue's is.
func (g *broadcast) tick() {
	g.mu.Lock()
	state, _ := g.overall()
	lead := g.leader()
	all := !slices.ContainsFunc(g.members, func(m *member) bool { return !m.left })
	g.mu.Unlock()
	if all {
		defer g.release()
	}
	if state != g.state {
		g.state = state
		beamlog.LogSafe("cast", "INFO", fmt.Sprintf("broadcast: %s (%s, on %d TVs)", state, g.item.Kind, len(g.members)), "")
	}
	switch {
	case state == "playing" && lead != nil:
		g.seen = true
		if now := g.now(); now.Sub(g.saved) > saveEvery {
			g.saved = now
			g.savePosition()
		}
	case state == "idle" && !g.forgotten:
		g.forgotten = true
		g.kept(g.positions.Forget(g.item.Src))
	}
}

func (g *broadcast) savePosition() {
	g.mu.Lock()
	lead := g.leader()
	// Only a position its stream still bears out is saved, whoever leads (#625)
	if lead == nil || !lead.going() || !lead.positionTrusted(g.now()) || !g.seen || g.forgotten {
		g.mu.Unlock()
		return
	}
	at, length := lead.sure(), g.length
	if lead.jump || lead.jumping {
		at = g.from
	}
	if length == 0 {
		length = lead.length
	}
	g.mu.Unlock()
	if length > 0 && at > length-resumeTail {
		g.kept(g.positions.Forget(g.item.Src))
	} else {
		g.kept(g.positions.Remember(g.item.Src, at, length))
	}
}

// ---------- commands, on the service's goroutine ----------

// wait has the members look at what they should be doing, and waits, not for ever, until all
// have done it.
func (g *broadcast) wait(done func(*member) bool, limit time.Duration) {
	for _, m := range g.members {
		m.poke()
	}
	late := time.After(limit)
	for {
		g.mu.Lock()
		busy := slices.ContainsFunc(g.members, func(m *member) bool { return !done(m) })
		g.mu.Unlock()
		if !busy {
			return
		}
		select {
		case <-g.took:
		case <-late:
			return
		}
	}
}

// caughtUp says whether a member has done what the commands so far asked. One that isn't playing
// yet looks when it gets there.
func (g *broadcast) caughtUp(m *member) bool { return m.left || !m.following || m.turn == g.turn }

// pause pauses every TV, or has them go on. One that's still getting ready waits when paused,
// and joins where the others are.
func (g *broadcast) pause(paused bool) {
	if g.ctx.Err() != nil {
		return
	}
	g.mu.Lock()
	g.paused = paused
	g.pauses++
	g.turn++
	for _, f := range g.formats {
		if f.sent != nil && f.sent.Shared != nil {
			f.sent.Shared.pause(paused)
		}
	}
	g.mu.Unlock()
	g.wait(g.caughtUp, g.pace.command)
}

// seek takes every TV to another place: `where` is a time, or how far from the leader.
func (g *broadcast) seek(where string) error {
	g.mu.Lock()
	to := g.from
	if lead := g.leader(); lead != nil {
		to = g.where(lead)
	}
	length := g.length
	if lead := g.leader(); length == 0 && lead != nil {
		length = lead.length
	}
	g.mu.Unlock()
	if relativeRe.MatchString(where) {
		by, _ := strconv.Atoi(where)
		to += float64(by)
	} else if t, ok := dlna.Seconds(where); ok {
		to = float64(t)
	} else {
		return refusal("can't read " + py.Repr(where) + " as a time")
	}
	if length > 0 {
		to = min(to, length-3)
	}
	g.mu.Lock()
	g.onward = forward(where)
	g.mu.Unlock()
	return g.seekTo(max(0, to), nil)
}

// resync takes the others to where the leader is.
func (g *broadcast) resync() error {
	g.mu.Lock()
	lead := g.leader()
	if lead == nil || !lead.going() {
		g.mu.Unlock()
		return refusal("no TV in the broadcast is playing yet")
	}
	to, stays := g.where(lead), lead
	if lead.mode == "stream" || lead.jump { // the conversion starts over, for it too; or it isn't there yet
		stays = nil
	}
	g.onward = false
	g.mu.Unlock()
	g.log("INFO", "broadcast: resync to "+clock(to)+", where "+lead.name+" is")
	return g.seekTo(to, stays)
}

// seekTo takes every TV there, but for one that stays where it is. A conversion starts over from
// there, once for each format; a TV that hasn't got the video yet starts there. It names those that
// refuse in time: one that's slower to answer than a command may take counts as neither refused nor done.
func (g *broadcast) seekTo(to float64, stays *member) error {
	g.mu.Lock()
	g.from = to
	for _, f := range g.formats {
		if f.video.live() { // it starts over where the stream is now, its start then 0
			g.from = 0
		}
	}
	g.turn++
	for cast, f := range g.formats {
		if f.video != nil && f.video.convert != nil && g.ctx.Err() == nil {
			g.send(f, cast)
		}
	}
	for _, m := range g.members {
		m.jump = m != stays // one that hasn't got the video forgets it, and starts there
		m.refusedJump = false
	}
	g.mu.Unlock()
	g.wait(g.caughtUp, g.pace.command)
	g.mu.Lock()
	defer g.mu.Unlock()
	var refused []string
	for _, m := range g.members {
		if m.refusedJump {
			refused = append(refused, m.name)
		}
	}
	if len(refused) > 0 {
		return refusal(strings.Join(refused, ", ") + noJump)
	}
	return nil
}

// stop stops every TV, and lets go of all that the broadcast holds. One that's still getting
// ready never plays.
func (g *broadcast) stop(limit time.Duration) {
	if g.ctx.Err() != nil {
		return
	}
	g.savePosition()
	g.cancel()
	g.wait(func(m *member) bool { return m.left }, limit)
	g.release()
}

// release lets go of what the TVs fetched: the conversions, and what was made of them.
func (g *broadcast) release() {
	if g.released {
		return
	}
	g.released = true
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, f := range g.formats {
		if f.sent != nil {
			f.sent.Back()
		}
		if f.video != nil {
			os.RemoveAll(f.video.dir)
		}
	}
	g.server.ForgetRelays()
}

// ---------- one TV ----------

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

// Only recent flow supports using a local estimate to guide other TVs, save a checkpoint,
// or infer completion. The lock is held.
func (m *member) positionTrusted(now time.Time) bool {
	return m.flow.until.IsZero() || m.flow.recent(now)
}

// now is its state for clients: once the broadcast is stopped it's stopped, even if it takes its
// TV a while. The lock is held.
func (m *member) now() (state, message string) {
	if m.g.ctx.Err() != nil && !ended(m.state) {
		return "stopped", ""
	}
	return m.state, m.message
}

// sure is where the TV last said it was, or was taken to, without what status has counted on to
// since: what's kept to resume from, and whether the video is over, go by this. The lock is held.
func (m *member) sure() float64 { return m.at - m.ahead }

// where is its position at this moment, for others to be taken to: from sure, on by the time since,
// however long the TV doesn't say where it is, but for a pause; or where it holds, until the TV's
// clock comes on to it, as clients are told (#664). The lock is held.
func (m *member) where() float64 {
	if m.held {
		return m.at
	}
	return m.ranOn(m.sure() + m.on)
}

// ranOn is where it is now if it was at `at` when seen. The lock is held.
func (m *member) ranOn(at float64) float64 {
	now := m.g.now()
	played := max(0, now.Sub(m.seen))
	if !m.flow.until.IsZero() {
		played = m.flow.elapsed(m.seen, now)
	}
	if !m.stand.IsZero() { // up to standsFor from the stand's start, a resume's too
		played = min(played, max(0, standsFor-m.seen.Sub(m.stand)))
	}
	if !m.midRun.IsZero() { // up to runOn from its last moving look (#664)
		played = min(played, runOn)
	}
	return m.advanced(at, played)
}

// shown is where clients are told it is: where the TV last said; or while an LG's clock stands at
// 0:00 after the load, as it plays, where it is since its PLAYING was believed (#636); or through
// graceSeek after a seek it took as it played or a resume, where it is since, up to seekRunsFor
// (#645). The lock is held.
func (m *member) shown() float64 {
	switch {
	case !m.eased.IsZero():
		played := min(max(0, m.g.now().Sub(m.eased)), easesFor(m.at, m.easesTo))
		return m.advanced(m.at, time.Duration(float64(played)*easePace))
	case !m.midRun.IsZero(): // it stays where it was until the count has come to it (#666)
		return max(m.at, m.where())
	case !m.stand.IsZero():
		return m.ranOn(m.at)
	case !m.goesOn.IsZero():
		return m.advanced(m.at, min(max(0, m.g.now().Sub(m.goesOn)), seekRunsFor))
	}
	return m.at
}

// stopsEasing has the slow count stay where it came to: the TV hasn't said it's there. It's still
// ahead of the TV as before, for what that says next. The lock is held.
func (m *member) stopsEasing() {
	if !m.eased.IsZero() && m.goesOn.IsZero() {
		at := m.shown()
		m.at, m.ahead, m.easesTo = at, m.ahead+at-m.at, at
	}
}

// ease is as the queue player's. The lock is held.
func (m *member) ease(sure, shown float64, now time.Time, runs bool) {
	m.at, m.ahead, m.eased, m.easesTo = shown, shown-sure, now, easesTo(sure, runs)
}

func (m *member) advanced(at float64, played time.Duration) float64 {
	if m.state == "playing" {
		at += played.Seconds()
	}
	if m.length > 0 {
		at = min(at, m.length)
	}
	return at
}

// where is the leader's position, or where it's being taken to. The lock is held.
func (g *broadcast) where(lead *member) float64 {
	if lead.jump || lead.jumping {
		return g.from
	}
	return lead.where()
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
func (m *member) moved(at float64) {
	m.do(func() {
		m.at, m.ahead, m.on, m.seen, m.stand, m.held = at, 0, 0, m.g.now(), time.Time{}, false
		m.midRun, m.wentOn, m.goesOn, m.eased = time.Time{}, time.Time{}, time.Time{}, time.Time{}
		m.pausing = pausing{open: true}
	})
}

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

func (m *member) run() {
	defer m.leave()
	defer func() {
		if r := recover(); r != nil {
			m.g.crash("broadcast", r, debug.Stack())
			m.giveUp()
			m.set("error", "something went wrong in Beam; see: beam logs")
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
			m.do(func() { m.taken.onward = g.onward })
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

// look follows the TV, as the queue's player follows its own.
func (m *member) look() {
	g := m.g
	l := m.tv.screen.look()
	if m.jumps() {
		return
	}
	if l.state == "?" {
		m.clock.sameSince = time.Time{}
		m.do(m.stopsEasing)
		if m.unknowns++; m.unknowns > looksLost || l.gone {
			m.fail(errors.New("Lost the TV"), "lost")
		}
		return
	}
	m.unknowns = 0
	settled, stopped := g.now().After(m.graceEnd), m.cast() && l.state == "STOPPED"
	if m.state == "starting" {
		why := m.refused()
		now := g.now()
		since := now.Sub(m.graceEnd.Add(-graceLoad)).Seconds()
		var at float64
		var known bool
		if l.state == "PLAYING" {
			at, known, _ = m.tv.screen.place()
		}
		plays := m.clock.news(l, at, known, m.lg(), now, since) || m.clock.movesOn(m.tv.screen, l)
		if g.server.Debug {
			m.clock.note(l, func(level, line string) { g.log(level, "broadcast: "+m.name+": "+line) })
		}
		fetched := m.fetched()
		now = g.now()
		switch {
		case !plays && loading(l.state) && fetched.flowing(now): // it plays, as the player's
			m.stuck = true
			m.do(func() {
				m.pending, m.owes = 0, true
				m.at, m.seen = m.offset+now.Sub(fetched.First).Seconds(), now
				m.flow.until = fetched.Last.Add(flowGap)
				m.state, m.message = "playing", ""
			})
			if g.server.Debug {
				g.log("INFO", "broadcast: "+m.name+": starting: the TV fetches the stream as it plays it, so it plays")
			}
		case plays:
			var from time.Time // when it said PLAYING, its clock standing at 0:00 since (#636)
			if m.pending > 0 {
				for try := 0; try < 3 && !m.tv.screen.seek(m.pending); try++ {
					pause(g.ctx, g.pace.look)
				}
				m.clock.from = m.pending - m.offset // as for a jump
				m.doubts()
				m.clock.sameSince = time.Time{}
			} else if l.state == "PLAYING" && known {
				m.clock.observe(at, g.now())
				if m.lg() {
					from = m.clock.stands()
				}
			}
			m.pending, m.owes = 0, true // and it may have been paused since
			if !from.IsZero() {
				m.do(func() { m.seen, m.stand = from, from }) // it plays from when it said so
			} else {
				m.moved(m.at)
			}
			m.set("playing", "")
		case why != nil:
			m.tv.screen.stop()
			m.fail(why, "refused")
		case stopped && l.why == "ERROR":
			m.fail(errors.New("The Cast device couldn't play the video"), "refused")
		case stopped && l.why == "FINISHED" && m.mode != "app" && settled:
			m.set("finished", "") // a short one, over between two looks
		case now.After(m.deadline):
			m.tv.screen.stop()
			if why = g.server.Refused(); why != nil {
				m.fail(why, "refused")
				return
			}
			if fetched.Bytes > 0 { // so it isn't the firewall
				m.fail(errors.New("The TV fetched the start of the video but didn't play it"), "didn't start")
				return
			}
			m.fail(errors.New("The TV didn't start playing. If it never fetched the video, run: beam firewall"), "didn't start")
		}
		return
	}
	if m.stuck { // use stream reads until the TV's clock starts moving
		fetched := m.fetched()
		m.do(func() {
			now := g.now()
			m.at = m.advanced(m.at, m.flow.observe(fetched, m.seen, now))
			m.seen = now
		})
	}
	switch {
	case l.state == "PLAYING" || l.state == "PAUSED_PLAYBACK" || loading(l.state):
		m.idles = 0
		var at, length float64
		var known bool
		early := !settled && !m.goesOn.IsZero() && l.state == "PLAYING" && m.state == "playing" && !m.stuck
		if early { // as for the queue's player (#666)
			if at, known, length = m.tv.screen.place(); known {
				now := g.now()
				var runs, waits bool
				m.do(func() { runs, waits = m.taken.says(m.offset+at, now) })
				if waits {
					m.do(func() {
						if shown := m.shown(); math.Floor(shown) > math.Floor(m.sure()) {
							m.ease(m.sure(), shown, now, true)
						}
					})
				}
				if runs {
					if to, ok := m.taken.further(m.length); ok && m.tv.screen.seek(to) {
						g.log("INFO", "broadcast: "+m.name+" landed before where it was; on to "+clock(to))
						m.moved(m.offset + at) // that's its old place now
						m.jumped(to)
						return
					}
					settled, m.graceEnd = true, time.Time{}
				}
			}
		}
		inLoad := !settled && m.loadGrace && l.state != "PAUSED_PLAYBACK"
		if inLoad { // as for the queue's player: once its clock is seen to run near the new video's start (#719)
			at, known, length = m.tv.screen.place()
			now := g.now()
			since := now.Sub(m.graceEnd.Add(-graceLoad)).Seconds()
			if !known {
				return
			}
			if at > max(0, m.at-m.offset)+since+1 || m.wentOn.IsZero() && !(m.clock.have && at > m.clock.from) {
				m.clock.observe(at, now)
				return
			}
		}
		if !settled && !inLoad {
			if m.pausing.early && l.state == "PAUSED_PLAYBACK" && m.state == "paused" {
				if at, known, _ := m.tv.screen.place(); known {
					m.do(func() {
						if shown, goes := m.pausing.at(m.at, m.offset+at, false); goes {
							m.at, m.ahead, m.on = shown, shown-(m.offset+at), 0
						}
					})
				}
			}
			return
		}
		if !early && !inLoad {
			at, known, length = m.tv.screen.place()
		}
		if known && m.stuck && at-m.clock.from >= 2 {
			m.stuck = false // its clock runs after all
		}
		now := g.now()
		var estimate time.Duration
		var fetched Fetch
		var stalled bool
		// while its clock stands at 0:00 after the load (or it doesn't say where it is), as it
		// plays, it counts on from its PLAYING; once that moves, or it says otherwise, or that's
		// past, it goes by the TV's again
		standing := !m.stand.IsZero() && l.state == "PLAYING" && (!known || at < 1) && !m.stuck && now.Sub(m.stand) <= standsFor
		advanced, back := false, known && m.clock.have && at < m.clock.from
		if known && !m.stuck {
			advanced = m.clock.observe(at, now)
			if settled && l.state == "PLAYING" && m.state == "playing" && m.mode == "stream" && !standing { // (a stand counts on by itself)
				fetched = m.fetched()
				estimate, stalled = m.clock.stalled(now, fetched)
			}
		}
		if l.state != "PLAYING" || m.state != "playing" || !known {
			m.clock.sameSince = time.Time{}
		}
		if stalled {
			m.stuck = true
		}
		m.do(func() {
			shown, paused, eased := m.shown(), m.state == "paused", !m.eased.IsZero()
			if !m.eased.IsZero() && (known || l.state != "PLAYING") {
				m.at, m.ahead, m.eased = shown, m.ahead+shown-m.at, time.Time{}
			} else if !known {
				m.stopsEasing()
			}
			if !standing && !m.stand.IsZero() {
				if l.state == "PAUSED_PLAYBACK" && m.state == "playing" { // from its own remote: where it was said to be (#645)
					at := m.shown()
					m.at, m.ahead, m.seen, m.held, m.heldMid = at, m.ahead+at-m.at, now, true, false
				}
				m.stand = time.Time{}
			}
			if m.held && known && (m.offset+at >= m.at-1 || m.heldMid && !holds(m.at, m.offset+at)) {
				m.held = false // the TV's clock has come on to where it was said to be, or was taken elsewhere
			}
			if advanced {
				m.wentOn = now
			} else if back {
				m.wentOn = time.Time{} // taken back: it isn't seen to run on from there yet
			}
			// An LG that says it's loading mid-play, its clock standing where it last moved, plays
			// on: it counts on from the look it moved at, up to runOn, as the queue's player does
			// (#664), and through a look that doesn't say where it is. Once its clock moves, it goes
			// by it, unless that's a little behind (holds): then it stays there until the TV's clock
			// comes on to it. Paused, it stays there too.
			mid := m.lg() && m.state == "playing" && loading(l.state) && known && !m.stuck && !m.held &&
				m.stand.IsZero() && m.flow.until.IsZero() && m.offset+at == m.sure() &&
				(!m.midRun.IsZero() || !m.wentOn.IsZero() && now.Sub(m.wentOn) <= runOn) // (one that stood longer had stopped)
			if mid {
				if m.midRun.IsZero() {
					m.midRun, m.seen = m.wentOn, m.wentOn
					m.at = max(shown, m.offset+at) // (a hold may have ended in this look, or a wait)
					m.ahead, m.on = m.at-(m.offset+at), 0
				}
			} else if !m.midRun.IsZero() && (known || l.state == "PAUSED_PLAYBACK") {
				counted := shown
				m.midRun = time.Time{}
				if !known || holds(counted, m.offset+at) {
					m.at, m.ahead, m.seen, m.held, m.heldMid = counted, m.ahead+counted-m.at, now, true, true
				}
			}
			if l.state == "PLAYING" { // or from its own remote
				if m.state != "playing" {
					m.held, m.wentOn = false, time.Time{} // what its clock says goes, as for the queue's player
				}
				m.state = "playing"
			} else if l.state == "PAUSED_PLAYBACK" {
				if m.state == "playing" {
					m.pausing = pausing{}
				}
				m.state = "paused"
			}
			if stalled {
				m.at, m.ahead, m.on, m.seen, m.held, m.goesOn = m.offset+at+estimate.Seconds(), 0, 0, now, false, time.Time{}
				if m.length > 0 {
					m.at = min(m.at, m.length)
				}
				m.flow = flowClock{until: fetched.Last.Add(flowGap)}
			} else if known && !m.stuck && !standing && !m.held && !mid { // (paused in a stand, a TV clock still at 0:00 isn't where it is)
				tv := m.offset + at
				m.at, m.ahead, m.on, m.seen, m.goesOn = tv, 0, 0, now, time.Time{} // what it says goes again (#645)
				if eased && !advanced && shown < tv+3 && m.state == "playing" {
					shown = min(shown, tv+1.99) // its clock stopped: back to the second after it
				}
				// to the second it says, as for the queue's player (#666)
				switch {
				case m.state == "paused" && paused:
					m.at, _ = m.pausing.at(shown, tv, true)
					m.ahead = m.at - tv
				case m.state == "paused": // just now, on its own remote
					m.pausing = pausing{said: true, tv: tv}
					if shown > tv && stays(shown, tv) {
						m.at, m.ahead = shown, shown-tv
					}
				case m.state == "playing" && !m.cast() && shown < tv+2 && (shown >= tv+1 || eased && shown > tv+0.5):
					m.ease(tv, shown, now, advanced) // until the TV is there
				}
				m.flow = flowClock{}
			} else if known && m.held && m.ahead > 0 { // status stands there still; the TV has said where it is
				m.ahead = m.at - (m.offset + at)
			}
			if settled && length > 0 && m.mode != "stream" {
				m.length = length
			}
		})
	case l.state == "STOPPED" || l.state == "NO_MEDIA_PRESENT":
		if !m.stand.IsZero() || !m.goesOn.IsZero() || !m.eased.IsZero() {
			m.do(func() { m.stand, m.goesOn, m.eased = time.Time{}, time.Time{}, time.Time{} }) // it goes by the TV's clock again (#636, #645)
		}
		if !settled {
			return
		}
		if m.idles++; m.idles >= looksIdle {
			m.over(l)
		}
	}
}

// fetched is what the TV has fetched of its conversion, as for the queue's player.
func (m *member) fetched() Fetch {
	if m.mode != "stream" {
		return Fetch{}
	}
	m.g.mu.Lock()
	sent := m.g.formats[m.cast()].sent
	m.g.mu.Unlock()
	if m.own != nil {
		sent = m.own
	}
	if sent != nil {
		return sent.Fetched(m.ips...)
	}
	return Fetch{}
}

// refused is why ffmpeg gave up on the link, as for the queue's player.
func (m *member) refused() *Error {
	m.g.mu.Lock()
	sent := m.g.formats[m.cast()].sent
	m.g.mu.Unlock()
	if m.own != nil {
		sent = m.own
	}
	if m.mode == "stream" && sent != nil && sent.Failed(m.ips...) {
		return m.g.server.Refused()
	}
	return nil
}

// over is for a TV that has stopped: at the end of the video, or because somebody stopped it or
// another app took over.
func (m *member) over(l looked) {
	if why := m.refused(); why != nil {
		m.fail(why, "refused")
		return
	}
	m.g.mu.Lock()
	sent := m.g.formats[m.cast()].sent
	nearEnd := m.length > 0 && m.sure() >= m.length-30 && m.positionTrusted(m.g.now())
	m.g.mu.Unlock()
	all := m.own != nil && m.own.Done()
	if m.mode == "stream" && m.own == nil {
		brokeOff := false
		if brokeOff, all = sent.Shared.end(m.ips); brokeOff && (!nearEnd || m.stuck) {
			m.fail(errors.New("The conversion stopped partway through"), "conversion failed")
			return
		}
	}
	seen := nearEnd || all
	if m.cast() { // a Cast device says, but for its YouTube app, which may not
		seen = l.why == "FINISHED" || l.why == "" && m.mode == "app" && nearEnd && !l.taken
	}
	switch {
	case seen:
		m.set("finished", "")
	case m.cast() && l.why == "ERROR":
		m.fail(errors.New("The Cast device stopped playing the video"), "stopped playing it")
	default:
		m.set("stopped", "Stopped on the TV")
	}
}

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

// ---------- the player's side ----------

// steer does a command that's for a broadcast, or starts one. done is false when it's the
// queue's.
func (p *queuePlayer) steer(cmd string, args []any, opts *py.Object) (done bool, err error) {
	starts := cmd == "play" || cmd == "add"
	if starts && py.Truthy(opts.Get("group")) {
		return true, p.startBroadcast(args, opts)
	}
	g := p.group
	if g == nil {
		if cmd == "resync" {
			return true, refusal("nothing is being broadcast; start with: cast play <file|link> --to A,B (or --all)")
		}
		return false, nil
	}
	g.mu.Lock()
	state, _ := g.overall()
	g.mu.Unlock()
	switch {
	case starts || cmd == "clear": // the queue takes over
		p.endBroadcast(p.pace.command)
		return false, nil
	case cmd == "resync":
		return true, g.resync()
	case cmd == "pause", cmd == "toggle" && state == "playing":
		g.pause(true)
	case cmd == "resume", cmd == "toggle":
		if active(state) {
			g.pause(false)
		} else { // stopped, finished or failed: again, from where it was
			p.again(g, false)
		}
	case cmd == "seek":
		where, err := argument(args, 0)
		if err != nil || !active(state) {
			return true, err
		}
		return true, g.seek(where)
	case cmd == "stop":
		g.stop(g.pace.command)
	case cmd == "restart": // its place is forgotten once it's stopped, which remembers it
		p.endBroadcast(p.pace.command)
		p.kept(p.positions.Forget(g.item.Src))
		p.again(g, true)
	default:
		return true, refusal("a broadcast plays one video; play something on one TV to use the queue")
	}
	return true, nil
}

func (p *queuePlayer) startBroadcast(args []any, opts *py.Object) error {
	if len(args) != 1 {
		return refusal("a broadcast plays one video at a time")
	}
	src, err := argument(args, 0)
	if err != nil {
		return err
	}
	if isLibrary(src) {
		return refusal("a broadcast plays files and links; play a library item on one TV")
	}
	if !slices.ContainsFunc(listed(opts.Get("group")), func(x any) bool { return text(py.AsObject(x).Get("host")) != "" }) {
		return refusal("none of those TVs can take a video")
	}
	p.endBroadcast(p.pace.command)
	p.savePosition()
	p.halt()
	if p.state = "idle"; len(p.items) > 0 { // the queue stays, for later
		p.state = "stopped"
	}
	p.message = ""
	p.group = p.newBroadcast(p.newItem(src, opts), opts, false)
	p.group.start()
	return nil
}

func (p *queuePlayer) again(g *broadcast, fromStart bool) {
	p.endBroadcast(p.pace.command)
	it := g.item
	p.group = p.newBroadcast(it, g.to, fromStart)
	p.group.start()
}

func (p *queuePlayer) endBroadcast(limit time.Duration) {
	if p.group != nil {
		p.group.stop(limit)
		p.group = nil
	}
}
