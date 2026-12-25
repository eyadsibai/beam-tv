//go:build linux || darwin

package demo

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"
)

const casterStartupTime = 5 * time.Second

type daemon struct {
	pid  int // guarded by supervisor.mu
	done chan struct{}
	err  error
}

// startCaster explicitly supervises the foreground caster. The supplied
// readiness check is for its private control socket, never the ordinary
// user's service. A failed start cancels and reaps the child before returning.
func (s *supervisor) startCaster(ready func(context.Context) error) error {
	if ready == nil {
		return errors.New("missing demo caster readiness check")
	}
	s.mu.Lock()
	if s.stopped || s.ctx.Err() != nil {
		s.mu.Unlock()
		return errors.New("demo ended")
	}
	if s.daemon != nil {
		s.mu.Unlock()
		return errors.New("demo caster already started")
	}
	d := &daemon{done: make(chan struct{})}
	s.daemon = d
	s.children.Add(1)
	s.running++
	s.mu.Unlock()
	go func() {
		defer close(d.done)
		defer s.end()
		code, err := s.child(s.ctx, childRequest{Role: "daemon", Tool: "cast", Args: []string{"daemon"}}, nil, io.Discard, io.Discard)
		if s.ctx.Err() == nil {
			if err != nil {
				d.err = fmt.Errorf("demo caster ended: %w", err)
			} else {
				d.err = fmt.Errorf("demo caster ended (exit %d)", code)
			}
			s.cancel()
		} else if err != nil && !errors.Is(err, s.ctx.Err()) {
			d.err = err
		}
	}()
	startup, cancel := context.WithTimeout(s.ctx, casterStartupTime)
	defer cancel()
	err := ready(startup)
	if err == nil {
		err = startup.Err()
	}
	if err != nil {
		s.cancel()
		<-d.done
		return errors.Join(err, d.err)
	}
	select {
	case <-d.done:
		return errors.Join(errors.New("demo caster did not stay running"), d.err)
	default:
		return nil
	}
}
