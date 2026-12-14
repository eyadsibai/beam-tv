//go:build linux || darwin

package contract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/netdial"
)

// Simulator is a pretend TV or speaker that's running, in this process (internal/sim/...)
// or another. Everything else about it is asked over HTTP on its control port, the same for
// every kind: GET /_sim/state is what it shows and what it was sent, as JSON, and POST
// /_sim/set changes it (400, and nothing changed, for a bad value).
type Simulator interface {
	Host() string // the loopback address it's on
	ControlPort() int
	Close() error
}

// Sim is a test's simulator.
type Sim struct {
	Simulator
	t testing.TB
}

// NewSim is the simulator that start started, for this test alone: it's closed when the
// test ends, so there's nothing to put back between tests.
func NewSim(t testing.TB, start func() (Simulator, error)) *Sim {
	t.Helper()
	s, err := start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return &Sim{s, t}
}

// Set changes the simulator: the fields of its state by their JSON names, and the ways it
// can misbehave.
func (s *Sim) Set(changes map[string]any) {
	s.t.Helper()
	body, err := json.Marshal(changes)
	if err != nil {
		s.t.Fatal(err)
	}
	s.ask("POST", "/_sim/set", body)
}

// State reads the simulator's state into state, a pointer to the kind's State or to a
// struct of only the fields a test looks at.
func (s *Sim) State(state any) {
	s.t.Helper()
	if err := json.Unmarshal(s.ask("GET", "/_sim/state", nil), state); err != nil {
		s.t.Fatalf("/_sim/state: %v", err)
	}
}

// direct never goes through a proxy.
var direct = &http.Client{
	Transport: &http.Transport{DialContext: netdial.Dialer{}.DialContext, DisableKeepAlives: true},
	Timeout:   10 * time.Second,
}

func (s *Sim) ask(method, path string, body []byte) []byte {
	s.t.Helper()
	answer, err := ask(method, "http://"+net.JoinHostPort(s.Host(), strconv.Itoa(s.ControlPort()))+path, body)
	if err != nil {
		s.t.Fatalf("%s %s: %v", path, body, err)
	}
	return answer
}

func ask(method, url string, body []byte) ([]byte, error) {
	req, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	r, err := direct.Do(req)
	if err != nil {
		return nil, err
	}
	defer r.Body.Close()
	answer, err := io.ReadAll(r.Body)
	if err == nil && r.StatusCode != http.StatusOK {
		err = fmt.Errorf("%s: %s", r.Status, answer)
	}
	return answer, err
}
