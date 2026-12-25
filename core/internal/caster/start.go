package caster

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"runtime/debug"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/route"
)

// forget is what was known of the video that was last on, and of a jump to its place. Two things stay:
//   - asked.owes: the same video may be tried another way, and the pause was asked of that too.
//   - saves: it's when places were last kept and whether the queue could be, whichever video is on.
func (p *queuePlayer) forget() {
	p.on = queueOn{}
	p.pos.goesTo(0)
	p.asked.pending, p.asked.jumps = 0, false
	p.heard.idles, p.heard.unknowns = 0, 0
}

// halt stops the TV, and getting ready or sending whatever we were, for somebody who asked for that or for
// another video.
func (p *queuePlayer) halt() { p.halts(screen.stop) }

// letGo is halt for what the caster does by itself: a TV that plays another sender's video by now is
// left alone (#744).
func (p *queuePlayer) letGo() { p.halts(screen.stopOurs) }

func (p *queuePlayer) halts(stop func(screen)) {
	if p.unconfirmed != nil {
		// The old URI may belong to another sender by the time an explicit
		// stop arrives. Check the exact load on each side independently.
		stop = func(s screen) {
			ctx, cancel := context.WithTimeout(context.Background(), sayWait)
			defer cancel()
			stopExact(ctx, s, p.attempt.uri, "discard")
		}
	}
	if p.attempt != nil && !p.attempt.again && (p.state == "starting" || p.state == "playing" || p.state == "paused") {
		stop(p.tv.screen)
	}
	p.takeBack()
}

// takeBack ends the attempt: the TV can fetch nothing more of it.
func (p *queuePlayer) takeBack() {
	if q := p.unconfirmed; q != nil {
		p.unconfirmed = nil
		q.abortStage()
		p.leave(q.tv.screen)
		p.retireMove()
	}
	p.releaseExcept(nil)
}

func (p *queuePlayer) releaseExcept(keep []string) {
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
	p.server.forgetExcept(keep)
	if a.video != nil {
		os.RemoveAll(a.video.dir)
	}
}

// start plays a video of the queue. to is a command's options, which name the TV it means (its
// address, its name for beam, and the way videos reach it); nil stays on the queue's.
func (p *queuePlayer) start(n int, fromStart bool, to *py.Object) {
	p.halt()
	p.asked.owes = false
	if p.tvGone() {
		if p.asked.waits { // else it's another queue, for a TV of its own
			p.note = "the TV " + p.tv.name + " isn't in the settings any more; playing on " + cmp.Or(text(to.Get("tv")), "the default one") + " instead"
			p.log("WARN", p.note)
		}
		p.tv = tv{via: "dlna"}
	}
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
			p.tv = tv{host: host, via: via}
		}
		// An explicit target can have a new name even when its address is unchanged.
		p.tv.name = text(to.Get("tv"))
	}
	if p.asked.waits && (n != p.index || fromStart) {
		// The held place only belongs to the film the message replaced.
		p.forget()
	}
	p.index = n
	p.history = p.recentSession(p.items[n])
	from := -1
	if fromStart || p.items[n].fromStart {
		from = 0
	} else if p.asked.waits && p.on.played {
		from = int(p.sure()) // held by message, even within the usual resume margins
	}
	p.getReady("Getting ready…", p.items[n], from)
	p.saveQueue()
}

// tvGone is whether a queue from its file waits for a TV that the settings no longer have.
func (p *queuePlayer) tvGone() bool {
	return p.tv.name != "" && p.tv.host == "" && !p.finder.known(p.tv.name)
}

// Note is what whoever gave the last command should know, though it was done; "" for nothing.
func (p *queuePlayer) Note() string {
	said := p.note
	p.note = ""
	return said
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
	if was.host == "" { // the client didn't say: it's older, or found no TV; or the queue comes from its file
		t, err := p.finder.where(a.ctx, was.name)
		if err != nil {
			failed(fmt.Errorf("can't find the TV%w", err))
			return
		}
		was = t
	}
	// A queued item may start hours after it was added.
	if remoteReceiver(was.name, was.host) && !forApp(it, was.cast()) {
		failed(route.ErrMedia)
		return
	}
	// Check a media server again at the instant this queue item is selected.
	// Use the local copy, never retain a signed URL in the queue or history.
	if it.Kind == "library" {
		var err error
		if it.resolved, err = p.prep.resolveLibrary(a.ctx, it, note); err != nil {
			failed(err)
			return
		}
	}
	var link *found
	if it.Kind == "url" && !forApp(it, was.cast()) {
		var err error
		note("Looking up the link…")
		if link, err = p.prep.lookUpItem(a.ctx, it); err != nil {
			failed(err)
			return
		}
	}
	t := &was
	if it.afterMessage {
		// Returning from a message must never run the wake path.
		if was.screen == nil || !was.screen.answers(a.ctx) {
			failed(errors.New("the TV no longer answers"))
			return
		}
	} else {
		var err error
		t, err = p.finder.find(a.ctx, was, note)
		if err != nil {
			failed(err)
			return
		}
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
	it.Duration, p.on.length = int(v.length), v.length
	p.pos.goesTo(float64(v.resume))
	p.on.resumed, p.on.subs, p.on.of, p.on.notice = v.resume, v.subs != "", v.of, v.notice
	switch {
	case v.app != "":
		p.on.mode = "app"
	case v.convert != nil:
		p.on.mode, p.on.offset = "stream", float64(v.resume)
	default:
		p.on.mode = "direct"
	}
	if v.convert == nil {
		p.asked.pending, p.asked.jumps = float64(v.resume), v.resume > 0
	}
	p.saveQueue()
	if err := p.serve(a); err != nil {
		p.fail(err)
		return
	}
	p.begin()
}

// begin hands the TV the video, and waits for it to start.
func (p *queuePlayer) begin() {
	if p.attempt.unasked && p.tv.screen.others() {
		p.takeBack()
		p.set("stopped", "Something else was started on the TV")
		return
	}
	if p.load() {
		p.set("starting", "Starting on the TV…")
		p.heard.starts(p.now().Add(startWait))
	}
}

// loadAgain has a player that has only just come up, and didn't take its first video, get it once
// more after a moment, as one that has just been woken gets that moment beforehand (#690). False
// for any other failure.
func (p *queuePlayer) loadAgain(err error) bool {
	var no *notTaken
	if !errors.As(err, &no) {
		return false
	}
	a, host := p.attempt, p.tv.host
	p.log("WARN", "the TV's player has only just come up and didn't take the video ("+no.why+"); giving it once more")
	a.again = true
	p.set("starting", "Starting on the TV…")
	p.getting.Add(1)
	go func() {
		defer p.getting.Done()
		if !pause(a.ctx, p.finder.settle) {
			return
		}
		p.finder.turns.free(a.ctx, host)
		p.post("load", func() {
			if p.attempt == a && a.ctx.Err() == nil {
				p.begin()
				a.again = false
			}
		})
	}()
	return true
}

// serve makes the video fetchable, for this TV alone.
func (p *queuePlayer) serve(a *attempt) (err error) {
	if it := p.current(); it != nil && it.Kind == "file" {
		a.fileAtLoad, _ = os.Stat(it.Src)
	}
	v := a.video
	if v.app != "" || v.remote != "" && v.subs == "" {
		return nil // the TV needs nothing from here
	}
	if a.base, a.closeDoor, err = p.server.openFor(p.tv.name, p.tv.host, p.tv.facing, p.tv.addresses); err != nil {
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
	var only []string
	for _, address := range p.tv.addresses {
		only = append(only, plainIP(address))
	}
	a.sent = &Sent{only: only, delay: p.current().delay, File: a.video.file, Convert: a.video.convert, Subs: a.video.subs, Cast: p.tv.cast()}
	p.server.Send(a.sent)
}

func (p *queuePlayer) media() handed {
	a, c := p.attempt, p.current()
	v := a.video
	h := handed{title: c.Title, app: v.app}
	if a.sent != nil && v.remote == "" {
		h.token = a.sent.token
	}
	switch {
	case v.app != "":
	case v.remote != "":
		h.url, h.mime, h.seekable = v.remote, v.mime, true
	case v.convert != nil:
		h.url, h.mime, h.live = a.base+a.sent.StreamPath(int(p.on.offset), p.now().Nanosecond()), v.convert.mime(), v.convert.Live
	default:
		h.url, h.mime, h.seekable = a.base+a.sent.FilePath(), MIME(v.file), true
	}
	if v.subs != "" {
		ext := "srt"
		if p.tv.cast() {
			ext = "vtt"
		}
		h.subs = a.base + a.sent.SubsPath(ext, p.on.offset)
	}
	if p.tv.cast() && p.on.mode == "direct" { // it can start further in by itself
		h.start, p.asked.jumps = p.asked.pending, false
	}
	return h
}

// load hands the TV the video. When it doesn't take it, that has been dealt with, and false
// comes back.
func (p *queuePlayer) load() bool {
	a, c := p.attempt, p.current()
	v := a.video
	h := p.media()
	a.uri = h.url
	late := p.tv.late
	p.tv.late = false
	err := p.tv.screen.load(h)
	switch {
	case err == nil:
		p.heard.loaded(p.now())
		return true
	case v.app != "": // its YouTube app didn't take it: as any other link, then
		if remoteReceiver(p.tv.name, p.tv.host) {
			p.fail(route.ErrMedia)
			return false
		}
		again := *c
		again.noApp = true
		p.getReady("Streaming the link instead…", again, int(p.pos.at))
		p.attempt.unasked = a.unasked
	case p.tv.cast() && p.inHD(false):
	case p.tv.cast():
		p.fail(errors.New("The Cast device refused the video: " + err.Error()))
	case late && p.loadAgain(err):
	default:
		p.fail(err)
	}
	return false
}

// inHD is for a video that went to a Cast device as it is, above 1080p, and didn't play: it's
// converted to 1080p, now and from now on. False when that isn't why. taken: the device took it, so what
// it was asked to replace is gone, and what's on it by the time this is ready came since.
func (p *queuePlayer) inHD(taken bool) bool {
	a, c, at := p.attempt, p.current(), int(p.pos.at)
	if c.hd || !a.video.uhd {
		return false
	}
	p.log("INFO", "the Cast device didn't play it above 1080p; converting it to 1080p")
	c.hd = true
	p.letGo()
	p.getReady("Converting it to 1080p for this Cast device…", *c, at)
	p.attempt.unasked = taken || a.unasked
	return true
}
