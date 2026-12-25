package web

import (
	"context"
	"crypto/rand"
	"errors"
	"net"

	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
)

// DemoExecutor is the session supervisor's command boundary. Every request is
// checked and executed there; the demo web server never starts a tool or pipe
// from its own process environment.
type DemoExecutor func(context.Context, []string, string) (bool, string)

type demoSession struct {
	cookie string
	state  func() any
}

// NewDemo creates an in-memory, separately authenticated remote for one demo.
// Its cookie name is unique even on the same loopback host as a real remote:
// cookie isolation is by host, not TCP port.
func NewDemo(execute DemoExecutor, state func() any) (*Server, string, error) {
	if execute == nil || state == nil {
		return nil, "", errors.New("the demo remote needs a session executor and state source")
	}
	key := rand.Text()
	rimokonlog.NoteSecret(key)
	b := &Beam{Path: func() string { return "rimokon" }, TV: "demo_tv", demoRun: execute,
		IsCommand: func(string) bool { return true },
		// The tour has one simulated TV. Its supervisor allows listing apps
		// and individual keys, but never an external pipe or a video link.
		About: func(string) Kind { return Kind{Apps: true} }}
	return &Server{Beam: b, keyNow: func() string { return key }, demo: &demoSession{cookie: "rimokon_demo_" + rand.Text(), state: state}}, key, nil
}

func demoListener(l net.Listener) bool {
	addr, ok := l.Addr().(*net.TCPAddr)
	return ok && addr.IP.To4() != nil && addr.IP.IsLoopback() && addr.Port != 0
}

func demoPost(path string) bool {
	switch path {
	case "/api/status", "/api/inputs", "/api/tvsearch", "/api/key", "/api/media", "/api/volume", "/api/app", "/api/type", "/api/cast", "/api/demo-sample":
		return true
	default:
		return false
	}
}
