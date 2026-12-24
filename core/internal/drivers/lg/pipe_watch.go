package lg

import (
	"context"
	"fmt"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

// subscribePipe asks the TV to tell the pipe what watch says.
func subscribePipe(tv *TV) error {
	for _, s := range [][2]string{{"kbd", "ssap://com.webos.service.ime/registerRemoteKeyboard"},
		{"fg", "ssap://com.webos.applicationManager/getForegroundAppInfo"},
		{"pw", "ssap://com.webos.service.tvpower/power/getPowerState"},
		{"vol", "ssap://audio/getVolume"}} {
		if err := tv.subscribe(s[0], s[1]); err != nil {
			return errLost{err}
		}
	}
	return nil
}

// watch says what the TV tells until its connection ends, the messages that came before that
// included, or until leave closes. With wakeOnOpen, a TV whose first power state is a standby
// is woken, once.
func (p *pipeState) watch(ctx context.Context, tv *TV, wakeOnOpen bool, leave <-chan struct{}) {
	for {
		var msg message
		select {
		case msg = <-tv.events:
		case <-leave:
			return
		case <-tv.done:
			select {
			case msg = <-tv.events:
			default:
				return
			}
		}
		power := p.hear(msg)
		if power == "" || !wakeOnOpen {
			continue
		}
		wakeOnOpen = false
		if power != "Active" && power != "Screen Off" && ctx.Err() == nil {
			// This uses the same configuration snapshot as the connected
			// session. A refusal to wake doesn't end an otherwise live pipe.
			if _, err := tv.conf.wake(); err != nil {
				fmt.Fprintf(tv.stderr(), "lgtv pipe: wake: %s\n", err)
			}
		}
	}
}

// hear takes in one message and says what it changed. It returns the TV's power state when
// that's what changed.
func (p *pipeState) hear(msg message) (power string) {
	id, _ := msg.Get("id").(string)
	payload := payloadOf(msg)
	p.mu.Lock()
	defer p.mu.Unlock()
	switch id {
	case "kbd":
		if focus, ok := keyboardFocus(msg, "kbd"); ok && focus != p.keyboard {
			p.keyboard = focus
			p.emit(obj("keyboard", focus))
		}
	case "pw":
		// "Active" when on; with Quick Start+ an "off" TV still answers, as "Active
		// Standby" or "Suspend", and ignores the remote; "Screen Off" is on, the
		// panel dark (#131)
		if st := payload.Get("state"); py.Truthy(st) && py.Str(st) != p.power {
			p.power = py.Str(st)
			p.emit(obj("power", p.power))
			return p.power
		}
	case "vol":
		p.sayVolume(payload)
	case "fg":
		if payload.Has("appId") && py.Str(payload.Get("appId")) != p.app {
			p.foreground(py.Str(payload.Get("appId")))
		}
	}
	return ""
}

// foreground says the app now in front. What was being typed on the last one's grid stops,
// and YouTube is followed while it's the one. Called with p.mu held.
func (p *pipeState) foreground(app string) {
	p.app = app
	p.appRevision++
	if p.gridCancel != nil {
		p.gridCancel()
	}
	g := ""
	if ga := gridApp(p.app); ga != nil {
		g = ga.title
	}
	p.emit(obj("app", p.app, "grid", g))
	p.ytFollow(p.app == youtubeApp)
}

// sayVolume says the TV's own volume and mute when getVolume's subscription tells of a
// change: the TV's remote was used, or a key the pipe sent landed (#617). The subscription's
// own answer is where it starts and says nothing (the bar has it from beam status); when
// that answer has no level it can read (refused, none, out of range), the first level after
// it is a change and is said. The line is the TV's even with a speaker linked, whose level
// stays the one the bar shows. An answer without a level is no change. Called with p.mu held.
func (p *pipeState) sayVolume(payload *py.Object) {
	first := !p.volumeHeard
	p.volumeHeard = true
	vol, err := volumeOf(payload)
	if err != nil || !vol.Known || p.volume != nil && *p.volume == vol {
		return
	}
	p.volume = &vol
	if !first {
		p.emit(obj("volume", intNum(vol.Level), "muted", vol.Muted))
	}
}
