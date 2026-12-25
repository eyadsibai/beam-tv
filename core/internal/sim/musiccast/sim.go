//go:build linux || darwin

// Package musiccast is a simulated Yamaha MusicCast speaker or receiver: the Yamaha Extended
// Control (YXC) API over HTTP, for testing Beam's side of it (the Go musiccast driver) without
// one. Test-only: nothing shipped uses it.
//
//	sim, err := musiccast.Start(musiccast.Options{})   // on an address of its own, a free port
//	sim.Set(map[string]any{"mode": "drip"})             // as POST /_sim/set
//	sim.State().Requests                                // as GET /_sim/state
//	sim.Close()
//
// YXC (Yamaha, "Yamaha Extended Control API Specification (Basic)" rev. 1.10): GET
// /YamahaExtendedControl/v1/system/getFeatures (each zone's volume range, range_step) and, for
// each zone (main and zone2 here), <zone>/getStatus, <zone>/setVolume?volume=N and
// <zone>/setMute?enable=true|false. Every answer is a JSON object whose response_code is 0 when
// it went well; a zone it hasn't answers response_code 3, a volume out of the zone's range 4.
// The main zone's range is 0-161, as many receivers', zone2's 0-60 in steps of 2.
//
// For tests, on the same port: GET /_sim/state (State) and POST /_sim/set (Set), which can have
// it answer in ways no client should take.
//
// It tests a client's side; it isn't Yamaha firmware. It was Python first
// (tests/sim/musiccast_sim.py), and answers as that did: testdata has the Python one's replies,
// and parity_test.go says where this one differs on purpose.
package musiccast

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"math/big"
	"net"
	"slices"
	"strings"
	"sync"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
)

// Modes are how it answers: "ok"; "drip" (a reply a byte at a time, slower than a command's
// deadline); "silent" (reads the request, never answers); "redirect" (302 to
// /_sim/redirected, which notes it was reached); "http500"; "not-json"; "huge" (a reply past
// any sane size); "bad-status" (a status line that isn't HTTP, holding a terminal's escapes);
// "hangup" (reads the request and hangs up); "short" (a whole answer, then hangs up before the
// length it said); "cut-chunk" (a whole answer in a chunk that's cut short); "bad-header" (a
// header line that isn't one, holding "secret"); "many-headers" (more than the 100 header
// lines Python's http.client takes); "nan" (a NaN in each answer: not JSON, though Python's
// json.loads takes it).
var Modes = []string{"ok", "drip", "silent", "redirect", "http500", "not-json", "huge", "bad-status", "hangup", "short",
	"cut-chunk", "bad-header", "many-headers", "nan"}

// answers are the modes with the real answer in them.
var answers = []string{"ok", "drip", "short", "cut-chunk", "bad-header", "many-headers", "nan"}

// Options: where. The zero value is on a free port, on an address of its own.
type Options struct {
	Host    string // "": on Linux an address of its own in 127.0.0.0/8, elsewhere 127.0.0.1
	Port    int    // 0: one nobody has, which Port says (a real one's is 80, which needs root)
	ID      string // its device_id ("": SIMULATED001)
	Network bool   // Host may be in 192.0.2.0/24, which a lab has on a network of its own
}

// Zone is one of the speaker's zones. A number past an int's range is the nearest int.
type Zone struct {
	Min, Max, Step, Volume int
	Mute                   bool
}

// Request is a YXC request it got.
type Request struct{ Path, Agent string }

// State is the simulated speaker, and what clients asked of it.
type State struct {
	Host       string
	Zones      map[string]Zone
	Mode       string // one of Modes
	Code       int    // the response_code every YXC answer has (0: as normal)
	NoRange    bool   // getFeatures leaves out range_step
	Requests   []Request
	Redirected int // how often /_sim/redirected was reached
}

// Sim is a running simulated MusicCast speaker.
type Sim struct {
	host, id string
	port     int
	server   simkit.Server
	done     chan struct{} // closed by Close: a silent or dripping answer goes no further
	close    sync.Once

	mu         sync.Mutex
	zones      *py.Object // name: *py.Object, its keys as given
	mode       string
	code       py.Number
	noRange    bool
	requests   []Request
	redirected int
}

// Start starts the speaker; it's listening once Start returns.
func Start(opts Options) (*Sim, error) {
	if opts.Port < 0 || opts.Port > 65535 {
		return nil, fmt.Errorf("%d isn't a port", opts.Port)
	}
	if opts.Host != "" {
		if err := simkit.CheckHost(opts.Host, opts.Network); err != nil {
			return nil, err
		}
		return start(opts)
	}
	var s *Sim
	err := simkit.OwnHost(func(host string) (err error) {
		opts.Host = host
		s, err = start(opts)
		return err
	})
	return s, err
}

func start(opts Options) (*Sim, error) {
	l, err := simkit.Listen(opts.Host, opts.Port)
	if err != nil {
		return nil, err
	}
	s := &Sim{host: opts.Host, id: cmp.Or(opts.ID, "SIMULATED001"), port: l.Addr().(*net.TCPAddr).Port, done: make(chan struct{})}
	s.reset()
	s.server.ServeHandler(l, nil, s)
	return s, nil
}

// Host is the address it serves on.
func (s *Sim) Host() string { return s.host }

// Port is its port: YXC's, and the endpoints for tests'.
func (s *Sim) Port() int { return s.port }

// Close ends every connection, and returns once its port is free.
func (s *Sim) Close() error {
	s.close.Do(func() {
		close(s.done)
		s.server.Close()
	})
	return nil
}

func defaultZone(min, max, step, volume int) *py.Object {
	n := func(i int) py.Number { return py.Number(fmt.Sprint(i)) }
	return simkit.Dict("min", n(min), "max", n(max), "step", n(step), "volume", n(volume), "mute", false)
}

// reset is the speaker as it started (s.mu held, or not yet shared).
func (s *Sim) reset() {
	s.zones = simkit.Dict("main", defaultZone(0, 161, 1, 80), "zone2", defaultZone(0, 60, 2, 30))
	s.mode, s.code, s.noRange = "ok", "0", false
	s.requests, s.redirected = []Request{}, 0
}

// State is a copy of its state.
func (s *Sim) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := State{Host: s.host, Zones: map[string]Zone{}, Mode: s.mode, Code: toInt(s.code), NoRange: s.noRange,
		Requests: slices.Clone(s.requests), Redirected: s.redirected}
	for _, name := range s.zones.Keys {
		z := s.zone(name)
		mute, _ := z.Get("mute").(bool)
		st.Zones[name] = Zone{Min: toInt(z.Get("min")), Max: toInt(z.Get("max")), Step: toInt(z.Get("step")),
			Volume: toInt(z.Get("volume")), Mute: mute}
	}
	return st
}

func (s *Sim) zone(name string) *py.Object { return s.zones.Get(name).(*py.Object) }

// toInt is a whole number's value, held to an int's range.
func toInt(v any) int {
	n, ok := wholeNumber(v)
	switch {
	case !ok:
		return 0
	case n.IsInt64() && n.Int64() >= math.MinInt && n.Int64() <= math.MaxInt:
		return int(n.Int64())
	case n.Sign() < 0:
		return math.MinInt
	}
	return math.MaxInt
}

// stateJSON is GET /_sim/state's answer, as the Python one wrote it (s.mu held).
func (s *Sim) stateJSON() string {
	requests := []any{}
	for _, r := range s.requests {
		requests = append(requests, simkit.Dict("path", r.Path, "agent", r.Agent))
	}
	return py.Dumps(simkit.Dict("host", s.host, "zones", s.zones, "mode", s.mode, "code", s.code, "no_range", s.noRange,
		"requests", requests, "redirected", s.redirected), true)
}

// Set changes the speaker, as POST /_sim/set does: all of it, or, when a value is wrong, none
// (but reset). It takes:
//   - "zones": {"<zone>": {"min", "max", "step", "volume", "mute"}}, merged into what's there
//     (a new zone starts as main did);
//   - "mode": how it answers, one of Modes;
//   - "code": the response_code every YXC answer has (0: as normal);
//   - "no_range": true: getFeatures leaves out range_step (a client falls back to max_volume);
//   - "reset": true: as it started (applied first, so the rest changes that);
//   - "clear": true: the requests go.
func (s *Sim) Set(changes map[string]any) error {
	o, err := simkit.Changes(changes)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.set(o)
}

// set is Set, in the order the Python one checked things (s.mu held).
func (s *Sim) set(changes *py.Object) error {
	if changes == nil {
		return errNotJSON
	}
	if py.Truthy(changes.Get("reset")) { // first: the other changes apply to a speaker as it starts
		s.reset()
	}
	zones := py.NewObject()
	if changes.Has("zones") {
		zones = py.AsObject(changes.Get("zones"))
		ok := zones != nil
		for _, name := range keys(zones) {
			ok = ok && py.AsObject(zones.Get(name)) != nil
		}
		if !ok {
			return errors.New(`zones: {"<zone>": {"min", "max", "step", "volume", "mute"}}`)
		}
	}
	for _, name := range zones.Keys {
		z := py.AsObject(zones.Get(name))
		ok := true
		for _, k := range []string{"min", "max", "step", "volume"} {
			_, whole := wholeNumber(z.Get(k))
			ok = ok && (!z.Has(k) || whole)
		}
		if _, isBool := z.Get("mute").(bool); !ok || z.Has("mute") && !isBool {
			return errors.New("zones: min, max, step and volume are whole numbers, mute true or false")
		}
	}
	mode := s.mode
	if changes.Has("mode") {
		if mode, _ = changes.Get("mode").(string); !slices.Contains(Modes, mode) {
			return fmt.Errorf("mode: one of %s", strings.Join(Modes, ", "))
		}
	}
	code := s.code
	if changes.Has("code") {
		n, ok := wholeNumber(changes.Get("code"))
		if !ok {
			return errors.New("code: a whole number")
		}
		code = py.Number(n.String())
	}
	for _, name := range zones.Keys {
		merged := defaultZone(0, 161, 1, 80)
		if s.zones.Has(name) {
			merged = s.zone(name)
		}
		z := py.AsObject(zones.Get(name))
		for _, k := range z.Keys {
			merged.Set(k, z.Get(k))
		}
		s.zones.Set(name, merged)
	}
	s.mode, s.code = mode, code
	if changes.Has("no_range") {
		s.noRange = py.Truthy(changes.Get("no_range"))
	}
	if py.Truthy(changes.Get("clear")) {
		s.requests, s.redirected = []Request{}, 0
	}
	return nil
}

func keys(o *py.Object) []string {
	if o == nil {
		return nil
	}
	return o.Keys
}

// wholeNumber is v when it's an int to Python, but for true and false.
func wholeNumber(v any) (*big.Int, bool) {
	n, ok := v.(py.Number)
	if !ok || n.IsFloat() {
		return nil, false
	}
	return new(big.Int).SetString(string(n), 10)
}
