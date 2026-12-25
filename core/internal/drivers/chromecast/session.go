package chromecast

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/castv2"
	"github.com/eyadsibai/rimokon/core/internal/shared/jsonv"
)

// Session is one connection to a Google Cast device, kept for as long as videos are sent to
// it, for the caster.
type Session struct {
	Host, Name, Model string
	caster            *caster
	life              context.Context
	end               context.CancelFunc
}

// Connect connects to the device at host. ctx is for the connecting only.
func Connect(ctx context.Context, host string) (*Session, error) {
	info := make(chan castv2.Info, 1)
	asking, enough := context.WithCancel(ctx)
	defer enough()
	go func() {
		i, _ := castv2.DeviceInfo(asking, host)
		info <- i
	}()
	life, end := context.WithCancel(context.Background())
	stop := context.AfterFunc(ctx, end) // given up on while connecting, its name waited for included
	l, err := connectLink(life, host)
	var who castv2.Info
	waited := err == nil
	if waited {
		who = <-info
	}
	if !stop() && err == nil {
		l.close()
		err = ctx.Err()
	}
	if err != nil {
		end()
		if !waited { // its name's lookup, cut short: nothing Connect started outlives it
			enough()
			<-info
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("can't reach the Cast device at " + host)
	}
	if who.Model == "Unknown model name" {
		who.Model = ""
	}
	return &Session{Host: host, Name: who.Name, Model: who.Model, caster: &caster{link: l, name: who.Name}, life: life, end: end}, nil
}

// Gone says whether the connection was lost, and couldn't be made again.
func (s *Session) Gone() bool {
	select {
	case <-s.caster.link.kept:
		return true
	default:
		return false
	}
}

// Do does one request: the fields of its answer. Requests are made one at a time:
//
//	{"cmd": "load", "url": ..., "mime": ..., "title": ..., "subs": <vtt url>, "start": secs, "live": bool}
//	{"cmd": "status"}  -> {"state": "PLAYING", "position": ..., ...}
//	{"cmd": "stop_ours", "given": [urls]}  -> {"left": true} if what's on isn't known to be ours: a stop
//	    nobody asked for. given is what other connections had it play
//	{"cmd": "others", "given": [urls]}  -> {"others": bool}: what's on is known to be another sender's
//	play, pause, stop; seek {"t": secs}; volume {"level": 0-100}; mute {"on": bool}; youtube {"video": id}
func (s *Session) Do(wait time.Duration, req *jsonv.Object) (*jsonv.Object, error) {
	if s.Gone() {
		return nil, errors.New("lost the Cast device")
	}
	ctx, cancel := context.WithTimeout(s.life, wait)
	defer cancel()
	out, err := s.caster.do(ctx, req)
	if err != nil && ctx.Err() != nil {
		return nil, fmt.Errorf("the Cast device didn't answer %s in %vs", text(req.Get("cmd")), wait.Seconds())
	}
	return out, err
}

func text(v any) string { s, _ := v.(string); return s }

// Close leaves the device.
func (s *Session) Close() {
	s.caster.link.close()
	s.end()
}
