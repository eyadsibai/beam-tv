//go:build linux || darwin

package contract

import (
	"net"
	"strings"
	"testing"
)

// webHome is a home that `rimokon web` runs in, with no use for its TV.
func webHome(t *testing.T) *Home {
	t.Helper()
	h := New(t)
	h.ConfigTOML("default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '127.0.0.20'\n")
	return h
}

func startsWeb(h *Home, port string) *Process {
	p := h.Start("web", "--host", "127.0.0.1", "--port", port)
	p.CloseInput()
	return p
}

// Between the choice of a port and web's start, another program can take it.
func TestWebOnFreePort_TakenMeanwhile(t *testing.T) {
	t.Parallel()
	listener := func(t *testing.T, port string) {
		l, err := net.Listen("tcp", "127.0.0.1:"+port)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		go func() { // hang up at once: web asks whether it's another web, and would wait
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				c.Close()
			}
		}()
	}
	for _, tc := range []struct {
		name string
		take func(t *testing.T, port string)
	}{
		{"by another program", listener},
		{"by another test's web", func(t *testing.T, port string) { // ours says so, and ends well
			other := webHome(t)
			p := startsWeb(other, port)
			other.Until("the other web", func() bool { return strings.Contains(p.Out(), "/?t=") })
		}},
	} {
		t.Run(tc.name+", once", func(t *testing.T) {
			t.Parallel()
			h := webHome(t)
			var ports []string
			var p *Process
			var address string
			if said := failures(t, h, func(h *Home) {
				p, address = h.WebOnFreePort("127.0.0.1", func(port string) *Process {
					if ports = append(ports, port); len(ports) == 1 {
						tc.take(t, port)
					}
					return startsWeb(h, port)
				})
				if p.Ended() || address != "127.0.0.1:"+ports[len(ports)-1] || !strings.Contains(p.Out(), "http://"+address+"/?t=") {
					t.Errorf("web on %s (ended: %v) says %q", address, p.Ended(), p.Out())
				}
			}); said != "" {
				t.Error(said)
			}
			if len(ports) != 2 || ports[0] == ports[1] {
				t.Errorf("tried ports %q, want two", ports)
			}
		})
	}
	t.Run("every time", func(t *testing.T) {
		t.Parallel()
		h := webHome(t)
		var ports []string
		said := failures(t, h, func(h *Home) {
			h.WebOnFreePort("127.0.0.1", func(port string) *Process {
				ports = append(ports, port)
				listener(t, port)
				return startsWeb(h, port)
			})
		})
		want := "other programs took 5 free ports before web listened on them: 127.0.0.1:" + strings.Join(ports, ", 127.0.0.1:")
		if len(ports) != 5 || said != want {
			t.Errorf("tried %d ports and said %q, want %q", len(ports), said, want)
		}
	})
}

// What another port wouldn't mend fails at once.
func TestWebOnFreePort_AnotherFailure(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, want string
		start      func(h *Home, port string) *Process
	}{
		{"no such TV", "no TV called 'nope'", func(h *Home, port string) *Process {
			p := h.Start("-t", "nope", "web", "--port", port)
			p.CloseInput()
			return p
		}},
		{"a port it may not have", "(Permission denied)", func(h *Home, port string) *Process {
			return h.Script("echo \"rimokon web: can't listen on 127.0.0.1:" + port + " (Permission denied); try --port\" >&2; exit 1")
		}},
		{"another port that's taken", "127.0.0.1:1 (Address already in use)", func(h *Home, port string) *Process {
			return h.Script(`echo "rimokon web: can't listen on 127.0.0.1:1 (Address already in use); try --port" >&2; exit 1`)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tries := 0
			said := failures(t, webHome(t), func(h *Home) {
				h.WebOnFreePort("127.0.0.1", func(port string) *Process { tries++; return tc.start(h, port) })
			})
			if tries != 1 || !strings.HasPrefix(said, "web ended with exit code ") || !strings.Contains(said, tc.want) {
				t.Errorf("tried %d times and said %q, want once, and %q", tries, said, tc.want)
			}
		})
	}
}
