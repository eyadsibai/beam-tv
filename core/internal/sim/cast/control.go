//go:build linux || darwin

package cast

import (
	"errors"
	"fmt"
	"math"

	"github.com/eyadsibai/beam-tv/core/internal/py"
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

func asInt(v any) (int, bool) {
	if str, ok := v.(string); ok {
		i, ok := py.Int(str)
		if !ok {
			return 0, false
		}
		if !i.IsInt64() {
			if i.Sign() < 0 {
				return math.MinInt, true
			}
			return math.MaxInt, true
		}
		v = py.Number(i.String())
	}
	f, ok := asFloat(v)
	if !ok {
		return 0, false
	}
	if f >= float64(math.MaxInt) {
		return math.MaxInt, true
	}
	if f <= float64(math.MinInt) {
		return math.MinInt, true
	}
	return int(f), true
}

func (s *Sim) applyLocked(p *py.Object) error {
	if s.closed {
		return errors.New("simulator is closing")
	}
	if p == nil {
		return errors.New("a JSON object")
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
		v, ok := asInt(p.Get("volume"))
		if !ok {
			return errors.New("volume is an integer")
		}
		s.level = float64(max(0, min(100, v))) / 100
	}
	if p.Has("muted") {
		s.muted = py.Truthy(p.Get("muted"))
	}
	if p.Has("app") {
		if v := p.Get("app"); py.Truthy(v) {
			id, _ := v.(string)
			if _, ok := apps[id]; !ok {
				return errors.New(py.ValueRepr(v))
			}
			s.launchLocked(id)
		} else {
			s.app, s.media, s.lastIdle = nil, nil, nil
		}
		s.broadcastReceiverLocked(nil)
	}
	for _, field := range []struct {
		key   string
		value *float64
	}{{"duration", &s.duration}, {"speed", &s.speed}} {
		if p.Has(field.key) {
			n, ok := asFloat(p.Get(field.key))
			if !ok {
				return fmt.Errorf("%s is a number", field.key)
			}
			*field.value = n
		}
	}
	for _, field := range []struct {
		key   string
		value *bool
	}{
		{"silent", &s.silent}, {"no_eureka", &s.noEureka}, {"no_https_eureka", &s.noHTTPS},
		{"eureka_403", &s.eureka403}, {"refuse_load", &s.refuseLoad}, {"refuse_volume", &s.refuseVolume},
		{"no_mdx", &s.noMDX}, {"no_pong", &s.noPong},
	} {
		if p.Has(field.key) {
			*field.value = py.Truthy(p.Get(field.key))
		}
	}
	if p.Has("drop_after") {
		n, ok := asInt(p.Get("drop_after"))
		if !ok {
			return errors.New("drop_after is an integer")
		}
		s.dropAfter = n
	}
	if p.Has("refuse") {
		s.refuse = py.Truthy(p.Get("refuse"))
		if s.refuse {
			s.refuseCastLocked()
		}
	}
	if !s.refuse {
		if err := s.listenCastLocked(); err != nil {
			return err
		}
	}
	if v := p.Get("playing"); py.Truthy(v) {
		playing := py.AsObject(v)
		url, ok := playing.Get("url").(string)
		if !ok {
			return errors.New("'url'")
		}
		state := "PLAYING"
		if playing.Has("state") {
			state = py.Str(playing.Get("state"))
		}
		s.playingLocked(url, state)
	}
	if v := p.Get("foreign"); py.Truthy(v) {
		switch v {
		case "app":
			s.launchLocked(foreignApp)
			s.broadcastReceiverLocked(nil)
		case "load":
			if s.media == nil {
				return errors.New("foreign load needs a media session")
			}
			s.foreignLocked()
		default:
			return fmt.Errorf("foreign is load or app, not %s", py.ValueRepr(v))
		}
	}
	if py.Truthy(p.Get("finish")) {
		if s.media == nil {
			return errors.New("nothing is playing")
		}
		s.media.at = s.media.duration
		s.endLocked("FINISHED")
		s.broadcastMediaLocked(nil)
	}
	if py.Truthy(p.Get("drop")) {
		s.dropCastLocked()
	}
	return nil
}
