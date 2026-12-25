//go:build linux || darwin

// Package roku is a simulated Roku: the server side of Roku's External Control Protocol (ECP),
// for testing Beam's Roku support without one. Test-only: nothing shipped uses it.
//
//	sim, err := roku.Start(roku.Options{})               // on an address of its own
//	sim.Set(map[string]any{"control": "limited"})        // as POST /_sim/set
//	sim.State().Keys                                     // as GET /_sim/state
//	sim.Close()
//
// ECP is plain HTTP on port 8060 with no pairing. It serves:
//   - SSDP: an M-SEARCH for roku:ecp (or ssdp:all) gets LOCATION http://<host>:<port>/ and
//     USN uuid:roku:ecp:<serial>, as a Roku answers;
//   - GET / (the UPnP device description), /query/device-info, /query/apps,
//     /query/active-app, /query/icon/<id> (a PNG), /query/media-player;
//   - POST /keypress/<key>, /keydown/<key>, /keyup/<key>: Home, Back, Select, the arrows,
//     Play, Rev, Fwd, InstantReplay, Info, Backspace, Search, Enter, VolumeUp/Down/Mute,
//     PowerOff/PowerOn/Power, ChannelUp/Down, InputTuner, InputHDMI1-4, InputAV1, and
//     Lit_<char> (URL-encoded, so Lit_%C3%A9 types é) for typing;
//   - POST /launch/<id>?contentId=...&mediaType=... (YouTube is 837: contentId is the video
//     id), and POST /input?k=v (input passed to the app on screen).
//
// Its state: the kind ("tv": a Roku TV, with power and inputs; "stick": a streaming player,
// always on, with neither), power (PowerOn, or DisplayOff: a Roku TV with Fast TV start is in
// standby but still answers ECP), the app on screen ("" is the home screen; tvinput.hdmi1 and
// so on are a TV's inputs), the volume (Roku has no absolute volume or volume query: only
// VolumeUp/Down/Mute, so the level is kept here for tests and never shown over ECP), the text
// typed, and every request.
//
// "Control by mobile apps" (Settings > System > Advanced system settings) is the control knob.
// "limited" answers 403 with "ECP command not allowed in limited mode." to every command and
// query except the device description and device-info (limited_allow changes which paths
// pass); "disabled" answers 403 to everything on the ECP port, though SSDP still answers. Roku
// doesn't publish exactly what each setting allows, and it has changed between Roku OS
// versions: these are a plausible model, to be checked on a real Roku.
//
// And for tests, on the same port: GET /_sim/state (State) and POST /_sim/set (Set).
//
// This tests a client's side of ECP, as Roku documents it and as client libraries see it
// (python-rokuecp's captured responses); it isn't Roku's firmware. It was Python first
// (formerly tests/sim/roku_sim.py), and answers as that did: testdata has the Python one's replies, and
// parity_test.go says where this one differs on purpose.
package roku

import (
	"errors"
	"fmt"
	"math/big"
	"net"
	"slices"
	"strings"
	"sync"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
)

// Its ports, a Roku's own. FreePort, in Options, is one nobody has.
const (
	DefaultPort     = 8060 // ECP, and the endpoints for tests
	DefaultSSDPPort = 1900
	FreePort        = -1
)

const (
	rokuOS  = "14.1.4"
	server  = "Roku/" + rokuOS + " UPnP/1.0 Roku/" + rokuOS
	serial  = "X00000SIM001" // fake: Roku serials are 12 characters
	udn     = "29600000-0000-1000-8000-020000000040"
	limited = "ECP command not allowed in limited mode."
)

// Options: which Roku, and where. The zero value is a Roku TV on 8060 and 1900, on an address
// of its own.
type Options struct {
	Host     string // "": on Linux an address of its own in 127.0.0.0/8, elsewhere 127.0.0.1
	Join     string // the interface address to hear SSDP's multicast on ("": unicast only)
	Port     int    // ECP's (0: 8060; FreePort: one nobody has, which Port says)
	SSDPPort int    // SSDP's (0: 1900; FreePort: one nobody has, which SSDPPort says)
	Kind     string // "tv" (default), a Roku TV, or "stick", a streaming player
	Control  string // "Control by mobile apps": "enabled" (default), "limited" or "disabled"
	MAC      string // the Wi-Fi MAC address it gives ("": the simulator's own)
}

// App is one the Roku has: an app ("appl"), or a Roku TV's input ("tvin").
type App struct{ ID, Name, Type, Version string }

var defaultApps = []App{ // Roku's channel ids for well-known apps
	{"12", "Netflix", "appl", "5.2.0"}, {"13", "Prime Video", "appl", "14.4.1"}, {"837", "YouTube", "appl", "2.24.4"},
	{"2285", "Hulu", "appl", "9.4.2"}, {"291097", "Disney Plus", "appl", "1.48.0"},
	{"151908", "The Roku Channel", "appl", "3.4.10"}, {"13535", "Plex - Free Movies & TV", "appl", "8.4.2"},
	{"22297", "Spotify Music", "appl", "2024.12.1"},
}

var tvInputs = []App{
	{"tvinput.dtv", "Live TV", "tvin", "1.0.0"}, {"tvinput.hdmi1", "HDMI 1", "tvin", "1.0.0"},
	{"tvinput.hdmi2", "HDMI 2", "tvin", "1.0.0"}, {"tvinput.hdmi3", "HDMI 3", "tvin", "1.0.0"},
	{"tvinput.hdmi4", "HDMI 4", "tvin", "1.0.0"}, {"tvinput.cvbs", "AV", "tvin", "1.0.0"},
}

var inputKeys = map[string]string{"InputTuner": "tvinput.dtv", "InputAV1": "tvinput.cvbs",
	"InputHDMI1": "tvinput.hdmi1", "InputHDMI2": "tvinput.hdmi2", "InputHDMI3": "tvinput.hdmi3", "InputHDMI4": "tvinput.hdmi4"}

var keys = map[string]bool{}

func init() {
	for _, k := range []string{"Home", "Rev", "Fwd", "Play", "Select", "Left", "Right", "Down", "Up", "Back",
		"InstantReplay", "Info", "Backspace", "Search", "Enter", "FindRemote", "VolumeDown", "VolumeMute",
		"VolumeUp", "PowerOff", "PowerOn", "Power", "ChannelUp", "ChannelDown"} {
		keys[k] = true
	}
	for k := range inputKeys {
		keys[k] = true
	}
}

// model is what device-info and the description say of a kind.
type model struct {
	modelName, modelNumber, friendly, name, location string
}

var models = map[string]model{
	"tv":    {"Roku TV", "7000X", "Roku TV", "Living Room Roku TV", "Living room"},
	"stick": {"Roku Streaming Stick 4K", "3820X", "Roku Streaming Stick 4K", "Bedroom Roku", "Bedroom"},
}

// Playing is what a deep link started.
type Playing struct {
	App, ContentID, MediaType string
	State                     string // "play" or "pause"
}

// Param is one of a query's: what Python's parse_qs made of it.
type Param struct{ Name, Value string }

// Params are a query's, each name once, in the order it first came, with its last value.
type Params []Param

// Get is the value of name ("": none).
func (ps Params) Get(name string) string {
	for _, p := range ps {
		if p.Name == name {
			return p.Value
		}
	}
	return ""
}

func (ps Params) object() *py.Object {
	o := py.NewObject()
	for _, p := range ps {
		o.Set(p.Name, p.Value)
	}
	return o
}

// Launch is a POST /launch/<id> of an app it has.
type Launch struct {
	ID     string
	Params Params
}

// State is the simulated Roku, and what clients did to it.
type State struct {
	Kind         string // "tv" or "stick"
	Power        string // "PowerOn", or "DisplayOff" (a TV in standby)
	Control      string // "enabled", "limited" or "disabled"
	LimitedAllow []string
	App          string // the app on screen ("": the home screen)
	Input        string // the input on screen ("hdmi1"), when it's one
	Screensaver  bool
	Volume       int
	Muted        bool
	Text         string // what was typed
	Name         string
	SSDP         bool     // it answers searches
	Apps         []App    // the apps it has, and a TV's inputs first
	Playing      *Playing // what a deep link started (nil: nothing)
	Keys         []string // each key: "Home", "down:Right", "up:Right"
	Launches     []Launch
	Inputs       []Params // each POST /input's
	Requests     []string // each ECP request: "GET /query/apps"
	Forbidden    int      // the ones refused by the control setting
}

// Sim is a running simulated Roku.
type Sim struct {
	opts   Options
	port   int
	server simkit.Server
	ssdp   *simkit.SSDP
	close  sync.Once

	mu           sync.Mutex
	kind         string
	control      string
	limitedAllow []string
	name         *string // the user's name for it (nil: the model's)
	power        string
	app          string
	screensaver  bool
	volume       int
	muted        bool
	text         string
	custom       []App // the apps it has (nil: defaultApps)
	playing      *Playing
	keys         []string
	launches     []Launch
	inputs       []Params
	requests     []string
	forbidden    int
}

// Start starts the Roku; it's listening once Start returns.
func Start(opts Options) (*Sim, error) {
	if opts.Kind == "" {
		opts.Kind = "tv"
	}
	if opts.Control == "" {
		opts.Control = "enabled"
	}
	if _, ok := models[opts.Kind]; !ok {
		return nil, errors.New("kind is one of tv, stick")
	}
	if !slices.Contains([]string{"enabled", "limited", "disabled"}, opts.Control) {
		return nil, errors.New("control is one of enabled, limited, disabled")
	}
	for _, p := range []*int{&opts.Port, &opts.SSDPPort} {
		if *p < FreePort || *p > 65535 {
			return nil, fmt.Errorf("%d isn't a port", *p)
		}
	}
	if opts.Host != "" {
		if err := simkit.CheckHost(opts.Host, opts.Join != ""); err != nil {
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

func port(p, otherwise int) int {
	switch p {
	case 0:
		return otherwise
	case FreePort:
		return 0
	}
	return p
}

func start(opts Options) (*Sim, error) {
	l, err := simkit.Listen(opts.Host, port(opts.Port, DefaultPort))
	if err != nil {
		return nil, err
	}
	ssdp, err := simkit.ListenSSDPOn(opts.Host, port(opts.SSDPPort, DefaultSSDPPort), opts.Join)
	if err != nil {
		l.Close()
		return nil, err
	}
	s := &Sim{opts: opts, port: l.Addr().(*net.TCPAddr).Port, ssdp: ssdp, kind: opts.Kind, control: opts.Control,
		limitedAllow: []string{"/", "/query/device-info"}, power: "PowerOn", volume: 20}
	s.clear()
	s.server.ServeHandler(l, nil, s)
	ssdp.BareUSN = true
	ssdp.Serve(server, simkit.SSDPAnswer{ST: "roku:ecp", Location: fmt.Sprintf("http://%s:%d/", opts.Host, s.port),
		USN: "uuid:roku:ecp:" + serial})
	return s, nil
}

// Host is the address it serves on.
func (s *Sim) Host() string { return s.opts.Host }

// Port is ECP's, and the endpoints for tests.
func (s *Sim) Port() int { return s.port }

// SSDPPort is the UDP port it hears searches on.
func (s *Sim) SSDPPort() int { return s.ssdp.Port() }

// Close ends every connection, and returns once its ports are free.
func (s *Sim) Close() error {
	s.close.Do(func() {
		s.server.Close()
		s.ssdp.Close()
	})
	return nil
}

// clear forgets what clients did (s.mu held).
func (s *Sim) clear() {
	s.keys, s.launches, s.inputs, s.requests = []string{}, []Launch{}, []Params{}, []string{}
	s.forbidden = 0
}

// apps are the ones it has, and a TV's inputs first (s.mu held).
func (s *Sim) apps() []App {
	apps := s.custom
	if apps == nil {
		apps = defaultApps
	}
	if s.kind == "tv" {
		return append(slices.Clone(tvInputs), apps...)
	}
	return apps
}

func (s *Sim) find(id string) (App, bool) {
	for _, a := range s.apps() {
		if a.ID == id {
			return a, true
		}
	}
	return App{}, false
}

func (s *Sim) model() model { return models[s.kind] }

func (s *Sim) theName() string {
	if s.name != nil && *s.name != "" {
		return *s.name
	}
	return s.model().name
}

// State is a copy of its state.
func (s *Sim) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state()
}

func (s *Sim) state() State {
	st := State{Kind: s.kind, Power: s.power, Control: s.control, LimitedAllow: slices.Clone(s.limitedAllow), App: s.app,
		Input: "", Screensaver: s.screensaver, Volume: s.volume, Muted: s.muted, Text: s.text, Name: s.theName(),
		SSDP: s.ssdp.Enabled(), Apps: slices.Clone(s.apps()), Keys: slices.Clone(s.keys), Inputs: slices.Clone(s.inputs),
		Requests: slices.Clone(s.requests), Forbidden: s.forbidden}
	if input, ok := strings.CutPrefix(s.app, "tvinput."); ok {
		st.Input = input
	}
	if s.playing != nil {
		p := *s.playing
		st.Playing = &p
	}
	for i, in := range st.Inputs { // each its own, as the launches' are
		st.Inputs[i] = slices.Clone(in)
	}
	for _, l := range s.launches {
		st.Launches = append(st.Launches, Launch{l.ID, slices.Clone(l.Params)})
	}
	if st.Launches == nil {
		st.Launches = []Launch{}
	}
	return st
}

// stateJSON is GET /_sim/state's answer, as the Python one wrote it (s.mu held).
func (s *Sim) stateJSON() string {
	st := s.state()
	strs := func(l []string) []any {
		out := []any{}
		for _, x := range l {
			out = append(out, x)
		}
		return out
	}
	apps, launches, inputs := []any{}, []any{}, []any{}
	for _, a := range st.Apps {
		apps = append(apps, simkit.Dict("id", a.ID, "name", a.Name))
	}
	for _, l := range st.Launches {
		launches = append(launches, simkit.Dict("id", l.ID, "params", l.Params.object()))
	}
	for _, in := range st.Inputs {
		inputs = append(inputs, in.object())
	}
	var playing any
	if p := st.Playing; p != nil {
		playing = simkit.Dict("app", p.App, "contentId", p.ContentID, "mediaType", p.MediaType, "state", p.State)
	}
	return py.Dumps(simkit.Dict("kind", st.Kind, "power", st.Power, "control", st.Control,
		"limited_allow", strs(st.LimitedAllow), "app", st.App, "input", st.Input, "screensaver", st.Screensaver,
		"volume", st.Volume, "muted", st.Muted, "text", st.Text, "name", st.Name, "ssdp", st.SSDP, "apps", apps,
		"playing", playing, "keys", strs(st.Keys), "launches", launches, "inputs", inputs,
		"requests", strs(st.Requests), "forbidden", st.Forbidden), true)
}

// Set changes the Roku, as POST /_sim/set does: all of it, or, when a value is wrong, none. It
// takes State's kind, power, control, limited_allow, app, screensaver, volume, muted, text and
// name (nil: the model's), and:
//   - "ssdp": false: it doesn't answer searches (any value Python takes as false);
//   - "apps": [{"id": ..., "name": ..., "version": ...}, ...]: the apps it has (nil: the usual
//     eight); an id may be a number;
//   - "clear": true: what clients did goes.
//
// A stick has no power or inputs of its own: setting one keeps it on, and off an input.
func (s *Sim) Set(changes map[string]any) error {
	o, err := simkit.Changes(changes)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.set(o)
}

// set is Set, in the order the Python one checked and changed things (s.mu held).
func (s *Sim) set(changes *py.Object) error {
	if changes == nil {
		return errors.New("send a JSON object")
	}
	for _, c := range []struct {
		name    string
		allowed []string
	}{{"kind", []string{"tv", "stick"}}, {"control", []string{"enabled", "limited", "disabled"}},
		{"power", []string{"PowerOn", "DisplayOff"}}} {
		if v, ok := changes.Get(c.name).(string); changes.Has(c.name) && (!ok || !slices.Contains(c.allowed, v)) {
			return fmt.Errorf("%s is one of %s", c.name, strings.Join(c.allowed, ", "))
		}
	}
	for _, k := range []string{"app", "text"} {
		if _, ok := changes.Get(k).(string); changes.Has(k) && !ok {
			return fmt.Errorf("%s is a string", k)
		}
	}
	if _, ok := changes.Get("name").(string); changes.Get("name") != nil && !ok {
		return errors.New("name is a string, or null for the model's")
	}
	if changes.Has("volume") {
		if n, ok := wholeNumber(changes.Get("volume")); !ok || n.Sign() < 0 || n.Cmp(big.NewInt(100)) > 0 {
			return errors.New("volume is a whole number from 0 to 100")
		}
	}
	for _, k := range []string{"screensaver", "muted"} {
		if _, ok := changes.Get(k).(bool); changes.Has(k) && !ok {
			return fmt.Errorf("%s is true or false", k)
		}
	}
	var allow []string
	if changes.Has("limited_allow") {
		l, ok := changes.Get("limited_allow").([]any)
		for _, x := range l {
			p, isText := x.(string)
			ok = ok && isText
			allow = append(allow, p)
		}
		if !ok {
			return errors.New("limited_allow is a list of paths")
		}
		if allow == nil {
			allow = []string{}
		}
	}
	custom, err := appList(changes.Get("apps"))
	if err != nil {
		return err
	}

	for _, k := range changes.Keys {
		switch v := changes.Get(k); k {
		case "kind":
			s.kind = v.(string)
		case "control":
			s.control = v.(string)
		case "limited_allow":
			s.limitedAllow = allow
		case "app":
			s.app = v.(string)
		case "screensaver":
			s.screensaver = v.(bool)
		case "volume":
			n, _ := wholeNumber(v)
			s.volume = int(n.Int64())
		case "muted":
			s.muted = v.(bool)
		case "text":
			s.text = v.(string)
		case "name":
			s.name = nil
			if name, ok := v.(string); ok {
				s.name = &name
			}
		case "power":
			s.power = v.(string)
		case "apps":
			s.custom = custom
		}
	}
	if s.kind == "stick" {
		s.power = "PowerOn" // a player has no power of its own to turn off
		if strings.HasPrefix(s.app, "tvinput.") {
			s.app = "" // nor inputs
		}
	}
	if changes.Has("ssdp") {
		s.ssdp.Enable(py.Truthy(changes.Get("ssdp")))
	}
	if changes.Has("app") {
		s.playing = nil
	}
	if py.Truthy(changes.Get("clear")) {
		s.clear()
	}
	return nil
}

// wholeNumber is v when it's an int to Python, but for true and false.
func wholeNumber(v any) (*big.Int, bool) {
	n, ok := v.(py.Number)
	if !ok || n.IsFloat() {
		return nil, false
	}
	return new(big.Int).SetString(string(n), 10)
}

// appList is the apps /_sim/set was sent: nil for null, the usual eight.
func appList(v any) ([]App, error) {
	if v == nil {
		return nil, nil
	}
	bad := errors.New(`apps is a list of {"id", "name"}, or null for the default list`)
	list, ok := v.([]any)
	if !ok {
		return nil, bad
	}
	apps := []App{}
	for _, x := range list {
		o := py.AsObject(x)
		if o == nil {
			return nil, bad
		}
		var a App
		switch id := o.Get("id").(type) {
		case string:
			a.ID = id
		case bool: // str(True), as an int to Python
			a.ID = map[bool]string{true: "True", false: "False"}[id]
		case py.Number:
			n, ok := wholeNumber(id)
			if !ok {
				return nil, bad
			}
			a.ID = n.String()
		default:
			return nil, bad
		}
		if a.Name, ok = o.Get("name").(string); !ok {
			return nil, bad
		}
		a.Type, a.Version = "appl", "1.0.0"
		if o.Has("version") {
			if a.Version, ok = o.Get("version").(string); !ok {
				// The Python one took any, and its app list then failed with the connection
				return nil, errors.New(`an app's version is a string`)
			}
		}
		apps = append(apps, a)
	}
	return apps, nil
}
