package mqtt

import (
	"context"
	"crypto/rand"
	"errors"
	"strings"
	"time"
)

// A bus is one clean session. It must use a retained offline will on
// Availability, QoS 0 for commands and acknowledge retained publishes.
// Never reconnect or queue work on an old session. The event loop below
// is the single writer. Transport callbacks only hand off fresh messages.
type Bus interface {
	Publish(ctx context.Context, topic, payload string, retain bool) error
	Subscribe(ctx context.Context, topics []string) error
}

type Message struct {
	Topic, Payload      string
	At                  time.Time
	QoS                 byte
	Retained, Duplicate bool
}

type Bridge struct {
	path         string
	manifest     manifest
	targets      []Target
	fields       []entity
	commands     map[string]entity
	observed     map[string]string
	online       bool
	connected    func()
	notify       func(string)
	pending      []string
	refused      map[string]time.Time // when each command topic was last reported
	Availability string
}

var ErrRefused = errors.New("MQTT action refused; check the selected device and its current settings")
var ErrReview = errors.New("MQTT export changed; review it before reconnecting")

func (x *Bridge) start(ctx context.Context, b Bus) error {
	x.online = false
	x.build(strings.ToLower(rand.Text()))
	if err := x.track(ctx, b, x.inventory()); err != nil {
		return err
	}
	if err := b.Publish(ctx, x.Availability, "offline", true); err != nil {
		return err
	}
	topics := []string{birth}
	for _, f := range x.fields {
		if f.command != "" {
			topics = append(topics, f.command)
		}
	}
	if err := b.Subscribe(ctx, topics); err != nil {
		return err
	}
	if err := x.announce(ctx, b); err != nil {
		return err
	}
	x.online = true
	return nil
}

func (x *Bridge) announce(ctx context.Context, b Bus) error {
	for i := range x.targets {
		if !x.authorized(i) {
			return ErrReview
		}
	}
	for _, f := range x.fields {
		if err := b.Publish(ctx, f.config, f.discovery, true); err != nil {
			return err
		}
	}
	clear(x.observed)
	return nil
}

func (x *Bridge) Shutdown(ctx context.Context, b Bus) error {
	x.online = false
	return b.Publish(ctx, x.Availability, "offline", true)
}

func (x *Bridge) changed(ctx context.Context, b Bus, k, v string) error {
	if old, ok := x.observed[k]; ok && old == v {
		return nil
	}
	if err := b.Publish(ctx, k, v, true); err != nil {
		return err
	}
	x.observed[k] = v
	return nil
}

func (x *Bridge) report(ctx context.Context, b Bus, i int, values map[string]string) error {
	if !x.authorized(i) {
		return ErrReview
	}
	for _, f := range x.fields {
		if f.target != i || f.Component == "button" || f.Component == "scene" {
			continue
		}
		value := values[f.Key]
		available := "online"
		if !f.Accepts(value) && !(f.Component == "select" && value == "None") {
			available = "offline"
			value = ""
		}
		if err := x.changed(ctx, b, f.base+"state", value); err != nil {
			return err
		}
		if err := x.changed(ctx, b, f.base+"available", available); err != nil {
			return err
		}
	}
	return nil
}

func (m Message) fresh() bool {
	age := time.Since(m.At)
	return age >= 0 && age <= 3*time.Second
}

func (x *Bridge) command(m Message) (entity, error) {
	if len(m.Payload) > 256 || len(m.Topic) > 384 {
		return entity{}, ErrRefused
	}
	f, ok := x.commands[m.Topic]
	if !ok || m.Retained || m.Duplicate || m.QoS != 0 || !f.Accepts(m.Payload) {
		return entity{}, ErrRefused
	}
	if !m.fresh() {
		return entity{}, ErrRefused
	}
	if !x.authorized(f.target) {
		x.online = false
		return entity{}, ErrReview
	}
	return f, nil
}
