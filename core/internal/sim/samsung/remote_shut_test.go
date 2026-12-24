//go:build linux || darwin

package samsung

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/sim/simtest"
)

// Its remote's port refuses, and it still says what it is and that it's on; coming on from
// standby doesn't open the port.
func TestRemoteShut(t *testing.T) {
	simtest.Turn(t)
	s, err := Start(Options{RemoteShut: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	check := func(when string) {
		t.Helper()
		c, err := net.DialTimeout("tcp", net.JoinHostPort(s.Host(), strconv.Itoa(wssPort)), time.Second)
		if err == nil {
			c.Close()
		}
		if !errors.Is(err, syscall.ECONNREFUSED) {
			t.Errorf("%s: %v", when, err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+s.Host()+":8001/api/v2/", nil)
		r, err := simtest.HTTP.Do(req)
		if err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Errorf("%s: %s", when, r.Status)
		}
	}
	check("on")
	s.Set(map[string]any{"tls_delay_ms": 1})
	s.Set(map[string]any{"power": "standby"})
	s.Set(map[string]any{"power": "on"})
	time.Sleep(100 * time.Millisecond) // well past the delay it would open after
	check("off and on again")
}
