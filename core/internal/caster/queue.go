package caster

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// ---------- the queue's file ----------

func (p *queuePlayer) loadQueue() {
	if p.queueFile != "" {
		if _, err := os.Stat(p.moveFile()); err == nil {
			p.interrupted = true
			p.message = "A move was interrupted. Check both TVs before resuming playback."
		}
	}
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
			Transcode: py.Truthy(i.Get("transcode")), Audio: i.Get("audio") == true, Subs: !i.Has("subs") || py.Truthy(i.Get("subs")), Duration: int(number(i.Get("duration"))),
			fromStart: i.Get("from_start") == true}
		if delay := number(i.Get("subtitle_offset_ms")); delay >= -float64(maxSubtitleOffset) && delay <= float64(maxSubtitleOffset) {
			it.delay = subtitleOffset(delay)
		}
		if it.Kind != "url" && it.Kind != "library" && it.Kind != computerSound {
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
	if o.Get("waits") == true && p.current() != nil { // it waits on (#829): one from before v0.14.0 doesn't say so
		on := py.AsObject(o.Get("tv"))
		p.state, p.asked.waits = "paused", true
		p.tv.name, p.tv.host = text(on.Get("name")), text(on.Get("host"))
		if text(on.Get("via")) == "chromecast" {
			p.tv.via = "chromecast"
		}
	}
}

// savedQueue is the state that a new service would start with, at the queue that the last one kept: idle,
// or paused if that waits. nil when it's empty, or there is none.
func savedQueue(stateDir string) *py.Object {
	p := &queuePlayer{queueFile: queueIn(stateDir), state: "idle", index: -1, tv: tv{via: "dlna"}}
	if p.loadQueue(); len(p.items) == 0 {
		return nil
	}
	return p.Status().State
}

// queueIn is the file that keeps the queue.
func queueIn(stateDir string) string { return filepath.Join(stateDir, "queue.json") }

func (p *queuePlayer) saveQueue() {
	items := []any{}
	for _, i := range p.items {
		o := py.NewObject().Set("src", i.Src).Set("kind", i.Kind).Set("title", i.Title).Set("transcode", i.Transcode).
			Set("subs", i.Subs).Set("duration", i.Duration)
		if i.Audio {
			o.Set("audio", true)
		}
		if i.fromStart {
			o.Set("from_start", true)
		}
		if i.delay != 0 {
			o.Set("subtitle_offset_ms", py.Number(strconv.FormatInt(int64(i.delay), 10)))
		}
		if i.Server != "" {
			o.Set("server", i.Server)
		}
		items = append(items, o)
	}
	o := py.NewObject().Set("items", items).Set("index", p.index)
	if p.asked.waits { // a service from before v0.14.0 leaves these two alone, and drops them as it writes
		on := py.NewObject().Set("name", p.tv.name).Set("via", p.tv.via)
		if p.tv.host != "" && !p.finder.known(p.tv.name) { // the settings have the others' addresses
			on.Set("host", p.tv.host)
		}
		o.Set("waits", true).Set("tv", on)
	}
	err := config.WritePrivate(p.queueFile, []byte(py.Dumps(o, true)))
	p.saves.behind = err != nil
	p.kept(err)
}

// catchUp writes the queue again if that failed the last time. Until it's written, only this service has it.
func (p *queuePlayer) catchUp() {
	if p.saves.behind {
		p.saveQueue()
	}
}

// kept logs, once, that the queue or a position couldn't be written: the video goes on.
func (p *queuePlayer) kept(err error) {
	if err != nil && !p.saves.failed {
		p.log("WARN", "can't keep the queue and where videos were stopped: "+err.Error())
	}
	p.saves.failed = err != nil
}

// ---------- changing it ----------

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
	p.asked.waits = false // that was the queue before
	p.start(start, false, opts)
	return nil
}

func (p *queuePlayer) newItem(src string, opts *py.Object) item {
	it := item{Src: src, Kind: "file", Title: src[strings.LastIndexByte(src, '/')+1:],
		Transcode: py.Truthy(opts.Get("transcode")), Audio: py.Truthy(opts.Get("audio")), Subs: !py.Truthy(opts.Get("no_subs")),
		fromStart: py.Truthy(opts.Get("from_start"))}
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
	case it.Audio && src == computerSound:
		it.Kind, it.Title = computerSound, computerSoundTitle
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
	case current && p.asked.waits && n < len(p.items):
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

// ---------- going on to the next ----------

// finished is a video seen to its end: on to the next.
func (p *queuePlayer) finished() {
	p.keep(p.current(), p.on.length, true)
	switch {
	case p.index+1 >= len(p.items):
		p.takeBack()
		p.set("idle", "Finished")
	case p.asked.owes, p.asked.paused:
		// Paused before it was seen to play (#721), or as it ended (#787): whoever asked expects no more
		// to play. A TV's own word that it's paused isn't enough, as some may say so at each video's end.
		p.wait(p.index + 1)
	default:
		p.letGo()
		p.start(p.index+1, false, nil)
		p.attempt.unasked = true
	}
}

// wait stops the queue at a video that hasn't been got ready, paused, until it's played.
func (p *queuePlayer) wait(n int) {
	p.takeBack()
	p.forget()
	p.index = n
	p.set("paused", "")
	p.asked.waits = true
	p.saveQueue()
}
