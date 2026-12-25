package mqtt

import (
	"context"
	"errors"
	"time"
)

type Will struct {
	Topic, Payload string
	Retained       bool
}

func (x *Bridge) Will() Will {
	return Will{Topic: x.Availability, Payload: "offline", Retained: true}
}

// One session and a bounded handoff. Close must tear down the
// connection without preserving pending work. On unexpected loss it must
// let the broker deliver the will.
type Session interface {
	Bus
	Messages() <-chan Message
	Lost() <-chan struct{}
	Close()
}

var ErrLink = errors.New("MQTT broker disconnected")

// Serve serializes device writes, coalesces overdue ticks and abandons the
// current subscription on any transport failure. A new connection always
// starts with fresh command topics and another check of the approved IDs.
func (x *Bridge) Serve(ctx context.Context, s Session, interval time.Duration) error {
	defer s.Close()
	if interval < 10*time.Second {
		return errors.New("poll at most once per ten seconds")
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = x.Shutdown(closeCtx, s)
	}()
	if err := x.Start(ctx, s); err != nil {
		return err
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-s.Lost():
			return ErrLink
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
			if err := x.Poll(ctx, s); err != nil {
				return err
			}
		case m, ok := <-s.Messages():
			if !ok {
				return ErrLink
			}
			select {
			case <-s.Lost():
				return ErrLink
			default:
			}
			if err := x.Receive(ctx, s, m); err != nil && !errors.Is(err, ErrRefused) {
				return err
			}
		}
	}
}
