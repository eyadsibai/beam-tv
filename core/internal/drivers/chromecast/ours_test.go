package chromecast

import (
	"fmt"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/castv2"
	"github.com/eyadsibai/rimokon/core/internal/shared/castv2/casttest"
)

// stop_ours is a stop nobody asked for (#744): it ends our own video, and no other sender's.

const (
	loadOurs = `{"id": 1, "cmd": "load", "url": "http://h/ours"}`
	askYT    = `{"id": 1, "cmd": "youtube", "video": "dQw4w9WgXcQ"}`
	stopOurs = `{"id": 9, "cmd": "stop_ours"}`
	stopped  = `{"id": 9, "ok": true}`
	left     = `{"id": 9, "ok": true, "left": true}`
)

// shows has the device play content in the app that's on, in a new media session, and say so.
func shows(d *casttest.Device, content string) {
	d.Mu.Lock()
	d.Session, d.State, d.Content = d.Session+50, "PLAYING", content
	tid, say := d.Transport, fmt.Sprintf(`{"type": "MEDIA_STATUS", "status": [{"mediaSessionId": %d, "playerState": "PLAYING", "media": {"contentId": %q}}]}`, d.Session, content)
	d.Mu.Unlock()
	d.Say(tid, castv2.NSMedia, say)
}

func TestStopOurs(t *testing.T) {
	theirs := func(h *helper, d *casttest.Device) { shows(d, "http://h/theirs") }
	for name, c := range map[string]struct {
		load  string
		setup func(d *casttest.Device)
		then  func(h *helper, d *casttest.Device)
		want  string
		on    string // what's on the device after
		still bool   // something is, which has no name
		stops int
	}{
		"ours":           {load: loadOurs, want: stopped, stops: 1},
		"theirs":         {load: loadOurs, then: theirs, want: left, on: "http://h/theirs"},
		"nothing loaded": {load: `{"id": 1, "cmd": "status"}`, setup: func(d *casttest.Device) { d.Play("PLAYING") }, want: left, on: "http://192.0.2.5/a.mp4"},
		"our app, started again": {load: loadOurs, then: func(h *helper, d *casttest.Device) {
			was := 0
			set(d, func() { was = d.Session })
			d.Launch(castv2.MediaReceiver)
			d.SayStatus()
			h.until(`"state": "TRANSITIONING"`)
			// It counts its sessions from the start again, and this one doesn't say what it plays
			set(d, func() { d.Session, d.State, d.Content = was, "PLAYING", "" })
		}, want: left, still: true},
		"it has ended": {load: loadOurs, then: func(h *helper, d *casttest.Device) {
			set(d, func() { d.Session, d.State = 0, "" })
		}, want: stopped},

		// The app doesn't answer the look: the STOP names our session, so theirs can't be hit
		"no answer, ours": {load: loadOurs, then: func(h *helper, d *casttest.Device) {
			set(d, func() { d.NoLook = true })
		}, want: stopped, stops: 1},
		"no answer, theirs": {load: loadOurs, then: func(h *helper, d *casttest.Device) {
			set(d, func() { d.NoLook = true })
			theirs(h, d)
		}, want: left, on: "http://h/theirs", stops: 1},

		// An odd device, which doesn't say what a LOAD put on
		"a bare answer, ours":   {load: loadOurs, setup: func(d *casttest.Device) { d.Bare = true }, want: stopped, stops: 1},
		"a bare answer, theirs": {load: loadOurs, setup: func(d *casttest.Device) { d.Bare = true }, then: theirs, want: left, on: "http://h/theirs"},
		"a bare answer, then none": {load: loadOurs, setup: func(d *casttest.Device) { d.Bare, d.NoLook = true, true },
			want: left, on: "http://h/ours"},

		// The YouTube app says which session our video has once it plays
		"YouTube, not known yet": {load: askYT, then: func(h *helper, d *casttest.Device) { set(d, func() { d.NoLook = true }) }, want: left},
		"YouTube, ours": {load: askYT, then: func(h *helper, d *casttest.Device) {
			shows(d, "dQw4w9WgXcQ")
			h.until(`"state": "PLAYING"`)
			set(d, func() { d.NoLook = true })
		}, want: stopped, stops: 1},
		"YouTube, theirs since": {load: askYT, then: func(h *helper, d *casttest.Device) {
			shows(d, "dQw4w9WgXcQ")
			h.until(`"state": "PLAYING"`)
			shows(d, "someoneElse")
		}, want: left, on: "someoneElse"},
		"YouTube, theirs before ours was seen": {load: askYT, then: func(h *helper, d *casttest.Device) {
			shows(d, "someoneElse")
			h.until(`"state": "PLAYING"`)
			set(d, func() { d.NoLook = true })
		}, want: left, on: "someoneElse"},
		"YouTube, then our file": {load: askYT, then: func(h *helper, d *casttest.Device) { h.ask(loadOurs) }, want: stopped, stops: 1},
	} {
		t.Run(name, func(t *testing.T) {
			d, _ := fakeDevice(t)
			fakeLounge(t, false)
			if c.setup != nil {
				c.setup(d)
			}
			h := start(t, d).ready()
			h.ask(c.load)
			if c.then != nil {
				c.then(h, d)
			}
			h.says(stopOurs, c.want)
			d.Mu.Lock()
			on, still := d.Content, d.Session != 0
			if !still {
				on = ""
			}
			d.Mu.Unlock()
			if on != c.on || c.still && !still {
				t.Errorf("on the device: %q, not %q", on, c.on)
			}
			if n := len(d.Payloads("media", "STOP")); n != c.stops {
				t.Errorf("%d STOPs, not %d", n, c.stops)
			}
		})
	}
}

// A service that ends gives its broadcast's TVs 3 s: a device that answers nothing has our STOP by then.
func TestStopOursIsSentInTime(t *testing.T) {
	d, _ := fakeDevice(t)
	castv2.RequestTimeout = 10 * time.Second // as it is, which fakeDevice shortens
	h := start(t, d).ready()
	h.ask(loadOurs)
	set(d, func() { d.Silent = true })
	began := time.Now()
	go h.ask(stopOurs)
	for len(d.Payloads("media", "STOP")) == 0 {
		if time.Since(began) > 2900*time.Millisecond {
			t.Fatal("no STOP yet")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// others is asked before a load nobody asked for (#823): whether what's on is known to be another sender's.
func TestOthers(t *testing.T) {
	const file, id = `"http://h/ours"`, `"dQw4w9WgXcQ"`
	launch := func(app string) func(h *helper, d *casttest.Device) {
		return func(h *helper, d *casttest.Device) {
			d.Launch(app)
			d.SayStatus()
			h.until(`"app_id": "` + app + `"`)
		}
	}
	for name, c := range map[string]struct {
		load, given string
		then        func(h *helper, d *casttest.Device)
		want        bool
	}{
		"ours":                         {load: loadOurs, given: file},
		"theirs":                       {load: loadOurs, given: file, then: func(h *helper, d *casttest.Device) { shows(d, "http://h/theirs") }, want: true},
		"nothing any more":             {load: loadOurs, given: file, then: func(h *helper, d *casttest.Device) { set(d, func() { d.Session, d.State = 0, "" }) }},
		"the idle screen":              {load: loadOurs, given: file, then: launch(castv2.Backdrop)},
		"another app":                  {load: loadOurs, given: file, then: launch(castv2.YouTubeApp), want: true},
		"another app, not told of yet": {load: loadOurs, given: file, then: func(h *helper, d *casttest.Device) { d.Launch(castv2.YouTubeApp) }, want: true},
		"no answer, theirs as last said": {load: loadOurs, given: file, then: func(h *helper, d *casttest.Device) {
			shows(d, "http://h/theirs")
			h.until(`"content": "http://h/theirs"`)
			set(d, func() { d.NoLook = true })
		}, want: true},
		"no answer, ours": {load: loadOurs, given: file, then: func(h *helper, d *casttest.Device) { set(d, func() { d.NoLook = true }) }},
		// YouTube's app goes on to another video by itself
		"YouTube after ours there": {load: askYT, given: file + ", " + id, then: func(h *helper, d *casttest.Device) { shows(d, "someoneElse") }},
	} {
		t.Run(name, func(t *testing.T) {
			d, _ := fakeDevice(t)
			fakeLounge(t, false)
			h := start(t, d).ready()
			h.ask(c.load)
			if c.then != nil {
				c.then(h, d)
			}
			h.says(`{"id": 9, "cmd": "others", "given": [`+c.given+`]}`, fmt.Sprintf(`{"id": 9, "ok": true, "others": %v}`, c.want))
		})
	}
}
