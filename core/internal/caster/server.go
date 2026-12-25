package caster

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"net"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/demomode"
)

// Server hands the TVs their videos, and ffmpeg a link's media.
//
// It listens only where it's needed, and only for as long: on the address that faces each TV
// being cast to (Open), and on 127.0.0.1 while there's a link to relay (Relay). Only those TVs,
// and this computer, get an answer, and only at an address with a random part; the rest get a
// 403 or a 404.
type Server struct {
	Port  int // 0 asks the kernel for a port when the first door opens
	Log   func(level, line string)
	Debug bool // log what the TVs ask for (CAST_DEBUG=1), to see why one won't play something

	boundPort atomic.Int32 // the kernel-selected port for Port == 0

	headerTime time.Duration    // a TV has to send its request's headers in; 10 s when it's 0
	quietTime  time.Duration    // a conversion may say nothing once its TV may have hung up; 30 s when it's 0
	now        func() time.Time // the clock what a TV fetched is timed by (the tests'); time.Now when nil

	mu     sync.Mutex
	doors  map[string]*door // by the address they listen on
	tvs    map[string]int   // the addresses that may connect, and how many TVs have each
	sent   map[string]*Sent // by token
	relays []*relay         // the oldest first
	inside func() *door     // releases the door the relays are behind
}

// port is the common port of the active doors (or the explicitly configured port).
func (s *Server) port() int {
	if s.Port != 0 {
		return s.Port
	}
	return int(s.boundPort.Load())
}

func (s *Server) log(level, line string) {
	if s.Log != nil {
		s.Log(level, line)
	}
}

func (s *Server) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *Server) find(token string) *Sent {
	s.mu.Lock()
	defer s.mu.Unlock()
	var found *Sent
	for t, v := range s.sent {
		if subtle.ConstantTimeCompare([]byte(t), []byte(token)) == 1 {
			found = v
		}
	}
	return found
}

// admits says whether an address may ask for anything: a TV that's been let in, or this computer.
func (s *Server) admits(ip string) bool {
	if thisComputer(ip) {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tvs[ip] > 0
}

func thisComputer(ip string) bool { return ip == "127.0.0.1" || ip == "::1" }

// plainIP is an address as a connection's is written: an IPv4 one never as IPv6, and no zone.
func plainIP(s string) string {
	s, _, _ = strings.Cut(s, "%")
	if ip := net.ParseIP(s); ip != nil {
		return ip.String()
	}
	return s
}

// secret is a random part of an address, n bytes of it.
func secret(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// ---------- what ffmpeg reads of a link ----------

// Relay gives ffmpeg an address on this computer for each of a link's media; page is the link,
// visited. Without it nothing at home is fetched.
func (s *Server) Relay(media []Media, page *Page) ([]string, error) {
	out, err := s.addRelays(media, page)
	return out, withHolder(err)
}

func (s *Server) addRelays(media []Media, page *Page) ([]string, error) {
	if demomode.Active() != nil {
		return nil, demomode.ErrOutside
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inside == nil {
		inside, err := s.open("127.0.0.1")
		if err != nil {
			return nil, err
		}
		s.inside = inside
	}
	var out []string
	for _, m := range media {
		r := newRelay(secret(24), m, page, s.port())
		r.log = s.log
		s.relays = append(s.relays, r)
		out = append(out, r.address("v", m.URL))
	}
	s.relays = s.relays[max(0, len(s.relays)-relaysKept):] // the oldest: links long gone
	return out, nil
}

// ForgetRelays is for when no link plays, or waits to: their addresses go, and the door to
// them closes. One an ffmpeg still reads goes when that ffmpeg has ended (#625): asking to stop
// it isn't its end.
func (s *Server) ForgetRelays() {
	s.forgetExcept(nil)
}

func (s *Server) forgetExcept(keep []string) {
	s.mu.Lock()
	for _, r := range s.relays {
		if !slices.Contains(keep, r.address("v", r.url)) {
			r.forgotten = true
		}
	}
	last := s.dropRelays()
	s.mu.Unlock()
	last.shutdown()
}

// dropRelays lets go of the forgotten relays that no ffmpeg reads, and the door with the last
// relay, which the caller shuts. The lock is held.
func (s *Server) dropRelays() (last *door) {
	s.relays = slices.DeleteFunc(s.relays, func(r *relay) bool { return r.forgotten && r.readers == 0 })
	if len(s.relays) == 0 && s.inside != nil {
		last = s.inside()
		s.inside = nil
	}
	return last
}

// readRelays is for an ffmpeg that's about to read c: the relays it reads stay until done, after
// it has ended, even once they're forgotten.
func (s *Server) readRelays(c *Conversion) (done func()) {
	if s == nil || c == nil {
		return func() {}
	}
	s.mu.Lock()
	var held []*relay
	for _, in := range c.Inputs {
		u, err := url.Parse(in)
		if !IsURL(in) || err != nil {
			continue
		}
		if parts := strings.Split(u.Path, "/"); len(parts) > 2 && parts[1] == "relay" {
			for _, r := range s.relays {
				if subtle.ConstantTimeCompare([]byte(r.key), []byte(parts[2])) == 1 && !slices.Contains(held, r) {
					r.readers++
					held = append(held, r)
				}
			}
		}
	}
	s.mu.Unlock()
	return sync.OnceFunc(func() {
		if len(held) == 0 {
			return
		}
		s.mu.Lock()
		for _, r := range held {
			r.readers--
		}
		last := s.dropRelays()
		s.mu.Unlock()
		last.shutdown()
	})
}

// Refused is why some of the link's media wasn't fetched, nil when nothing was refused. A
// forgotten relay's reasons are an earlier link's.
func (s *Server) Refused() (why *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.relays {
		if r.forgotten {
			continue
		}
		if w := r.refused(); w != nil && (why == nil || why == errAround) {
			why = w
		}
	}
	return why
}

// wentAround notes that an ffmpeg asked for an address other than the relay's, if it's one of
// Beam's by its login: any program here can ask.
func (s *Server) wentAround(login string) bool {
	s.mu.Lock()
	relays := slices.Clone(s.relays)
	s.mu.Unlock()
	var from *relay
	for _, r := range relays {
		if subtle.ConstantTimeCompare([]byte("Basic "+base64.StdEncoding.EncodeToString([]byte("beam:"+r.login))), []byte(login)) == 1 {
			from = r
		}
	}
	if from == nil {
		return false
	}
	from.refuse(errAround)
	return true
}

// ffmpegEnv is the environment of an ffmpeg that reads a link: the relay is its proxy, for every
// address, so one it finds in the media by itself gets no further than here. The user's own proxy
// is the relay's to use. The login tells that it's this ffmpeg that asks; it isn't the key in the
// relay's address, which is on the command line for all to read. nil, this program's, for a file.
func (s *Server) ffmpegEnv(c *Conversion) []string {
	i := slices.IndexFunc(c.Inputs, IsURL)
	if i < 0 {
		return nil
	}
	login := ""
	if u, err := url.Parse(c.Inputs[i]); err == nil {
		if parts := strings.Split(u.Path, "/"); len(parts) > 2 {
			if r := s.relay(parts[2]); r != nil {
				login = "beam:" + r.login + "@"
			}
		}
	}
	env := slices.DeleteFunc(os.Environ(), func(v string) bool {
		name, _, _ := strings.Cut(v, "=")
		return strings.HasSuffix(strings.ToLower(name), "_proxy")
	})
	return append(env, "http_proxy=http://"+login+"127.0.0.1:"+strconv.Itoa(s.port()), "no_proxy=")
}

func (s *Server) relay(key string) *relay {
	s.mu.Lock()
	defer s.mu.Unlock()
	var found *relay
	for _, r := range s.relays {
		if subtle.ConstantTimeCompare([]byte(r.key), []byte(key)) == 1 {
			found = r
		}
	}
	return found
}
