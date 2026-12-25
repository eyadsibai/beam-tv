//go:build linux || darwin

package cast

import (
	"errors"
	"fmt"
	"math"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

func asFloat(v any) (float64, bool) {
	var f float64
	switch x := v.(type) {
	case py.Number:
		f = x.Float()
	case int:
		f = float64(x)
	case bool:
		if x {
			f = 1
		}
	case string:
		n, ok := py.ParseFloat(x)
		if !ok {
			return 0, false
		}
		f = n
	default:
		return 0, false
	}
	return f, !math.IsNaN(f) && !math.IsInf(f, 0)
}

func floatOrZero(v any) (float64, bool) {
	if !py.Truthy(v) {
		return 0, true
	}
	return asFloat(v)
}

// numEqual is Python's numeric equality, without coercing strings.
func numEqual(v any, n int) bool {
	switch v.(type) {
	case int, py.Number, bool:
		f, ok := asFloat(v)
		return ok && f == float64(n)
	}
	return false
}

// Volume is clamped by the caller, so only volume conversion may saturate.
// A drop threshold must be represented exactly after Python-style truncation.
func asInt(v any, clamp bool) (int, bool) {
	if n, ok := v.(py.Number); ok && !n.IsFloat() {
		v = string(n)
	}
	if str, ok := v.(string); ok {
		i, ok := py.Int(str)
		if !ok {
			return 0, false
		}
		if !i.IsInt64() {
			if i.Sign() < 0 {
				return math.MinInt, clamp
			}
			return math.MaxInt, clamp
		}
		n := i.Int64()
		if n < int64(math.MinInt) {
			return math.MinInt, clamp
		}
		if n > int64(math.MaxInt) {
			return math.MaxInt, clamp
		}
		return int(n), true
	}
	f, ok := asFloat(v)
	if !ok {
		return 0, false
	}
	f = math.Trunc(f)
	if f >= -float64(math.MinInt) {
		return math.MaxInt, clamp
	}
	if f < float64(math.MinInt) {
		return math.MinInt, clamp
	}
	return int(f), true
}

// parsedControl holds the fields whose conversion can fail, and the final
// listener state. The update is checked in application order, because reset,
// app, playing and foreign can change whether a media session exists.
type parsedControl struct {
	volume, dropAfter                        int
	duration, speed, slowPause, slowStop     float64
	appID, playingURL, playingState, foreign string
	refuseMedia, foreignControlReply         string
	playing, playingInApp, refuse            bool
	playingAt                                float64
}

func (s *Sim) parseControlLocked(p *py.Object) (parsedControl, error) {
	update := parsedControl{refuse: s.refuse}
	hasMedia := s.media != nil
	if py.Truthy(p.Get("reset")) {
		hasMedia, update.refuse = false, false
	}
	if p.Has("volume") {
		v, ok := asInt(p.Get("volume"), true)
		if !ok {
			return update, errors.New("volume is an integer")
		}
		update.volume = v
	}
	if p.Has("app") {
		hasMedia = false
		if v := p.Get("app"); py.Truthy(v) {
			id, _ := v.(string)
			if _, ok := apps[id]; !ok {
				return update, errors.New(py.ValueRepr(v))
			}
			update.appID = id
		}
	}
	for _, field := range []struct {
		key   string
		value *float64
	}{{"duration", &update.duration}, {"speed", &update.speed}, {"slow_pause", &update.slowPause}, {"slow_stop", &update.slowStop}} {
		if p.Has(field.key) {
			n, ok := asFloat(p.Get(field.key))
			if !ok {
				return update, fmt.Errorf("%s is a number", field.key)
			}
			*field.value = n
		}
	}
	if p.Has("drop_after") {
		n, ok := asInt(p.Get("drop_after"), false)
		if !ok {
			return update, errors.New("drop_after is an integer")
		}
		update.dropAfter = n
	}
	if p.Has("refuse") {
		update.refuse = py.Truthy(p.Get("refuse"))
	}
	if p.Has("refuse_media") {
		reason, ok := p.Get("refuse_media").(string)
		if !ok {
			return update, errors.New("refuse_media is a reason string")
		}
		update.refuseMedia = reason
	}
	if p.Has("foreign_control_reply") {
		command, ok := p.Get("foreign_control_reply").(string)
		if !ok || (command != "" && command != "PAUSE" && command != "STOP") {
			return update, errors.New("foreign_control_reply is PAUSE, STOP or empty")
		}
		update.foreignControlReply = command
	}
	if v := p.Get("playing"); py.Truthy(v) {
		playing := py.AsObject(v)
		url, ok := playing.Get("url").(string)
		if !ok {
			return update, errors.New("'url'")
		}
		update.playingURL, update.playingState = url, "PLAYING"
		if playing.Has("state") {
			update.playingState = py.Str(playing.Get("state"))
		}
		if playing.Has("position") {
			at, ok := asFloat(playing.Get("position"))
			if !ok {
				return update, errors.New("position is a number")
			}
			update.playingAt = at
		}
		update.playingInApp = py.Truthy(playing.Get("in_app"))
		update.playing, hasMedia = true, true
	}
	if v := p.Get("foreign"); py.Truthy(v) {
		switch v {
		case "app":
			update.foreign, hasMedia = "app", false
		case "load":
			if !hasMedia {
				return update, errors.New("foreign load needs a media session")
			}
			update.foreign = "load"
		default:
			return update, fmt.Errorf("foreign is load or app, not %s", py.ValueRepr(v))
		}
	}
	if py.Truthy(p.Get("finish")) && !hasMedia {
		return update, errors.New("nothing is playing")
	}
	return update, nil
}

func (s *Sim) applyLocked(p *py.Object) error {
	if s.closed {
		return errors.New("simulator is closing")
	}
	if p == nil {
		return errors.New("a JSON object")
	}
	update, err := s.parseControlLocked(p)
	if err != nil {
		return err
	}
	// Reopening can fail if another listener has the port. Bind before
	// committing any state changes; the new accept loop cannot admit a
	// connection until this update releases s.mu.
	if !update.refuse {
		if err := s.listenCastLocked(); err != nil {
			return err
		}
	}
	if py.Truthy(p.Get("reset")) {
		s.resetLocked()
		s.dropCastLocked()
	}
	if py.Truthy(p.Get("clear")) {
		s.clearLocked()
	}
	for _, field := range []struct {
		key   string
		value *string
	}{{"name", &s.name}, {"model", &s.model}} {
		if p.Has(field.key) {
			*field.value = py.Str(p.Get(field.key))
		}
	}
	if p.Has("volume") {
		s.level = float64(max(0, min(100, update.volume))) / 100
	}
	if p.Has("muted") {
		s.muted = py.Truthy(p.Get("muted"))
	}
	if p.Has("app") {
		if update.appID != "" {
			s.launchLocked(update.appID)
		} else {
			s.app, s.media, s.lastIdle = nil, nil, nil
		}
		s.broadcastReceiverLocked(nil)
	}
	if p.Has("duration") {
		s.duration = update.duration
	}
	if p.Has("speed") {
		s.speed = update.speed
	}
	if p.Has("slow_pause") {
		s.slowPause = update.slowPause
	}
	if p.Has("slow_stop") {
		s.slowStop = update.slowStop
	}
	for _, field := range []struct {
		key   string
		value *bool
	}{
		{"standby", &s.standby}, {"inactive_input", &s.inactiveInput}, {"silent", &s.silent}, {"no_eureka", &s.noEureka}, {"no_https_eureka", &s.noHTTPS},
		{"eureka_403", &s.eureka403}, {"refuse_load", &s.refuseLoad}, {"refuse_volume", &s.refuseVolume},
		{"no_mdx", &s.noMDX}, {"no_pong", &s.noPong}, {"ignore_media_status", &s.ignoreMediaStatus},
	} {
		if p.Has(field.key) {
			*field.value = py.Truthy(p.Get(field.key))
		}
	}
	if p.Has("hold_load_reply") {
		s.holdLoadReply = py.Truthy(p.Get("hold_load_reply"))
		if !s.holdLoadReply {
			s.releaseLoadRepliesLocked()
		}
	}
	if p.Has("drop_after") {
		s.dropAfter = update.dropAfter
	}
	if p.Has("refuse_media") {
		s.refuseMedia = update.refuseMedia
	}
	if p.Has("foreign_control_reply") {
		s.foreignControlReply = update.foreignControlReply
	}
	s.refuse = update.refuse
	if p.Has("refuse") && s.refuse {
		s.refuseCastLocked()
	}
	if update.playing {
		s.playingLocked(update.playingURL, update.playingState, update.playingAt, update.playingInApp)
	}
	switch update.foreign {
	case "app":
		s.launchLocked(foreignApp)
		s.broadcastReceiverLocked(nil)
	case "load":
		// Withhold the unsolicited update; GET_STATUS still reports the
		// actual current media.
		s.foreignLocked(!py.Truthy(p.Get("delay_foreign_announcement")))
	}
	if py.Truthy(p.Get("finish")) {
		s.media.at = s.media.duration
		s.endLocked("FINISHED")
		s.broadcastMediaLocked(nil)
	}
	if py.Truthy(p.Get("drop")) {
		s.dropCastLocked()
	}
	return nil
}
