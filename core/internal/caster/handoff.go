package caster

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/route"
	"github.com/eyadsibai/rimokon/core/internal/shared/runtime"
)

// MovePlayback is deliberately a single request to an existing player. Neither
// starting a service from disk nor retrying a lost reply can prove ownership.
func MovePlayback(ctx context.Context, from, to string) (string, error) {
	if !config.IsName(from) || !config.IsName(to) {
		return "", errors.New("use exact saved TV names for a move")
	}
	dir, err := runtime.Dir("cast")
	if err != nil {
		return "", err
	}
	c, err := connect(dir, time.Second)
	if err != nil || c == nil {
		return "", errors.New("no active cast to move")
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(2 * time.Minute))
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	r, err := ask(c, request("handoff", nil, py.NewObject().Set("from", from).Set("to", to)))
	if err != nil || r.Get("ok") != true {
		if r != nil && text(r.Get("error")) != "" {
			return "", errors.New(text(r.Get("error")))
		}
		return "", errors.New("the move was interrupted; check both TVs before trying again")
	}
	return text(r.Get("note")), nil
}

// On says whether a cast from this computer is on the TV called name, and whether it's in that TV's
// own YouTube app, where the video plays without this computer.
func On(name string) (casting, inApp bool) {
	dir, err := runtime.Dir("cast")
	if err != nil {
		return false, false
	}
	c, err := connect(dir, time.Second)
	if err != nil || c == nil {
		return false, false
	}
	c.SetDeadline(time.Now().Add(5 * time.Second))
	r, err := ask(c, request("status", nil, nil))
	if err != nil {
		return false, false
	}
	st := py.AsObject(r.Get("state"))
	if !slices.Contains([]string{"preparing", "starting", "playing", "paused"}, text(st.Get("state"))) {
		return false, false
	}
	if group, ok := st.Get("group").([]any); ok {
		return slices.ContainsFunc(group, func(tv any) bool { return text(py.AsObject(tv).Get("name")) == name }), false
	}
	if c, err = connect(dir, time.Second); err != nil || c == nil {
		return false, false
	}
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if r, err = ask(c, request("hello", nil, nil)); err != nil || text(r.Get("tv")) != name {
		return false, false
	}
	return true, st.Get("mode") == "app"
}

// A move runs as one player action. The socket goroutines can still answer
// status, or interrupt it before commit. No second command can change the
// queue in between checking ownership and adopting the new load.
func (s *Service) cancelMove() {
	s.moves.Lock()
	cancel := s.abortMove
	s.moves.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *Service) handoff(c net.Conn, opts *py.Object) *py.Object {
	c.SetDeadline(time.Now().Add(2 * time.Minute))
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	s.moves.Lock()
	if s.abortMove != nil {
		s.moves.Unlock()
		return py.NewObject().Set("error", "another move is in progress")
	}
	s.abortMove = cancel
	s.moves.Unlock()
	defer func() { s.moves.Lock(); s.abortMove = nil; s.moves.Unlock() }()
	// Closing the request is cancellation. Never wait for an unbounded stream.
	go func() {
		var b [1]byte
		c.Read(b[:])
		cancel()
	}()
	reply := make(chan *py.Object, 1)
	do := func() error {
		p, ok := s.player.(*queuePlayer)
		if !ok || s.film != nil || opts == nil || ctx.Err() != nil {
			return errors.New("only a single playing video can move")
		}
		return p.movePlayback(ctx, text(opts.Get("from")), text(opts.Get("to")))
	}
	select {
	case s.actions <- action{what: "handoff", do: do, reply: reply}:
	case <-ctx.Done():
		return py.NewObject().Set("error", "move cancelled")
	}
	select {
	case r := <-reply:
		return r
	case <-time.After(110 * time.Second):
		return py.NewObject().Set("error", "move unconfirmed; check both TVs")
	}
}

const moveTolerance = 2 // seconds between the two observed positions

type moveTargets struct {
	from, to tv
	identity [2]string
}

func (p *queuePlayer) targets(from, to string) (moveTargets, error) {
	var pair moveTargets
	cfg, err := config.Settings()
	if err != nil {
		return pair, errors.New("can't read TV settings")
	}
	_, tvs := config.TVs(cfg)
	for i, name := range []string{from, to} {
		target := []*tv{&pair.from, &pair.to}[i]
		line := tvs[name]
		if line == nil || !config.IsName(name) || line.Value("host") == "" || !device.About(line.Value("kind")).Casts() {
			return pair, errors.New("move needs two exact saved TV names with video playback")
		}
		pair.identity[i] = config.FormatTV(line)
		*target = tv{name: name, host: line.Value("host"), via: (&command{stderr: io.Discard}).via(name)}
	}
	if remoteReceiver(to, pair.to.host) {
		return pair, route.ErrMedia
	}
	mac := tvs[from].Value("mac")
	if from == to || strings.EqualFold(pair.from.host, pair.to.host) || mac != "" && strings.EqualFold(mac, tvs[to].Value("mac")) {
		return pair, errors.New("choose two different TVs for a move")
	}
	if from != p.tv.name || pair.from.host != p.tv.host || pair.from.via != p.tv.via {
		return pair, errors.New("the named source isn't the TV playing this cast")
	}
	return pair, nil
}

// awake opens only the player's connection. find would try waking a TV.
func (f *finder) awake(ctx context.Context, t tv, source tv) (tv, error) {
	if device.About(f.kind(t.name)).LatePlayer && (f.on == nil || !f.on(ctx, t.name, t.host)) {
		return t, errors.New("the second TV couldn't confirm it is on; turn it on and check pairing")
	}
	t.addresses = f.stands(ctx, t.host)
	for _, addr := range t.addresses {
		if slices.Contains(source.addresses, addr) || addr == source.host {
			return t, errors.New("both names point to the same TV")
		}
	}
	var err error
	t.facing, err = f.facing(ctx, t.host)
	if err != nil || len(t.addresses) == 0 {
		return t, errors.New("the second TV isn't reachable")
	}
	if t.cast() {
		t.screen, t.model, err = f.cast(ctx, t.host)
	} else {
		t.screen, err = f.dlna(ctx, t.host, f.searchPort())
	}
	if err != nil {
		return t, errors.New("the second TV didn't answer; turn it on first")
	}
	t.screen = f.turns.screen(t.host, t.screen)
	t.lg = !t.cast() && device.About(f.kind(t.name)).LatePlayer
	return t, nil
}

// Keep the recovery record free of addresses, paths, and load credentials.
// A restarted service can warn but never issue a stop based on this file.
func (p *queuePlayer) retireMove() {
	if p.queueFile != "" {
		_ = os.Remove(p.moveFile())
	}
}

func (p *queuePlayer) moveFile() string {
	return filepath.Join(filepath.Dir(p.queueFile), "move.json")
}

func (p *queuePlayer) recordMove(to string, phase string, at int) error {
	if p.queueFile == "" {
		return errors.New("the player has no state directory for a move")
	}
	data := py.NewObject().Set("from", p.tv.name).Set("to", to).Set("phase", phase).Set("second", at)
	if config.WritePrivate(p.moveFile(), []byte(py.Dumps(data, true))) != nil {
		return errors.New("couldn't save the move before changing playback")
	}
	return nil
}

func (p *queuePlayer) sameVideo() bool {
	it := p.current()
	if it == nil || p.attempt == nil {
		return false
	}
	if it.Kind == "library" {
		if p.library == nil || it.Server == "" {
			return false
		}
		same, _, err := p.library.SameServer(it.Src, it.Server)
		return err == nil && same
	}
	if it.Kind == "url" { // the relay for the first TV goes on with the addresses it has
		return true
	}
	was := p.attempt.fileAtLoad
	now, err := os.Stat(it.Src)
	return err == nil && was != nil && now.Mode().IsRegular() && os.SameFile(was, now) && was.Size() == now.Size() && was.ModTime().Equal(now.ModTime())
}

func (p *queuePlayer) movePlayback(ctx context.Context, from, to string) error {
	it := p.current()
	if p.unconfirmed != nil {
		return errors.New("check both TVs and use rimokon cast stop before another move")
	}
	if p.group != nil || p.state != "playing" || !p.on.played || it == nil ||
		p.attempt == nil || p.attempt.uri == "" || !slices.Contains([]string{"file", "library", "url", computerSound}, it.Kind) {
		return errors.New("move needs one playing video or song cast by Rimokon")
	}
	if p.attempt.video.live() {
		return errors.New("a live stream can't be moved: stop it, and cast it to the other TV")
	}
	if !p.sameVideo() {
		return errors.New("the file or library changed since this video started")
	}
	pair, err := p.targets(from, to)
	if err != nil {
		return err
	}
	if _, err = p.playingAt(ctx); err != nil {
		return err
	}
	target, err := p.finder.awake(ctx, pair.to, p.tv)
	if err != nil {
		return err
	}
	// q owns only the staged attempt. It has neither a queue file nor a
	// position writer. The service's queue stays with the first TV.
	q := &queuePlayer{tv: target, items: []item{*it}, server: p.server, now: p.now, log: p.log}
	committed, uncertain := false, false
	defer func() {
		sent := q.attempt != nil && q.attempt.uri != ""
		if !committed && !uncertain {
			q.abortStage()
			p.leave(target.screen)
		}
		if !uncertain && sent {
			p.retireMove()
		}
	}()
	q.keepRelays = p.inputs()
	if err = freeForMove(ctx, target.screen); err != nil {
		return err
	}
	// Never pass a server token to a second renderer.
	if it.Kind == "library" {
		q.items[0].Transcode = true
	}
	var link *found
	if it.Kind == "url" {
		q.items[0].noApp = true // its place there couldn't be checked
		if link, err = p.prep.lookUpItem(ctx, *it); err != nil {
			return errors.New("can't look the link up again for the second TV")
		}
	}
	v, err := p.prep.prepare(ctx, q.items[0], link, &q.tv, 0, func(string) {})
	if err != nil {
		return errors.New("can't prepare this video for the second TV")
	}
	a := &attempt{video: v}
	a.ctx, a.cancel = context.WithCancel(context.Background())
	q.attempt = a
	if v.remote != "" || v.app != "" || v.convert != nil && v.convert.Live {
		return errors.New("the second TV needs a seekable file or a private converted stream")
	}
	if err = q.serve(a); err != nil {
		return errors.New("couldn't serve the video to the second TV")
	}
	at, err := p.playingAt(ctx)
	if err != nil {
		return err
	}
	if err = p.recordMove(to, "starting", int(at)); err != nil {
		return err
	}
	checkSettings := func() error {
		fresh, e := p.targets(from, to)
		if e != nil || fresh.identity != pair.identity || !p.sameVideo() {
			return errors.New("the TV settings or the video changed during the move")
		}
		return ctx.Err()
	}
	if err = checkSettings(); err != nil {
		return err
	}
	if err = q.startAt(ctx, int(at)); err != nil {
		return err
	}
	until, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	_, err = p.matchPlayback(until, q)
	if err != nil {
		return err
	}
	if err = checkSettings(); err != nil {
		return err
	}
	if err = p.recordMove(to, "stopping", int(q.pos.at)); err != nil {
		return err
	}
	// Recheck both loads after writing the record. The second measurement is reported.
	gap, err := q.verifyLoad(until, p)
	if err != nil {
		return err
	}
	if err = checkSettings(); err != nil {
		return err
	}
	// A phone may go away after the stop went out. Finish verifying its
	// result on our own deadline, and never replay an uncertain stop.
	stopCtx, endStop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer endStop()
	if err = stopExact(stopCtx, p.tv.screen, p.attempt.uri, "commit"); errors.Is(err, errNotOurs) {
		// Another session or an unknown identity: no stop went out.
		return errNotOurs
	} else if err != nil {
		uncertain = true
		p.unconfirmed = q
		p.message = "Both TVs may be playing. Check both TVs. To end both owned casts: rimokon cast stop."
		return errors.New("couldn't confirm the first TV stopped; both TVs may be playing. Check them, or end both casts with rimokon cast stop")
	}
	p.releaseExcept(q.inputs())
	p.leave(p.tv.screen)
	p.tv, p.attempt, p.on, p.pos = q.tv, q.attempt, q.on, q.pos
	p.asked, p.heard = queueAsked{}, heard{}
	p.set("playing", "")
	p.pos.runsFrom = p.now()
	p.on.played = true
	p.heard.loaded(p.now())
	confirmRecent(p.history, p.tv)
	p.saveQueue()
	p.savePosition()
	committed = true
	if p.saves.behind {
		uncertain = true
		return errors.New("playing on the second TV, but the queue couldn't be saved; check cast status")
	}
	p.note = fmt.Sprintf("Moved from %s to %s (position difference %.1f s).", from, to, gap)
	return nil
}

func (p *queuePlayer) inputs() []string {
	if a := p.attempt; a != nil && a.video != nil && a.video.convert != nil {
		return a.video.convert.Inputs
	}
	return nil
}

func (q *queuePlayer) abortStage() {
	if q.attempt == nil {
		return
	}
	if q.attempt.uri != "" {
		ctx, cancel := context.WithTimeout(context.Background(), sayWait)
		defer cancel()
		stopExact(ctx, q.tv.screen, q.attempt.uri, "discard")
	}
	q.releaseExcept(q.keepRelays)
}

func (q *queuePlayer) verifyLoad(ctx context.Context, p *queuePlayer) (float64, error) {
	to, err := q.playingAt(ctx)
	if err != nil {
		return 0, errNotOurs
	}
	from, err := p.playingAt(ctx)
	if err != nil {
		return 0, err
	}
	if math.Abs(from-to) > moveTolerance {
		return 0, errors.New("the two positions changed before the first TV could be stopped")
	}
	q.pos.goesTo(to)
	return math.Abs(from - to), nil
}

func (q *queuePlayer) startAt(ctx context.Context, second int) error {
	a := q.attempt
	a.from, a.video.resume = second, second
	q.on = queueOn{length: a.video.length, of: a.video.of, subs: a.video.subs != "", mode: "direct", resumed: second}
	if a.video.convert != nil {
		q.on.mode, q.on.offset = "stream", float64(second)
	}
	q.asked.pending = float64(second)
	h := q.media()
	h.moving, h.until = true, ctx
	// File paths stay local. The token identifies the media, the suffix the
	// format; the visible title remains the queue title.
	if a.video.file != "" && a.video.convert == nil && a.sent != nil {
		h.url = a.base + "/file/" + a.sent.token + "/video" + filepath.Ext(a.video.file)
	}
	a.uri = h.url
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if q.tv.screen.load(h) != nil {
		return errors.New("the second TV didn't accept the video")
	}
	return nil
}

func (p *queuePlayer) playingAt(ctx context.Context) (float64, error) {
	r, err := readMove(ctx, p.tv.screen, p.attempt.uri)
	if err == nil && (r.state == "STOPPED" || r.state == "NO_MEDIA_PRESENT") {
		p.takeBack()
		p.set("stopped", "The first TV stopped during the move")
	}
	if err != nil || r.state != "PLAYING" || !r.known {
		return 0, errors.New("cannot confirm the same video is still playing on the first TV")
	}
	if r.at < 0 || math.IsNaN(r.at) || math.IsInf(r.at, 0) || r.at > math.MaxInt32 {
		return 0, errNotOurs
	}
	return p.on.offset + r.at, nil
}

// A load acknowledgement, a predicted clock and the last polled state are
// all insufficient. Only fresh samples of the two exact loads can commit.
func (p *queuePlayer) matchPlayback(ctx context.Context, q *queuePlayer) (float64, error) {
	sought := false
	for pause(ctx, 150*time.Millisecond) {
		from, err := p.playingAt(ctx)
		if err != nil {
			return 0, err
		}
		r, err := readMove(ctx, q.tv.screen, q.attempt.uri)
		if err != nil {
			return 0, err
		}
		if r.state == "PAUSED_PLAYBACK" {
			return 0, errors.New("the second TV paused during the move")
		}
		// A renderer may briefly echo our URI, PLAYING and a running
		// clock while still trying to open the door. A load-specific
		// fetch is independent evidence it reached this server.
		if r.state != "PLAYING" || !r.known || q.attempt.sent == nil || !q.attempt.sent.Reached(q.tv.addresses...) {
			continue
		}
		at := q.on.offset + r.at
		gap := math.Abs(from - at)
		if gap <= moveTolerance {
			q.pos.goesTo(at)
			return gap, nil
		}
		if !sought {
			if err := alignMove(ctx, q.tv.screen, q.attempt.uri, from-q.on.offset); err != nil {
				return 0, errors.New("the second TV couldn't seek to the current position")
			}
			sought = true
		}
	}
	return 0, errors.New("the second TV didn't confirm playback within two seconds of the first")
}
