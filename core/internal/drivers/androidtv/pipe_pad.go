package androidtv

import (
	"math"
	"time"
)

// dpad makes the remote window's touchpad work on a TV with no pointer: movement becomes
// arrow keys, one for each dpadStep of travel along the stronger direction; a click is OK,
// and each step of scrolling moves a row. TV launchers ignore touch, so these work
// everywhere. A pause of dpadPause ends a swipe, so what's left of its travel doesn't carry
// into the next one.
type dpad struct {
	x, y float64
	at   time.Time
}

const (
	dpadStep    = 90.0 // pointer units an arrow (the remote's speed setting scales what it sends)
	dpadPause   = 350 * time.Millisecond
	dpadMost    = 8 // arrows from one batch of movement, so a wild flick doesn't run away
	dpadBacklog = 4 // arrows waiting to go out, arrowGap apart; more are dropped
	arrowGap    = 40 * time.Millisecond
)

func (p *dpad) move(now time.Time, dx, dy float64) []string {
	if now.Sub(p.at) > dpadPause {
		p.x, p.y = 0, 0
	}
	p.at = now
	p.x += dx
	p.y += dy
	var keys []string
	for len(keys) < dpadMost {
		ax, ay := math.Abs(p.x), math.Abs(p.y)
		switch {
		case ax >= dpadStep && ax >= ay:
			if p.x > 0 {
				keys = append(keys, "RIGHT")
			} else {
				keys = append(keys, "LEFT")
			}
			p.x -= math.Copysign(dpadStep, p.x)
			p.y = 0
		case ay >= dpadStep:
			if p.y > 0 {
				keys = append(keys, "DOWN")
			} else {
				keys = append(keys, "UP")
			}
			p.y -= math.Copysign(dpadStep, p.y)
			p.x = 0
		default:
			return keys
		}
	}
	p.x, p.y = 0, 0
	return keys
}

// scrolled is the arrows for steps of scrolling, five at most.
func scrolled(steps float64) []string {
	key := "UP"
	if steps > 0 {
		key = "DOWN"
	}
	var keys []string
	for range int(min(math.Abs(steps), 5)) {
		keys = append(keys, key)
	}
	return keys
}
