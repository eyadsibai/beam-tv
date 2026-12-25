//go:build linux || darwin

package demo

import (
	"errors"
	"net"
	"net/url"

	"github.com/eyadsibai/rimokon/core/internal/web"
)

type browser struct {
	link string
	done chan struct{}
	err  error
}

// startBrowser publishes exactly one authenticated browser endpoint for this
// session. It uses the same executor as the terminal and browser. The
// supervisor's lifetime owns the listener and any commands started from it.
func (s *supervisor) startBrowser() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped || s.ctx.Err() != nil {
		return "", errors.New("demo ended")
	}
	if s.browser != nil {
		return s.browser.link, nil
	}
	remote, key, err := web.NewDemo(s.Execute, func() any { return s.session.State() })
	if err != nil {
		return "", err
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	address := url.URL{Scheme: "http", Host: l.Addr().String(), Path: "/", RawQuery: url.Values{"t": []string{key}}.Encode()}
	b := &browser{link: address.String(), done: make(chan struct{})}
	s.browser = b
	go func() {
		defer close(b.done)
		defer l.Close()
		b.err = remote.Serve(s.ctx, l)
		if b.err != nil {
			s.cancel()
		}
	}()
	return b.link, nil
}
