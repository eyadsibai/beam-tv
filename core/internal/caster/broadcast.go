package caster

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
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
	history *recent.Session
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
	fromStart bool // whatever is remembered

	ctx     context.Context // done once it's stopped
	cancel  context.CancelFunc
	formats map[bool]*format // for Google Cast, and for DLNA

	mu     sync.Mutex
	title  string
	length float64
	from   float64 // where a TV that's handed the video now starts
	began  int     // where the video was resumed from
	paused bool
	pauses int          // how often it was paused, or went on
	of     places.Media // which video it is
	notice string       // why it isn't gone on with from its place (placeLost)
	lost   bool         // it's been said
	turn   int          // of the commands: a member has its own, which says how far it has got

	took chan struct{} // a member has got further

	// the service's goroutine alone has these
	placed          bool // where it is has been saved
	state           string
	saved           time.Time
	seen, forgotten bool
	released        bool
	unasked         bool // its end is the service's: nobody asked for a stop (set before it's cancelled; its TVs read it then)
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
	g := &broadcast{item: it, fromStart: fromStart || it.fromStart, history: p.recentSession(it), to: to, title: it.Title, server: p.server, finder: p.finder, prep: p.prep, positions: p.positions, log: p.log,
		crash: p.crash, kept: p.kept, now: p.now, pace: p.pace, formats: map[bool]*format{false: {}, true: {}}, took: make(chan struct{}, 1)}
	g.ctx, g.cancel = context.WithCancel(context.Background())
	g.changed = func() {
		p.post("broadcast", func() {
			if p.group == g {
				g.tick()
			}
		})
	}
	if it.Kind == "url" && !it.Transcode && !it.Audio {
		g.video = youtubeVideo(it.Src)
	}
	if !fromStart && !it.fromStart {
		g.began = p.prep.resumeAt(it)
	}
	g.from = float64(g.began)
	// Both formats are made from one look at the link
	g.link = sync.OnceValues(func() (*found, error) {
		if it.Kind != "url" {
			return nil, nil
		}
		return g.prep.lookUpItem(g.ctx, it)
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
		m.device.ips = []string{m.host}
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
		f.err = errors.New("something went wrong in Rimokon; see: rimokon logs") // unless it gets to the end of this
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
			if m.device.answered {
				target = target.And(CastTarget(m.device.model, m.kind))
			}
			g.mu.Unlock()
		}
	}
	link, err := g.link()
	if err != nil {
		return err
	}
	g.mu.Lock()
	began := g.began // (the other format may have found that it's of another file)
	g.mu.Unlock()
	v, err := g.prep.prepareFor(g.ctx, g.item, link, target, began, g.fromStart, note)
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
	g.of = v.of
	if v.notice != "" && !g.lost { // nothing has gone out from the place that's lost
		if g.from == float64(g.began) {
			g.from = 0
		}
		g.notice, g.began, g.lost = v.notice, 0, true
	}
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
				expect = append(expect, m.device.ips)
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
			if m.on.mode != "tvapp" && (going && m.going() && m.positionTrusted(now) || !going && m.state == "starting") {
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
		rows = append(rows, row(m.name, m.kind, m.via, state, message, m.on.mode, m.shown(), m.on.length))
	}
	length := g.length
	if length == 0 {
		length = lead.on.length
	}
	subs := false
	for _, f := range g.formats {
		subs = subs || f.sent != nil && f.sent.Subs != ""
	}
	began := g.began
	if lead.on.keeps > 0 { // it wasn't taken there
		began = 0
	}
	places := func() (leader int, tvs []int) {
		g.mu.Lock()
		defer g.mu.Unlock()
		for _, m := range g.members {
			tvs = append(tvs, int(m.shown()))
		}
		return int(lead.shown()), tvs
	}
	st := status{Host: lead.host, TV: lead.name, Via: lead.via, places: places, State: py.NewObject().
		Set("state", state).Set("message", message).Set("waiting", false).Set("index", 0).
		Set("title", g.title).Set("src", g.item.Src).Set("kind", g.item.Kind).
		Set("position", int(lead.shown())).Set("duration", int(length)).
		Set("mode", lead.on.mode).Set("subtitles", subs).Set("resumed_from", began).Set("via", lead.via).
		Set("queue", []any{py.NewObject().Set("title", g.title).Set("src", g.item.Src).Set("kind", g.item.Kind).Set("duration", int(length))}).
		Set("group", append(rows, g.skipped...)).Set("leader", leads)}
	if g.live() {
		st.State.Set("live", true)
	}
	return st
}

// tick is the service's look at it: what it logs, and where the video is, remembered as the
// queue's is.
func (g *broadcast) tick() {
	g.mu.Lock()
	state, _ := g.overall()
	lead := g.leader()
	all := !slices.ContainsFunc(g.members, func(m *member) bool { return !m.part.left })
	g.mu.Unlock()
	if all {
		defer g.release()
	}
	if state != g.state {
		g.state = state
		rimokonlog.LogSafe("cast", "INFO", fmt.Sprintf("broadcast: %s (%s, on %d TVs)", state, g.item.Kind, len(g.members)), "")
	}
	switch {
	case state == "playing" && lead != nil:
		g.seen = true
		if now := g.now(); now.Sub(g.saved) > saveEvery || g.item.fromStart && !g.placed {
			g.saved = now
			g.savePosition()
		}
	case state == "idle" && !g.forgotten:
		g.forgotten = true
		g.keep(0, true)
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
	at := lead.sure()
	if lead.order.jump || lead.order.jumping {
		at = g.from
	} else if at < lead.on.keeps {
		g.mu.Unlock()
		return
	}
	g.mu.Unlock()
	g.keep(at, false)
}

// live is whether it's a live stream, once it's ready. The lock is held.
func (g *broadcast) live() bool {
	for _, f := range g.formats {
		if f.video.live() {
			return true
		}
	}
	return false
}

// keep is as the queue's player's.
func (g *broadcast) keep(at float64, ended bool) {
	g.mu.Lock()
	of, length, live := g.of, g.length, g.live()
	if lead := g.leader(); length == 0 && lead != nil {
		length = lead.on.length
	}
	g.mu.Unlock()
	if live {
		return
	}
	err := g.positions.seen(g.item, of, at, length, ended)
	g.kept(err)
	g.placed = g.placed || err == nil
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
func (g *broadcast) caughtUp(m *member) bool {
	return m.part.left || !m.part.following || m.order.turn == g.turn
}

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
	if g.live() && g.item.Audio {
		g.mu.Unlock()
		return refusal(noJumpLive)
	}
	to := g.from
	if lead := g.leader(); lead != nil {
		to = g.where(lead)
	}
	length := g.length
	if lead := g.leader(); length == 0 && lead != nil {
		length = lead.on.length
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
	if lead.on.mode == "stream" || lead.order.jump { // the conversion starts over, for it too; or it isn't there yet
		stays = nil
	}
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
		m.order.jump = m != stays // one that hasn't got the video forgets it, and starts there
		m.order.refusedJump = false
	}
	g.mu.Unlock()
	g.wait(g.caughtUp, g.pace.command)
	g.mu.Lock()
	defer g.mu.Unlock()
	var refused []string
	for _, m := range g.members {
		if m.order.refusedJump {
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
	g.wait(func(m *member) bool { return m.part.left }, limit)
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
	g.notice = ""
	state, _ := g.overall()
	g.mu.Unlock()
	for _, m := range g.members {
		m.do(func() {
			if saysHeldJump(m.message) {
				m.message = ""
			}
		})
	}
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
		for _, m := range g.members { // a failure has been seen, as the queue's has
			m.do(func() {
				if m.state == "error" {
					m.state, m.message = "stopped", ""
				}
			})
		}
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
	if p.asked.waits { // no longer: it's as one that was stopped
		p.asked.waits = false
		p.saveQueue()
	}
	p.group = p.newBroadcast(p.newItem(src, opts), opts, false)
	p.group.start()
	return nil
}

func (p *queuePlayer) again(g *broadcast, fromStart bool) {
	p.endBroadcast(p.pace.command)
	it := g.item
	it.fromStart = it.fromStart && !g.placed
	p.group = p.newBroadcast(it, g.to, fromStart)
	p.group.start()
}

func (p *queuePlayer) endBroadcast(limit time.Duration) {
	if p.group != nil {
		p.group.stop(limit)
		p.group = nil
	}
}
