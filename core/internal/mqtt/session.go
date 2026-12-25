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

// Readers can overlap, but only the service goroutine publishes or sets
// anything. At most one observation per device. An interrupted read can
// never replace the reading taken after a write.
type observation struct {
	stop   context.CancelFunc
	ready  chan struct{}
	values map[string]string
}

// A command that goes on being refused is reported this often.
const refusalsApart = 10 * time.Minute

type cycle struct {
	*Bridge
	ctx    context.Context
	bus    Bus
	active map[int]*observation
	wake   chan struct{}
	born   time.Time        // when Home Assistant last said it's back, and was answered
	again  <-chan time.Time // when the next answer is due, for one that said so since
}

// Anybody may say that Home Assistant is back. All devices are asked then, and all of the
// discovery is sent: no more often than this.
var birthsApart = 10 * time.Second

func (c *cycle) welcome() error {
	if c.again != nil {
		return nil
	}
	if wait := birthsApart - time.Since(c.born); wait > 0 {
		c.again = time.After(wait)
		return nil
	}
	c.born = time.Now()
	if err := c.announce(c.ctx, c.bus); err != nil {
		c.online = false
		return err
	}
	c.refreshAll()
	return nil
}

func (x *Bridge) cycle(ctx context.Context, b Bus) *cycle {
	return &cycle{Bridge: x, ctx: ctx, bus: b, active: map[int]*observation{}, wake: make(chan struct{}, 1)}
}

func (c *cycle) refresh(i int) {
	if c.active[i] != nil {
		return
	}
	probe, stop := context.WithTimeout(c.ctx, 3*time.Second)
	r := &observation{stop: stop, ready: make(chan struct{})}
	c.active[i] = r
	go func() {
		r.values = c.targets[i].Device.Observe(probe)
		if probe.Err() != nil {
			r.values = nil
		}
		close(r.ready)
		// The loop drains all completed reads. One wakeup covers them all.
		select {
		case c.wake <- struct{}{}:
		default:
		}
	}()
}

func (c *cycle) refreshAll() {
	for i := range c.targets {
		if len(c.targets[i].Fields) > 0 {
			c.refresh(i)
		}
	}
}

func (c *cycle) interrupt(i int) {
	if r := c.active[i]; r != nil {
		r.stop()
		<-r.ready
		delete(c.active, i)
	}
}

func (c *cycle) finish() {
	for _, r := range c.active {
		r.stop()
	}
	for _, r := range c.active {
		<-r.ready
	}
}

func (c *cycle) publishReady() error {
	for i, r := range c.active {
		select {
		case <-r.ready:
			c.interrupt(i)
			if err := c.report(c.ctx, c.bus, i, r.values); err != nil {
				c.online = false
				return err
			}
			if d, ok := c.targets[i].Device.(Shower); ok {
				d.Shown(r.values)
			}
		default:
		}
	}
	if len(c.active) == 0 {
		return c.changed(c.ctx, c.bus, c.Availability, "online")
	}
	return nil
}

func (c *cycle) receive(m Message) error {
	if !c.online || c.ctx.Err() != nil {
		return ErrRefused
	}
	if m.Topic == birth && m.Payload == "online" {
		if m.Retained {
			return nil
		}
		return c.welcome()
	}
	f, err := c.command(m)
	// Only a reviewed topic, never the payload or a driver error.
	defer func() {
		// Nor again and again: whoever sends them could fill the journal.
		if known, ok := c.commands[m.Topic]; ok && c.notify != nil && err != nil && time.Since(c.refused[m.Topic]) > refusalsApart {
			c.refused[m.Topic] = time.Now()
			c.notify("refused command: " + c.targets[known.target].Name + " " + known.Key)
		}
	}()
	if err != nil {
		return err
	}
	// Interrupt just this owner. Reads of the other TVs carry on. The
	// publisher ignores any wakeup from the interrupted observation.
	scene := f.Component == "scene"
	if scene {
		// A scene may touch several reviewed devices. An earlier status
		// read must not overwrite the result on a linked speaker.
		for i := range c.active {
			c.interrupt(i)
		}
	} else {
		c.interrupt(f.target)
	}
	if c.ctx.Err() != nil {
		return c.ctx.Err()
	}
	if !c.authorized(f.target) {
		err = ErrReview
		return err
	}
	// Draining a cancelled read can itself take the rest of the
	// command window. Never start such a late action.
	if !m.fresh() {
		c.refreshAll()
		err = ErrRefused
		return err
	}
	run, cancel := context.WithTimeout(c.ctx, 8*time.Second)
	defer cancel()
	err = c.targets[f.target].Device.Set(run, f.Key, m.Payload)
	// A timeout can mean a lost reply. Check what the device says, even then.
	if scene {
		c.refreshAll()
	} else {
		c.refresh(f.target)
	}
	if err != nil {
		return ErrRefused
	}
	return nil
}

func (x *Bridge) Serve(ctx context.Context, s Session, interval time.Duration) error {
	defer s.Close()
	if interval < 10*time.Second {
		return errors.New("poll at most once per ten seconds")
	}
	defer func() {
		short, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = x.Shutdown(short, s)
	}()
	if err := x.start(ctx, s); err != nil {
		return err
	}
	c := x.cycle(ctx, s)
	defer c.finish()
	if x.connected != nil {
		x.connected()
	}
	c.refreshAll()
	tick := time.NewTicker(interval)
	defer tick.Stop()
	clock := clocks{start: now()}
	for {
		if clock.slept() {
			return ErrLink
		}
		select {
		case <-s.Lost():
			return ErrLink
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
			c.refreshAll()
		case <-c.again:
			c.again = nil
			if err := c.welcome(); err != nil {
				return err
			}
		case <-c.wake:
			if err := c.publishReady(); err != nil {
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
			// What was sent before the computer slept arrives now, and looks new. The
			// next session has other command topics.
			if clock.slept() {
				return ErrLink
			}
			if err := c.receive(m); err != nil && !errors.Is(err, ErrRefused) {
				return err
			}
		}
	}
}
