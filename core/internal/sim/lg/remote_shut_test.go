//go:build linux || darwin

package lg

import (
	"errors"
	"net"
	"net/http"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/ws"
	"github.com/eyadsibai/rimokon/core/internal/sim/simtest"
)

// Nobody at the TV answers its prompt: it says so much and no more, and nobody is let in.
func TestAPromptNobodyAnswers(t *testing.T) {
	simtest.Turn(t)
	s, err := Start(Options{Pairing: "timeout", PromptTime: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c, err := ws.Dial(within(t, 10*time.Second), "ws://"+s.Host()+":3000/")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Abort()
	c.Send(pair)
	hear(t, c, "PROMPT")
	stop := time.AfterFunc(300*time.Millisecond, c.Abort)
	defer stop.Stop()
	if msg, err := c.Recv(); err == nil {
		t.Errorf("it said %s", msg)
	}
	if st := s.State(); st.Paired != 0 || st.Prompts != 1 {
		t.Errorf("%d paired of %d prompts", st.Paired, st.Prompts)
	}
}

// Its remote's ports refuse, and what else it has answers; a wake doesn't open them.
func TestRemoteShut(t *testing.T) {
	simtest.Turn(t)
	s, err := Start(Options{RemoteShut: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	check := func(when string) {
		t.Helper()
		for _, port := range []int{wsPort, wssPort} {
			c, err := net.DialTimeout("tcp", net.JoinHostPort(s.Host(), strconv.Itoa(port)), time.Second)
			if err == nil {
				c.Close()
			}
			if !errors.Is(err, syscall.ECONNREFUSED) {
				t.Errorf("%s, port %d: %v", when, port, err)
			}
		}
		for _, page := range []string{":36866/apps/YouTube", ":1817/description.xml"} {
			req, _ := http.NewRequestWithContext(within(t, 5*time.Second), http.MethodGet, "http://"+s.Host()+page, nil)
			r, err := simtest.HTTP.Do(req)
			if err != nil {
				t.Errorf("%s, %s: %v", when, page, err)
				continue
			}
			r.Body.Close()
			if r.StatusCode != http.StatusOK {
				t.Errorf("%s, %s: %s", when, page, r.Status)
			}
		}
	}
	check("on")
	s.Set(map[string]any{"power": "off"})
	s.Set(map[string]any{"power": "on"})
	check("off and on again")
}
