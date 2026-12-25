//go:build linux || darwin

// Package cast is a simulated Google Cast device for Beam's tests. It provides
// CASTV2 over TLS, Eureka over HTTPS and HTTP, and the HTTP control endpoints of
// tests/sim/cast_sim.py. The simulator never listens outside loopback.
// Between clears or resets it records at most 4096 Cast/Eureka requests and
// 4 MiB of variable input bytes. Over-limit Cast requests close their sender;
// Eureka returns 503. State and control requests remain available.
package cast

import (
	"cmp"
	"crypto/tls"
	"net"
	"sync"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
)

const (
	CastPort  = 8009
	HTTPSPort = 8443
	HTTPPort  = 8008

	Name       = "Kitchen TV"
	Model      = "Chromecast Ultra"
	udn        = "5bb2a2d0-7c3b-11ee-b962-0242ac120002"
	foreignApp = "CA5E8412"
	foreignURL = "http://192.0.2.99/someone-else.mp4"

	// At most one additional load or screen ID is retained per Cast
	// message. The request limit bounds fixed per-entry overhead and the
	// byte limit covers variable input (64 maximum-size Cast frames).
	maxHistoryRequests = 4096
	maxHistoryBytes    = 4 << 20
)

// Options selects the simulator's IPv4 loopback address. An empty Host chooses
// one with all three ports free.
type Options struct {
	Host    string
	UDN     string // the device's id ("": the usual one)
	Network bool   // Host may be in 192.0.2.0/24, which a lab has on a network of its own
}

// Sim is a running device. All state and all listener/connection registrations
// are protected by mu; no network I/O waits while mu is held.
type Sim struct {
	host, udn         string
	tlsConfig         *tls.Config
	mu                sync.Mutex
	wg                sync.WaitGroup
	closed            bool
	close             sync.Once
	done              chan struct{}
	cast, http, https net.Listener
	sockets           map[net.Conn]bool    // true for Cast, including incomplete TLS handshakes
	conns             map[*connection]bool // handshaken Cast connections

	next                                                                                  int
	name, model                                                                           string
	level                                                                                 float64
	muted                                                                                 bool
	app                                                                                   *app
	media                                                                                 *media
	lastIdle                                                                              *py.Object
	duration, speed                                                                       float64
	standby, inactiveInput                                                                bool
	refuse, silent, noEureka, noHTTPS, eureka403, refuseLoad, refuseVolume, noMDX, noPong bool
	dropAfter                                                                             int
	messages, loads, screenIDs, eureka                                                    []any
	historyBytes                                                                          int
	refuseMedia                                                                           string // optional refusal reason for PLAY, PAUSE, STOP and SEEK
	ignoreMediaStatus                                                                     bool   // GET_STATUS receives no reply; media control still works
	holdLoadReply                                                                         bool
	heldLoads                                                                             map[*connection]heldLoadReply
	foreignControlReply                                                                   string  // one-shot collision on the selected media command
	slowPause, slowStop                                                                   float64 // seconds from taking a PAUSE or STOP to doing it
}

// Start binds all three ports before returning.
func Start(opts Options) (*Sim, error) {
	cert, err := simkit.Certificate(Name)
	if err != nil {
		return nil, err
	}
	tc := &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	if opts.Host != "" {
		if err := simkit.CheckHost(opts.Host, opts.Network); err != nil {
			return nil, err
		}
		return start(opts, tc)
	}
	var sim *Sim
	err = simkit.OwnHost(func(host string) (err error) {
		opts.Host = host
		sim, err = start(opts, tc)
		return err
	})
	return sim, err
}

func start(opts Options, tc *tls.Config) (*Sim, error) {
	host := opts.Host
	s := &Sim{host: host, udn: cmp.Or(opts.UDN, udn), tlsConfig: tc, next: 1, done: make(chan struct{}),
		sockets: make(map[net.Conn]bool), conns: make(map[*connection]bool)}
	s.resetLocked()
	var err error
	for _, endpoint := range []struct {
		port int
		dest *net.Listener
	}{
		{CastPort, &s.cast}, {HTTPPort, &s.http}, {HTTPSPort, &s.https},
	} {
		*endpoint.dest, err = simkit.Listen(host, endpoint.port)
		if err != nil {
			for _, l := range []net.Listener{s.cast, s.http, s.https} {
				if l != nil {
					l.Close()
				}
			}
			return nil, err
		}
	}
	s.serveLocked(s.cast, CastPort)
	s.serveLocked(s.http, HTTPPort)
	s.serveLocked(s.https, HTTPSPort)
	s.wg.Add(1)
	go s.clock()
	return s, nil
}

func (s *Sim) Host() string     { return s.host }
func (s *Sim) ControlPort() int { return HTTPPort }

// Close stops listening, drops connections (including incomplete TLS
// handshakes) and waits until all users of the listeners have gone.
func (s *Sim) Close() error {
	s.close.Do(func() {
		s.mu.Lock()
		s.closed = true
		close(s.done)
		for _, l := range []net.Listener{s.cast, s.http, s.https} {
			if l != nil {
				l.Close()
			}
		}
		s.dropCastLocked()
		for c := range s.sockets {
			c.Close()
		}
		s.mu.Unlock()
		s.wg.Wait()
	})
	return nil
}

func (s *Sim) serveLocked(l net.Listener, port int) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			raw, err := l.Accept()
			if err != nil {
				return
			}
			s.mu.Lock()
			if s.closed || port == CastPort && s.cast != l {
				s.mu.Unlock()
				raw.Close()
				continue
			}
			s.sockets[raw] = port == CastPort
			s.wg.Add(1)
			s.mu.Unlock()
			go s.serve(raw, port)
		}
	}()
}

func (s *Sim) serve(raw net.Conn, port int) {
	defer s.wg.Done()
	defer func() {
		raw.Close()
		s.mu.Lock()
		delete(s.sockets, raw)
		s.mu.Unlock()
	}()
	var c net.Conn = raw
	if port != HTTPPort {
		tlsConn := tls.Server(raw, s.tlsConfig)
		raw.SetDeadline(time.Now().Add(10 * time.Second))
		if err := tlsConn.Handshake(); err != nil {
			return
		}
		raw.SetDeadline(time.Time{})
		c = tlsConn
	}
	if port == CastPort {
		s.serveCast(raw, c)
	} else {
		s.serveHTTP(c, port)
	}
}

func (s *Sim) listenCastLocked() error {
	if s.cast != nil {
		return nil
	}
	l, err := simkit.Listen(s.host, CastPort)
	if err != nil {
		return err
	}
	s.cast = l
	s.serveLocked(l, CastPort)
	return nil
}

func (s *Sim) refuseCastLocked() {
	if s.cast != nil {
		s.cast.Close()
		s.cast = nil
	}
	// Include connections not yet admitted by the TLS handshake.
	for c, cast := range s.sockets {
		if cast {
			c.Close()
			delete(s.sockets, c)
		}
	}
	s.dropCastLocked()
}

func (s *Sim) dropCastLocked() {
	for c := range s.conns {
		s.dropLocked(c)
	}
}

func (s *Sim) clock() {
	defer s.wg.Done()
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-t.C:
			s.mu.Lock()
			if m := s.media; m != nil && m.state == "PLAYING" && s.positionLocked() >= m.duration {
				m.at = m.duration
				s.endLocked("FINISHED")
				s.broadcastMediaLocked(nil)
			}
			s.mu.Unlock()
		}
	}
}

func (s *Sim) resetLocked() {
	s.name, s.model, s.level, s.muted = Name, Model, 0.3, false
	s.app, s.media, s.lastIdle = nil, nil, nil
	s.duration, s.speed = 600, 1
	s.standby, s.inactiveInput = false, false
	s.refuse, s.silent, s.noEureka, s.noHTTPS, s.eureka403 = false, false, false, false, false
	s.refuseLoad, s.refuseVolume, s.noMDX, s.noPong, s.dropAfter = false, false, false, false, 0
	s.refuseMedia = ""
	s.ignoreMediaStatus = false
	s.holdLoadReply, s.heldLoads = false, nil
	s.foreignControlReply = ""
	s.slowPause, s.slowStop = 0, 0
	s.clearLocked()
}

func (s *Sim) clearLocked() {
	s.messages, s.loads, s.screenIDs, s.eureka = []any{}, []any{}, []any{}, []any{}
	s.historyBytes = 0
}

// Call immediately before recording a request, under mu. Reject rather than
// evict observations that a contract test may still need to assert.
func (s *Sim) admitHistoryLocked(bytes int) bool {
	if len(s.messages)+len(s.eureka) >= maxHistoryRequests || bytes > maxHistoryBytes-s.historyBytes {
		return false
	}
	s.historyBytes += bytes
	return true
}

func (s *Sim) nextLocked() int { n := s.next; s.next++; return n }

func (s *Sim) stateLocked() *py.Object {
	var id, name string
	if s.app != nil {
		id, name = s.app.id, s.app.name
	}
	var state any
	if m := s.media; m != nil {
		state = simkit.Dict("state", m.state, "content", m.info.Get("contentId"),
			"position", number(round(s.positionLocked(), 3)), "duration", number(m.duration), "session", m.id)
	}
	return simkit.Dict("name", s.name, "model", s.model, "volume", int(round(s.level*100, 0)),
		"level", number(s.level), "muted", s.muted, "app", id, "app_name", name, "media", state,
		"messages", s.messages, "loads", s.loads, "screen_ids", s.screenIDs, "eureka", s.eureka,
		"no_https_eureka", s.noHTTPS, "eureka_403", s.eureka403, "connections", len(s.conns),
		"refuse", s.refuse, "silent", s.silent, "drop_after", s.dropAfter, "no_eureka", s.noEureka,
		"refuse_load", s.refuseLoad, "refuse_volume", s.refuseVolume, "no_mdx", s.noMDX, "no_pong", s.noPong,
		"speed", number(s.speed), "duration", number(s.duration))
}

// State returns an independent snapshot, in the same JSON shape as /_sim/state.
func (s *Sim) State() *py.Object {
	s.mu.Lock()
	defer s.mu.Unlock()
	return clone(s.stateLocked()).(*py.Object)
}

// clone keeps a snapshot independent even for nested LOAD metadata and track
// arrays. The state consists of the ordered JSON values accepted by py.Load.
func clone(v any) any {
	switch value := v.(type) {
	case *py.Object:
		out := py.NewObject()
		for _, key := range value.Keys {
			out.Set(key, clone(value.Get(key)))
		}
		return out
	case []any:
		out := make([]any, len(value))
		for i, item := range value {
			out[i] = clone(item)
		}
		return out
	default:
		return v
	}
}

// Set applies controls as POST /_sim/set would.
func (s *Sim) Set(changes map[string]any) error {
	v, err := simkit.Changes(changes)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.applyLocked(v)
}
