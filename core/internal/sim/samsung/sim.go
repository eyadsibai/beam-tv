//go:build linux || darwin

// Package samsung is a simulated Samsung Tizen TV (2016+): the TV's side of its remote
// control API, for testing Beam's Samsung support without a TV. Test-only: nothing shipped
// uses it.
//
//	sim, err := samsung.Start(samsung.Options{})        // on an address of its own
//	sim.Set(map[string]any{"pairing": "deny"})          // as POST /_sim/set
//	sim.State().Keys                                    // as GET /_sim/state
//	sim.Close()
//
// It serves what Samsung's SmartThings remote and samsungtvws talk to:
//   - the remote control WebSocket, /api/v2/channels/samsung.remote.control, on 8001 (ws)
//     and 8002 (wss, self-signed): ms.channel.connect with a token for a new client once
//     the prompt on the TV is accepted (ms.channel.unauthorized when it's refused); remote
//     keys (ms.remote.control, SendRemoteKey), text (SendInputString), and
//     ms.channel.emit's ed.installedApp.get and ed.apps.launch;
//   - the REST API on the same ports: GET /api/v2/ (the device info, with PowerState and
//     wifiMac) and GET, POST and DELETE /api/v2/applications/<id> (status, launch, close);
//   - a DLNA MediaRenderer on 9197 with RenderingControl (volume and mute go through it, as
//     on real Samsung TVs) and AVTransport (what `beam cast` plays videos through), and
//     SSDP answers for it and RemoteControlReceiver;
//   - standby and Wake-on-LAN: KEY_POWER puts it in standby (REST still answers, with
//     PowerState "standby"; the WebSocket and DLNA don't) until a magic packet for MAC.
//
// And for tests, on 9197: GET /_sim/state (State) and POST /_sim/set (Set).
//
// The message shapes follow samsungtvws (github.com/xchwarze/samsung-tv-ws-api), the client
// library Beam used before its Go driver, and the captured responses in its tests. This tests
// Beam's side of the protocol; it isn't Samsung's firmware. It was Python first
// (formerly tests/sim/samsungtv_sim.py), and answers as that did: testdata has the Python one's
// replies, and parity_test.go says where this one differs on purpose.
package samsung

import (
	crand "crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
)

// The TCP ports it serves on, a real TV's own. SSDP's UDP 1900 is the other one it needs.
const (
	wsPort, wssPort = 8001, 8002 // the remote API
	dlnaPort        = 9197       // DLNA, and the endpoints for tests
)

// Ports are every port it needs on its address.
var Ports = []int{wsPort, wssPort, dlnaPort, 1900}

// Options: who the simulated TV is. The zero value is a TV on an address of its own.
type Options struct {
	Host    string // "": on Linux an address of its own in 127.0.0.0/8, elsewhere 127.0.0.1
	Join    string // the interface address to hear SSDP's multicast on ("": unicast only)
	MAC     string // the device info's wifiMac, which Wake-on-LAN wakes
	Name    string
	Model   string
	Pairing string // what the person at the TV does with the prompt: "accept" (default), "deny", "timeout" (nothing)
	// PromptTime is how long that person takes (0: 0.3 s)
	PromptTime time.Duration
	RemoteShut bool         // 8002 refuses connections while the rest answers (#758)
	NoToken    bool         // an older TV: it lets a client in once the prompt is accepted, but issues no token
	WOL        bool         // hear Wake-on-LAN on UDP 9 and 7, on every address (scripts/tv-emulator's network only)
	Gate       *simkit.Gate // stands before its ports, the control port (which is DLNA's) too
}

// Defaults for Options' empty fields.
const (
	DefaultMAC   = "02:00:00:00:00:30"
	DefaultName  = "[TV] Samsung Q60 Series (55)"
	DefaultModel = "QE55Q60AAUXXU"
)

// App is an app the TV has. Type 2 is a web app that takes a DEEP_LINK, 4 a native one.
type App struct {
	ID   string
	Name any // a string, or nil: some TVs list an app with none
	Type int
}

var defaultApps = []App{
	{"111299001912", "YouTube", 2}, {"3201907018807", "Netflix", 2}, {"3201910019365", "Prime Video", 2},
	{"3201512006963", "Plex", 2}, {"org.tizen.browser", "Internet", 4},
}

// Launch is an app launched over REST (Via "rest"), or over the WebSocket (with the rest).
type Launch struct {
	AppID      string `json:"appId"`
	Via        string `json:"via"`
	ActionType string `json:"action_type"`
	MetaTag    string `json:"metaTag"`
	// LeftOut names what a client launching it over the WebSocket didn't give ("action_type",
	// "metaTag"; with a space between them): null in the state, and "" above, as an empty one is.
	LeftOut string `json:"-"`
	said    *py.Object
}

// MarshalJSON is the launch with what the client said of it: over the WebSocket, null for what
// it left out.
func (l Launch) MarshalJSON() ([]byte, error) {
	if l.said == nil { // not one the simulator noted
		return nil, errors.New("a Launch is for reading")
	}
	return []byte(py.Dumps(l.said, true)), nil
}

// UnmarshalJSON reads what MarshalJSON writes.
func (l *Launch) UnmarshalJSON(b []byte) error {
	v, err := py.Load(b)
	o := py.AsObject(v)
	if err != nil || o == nil {
		return errors.New("not a launch")
	}
	*l = launchFrom(o)
	l.said = nil // two launches alike are ==
	return nil
}

// launchFrom is the launch the state shows as said.
func launchFrom(said *py.Object) Launch {
	l := Launch{said: said}
	var out []string
	for _, f := range []struct {
		name string
		to   *string
	}{{"appId", &l.AppID}, {"via", &l.Via}, {"action_type", &l.ActionType}, {"metaTag", &l.MetaTag}} {
		if *f.to, _ = said.Get(f.name).(string); said.Has(f.name) && said.Get(f.name) == nil {
			out = append(out, f.name)
		}
	}
	l.LeftOut = strings.Join(out, " ")
	return l
}

// State is the simulated TV, and what clients did to it.
type State struct {
	Power    string   `json:"power"` // "on" or "standby"
	Volume   int      `json:"volume"`
	Muted    bool     `json:"muted"`
	App      string   `json:"app"` // the app on screen ("": TV)
	Source   string   `json:"source"`
	Keys     []string `json:"keys"`
	Launches []Launch `json:"launches"`
	Texts    []string `json:"texts"`
	Clients  []string `json:"clients"` // the name each connection gave
	Paired   int      `json:"paired"`  // tokens issued
	Prompts  int      `json:"prompts"`
	Pairing  string   `json:"pairing"`
	// ListApps: true, false (a TV that won't list its apps says nothing) or "error" (ms.error)
	ListApps any                `json:"list_apps"`
	MAC      string             `json:"mac"`
	DLNA     simkit.PlayerState `json:"dlna"`
	// IssueToken: false for an older TV, which remembers a client by its name instead
	IssueToken bool `json:"issue_token"`
	// Garbled: the REST device info isn't JSON ("text"), or has no "device" ("no_device")
	Garbled *string `json:"garbled"`
	// Silent: "ws" (the remote control connection is taken, and nothing said on it), "rest"
	// (the device info never answers)
	Silent []string `json:"silent"`
	// EdenUpdate: ed.edenTV.update straight after ms.channel.connect. A real TV sends one;
	// samsungtvws took it for the answer to its next request
	EdenUpdate  bool             `json:"eden_update"`
	KeyTimes    []simkit.Seconds `json:"key_times"`     // when each key came, in seconds since it started
	AppProbes   []string         `json:"app_probes"`    // each REST status request for an app
	AppListAsks int              `json:"app_list_asks"` // each ed.installedApp.get
	// Noise: before its app list, a frame that isn't JSON and an unrelated event
	Noise      bool        `json:"noise"`
	KeyActions []KeyAction `json:"key_actions,omitempty"`
}

// KeyAction records an edge of a held remote key.
type KeyAction struct {
	Command string         `json:"command"`
	Key     string         `json:"key"`
	At      simkit.Seconds `json:"at"` // since the simulator started
}

// Sim is a running simulated TV.
type Sim struct {
	opts    Options
	udn     string
	started time.Time
	server  simkit.Server
	ssdp    *simkit.SSDP
	wol     *simkit.WakeOnLAN
	player  *simkit.Player
	done    chan struct{}
	close   sync.Once

	mu      sync.Mutex
	st      State
	tokens  map[string]bool
	allowed map[string]bool // the names a TV that issues no token has let in
	apps    []App
	sockets map[*simkit.WS]bool
	prompt  chan struct{} // closed when another connection dismisses this pairing prompt
	says    words
	asked   int // GET /api/v2/s, for a test that the TV wasn't asked; not in State, which parity holds

	tls  net.Listener // the TLS port's, nil while it's shut (tls_delay_ms)
	cert tls.Certificate
	api  simkit.Routes
}

// words are what it says instead of doing as it's asked.
type words struct {
	pairDelayMS        int // time to answer (0: Options.PromptTime)
	singlePrompt       bool
	closeAfterPair     bool
	recordKeys         bool
	nextToken          string     // the token the next pairing gets ("": a random one)
	refusal            *py.Object // what it says instead of letting a client in (nil: as usual)
	reason             string     // the remote channel's handshake is refused with 403 and this reason
	fault              string     // DLNA volume requests fail, saying this
	rejectUnknownToken bool       // refuse an unknown token before accepting a new pairing
	tlsDelayMS         int        // after coming on, its TLS port opens this much later
	noTokenAuth        bool       // TokenAuthSupport is false in its device info
}

// Start starts the TV; it's listening once Start returns.
func Start(opts Options) (*Sim, error) {
	for _, d := range []struct {
		field *string
		value string
	}{{&opts.MAC, DefaultMAC}, {&opts.Name, DefaultName}, {&opts.Model, DefaultModel}, {&opts.Pairing, "accept"}} {
		if *d.field == "" {
			*d.field = d.value
		}
	}
	if err := checkPairing(opts.Pairing); err != nil {
		return nil, err
	}
	if opts.PromptTime == 0 {
		opts.PromptTime = 300 * time.Millisecond
	}
	if opts.Host != "" {
		if err := simkit.CheckHost(opts.Host, opts.Join != "" || opts.WOL); err != nil {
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

func start(opts Options) (s *Sim, err error) {
	var taken []io.Closer
	defer func() {
		if err != nil {
			for _, c := range taken {
				c.Close()
			}
		}
	}()
	var ls []net.Listener
	for _, port := range []int{wsPort, wssPort, dlnaPort} {
		l, err := simkit.Listen(opts.Host, port)
		if err != nil {
			return nil, err
		}
		taken, ls = append(taken, l), append(ls, opts.Gate.Listener(l))
	}
	cert, err := simkit.Certificate(opts.Host)
	if err != nil {
		return nil, err
	}
	ssdp, err := simkit.ListenSSDP(opts.Host, opts.Join)
	if err != nil {
		return nil, err
	}
	s = &Sim{opts: opts, udn: "uuid:" + simkit.UUID("samsung-"+opts.Host), started: time.Now(), ssdp: ssdp,
		player: simkit.NewPlayer(opts.Host), done: make(chan struct{}),
		tokens: map[string]bool{}, allowed: map[string]bool{}, apps: defaultApps, sockets: map[*simkit.WS]bool{},
		st: State{Power: "on", Volume: 15, Source: "TV", Pairing: opts.Pairing, ListApps: true, MAC: opts.MAC,
			IssueToken: !opts.NoToken, Silent: []string{}, EdenUpdate: true}}
	s.clear()
	if opts.WOL {
		if s.wol, err = simkit.ListenWakeOnLAN(opts.MAC, s.wake); err != nil {
			ssdp.Close()
			return nil, err
		}
	}
	api := simkit.Routes{
		{Methods: "GET", Path: "/api/v2/", Handle: s.deviceInfo},
		{Path: "/api/v2/applications/{id}", Handle: s.application},
		{Methods: "GET", Path: "/api/v2/channels/{name}", Handle: s.channel},
	}
	s.tls, s.cert, s.api = ls[1], cert, api
	s.server.Serve(ls[0], nil, api)
	if opts.RemoteShut {
		s.tls = nil
		ls[1].Close()
	} else {
		s.server.Serve(ls[1], &cert, api)
	}
	s.server.Serve(ls[2], nil, append(simkit.Routes{
		{Methods: "GET", Path: "/dmr", Handle: s.whenOn(s.description)},
		{Methods: "POST", Path: "/upnp/control/RenderingControl1", Handle: s.whenOn(s.renderingControl)},
		{Methods: "POST", Path: "/upnp/control/AVTransport1", Handle: s.whenOn(s.avTransport)},
	}, simkit.ControlRoutes(func() any { return s.State() }, s.set)...))
	location := fmt.Sprintf("http://%s:%d/dmr", opts.Host, dlnaPort)
	var answers []simkit.SSDPAnswer
	for _, st := range []string{"urn:schemas-upnp-org:device:MediaRenderer:1", simkit.RenderingControl, simkit.AVTransport,
		simkit.ConnectionManager, "urn:samsung.com:device:RemoteControlReceiver:1"} {
		answers = append(answers, simkit.SSDPAnswer{ST: st, Location: location, USN: s.udn})
	}
	ssdp.Serve("SHP, UPnP/1.0, Samsung UPnP SDK/1.0", answers...)
	return s, nil
}

// Host is the address it serves on.
func (s *Sim) Host() string { return s.opts.Host }

// InfoAsks is how many times its device info (GET /api/v2/) was asked for.
func (s *Sim) InfoAsks() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.asked
}

// ControlPort is the port of /_sim/state and /_sim/set.
func (s *Sim) ControlPort() int { return dlnaPort }

// Close ends every connection, and returns once its ports are free.
func (s *Sim) Close() error {
	s.close.Do(func() {
		s.mu.Lock()
		close(s.done)
		s.mu.Unlock()
		s.server.Close()
		s.ssdp.Close()
		s.player.Close()
		if s.wol != nil {
			s.wol.Close()
		}
	})
	return nil
}

// State is a copy of its state.
func (s *Sim) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.st
	st.Paired = len(s.tokens)
	st.DLNA = s.player.State()
	st.Keys, st.Texts, st.Clients = slices.Clone(st.Keys), slices.Clone(st.Texts), slices.Clone(st.Clients)
	st.Launches, st.AppProbes = slices.Clone(st.Launches), slices.Clone(st.AppProbes)
	st.KeyTimes, st.Silent = slices.Clone(st.KeyTimes), slices.Clone(st.Silent)
	st.KeyActions = slices.Clone(st.KeyActions)
	return st
}

// clear forgets what clients did (s.mu held).
func (s *Sim) clear() {
	s.st.Keys, s.st.Launches, s.st.Texts, s.st.Clients = []string{}, []Launch{}, []string{}, []string{}
	s.st.KeyTimes, s.st.AppProbes = []simkit.Seconds{}, []string{}
	s.st.Prompts, s.st.AppListAsks = 0, 0
	s.st.KeyActions = nil
	s.player.Clear()
}

func checkPairing(v string) error {
	if v != "accept" && v != "deny" && v != "timeout" {
		return errors.New("pairing is accept, deny or timeout")
	}
	return nil
}

// Set changes the TV, as POST /_sim/set does: all of it, or, when a value is wrong or a name
// unknown, none. It takes State's power, volume, muted, app, pairing, list_apps, issue_token,
// garbled, silent, eden_update and noise, and:
//   - "apps": [[id, name, type], ...]: the apps it has (nil: the usual five);
//   - "pairing_delay_ms": how long the person at the TV takes to answer (0: the default);
//     "single_pairing_prompt": true makes another remote connection dismiss the prompt;
//     "close_after_pair": true makes the TV close the connection after sending a new token;
//   - "record_key_actions": true records Press and Release edges in the state;
//   - "next_token": "12345678": the token the next pairing gets, so a test can look for it;
//   - "refusal": {"event": ..., ...}: what the TV says instead of letting a client in, as sent
//     ("": as usual); "reason": "...": the remote channel's handshake is refused with 403 and
//     this reason; "fault": "...": DLNA volume requests fail, saying this: for a TV that repeats
//     the token it was sent in any of them;
//   - "refuse": true: the DLNA player refuses every video;
//   - "forget": true: every client it knew is a new one; "clear": true: what clients did goes.
//   - "reject_unknown_token": true: reject an unknown token, but permit pairing without one.
//   - "token_auth": false: its device info says that it gives no tokens (which issue_token decides);
//   - "tls_delay_ms": n: when it comes on from standby, its TLS port (the remote, and the REST
//     app API on it) takes connections only n ms later, as a TV that's still starting.
func (s *Sim) Set(changes map[string]any) error {
	o, err := simkit.Changes(changes)
	if err != nil {
		return err
	}
	return s.set(o)
}

func (s *Sim) set(changes *py.Object) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, says, apps := s.st, s.says, s.apps
	power, refuse := "", s.player.State().Refuse
	var forget, clearLog bool
	for _, k := range changes.Keys {
		var err error
		v := changes.Get(k)
		switch k {
		case "power":
			if power, _ = v.(string); power != "on" && power != "standby" {
				err = errors.New("power is on or standby")
			}
		case "volume":
			err = simkit.SetInt(k, v, &st.Volume)
		case "muted":
			err = simkit.SetBool(k, v, &st.Muted)
		case "app":
			err = simkit.SetText(k, v, &st.App)
		case "pairing":
			st.Pairing, _ = v.(string)
			err = checkPairing(st.Pairing)
		case "list_apps":
			if st.ListApps = v; v != true && v != false && v != "error" {
				err = errors.New("list_apps is true, false or error")
			}
		case "issue_token":
			err = simkit.SetBool(k, v, &st.IssueToken)
		case "token_auth":
			gives := true
			err = simkit.SetBool(k, v, &gives)
			says.noTokenAuth = !gives
		case "garbled":
			st.Garbled = nil
			if g, _ := v.(string); g == "text" || g == "no_device" {
				st.Garbled = &g
			} else if v != nil {
				err = errors.New("garbled is null, text or no_device")
			}
		case "silent":
			st.Silent, err = silences(v)
		case "eden_update":
			err = simkit.SetBool(k, v, &st.EdenUpdate)
		case "noise":
			err = simkit.SetBool(k, v, &st.Noise)
		case "apps":
			apps, err = appList(v)
		case "pairing_delay_ms":
			err = simkit.SetInt(k, v, &says.pairDelayMS)
			if err == nil && (says.pairDelayMS < 0 || says.pairDelayMS > 120000) {
				err = errors.New("pairing_delay_ms must be between 0 and 120000")
			}
		case "single_pairing_prompt":
			err = simkit.SetBool(k, v, &says.singlePrompt)
		case "close_after_pair":
			err = simkit.SetBool(k, v, &says.closeAfterPair)
		case "record_key_actions":
			err = simkit.SetBool(k, v, &says.recordKeys)
		case "next_token":
			err = simkit.SetText(k, v, &says.nextToken)
		case "reject_unknown_token":
			err = simkit.SetBool(k, v, &says.rejectUnknownToken)
		case "tls_delay_ms":
			err = simkit.SetInt(k, v, &says.tlsDelayMS)
			if err == nil && (says.tlsDelayMS < 0 || says.tlsDelayMS > 120000) {
				err = errors.New("tls_delay_ms must be between 0 and 120000")
			}
		case "refusal":
			if says.refusal = py.AsObject(v); says.refusal == nil && v != "" {
				err = errors.New(`refusal is an object, or ""`)
			}
		case "reason":
			if err = simkit.SetText(k, v, &says.reason); err == nil && strings.ContainsAny(says.reason, "\r\n") {
				err = errors.New("reason is one line")
			}
		case "fault":
			err = simkit.SetText(k, v, &says.fault)
		case "refuse":
			err = simkit.SetBool(k, v, &refuse)
		case "forget":
			err = simkit.SetBool(k, v, &forget)
		case "clear":
			err = simkit.SetBool(k, v, &clearLog)
		default:
			err = fmt.Errorf("there is no %s to set", k)
		}
		if err != nil {
			return err
		}
	}
	s.st, s.says, s.apps = st, says, apps
	s.player.Refuse(refuse)
	if power != "" {
		s.setPower(power)
	}
	if forget {
		clear(s.tokens)
		clear(s.allowed)
	}
	if clearLog {
		s.clear()
	}
	return nil
}

func silences(v any) ([]string, error) {
	l, ok := v.([]any)
	out := []string{}
	for _, x := range l {
		if x != "ws" && x != "rest" {
			ok = false
			break
		}
		out = append(out, x.(string))
	}
	if !ok {
		return nil, errors.New("silent is a list of ws and rest")
	}
	return out, nil
}

func appList(v any) ([]App, error) {
	if v == nil {
		return defaultApps, nil
	}
	bad := errors.New(`apps is [["id", "name", type], ...]`)
	l, ok := v.([]any)
	if !ok {
		return nil, bad
	}
	var apps []App
	for _, x := range l {
		a, _ := x.([]any)
		if len(a) != 3 {
			return nil, bad
		}
		id, ok := a[0].(string)
		_, named := a[1].(string)
		kind, isNumber := a[2].(py.Number)
		n, err := strconv.Atoi(string(kind))
		if !ok || !named && a[1] != nil || !isNumber || err != nil {
			return nil, bad
		}
		apps = append(apps, App{id, a[1], n})
	}
	return apps, nil
}

// setPower puts it in standby, where only REST answers, or wakes it (s.mu held).
func (s *Sim) setPower(power string) {
	if power == "on" && s.st.Power != "on" && s.says.tlsDelayMS > 0 && s.tls != nil {
		s.tls.Close() // its server stops with it
		s.tls = nil
		go s.openTLS(time.Duration(s.says.tlsDelayMS) * time.Millisecond)
	}
	s.st.Power = power
	s.ssdp.Enable(power == "on")
	if power != "on" {
		s.dismissPrompt()
		for ws := range s.sockets {
			ws.Close()
			delete(s.sockets, ws)
		}
	}
}

// openTLS opens the TLS port again after a while, if it's still on then and still shut.
func (s *Sim) openTLS(after time.Duration) {
	select {
	case <-time.After(after):
	case <-s.done:
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.done: // closed meanwhile (Close closes done with mu held)
		return
	default:
	}
	if s.tls != nil || s.opts.RemoteShut {
		return
	}
	l, err := simkit.Listen(s.opts.Host, wssPort)
	if err != nil {
		return
	}
	s.tls = l
	s.server.Serve(l, &s.cert, s.api)
}

func (s *Sim) wake() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setPower("on")
}

// ----- REST -----

func (s *Sim) deviceInfo(w http.ResponseWriter, r *http.Request, _ string) {
	s.mu.Lock()
	s.asked++
	silent, garbled, power := slices.Contains(s.st.Silent, "rest"), s.st.Garbled, s.st.Power
	gives := strconv.FormatBool(!s.says.noTokenAuth)
	s.mu.Unlock()
	if silent { // until the client gives up
		select {
		case <-r.Context().Done():
		case <-s.done:
		}
		return
	}
	if garbled != nil && *garbled == "text" {
		simkit.Reply(w, 200, "text/html", "<html><body>Service Unavailable</body></html>")
		return
	}
	device := simkit.Dict("FrameTVSupport", "false", "GamePadSupport", "true", "ImeSyncedSupport", "true",
		"Language", "en_US", "OS", "Tizen", "PowerState", power, "TokenAuthSupport", gives, "VoiceSupport", "true",
		"WallScreenRatio", "0", "WallService", "false", "countryCode", "US", "description", "Samsung DTV RCR",
		"developerIP", "0.0.0.0", "developerMode", "0", "duid", s.udn, "firmwareVersion", "Unknown",
		"id", s.udn, "ip", s.opts.Host, "model", "21_PONTUSM_UHD", "modelName", s.opts.Model, "name", s.opts.Name,
		"networkType", "wired", "resolution", "3840x2160", "smartHubAgreement", "true",
		"type", "Samsung SmartTV", "udn", s.udn, "wifiMac", s.opts.MAC)
	supports := simkit.Dict("DMP_DRM_PLAYREADY", "false", "remote_available", "true", "remote_fourDirections", "true",
		"remote_touchPad", "true")
	info := py.NewObject()
	if garbled == nil {
		info.Set("device", device)
	}
	info.Set("id", s.udn).Set("isSupport", simkit.JSON(supports)).Set("name", s.opts.Name).Set("remote", "1.0").
		Set("type", "Samsung SmartTV").Set("uri", fmt.Sprintf("http://%s:%d/api/v2/", s.opts.Host, wsPort)).Set("version", "2.0.25")
	simkit.ReplyJSON(w, 200, info)
}

// application is an app's status, launch (POST) or close (DELETE).
func (s *Sim) application(w http.ResponseWriter, r *http.Request, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.st.Power != "on" {
		simkit.Error(w, http.StatusServiceUnavailable)
		return
	}
	if r.Method == "GET" {
		s.st.AppProbes = append(s.st.AppProbes, id)
	}
	n := slices.IndexFunc(s.apps, func(a App) bool { return a.ID == id })
	if n < 0 {
		simkit.ReplyJSON(w, 404, simkit.Dict("code", 404, "message", "Not found error.", "status", 404))
		return
	}
	switch r.Method {
	case "POST":
		s.st.Launches = append(s.st.Launches, launchFrom(simkit.Dict("appId", id, "via", "rest")))
		s.st.App = id
		simkit.ReplyJSON(w, 200, true)
	case "DELETE":
		if s.st.App == id {
			s.st.App = ""
		}
		simkit.ReplyJSON(w, 200, true)
	default:
		on := s.st.App == id
		simkit.ReplyJSON(w, 200, simkit.Dict("id", id, "name", s.apps[n].Name, "running", on, "version", "1.0.0", "visible", on))
	}
}

// ----- the remote control WebSocket -----

func (s *Sim) channel(w http.ResponseWriter, r *http.Request, name string) {
	s.mu.Lock()
	on, reason := s.st.Power == "on", s.says.reason
	s.mu.Unlock()
	switch {
	case name != "samsung.remote.control":
		simkit.Error(w, http.StatusNotFound)
	case !on:
		simkit.Error(w, http.StatusServiceUnavailable) // in standby only REST answers
	case reason != "":
		s.refuseHandshake(w, reason)
	default:
		if ws := s.server.Accept(w, r, 0); ws != nil {
			s.remote(ws, r)
		}
	}
}

// refuseHandshake answers 403 with a reason of the TV's own, which package http has no way to say.
func (s *Sim) refuseHandshake(w http.ResponseWriter, reason string) {
	conn, _, end, err := s.server.Hijack(w)
	if err != nil {
		return
	}
	defer end()
	fmt.Fprintf(conn, "HTTP/1.1 403 %s\r\nContent-Length: 0\r\nDate: %s\r\n\r\n",
		reason, time.Now().UTC().Format(http.TimeFormat))
}

// remote is one client of the remote control.
func (s *Sim) remote(ws *simkit.WS, r *http.Request) {
	defer ws.Finish()
	s.mu.Lock()
	if s.st.Power != "on" { // it went to standby meanwhile
		s.mu.Unlock()
		return
	}
	s.sockets[ws] = true
	refusal, silent := s.says.refusal, slices.Contains(s.st.Silent, "ws")
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.sockets, ws)
		s.mu.Unlock()
	}()
	if refusal != nil && len(refusal.Keys) > 0 {
		ws.SendJSON(refusal)
		return
	}
	if silent { // until the client gives up
		for {
			if _, err := ws.Recv(); err != nil {
				return
			}
		}
	}
	if !s.letIn(ws, r.URL.Query().Get("name"), r.URL.Query().Get("token")) {
		return
	}
	for {
		msg, err := ws.Recv()
		if err != nil {
			return
		}
		if !s.command(ws, msg) {
			ws.Drop()
			return
		}
	}
}

// dismissPrompt cancels the on-screen prompt, with s.mu held.
func (s *Sim) dismissPrompt() {
	if s.prompt != nil {
		close(s.prompt)
		s.prompt = nil
	}
}

var edenUpdate = simkit.Dict("data", simkit.Dict("update_type", "ed.edenApp.update"), "event", "ed.edenTV.update")

// letIn says whether the client is in: at once when the TV knows it, or once the person at the
// TV has said so.
func (s *Sim) letIn(ws *simkit.WS, name64, token string) bool {
	id := make([]byte, 8)
	crand.Read(id)
	client := simkit.Dict("attributes", simkit.Dict("name", name64), "connectTime", 0, "deviceName", name64,
		"id", hex.EncodeToString(id), "isHost", false)
	data := simkit.Dict("clients", []any{client}, "id", hex.EncodeToString(id))
	nameBytes, ok := simkit.DecodeBase64(name64)
	name := ""
	if ok {
		name = py.DecodeReplace(nameBytes)
	}

	s.mu.Lock()
	if s.says.singlePrompt {
		s.dismissPrompt()
	}
	known := token != "" && s.tokens[token] || !s.st.IssueToken && s.allowed[name]
	if !known && token != "" && s.says.rejectUnknownToken {
		s.mu.Unlock()
		ws.SendJSON(simkit.Dict("event", "ms.channel.unauthorized", "from", "host"))
		return false
	}
	closeAfterPair := false
	if !known {
		s.st.Prompts++ // the TV shows "Allow <name> to connect?"
		delay := s.opts.PromptTime
		if s.says.pairDelayMS != 0 {
			delay = time.Duration(s.says.pairDelayMS) * time.Millisecond
		}
		var prompt chan struct{}
		if s.says.singlePrompt {
			prompt = make(chan struct{})
			s.prompt = prompt
		}
		s.mu.Unlock()
		select {
		case <-time.After(delay):
		case <-prompt:
			return false
		case <-s.done:
			return false
		}
		s.mu.Lock()
		if !s.sockets[ws] || prompt != nil && s.prompt != prompt {
			s.mu.Unlock()
			return false
		}
		if prompt != nil {
			s.prompt = nil
		}
		if s.st.Pairing != "accept" {
			event := "ms.channel.unauthorized"
			if s.st.Pairing == "timeout" {
				event = "ms.channel.timeOut"
			}
			s.mu.Unlock()
			ws.SendJSON(simkit.Dict("event", event, "from", "host"))
			return false
		}
		if s.st.IssueToken {
			if token, s.says.nextToken = s.says.nextToken, ""; token == "" {
				token = strconv.Itoa(10_000_000 + rand.IntN(90_000_000))
			}
			s.tokens[token] = true
			data.Set("token", token)
			closeAfterPair = s.says.closeAfterPair
		} else {
			s.allowed[name] = true
		}
	}
	defer s.mu.Unlock()
	if ws.SendJSON(simkit.Dict("data", data, "event", "ms.channel.connect", "from", "host")) != nil {
		return false
	}
	s.st.Clients = append(s.st.Clients, name)
	if closeAfterPair {
		return false // Finish queues the close after the token event.
	}
	if s.st.EdenUpdate {
		ws.SendJSON(edenUpdate)
	}
	return true
}

func unrecognized(method string) *py.Object {
	return simkit.Dict("event", "ms.error", "data", simkit.Dict("message", "unrecognized method value"+method))
}

// command does what a message asks. False when it's one the Python simulator broke on, which
// dropped the connection: text that isn't base64, params that aren't an object.
func (s *Sim) command(ws *simkit.WS, raw string) bool {
	v, err := py.Load([]byte(raw))
	req := py.AsObject(v)
	if err != nil || !req.Has("method") {
		ws.SendJSON(unrecognized(""))
		return true
	}
	params := py.AsObject(req.Get("params"))
	if params == nil && py.Truthy(req.Get("params")) {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch req.Get("method") {
	case "ms.remote.control":
		switch params.Get("TypeOfRemote") {
		case "SendRemoteKey":
			cmd, _ := params.Get("Cmd").(string)
			if cmd == "Click" || cmd == "Press" || cmd == "Release" {
				key, ok := params.Get("DataOfCmd").(string)
				if !ok && params.Has("DataOfCmd") {
					return false
				}
				if cmd != "Click" && s.says.recordKeys {
					s.st.KeyActions = append(s.st.KeyActions, KeyAction{
						Command: cmd, Key: key, At: simkit.Seconds(time.Since(s.started).Seconds()),
					})
				}
				if cmd != "Release" {
					s.key(key)
				}
			}
		case "SendInputString":
			text64, ok := params.Get("Cmd").(string)
			text, isBase64 := simkit.DecodeBase64(text64)
			if !ok && params.Has("Cmd") || !isBase64 {
				return false
			}
			s.st.Texts = append(s.st.Texts, py.DecodeReplace(text))
		}
	case "ms.channel.emit":
		switch params.Get("event") {
		case "ed.installedApp.get":
			s.listApps(ws)
		case "ed.apps.launch":
			data := py.AsObject(params.Get("data"))
			if data == nil && py.Truthy(params.Get("data")) {
				return false
			}
			l := launchFrom(simkit.Dict("appId", data.Get("appId"), "action_type", data.Get("action_type"), "metaTag", data.Get("metaTag")))
			s.st.Launches = append(s.st.Launches, l)
			s.st.App = l.AppID
			ws.SendJSON(simkit.Dict("data", 200, "event", "ed.apps.launch", "from", "host"))
		}
	default:
		ws.SendJSON(unrecognized(" : " + py.Str(req.Get("method"))))
	}
	return true
}

func (s *Sim) listApps(ws *simkit.WS) {
	s.st.AppListAsks++
	if s.st.ListApps == "error" {
		ws.SendJSON(unrecognized(""))
		return
	}
	if s.st.ListApps == false {
		return // many 2020+ TVs don't answer this
	}
	if s.st.Noise {
		ws.Send("not json")
		ws.SendJSON(edenUpdate)
	}
	list := []any{}
	for _, a := range s.apps {
		list = append(list, simkit.Dict("appId", a.ID, "app_type", a.Type,
			"icon", "/opt/share/webappservice/apps_icon/FirstScreen/"+a.ID+"/250x250.png", "is_lock", 0, "name", a.Name))
	}
	ws.SendJSON(simkit.Dict("data", simkit.Dict("data", list), "event", "ed.installedApp.get", "from", "host"))
}

var hdmiKey = regexp.MustCompile(`^KEY_HDMI([0-9]?)$`)

func (s *Sim) key(key string) {
	s.st.Keys = append(s.st.Keys, key)
	s.st.KeyTimes = append(s.st.KeyTimes, simkit.Seconds(time.Since(s.started).Round(100*time.Microsecond).Seconds()))
	switch key {
	case "KEY_VOLUP":
		s.st.Volume = min(100, s.st.Volume+1)
	case "KEY_VOLDOWN":
		s.st.Volume = max(0, s.st.Volume-1)
	case "KEY_MUTE":
		s.st.Muted = !s.st.Muted
	case "KEY_HOME":
		s.st.App = ""
	case "KEY_POWER":
		s.setPower("standby")
	default:
		if m := hdmiKey.FindStringSubmatch(key); m != nil {
			s.st.Source = "HDMI" + m[1]
		}
	}
}

// ----- DLNA -----

// whenOn is h while the TV is on, and a 503 in standby.
func (s *Sim) whenOn(h func(w http.ResponseWriter, r *http.Request)) func(http.ResponseWriter, *http.Request, string) {
	return func(w http.ResponseWriter, r *http.Request, _ string) {
		s.mu.Lock()
		on := s.st.Power == "on"
		s.mu.Unlock()
		if !on {
			simkit.Error(w, http.StatusServiceUnavailable)
			return
		}
		h(w, r)
	}
}

func (s *Sim) description(w http.ResponseWriter, _ *http.Request) {
	var services string
	for _, st := range []struct{ name, urn string }{{"RenderingControl", simkit.RenderingControl},
		{"AVTransport", simkit.AVTransport}, {"ConnectionManager", simkit.ConnectionManager}} {
		services += fmt.Sprintf("<service><serviceType>%[2]s</serviceType><serviceId>urn:upnp-org:serviceId:%[1]s</serviceId>\n"+
			"<SCPDURL>%[1]s_1.xml</SCPDURL><controlURL>/upnp/control/%[1]s1</controlURL><eventSubURL>/upnp/event/%[1]s1</eventSubURL></service>\n",
			st.name, st.urn)
	}
	simkit.Reply(w, 200, "text/xml", fmt.Sprintf(`<?xml version="1.0"?>
<root xmlns="urn:schemas-upnp-org:device-1-0" xmlns:dlna="urn:schemas-dlna-org:device-1-0" xmlns:sec="http://www.sec.co.kr/dlna">
<specVersion><major>1</major><minor>0</minor></specVersion>
<device><deviceType>urn:schemas-upnp-org:device:MediaRenderer:1</deviceType>
<friendlyName>%s</friendlyName><manufacturer>Samsung Electronics</manufacturer>
<modelName>%s</modelName><modelDescription>Samsung TV DMR</modelDescription><UDN>%s</UDN>
<serviceList>
%s</serviceList></device></root>`, simkit.EscapeXML(s.opts.Name), simkit.EscapeXML(s.opts.Model), s.udn, services))
}

var digits = regexp.MustCompile(`^[0-9]+$`)

func (s *Sim) renderingControl(w http.ResponseWriter, r *http.Request) {
	action := simkit.SOAPAction(r)
	body, _ := io.ReadAll(r.Body)
	volume, mute := simkit.Arg(string(body), "DesiredVolume"), simkit.Arg(string(body), "DesiredMute")
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.says.fault != "" {
		simkit.Reply(w, 500, "text/xml", simkit.Envelope("<s:Fault>"+simkit.EscapeXML(s.says.fault)+"</s:Fault>"))
		return
	}
	out := ""
	switch {
	case action == "GetVolume":
		out = fmt.Sprintf("<CurrentVolume>%d</CurrentVolume>", s.st.Volume)
	case action == "SetVolume" && digits.MatchString(volume):
		n, err := strconv.Atoi(volume)
		if s.st.Volume = min(n, 100); err != nil { // more than an int holds
			s.st.Volume = 100
		}
	case action == "GetMute":
		out = "<CurrentMute>0</CurrentMute>"
		if s.st.Muted {
			out = "<CurrentMute>1</CurrentMute>"
		}
	case action == "SetMute" && slices.Contains([]string{"0", "1", "true", "false"}, mute):
		s.st.Muted = mute == "1" || mute == "true"
	default:
		simkit.Reply(w, 500, "text/xml", simkit.Fault(401, "Invalid Action"))
		return
	}
	w.Header()["EXT"] = []string{""}
	simkit.Reply(w, 200, "text/xml", simkit.Response(simkit.RenderingControl, action, out))
}

func (s *Sim) avTransport(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	status, reply := s.player.Do(simkit.SOAPAction(r), string(body))
	w.Header()["EXT"] = []string{""}
	simkit.Reply(w, status, "text/xml", reply)
}
