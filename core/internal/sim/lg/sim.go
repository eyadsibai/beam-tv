//go:build linux || darwin

// Package lg is a simulated LG webOS TV: the TV's side of SSAP, its second-screen API, for
// testing Beam's LG support without a TV. Test-only: nothing shipped uses it.
//
//	sim, err := lg.Start(lg.Options{})                  // on an address of its own
//	sim.Set(map[string]any{"app": "netflix"})           // as POST /_sim/set
//	sim.State().Launches                                // as GET /_sim/state
//	sim.Close()
//
// It serves what LG's phone apps and Beam talk to:
//   - SSAP over WebSocket on 3000 (ws) and 3001 (wss, self-signed): the register handshake, with
//     a pairing PROMPT that issues a client-key, then requests and subscriptions to ssap:// URIs
//     (volume, power, apps, inputs, toasts, the keyboard, media keys), and the read-only ones a
//     real TV answers (getCurrentSWInformation is refused with a 401, as current firmware does);
//   - the pointer input socket getPointerInputSocket hands out (button, move, click, scroll);
//   - screenshots: ssap://tv/executeOneShot answers an imageUri on 3000, a 960x540 JPEG;
//   - power: ssap://system/turnOff closes 3000, 3001 and 36866 until a magic packet for MAC, or
//     with Quick Start+ leaves them answering, in "Active Standby";
//   - the YouTube app's search link: launched again while it's started, with contentTarget
//     https://www.youtube.com/tv?launch=search&q=<search>, it shows that search's results, as
//     the real app does; the launch that starts it only starts it;
//   - DIAL on 36866, the way a phone's cast button starts the YouTube app. GET /apps/YouTube says
//     its state and, once DIAL has launched it, its lounge screenId; POST launches it (201);
//     DELETE /apps/YouTube/run stops it. As on a real TV (#147, #148), a YouTube started over
//     SSAP is "running" with an empty <additionalData> until a DIAL POST, which re-attaches it
//     and names its screen; and what DIAL launched, SSAP's system.launcher/close is refused
//     with "403 access denied", while DIAL's DELETE stops it;
//   - SSDP answers for webos-second-screen, and its device description on 1817;
//   - with Options.DLNA, the MediaRenderer every webOS TV has, which `beam cast` sends videos to:
//     SSDP answers for it, and its description and SOAP control on 1817. Play fetches the
//     video's first bytes, as a TV does.
//
// And for tests, on 1817: GET /_sim/state (State) and POST /_sim/set (Set), and what stands in
// for developer.lge.com's Developer Mode session calls (/secure/CheckDevModeSession.dev and
// ResetDevModeSession.dev, with LGTV_DEVMODE_URL=http://<host>:1817).
//
// The message shapes follow the client libraries that speak this protocol to real TVs, and the
// responses they captured: aiowebostv (github.com/home-assistant-libs/aiowebostv), pywebostv
// (github.com/supersaiyanmode/PyWebOSTV) and LGWebOSRemote (github.com/klattimer/LGWebOSRemote),
// and were checked against a real webOS TV's replies (#91; the values here are generic). This
// tests Beam's side of the protocol; it isn't LG's firmware. It was Python first
// and answers as that did: testdata retains the recorded Python replies, and parity_test.go
// says where this one differs on purpose.
package lg

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
)

// The TCP ports it serves on, a real TV's own but for controlPort. SSDP's UDP 1900 is the
// other one it needs.
const (
	wsPort, wssPort = 3000, 3001 // SSAP
	dialPort        = 36866
	controlPort     = 1817 // the descriptions, DLNA, and the endpoints for tests
)

// Ports are every port it needs on its address.
var Ports = []int{wsPort, wssPort, controlPort, dialPort, 1900}

// DemoOptions restricts a simulated TV to an isolated interactive session.
// AllowMedia must accept only the session's caster endpoint; it is consulted
// after checking that the URL is an explicit IPv4 loopback HTTP address.
type DemoOptions struct {
	AutoPair   bool // a visitor has no physical screen on which to accept a prompt
	AllowMedia func(*url.URL) bool
}

// Endpoints names the TCP listeners the TV owns. In demo mode their ports are
// allocated by the kernel; the ordinary simulator retains its protocol ports.
type Endpoints struct {
	SSAP, TLS, DIAL, Control int
}

// Options: who the simulated TV is. The zero value is a TV on an address of its own.
type Options struct {
	Demo    *DemoOptions // private dynamic listeners, no discovery or test HTTP routes
	Host    string       // "": on Linux an address of its own in 127.0.0.0/8, elsewhere 127.0.0.1
	Join    string       // the interface address to hear SSDP's multicast on ("": unicast only)
	MAC     string       // the one Wake-on-LAN wakes
	Name    string
	Model   string
	Pairing string // what the person at the TV does with the prompt: "accept" (default), "deny", "timeout" (nothing)
	// PromptTime is how long that person takes (0: 0.3 s)
	PromptTime time.Duration
	// RemoteShut has 3000 and 3001 refuse connections while the rest answers (#758). Which ports a
	// real LG shuts with "LG Connect Apps" off wasn't recorded.
	RemoteShut      bool
	DLNA            bool          // also the TV's DLNA MediaRenderer
	DLNAWakeDelay   time.Duration // time after waking from off before the renderer answers
	AudioWakeDelay  time.Duration // time after wake before audio writes are accepted
	DLNAStreamReads bool          // consume a conversion continuously instead of sampling its first bytes
	Moonlight       bool          // Moonlight is sideloaded on it (com.limelight.webos), as the wireless screen needs
	DottedAppName   bool          // a launcher title containing a dot, distinct from its ID
	HomeDashboard   bool          // the launcher lists Home Dashboard, but not the Home screen
	WOL             bool          // hear Wake-on-LAN on UDP 9 and 7, on every address (scripts/tv-emulator's network only)
	// LoadTransition is what the renderer says while it loads a video it's told to play from its
	// beginning, as a real LG does (#606, #629). RealLoad is the real TV's; the zero value plays
	// at once.
	LoadTransition Load
	// PausedSeekRefused has the renderer refuse a Seek while it's paused, as a real LG C1 paused at the
	// TV itself seemed to (#782). Its answer wasn't recorded: here it's UPnP's 701.
	PausedSeekRefused bool
	// PlayFault is what goes wrong when the renderer is told to play a video from its beginning (#770).
	// None was seen on a real TV: they're what the caster has to cope with.
	PlayFault string
	// Gate, when there is one, stands before the ports a client uses (all but the control port).
	Gate *simkit.Gate
}

// The faults of Options.PlayFault.
const (
	PlayRefused = "refused" // it answers UPnP's 701 at once, and stays STOPPED
	PlayLost    = "lost"    // it hangs up without an answer, and stays STOPPED
	PlayStops   = "stops"   // it takes it, and is STOPPED again a second later, by itself
)

// Load is what an LG's renderer says after SetAVTransportURI and Play, phase by phase, each
// as long as given (0: none):
//   - Stale: still PLAYING, with the video before's TrackURI and TrackDuration at 0:00 (only
//     when there was one);
//   - Stopped: then STOPPED, still with the video before's;
//   - Unknown: then TRANSITIONING, with TrackDuration 0:00:00, at 0:00;
//   - Running: then TRANSITIONING, with the duration known and the clock running from 0:00;
//     then PLAYING, the clock going on.
//
// From STOPPED until Settle after it says PLAYING, each AVTransport reply takes Slow, though it
// says what it did when it was asked.
//
// A video it has played before loads another way, when Again or Still is set. A file goes by its
// name, the last part of its /file/<token>/<name> address, as the caster gives each load a token
// of its own; any other address (a conversion's, which names every video video.mkv, with where
// it starts and when) goes by all of it:
//   - Again: STOPPED, with the video before's;
//   - Still: then PLAYING, though GetPositionInfo says 0:00; then its clock as it is. Its
//     replies aren't slow.
//
// It has one clock, which started Behind after the PLAYING: Played starts that late too. A real
// LG's picture went on before its DLNA clock did; the simulator has no picture of its own.
//
// Taken elsewhere by a Seek as it plays, its clock (and Played) goes on from there SeekBehind
// after the Seek. With Keyframes, how far apart the video's are, it goes on from the one before the
// target instead, and says the target until then: a real LG did, 0.7 s after a Seek to 0:35 (#781).
// RealLoad has none, as the simulator can't know the video's. Resumed (a Play while
// PAUSED_PLAYBACK), it says TRANSITIONING for Resume, its clock going on at once from the start of the second it was paused in.
//
// Held is how long its answer to the Play that starts a video takes, though the video loads and
// plays: then an error, as an LG's is (dlna.Player.Play).
type Load struct {
	Stale, Stopped, Unknown, Running time.Duration
	Slow, Settle                     time.Duration
	Again, Still, Behind             time.Duration
	SeekBehind, Resume, Held         time.Duration
	Keyframes                        time.Duration
}

// RealLoad is what a real LG does (#629): its renderer answered PLAYING for the video before
// at 0:00 (half a second of it on a probe asking every 0.5 s, and on every load the caster
// looked at, once a second: so 1.5 s here), STOPPED, TRANSITIONING without a duration for 3-4
// s, then with it and its clock running, then PLAYING at 2-3 s; its replies took 0.5-2 s while
// it loaded, and about 50 ms otherwise.
//
// A video it had played before (#636: jump 1 back to the first video, a second next, and every
// load of a second run with the same two files) said STOPPED for 1-2 s, then PLAYING, with no
// TRANSITIONING; its screen showed the video's clock at 0:01-0:02 3 s after the move, but its
// GetPositionInfo said 0:00 for about 7 s after the caster first saw PLAYING, then 4, 5, 6: its
// DLNA clock about 3 s behind that PLAYING, 2 s behind the picture. So here its clock starts
// 2.5 s after the PLAYING, and says 4.5 once it's no longer 0:00.
//
// After prev started a video over (#645: a Seek to 0:00 as it played), its clock read the time
// since about 1.5 s after it took the seek (1.3-1.9 s in a second capture), once the caster read
// it again 4 s later (graceSeek); what it said before that isn't known. So here its clock goes
// on 1.5 s after a Seek.
//
// After cast resume (real LG, 2026-12-22, 3 rounds, asked every 0.5 s), it said TRANSITIONING at
// the paused second about 0.4 s after the command, then PLAYING a second on about 0.9 s after
// it, and on each second after that: its clock went on at once, from the start of that second. So
// here it says TRANSITIONING for 0.5 s after a resume, and is a second on 1 s after it.
func RealLoad() Load {
	return Load{Stale: 1500 * time.Millisecond, Stopped: 500 * time.Millisecond, Unknown: 3500 * time.Millisecond,
		Running: 2500 * time.Millisecond, Slow: time.Second, Settle: 3 * time.Second,
		Again: time.Second, Still: 7 * time.Second, Behind: 2500 * time.Millisecond,
		SeekBehind: 1500 * time.Millisecond, Resume: 500 * time.Millisecond}
}

// Scaled is l with every time multiplied by by: a load as a real LG's, faster.
func (l Load) Scaled(by float64) Load {
	f := func(d time.Duration) time.Duration { return time.Duration(float64(d) * by) }
	return Load{Stale: f(l.Stale), Stopped: f(l.Stopped), Unknown: f(l.Unknown), Running: f(l.Running), Slow: f(l.Slow), Settle: f(l.Settle),
		Again: f(l.Again), Still: f(l.Still), Behind: f(l.Behind), SeekBehind: f(l.SeekBehind), Resume: f(l.Resume), Held: f(l.Held), Keyframes: l.Keyframes}
}

// again is whether a video it has played before loads as Again and Still have it.
func (l Load) again() bool { return l.Again > 0 || l.Still > 0 }

func (l Load) on() bool { return l != Load{} }

// Defaults for Options' empty fields.
const (
	DefaultMAC   = "02:00:00:00:00:20"
	DefaultName  = "[LG] webOS TV OLED55C1PVA"
	DefaultModel = "OLED55C1PVA"
)

// Power is a power state the TV reports; off, it isn't there to report any.
const (
	active, screenOff, activeStandby, off = "Active", "Screen Off", "Active Standby", "off"
)

const (
	homeApp = "com.webos.app.home"
	liveTV  = "com.webos.app.livetv"
	browser = "com.webos.app.browser"
	youTube = "youtube.leanback.v4"
)

// Launch is an app launched over SSAP.
type Launch struct {
	ContentID string         `json:"contentId,omitempty"`
	ID        string         `json:"id"`
	Params    map[string]any `json:"params"`
	said      any            // the params, as the client wrote them
}

// MarshalJSON is the launch with what the client said of it.
func (l Launch) MarshalJSON() ([]byte, error) {
	obj := simkit.Dict("id", l.ID, "params", l.said)
	if l.ContentID != "" {
		obj.Set("contentId", l.ContentID)
	}
	return []byte(simkit.JSON(obj)), nil
}

// Pointer is a message on the pointer input socket that isn't a button: a move, click or scroll.
type Pointer struct {
	Type string     `json:"type"`
	DX   string     `json:"dx"`
	DY   string     `json:"dy"`
	Down string     `json:"down"`
	said *py.Object // every field of it
}

// MarshalJSON is the fields the client sent.
func (p Pointer) MarshalJSON() ([]byte, error) {
	if p.said == nil { // not one the simulator noted
		return nil, errors.New("a Pointer is for reading")
	}
	return []byte(simkit.JSON(p.said)), nil
}

// Input is whether an HDMI input has a signal, and whether it has a cable. They differ: as on
// real firmware, HDMI_1 has a device plugged in, yet isn't connected.
type Input struct {
	Connected  bool `json:"connected"`
	HDMIPlugIn bool `json:"hdmiPlugIn"`
}

// Seconds is simkit's.
type Seconds = simkit.Seconds

// State is the simulated TV, and what clients did to it.
type State struct {
	Power         string    `json:"power"` // "Active", "Screen Off", "Active Standby" or "off"
	Volume        int       `json:"volume"`
	Muted         bool      `json:"muted"`
	App           string    `json:"app"`      // the app on screen
	Keyboard      bool      `json:"keyboard"` // the webOS system keyboard has focus
	Text          string    `json:"text"`     // what was typed there
	Keys          []string  `json:"keys"`     // the pointer socket's buttons, and the keyboard's "ENTER"
	Pointer       []Pointer `json:"pointer"`
	Toasts        []string  `json:"toasts"`
	Alerts        []Alert   `json:"alerts,omitempty"` // alerts still visible
	Launches      []Launch  `json:"launches"`
	Media         []string  `json:"media"` // "play", "pause", ...
	Paired        int       `json:"paired"`
	Prompts       int       `json:"prompts"`
	Registrations int       `json:"registrations"`
	Pairing       string    `json:"pairing"`
	MAC           string    `json:"mac"`

	Inputs        map[string]Input `json:"inputs"`
	SoundOutput   string           `json:"sound_output"`
	Shots         int              `json:"shots"`          // screenshots taken
	Fetches       int              `json:"fetches"`        // and fetched
	Running       []string         `json:"running"`        // the apps started, sorted
	YouTubeSearch string           `json:"youtube_search"` // the search YouTube shows its results for ("", null in JSON: none)
	LaunchDelay   Seconds          `json:"launch_delay"`
	// StallHandshakes is how many WebSocket handshakes it will leave unanswered
	StallHandshakes  int                    `json:"stall_handshakes"`
	DIAL             DIALState              `json:"dial"`
	Stalled          int                    `json:"stalled"` // how many it has
	Errors           map[string]string      `json:"errors"`
	Unanswered       []string               `json:"unanswered"`
	MuteDelay        MuteDelay              `json:"mute_delay"`
	QuickStart       bool                   `json:"quick_start"`
	MoonlightInstall *MoonlightInstallState `json:"moonlight_install,omitempty"`
	DevMode          DevModeState           `json:"devmode"`
	DLNA             *DLNAState             `json:"dlna"` // nil without Options.DLNA
}

// Alert is a visible notification with its own closeable identifier.
type Alert struct {
	ID      string `json:"id"`
	Message string `json:"message"`
	Button  string `json:"button"`
}

// DIALState is the DIAL server's, and YouTube's as it knows it.
type DIALState struct {
	Started     bool     `json:"started"` // DIAL launched YouTube
	Screen      string   `json:"screen"`  // the screen id it gives for YouTube ("", null in JSON: none)
	Log         []string `json:"log"`     // the requests that change things: "POST", "DELETE"
	Reattach    bool     `json:"reattach"`
	Errors      int      `json:"errors"`
	Garbled     int      `json:"garbled"`
	Screens     bool     `json:"screens"`
	Standby     bool     `json:"standby"`
	StopRefused bool     `json:"stop_refused"`
}

// MuteDelay is how long setMute takes to take effect.
type MuteDelay struct {
	On  Seconds `json:"on"`
	Off Seconds `json:"off"`
}

// DevModeState counts the Developer Mode session calls.
type DevModeState struct {
	Checks int `json:"checks"`
	Resets int `json:"resets"`
}

// DLNAState is the MediaRenderer's.
type DLNAState struct {
	State   string   `json:"state"`
	URI     string   `json:"uri"`
	Actions []string `json:"actions"`
	Fetches []int    `json:"fetches"` // the HTTP status of each video fetched (0: no answer)
}

// Sim is a running simulated TV.
type Sim struct {
	demoBytes atomic.Int64 // bytes actually read from the private caster
	opts      Options
	endpoints Endpoints
	pointer   string        // the pointer input socket's path
	tv        simkit.Server // 3000, 3001 and 36866: what goes when the TV is off
	control   simkit.Server // 1817, which stays
	ssdp      *simkit.SSDP
	wol       *simkit.WakeOnLAN
	player    *simkit.Player
	done      chan struct{}
	close     sync.Once

	mu           sync.Mutex
	st           State
	more         settings
	closed       bool
	turnedOn     context.Context // until it turns off
	dlnaReadyAt  time.Time       // renderer availability after a full wake
	audioReadyAt time.Time       // audio write availability after wake
	loading      loading         // the load under way (Options.LoadTransition)
	played       map[string]bool // the videos its renderer has been told to play, by file name
	noSeeks      int             // it refuses so many more (RefuseSeeks)
	noLoads      int             // and doesn't take so many videos (FailLoads)
	loadFault    string
	goOff        func()
	running      map[string]bool
	searched     bool // YouTubeSearch is one, though it may be ""
	fresh        bool // YouTube's current run began with a DIAL launch
	keys         map[string]bool
	muting       int // counts what setMutes on their way are dropped by
	// muteDue is when the last setMute to land was due: one due before it lands too late, as
	// though in its place, and changes nothing (timers due close together fire in any order)
	muteDue time.Time
	// muteLanded, for tests, hears each delayed setMute land (or be dropped), after it has
	muteLanded     func()
	captures       []capture
	actions        []string // the SOAP actions of both DLNA services
	sockets        map[*simkit.WS]string
	subs           []subscription
	alertSerial    uint64 // never reuse an ID after an alert is closed
	lastUnanswered string // the last SSAP request it intentionally left without an answer

	dismissedAlerts map[string]bool // IDs dismissed by the viewer, for a later timed close
}

// settings are what only /_sim/set sees.
type settings struct {
	errors         *py.Object // State.Errors, in the order they were given
	screen         string     // the image on screen
	name, model    string
	devToken       string
	devInstallMode string
	devEcho        bool
	buttonDelay    Seconds // how long a button on the pointer socket takes to be pressed
	// how long an ask for the app on screen takes to be answered
	foregroundDelay Seconds
	leaveOnceSeen   [2]string // once an answer names [0] on screen, [1] comes on ("": none)
	dialStopRace    bool      // YouTube exits just before the next DIAL DELETE
}

type capture struct{ path, image string }

type subscription struct {
	ws  *simkit.WS
	id  any
	uri string
}

// Start starts the TV; it's listening once Start returns.
func Start(opts Options) (*Sim, error) {
	if opts.Demo != nil {
		if opts.Join != "" || opts.WOL {
			return nil, errors.New("a demo TV cannot listen for discovery or Wake-on-LAN")
		}
		if opts.DLNA && opts.Demo.AllowMedia == nil {
			return nil, errors.New("a demo renderer needs a media policy")
		}
		if opts.Host == "" {
			opts.Host = "127.0.0.1"
		}
		if err := simkit.CheckDemoHost(opts.Host); err != nil {
			return nil, err
		}
		demo := *opts.Demo
		opts.Demo = &demo
	}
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

func start(opts Options) (*Sim, error) {
	s := newSim(opts)
	if err := s.listen(); err != nil {
		return nil, err
	}
	return s, nil
}

// newSim is the TV as it starts, not listening yet.
func newSim(opts Options) *Sim {
	s := &Sim{opts: opts, pointer: "/resources/" + randomHex(20) + "/netinput.pointer.sock", player: simkit.NewPlayer(opts.Host),
		done: make(chan struct{}), running: map[string]bool{}, keys: map[string]bool{}, sockets: map[*simkit.WS]string{},
		more: settings{errors: py.NewObject(), screen: solidJPEG(24, 32, 48), name: opts.Name, model: opts.Model},
		st: State{Power: active, Volume: 12, App: liveTV, Pairing: opts.Pairing, MAC: opts.MAC, Inputs: map[string]Input{},
			SoundOutput: "tv_speaker", DIAL: DIALState{Reattach: true, Screens: true, Standby: true}}}
	if opts.Demo == nil {
		s.endpoints = Endpoints{SSAP: wsPort, TLS: wssPort, DIAL: dialPort, Control: controlPort}
	}
	s.player.Get = s.fetchVideo
	for _, in := range inputs {
		s.st.Inputs[in.id] = in.Input
	}
	s.clear()
	return s
}

// listen opens the TV's ports, and serves them. When it can't, it leaves nothing open.
func (s *Sim) listen() error {
	opts := s.opts
	failed := func(err error) error {
		if s.goOff != nil {
			s.goOff()
		}
		s.player.Close()
		return err
	}
	control, err := simkit.Listen(opts.Host, s.endpoints.Control)
	if err != nil {
		return failed(err)
	}
	if opts.Demo != nil {
		s.endpoints.Control = control.Addr().(*net.TCPAddr).Port
	} else if s.ssdp, err = simkit.ListenSSDP(opts.Host, opts.Join); err != nil {
		control.Close()
		return failed(err)
	}
	if err = s.serve(); err == nil && opts.WOL {
		s.wol, err = simkit.ListenWakeOnLAN(opts.MAC, func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.wake()
		})
	}
	if err != nil {
		control.Close()
		if s.ssdp != nil {
			s.ssdp.Close()
		}
		s.tv.Close()
		return failed(err)
	}
	routes := simkit.Routes{
		{Methods: "GET", Path: "/description.xml", Handle: s.description},
		{Methods: "GET", Path: "/dmr.xml", Handle: s.dmr},
		{Methods: "POST", Path: "/dmr/control/{service}", Handle: s.dmrControl},
	}
	if opts.Demo == nil {
		routes = append(routes,
			simkit.Route{Methods: "POST", Path: "/_sim/devmode-ssh", Handle: s.devmodeSSH},
			simkit.Route{Methods: "GET", Path: "/secure/CheckDevModeSession.dev", Handle: s.devMode(false)},
			simkit.Route{Methods: "GET", Path: "/secure/ResetDevModeSession.dev", Handle: s.devMode(true)})
		routes = append(routes, simkit.ControlRoutes(s.stateJSON, s.set)...)
	}
	s.control.Serve(control, nil, routes)
	if s.ssdp == nil {
		return nil
	}
	base := fmt.Sprintf("http://%s:%d", opts.Host, s.endpoints.Control)
	answers := []simkit.SSDPAnswer{{ST: secondScreen, Location: base + "/description.xml", USN: s.udn("lg-")}}
	if opts.DLNA {
		for _, st := range []string{simkit.AVTransport, simkit.RenderingControl} {
			answers = append(answers, simkit.SSDPAnswer{ST: st, Location: base + "/dmr.xml", USN: s.udn("lg-dmr-")})
		}
		s.ssdp.AllowAnswer = func(a simkit.SSDPAnswer) bool {
			if a.ST == secondScreen {
				return true
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.rendererReady()
		}
	}
	s.ssdp.Serve("WebOS/4.1.0 UPnP/1.0 webOSTV/1.0", answers...)
	return nil
}

// serve listens on 3000, 3001 and DIAL's 36866 (that alone with RemoteShut), or on none of them.
func (s *Sim) serve() error {
	cert, err := simkit.Certificate(s.opts.Host)
	if err != nil {
		return err
	}
	var ls []net.Listener
	ports := []int{s.endpoints.DIAL, s.endpoints.SSAP, s.endpoints.TLS}
	if s.opts.RemoteShut {
		ports = ports[:1]
	}
	for _, port := range ports {
		l, err := simkit.Listen(s.opts.Host, port)
		if err != nil {
			for _, l := range ls {
				l.Close()
			}
			return err
		}
		ls = append(ls, s.opts.Gate.Listener(l))
	}
	if s.opts.Demo != nil && len(ls) == 3 && s.endpoints.SSAP == 0 {
		s.endpoints.SSAP = ls[1].Addr().(*net.TCPAddr).Port
		s.endpoints.TLS = ls[2].Addr().(*net.TCPAddr).Port
		s.endpoints.DIAL = ls[0].Addr().(*net.TCPAddr).Port
	}
	s.turnedOn, s.goOff = context.WithCancel(context.Background())
	ssap := simkit.Routes{
		{Methods: "GET", Path: "/", Handle: s.socket(-1, s.ssap)},
		{Methods: "GET", Path: s.pointer, Handle: s.socket(0, s.pointerInput)},
		{Methods: "GET", Path: "/resources/{token}/capture.jpg", Handle: s.capture},
	}
	if !s.opts.RemoteShut {
		s.tv.Serve(ls[1], nil, ssap)
		s.tv.Serve(ls[2], &cert, ssap)
	}
	s.tv.Serve(ls[0], nil, simkit.Routes{
		{Methods: "GET", Path: "/apps/{name}", Handle: s.dial(s.dialApp)},
		{Methods: "POST", Path: "/apps/{name}", Handle: s.dial(s.dialLaunch)},
		{Methods: "DELETE", Path: "/apps/{name}/run", Handle: s.dial(s.dialStop)},
	})
	return nil
}

// Host is the address it serves on.
func (s *Sim) Host() string { return s.opts.Host }

// Endpoints reports the TCP listener ports owned by this TV.
func (s *Sim) Endpoints() Endpoints { return s.endpoints }

// ControlPort is the port of the device descriptions and (outside a demo) test endpoints.
func (s *Sim) ControlPort() int { return s.endpoints.Control }

// ClosePointerSockets closes only the button/pointer sockets, leaving SSAP and its
// subscriptions active. It returns the number of connections asked to close.
func (s *Sim) ClosePointerSockets() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for ws, path := range s.sockets {
		if path == s.pointer {
			ws.Close()
			n++
		}
	}
	return n
}

// Close ends every connection, and returns once its ports are free.
func (s *Sim) Close() error {
	s.close.Do(func() {
		close(s.done)
		s.mu.Lock()
		s.closed = true
		s.goOff()
		s.mu.Unlock()
		s.control.Close()
		s.tv.Close()
		if s.ssdp != nil {
			s.ssdp.Close()
		}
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
	return s.state()
}

// ClockStands has the DLNA renderer report a frozen position while playback continues.
func (s *Sim) ClockStands(on bool) { s.player.ClockStands(on) }

// Loading is where its renderer is in the load Options.LoadTransition has it go through:
// "stale", "stopped", "unknown" or "running" (as Load has them); for a video it has played
// before, "stopped" or "still" (PLAYING, its clock said to be at 0:00); or "" when it isn't
// loading.
func (s *Sim) Loading() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.player.State().State != "PLAYING" {
		return ""
	}
	return s.loading.phase(s.opts.LoadTransition, time.Now())
}

// Subscribed says whether a client is subscribed to uri now. Its first answer was sent then, so
// what changes after is told as a change.
func (s *Sim) Subscribed(uri string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.ContainsFunc(s.subs, func(sub subscription) bool { return sub.uri == uri })
}

// RefuseSeeks has its renderer refuse the next n times it's told to go elsewhere.
func (s *Sim) RefuseSeeks(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.noSeeks = n
}

// FailLoads has its renderer not take the next n videos it's given: PlayRefused answers with an
// error, PlayLost hangs up. No real LG was seen doing either (#690).
func (s *Sim) FailLoads(n int, fault string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.noLoads, s.loadFault = n, fault
}

// seekRefused is whether it refuses this one. The lock is held.
func (s *Sim) seekRefused(state string) bool {
	if s.noSeeks > 0 {
		s.noSeeks--
		return true
	}
	return s.opts.PausedSeekRefused && state == "PAUSED_PLAYBACK"
}

// Played is where its renderer's video is, by its own clock, whatever it says (seconds; 0 when
// it isn't playing one).
func (s *Sim) Played() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.player.State().Position
}

// DemoBytes is the number of media bytes actually read in the demo.
func (s *Sim) DemoBytes() int64 { return s.demoBytes.Load() }

// LastUnansweredRequest is the URI of the last deliberately unanswered SSAP request
// since clearing the simulator's observations. It's for in-process test synchronization.
func (s *Sim) LastUnansweredRequest() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastUnanswered
}

// state is State, with s.mu held.
func (s *Sim) state() State {
	st := s.st
	if st.MoonlightInstall != nil {
		copy := *st.MoonlightInstall
		st.MoonlightInstall = &copy
	}
	st.Paired = len(s.keys)
	st.Keys, st.Pointer, st.Toasts = slices.Clone(st.Keys), slices.Clone(st.Pointer), slices.Clone(st.Toasts)
	st.Alerts = slices.Clone(st.Alerts)
	st.Launches, st.Media, st.Inputs = slices.Clone(st.Launches), slices.Clone(st.Media), maps.Clone(st.Inputs)
	st.DIAL.Log, st.Unanswered = slices.Clone(st.DIAL.Log), append([]string{}, st.Unanswered...)
	st.Running = slices.Sorted(maps.Keys(s.running))
	st.Errors = map[string]string{}
	for _, uri := range s.more.errors.Keys {
		st.Errors[uri] = s.more.errors.Get(uri).(string)
	}
	if s.opts.DLNA {
		p := s.player.State()
		st.DLNA = &DLNAState{State: p.State, URI: p.URI, Actions: slices.Clone(s.actions), Fetches: []int{}}
		for _, f := range p.Fetches {
			if f.Done {
				st.DLNA.Fetches = append(st.DLNA.Fetches, f.Status)
			}
		}
	}
	return st
}

// stateJSON is State with null for what there's none of, and the errors in their order: all
// of one moment.
func (s *Sim) stateJSON() any {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.state()
	v, _ := py.Load([]byte(simkit.JSON(st)))
	o := py.AsObject(v)
	o.Set("errors", s.more.errors) // replaced whole by a set, never changed in place
	if !s.searched {
		o.Set("youtube_search", nil)
	}
	if st.DIAL.Screen == "" {
		py.AsObject(o.Get("dial")).Set("screen", nil)
	}
	return o
}

// clear forgets what clients did (s.mu held).
func (s *Sim) clear() {
	s.st.Keys, s.st.Pointer, s.st.Toasts = []string{}, []Pointer{}, []string{}
	s.st.Launches, s.st.Media = []Launch{}, []string{}
	s.lastUnanswered = ""
	s.st.Shots, s.st.Fetches, s.st.Stalled = 0, 0, 0
	clear(s.running)
	s.running[s.st.App] = true
	s.st.LaunchDelay, s.more.buttonDelay, s.more.foregroundDelay = 0, 0, 0
	s.more.leaveOnceSeen = [2]string{}
	s.st.DIAL.Log = []string{}
	s.forgetYouTube()
	s.st.DevMode, s.more.devEcho = DevModeState{}, false
	if st := s.st.MoonlightInstall; st != nil {
		// The recording is cleared. The staged file and installed apps remain.
		*st = MoonlightInstallState{StagedBytes: st.StagedBytes}
	}
	s.actions = []string{}
	s.player.Clear()
	s.loading, s.played = loading{}, map[string]bool{}
}

// forgetYouTube is what's left of it once it stops.
func (s *Sim) forgetYouTube() {
	s.st.YouTubeSearch, s.searched = "", false
	s.st.DIAL.Started, s.st.DIAL.Screen, s.fresh = false, "", false
}

func checkPairing(v string) error {
	if v != "accept" && v != "deny" && v != "timeout" {
		return errors.New("pairing is accept, deny or timeout")
	}
	return nil
}

// Set changes the TV, as POST /_sim/set does: all of it, or, when a value is wrong or a name
// unknown, none. It takes State's volume, muted, app, keyboard, text, pairing, sound_output and
// inputs ({"HDMI_1": {"connected": true}}); a volume or mute that changes is told to
// subscribers as one set over SSAP is, as a change on the TV's own remote would be. And:
//   - "power": "off" turns it off and "on" wakes it; "Active", "Screen Off" or "Active Standby"
//     is a state it reports while it answers;
//   - "quick_start": true: off (ssap://system/turnOff) leaves it answering, in "Active Standby";
//   - "screenshot": [r, g, b] is the screen, a JPEG of that colour; "<base64>", a JPEG or PNG of
//     your own;
//   - "errors": {"<uri>": "<text>"}: requests to that URI answer an error with that text, as
//     current firmware refuses some with "401 insufficient permissions"; "unanswered":
//     ["<uri>"]: they get no answer at all, as from a TV too busy to reply;
//   - "stall_handshakes": N: the next N WebSocket handshakes (SSAP or the pointer socket) are
//     taken but never answered, as a real TV now and then drops one;
//   - "launch_delay": secs: an app that isn't running comes on screen that long after its launch
//     is answered, as a slow-starting app does;
//   - "button_delay": secs: a button on the pointer socket is pressed that long after it comes,
//     so what's sent over SSAP after it may land first;
//   - "foreground_delay": secs: an ask for the app on screen is answered that long after it
//     comes, with the app on screen then;
//   - "leave_once_seen": {"<app>": "<other app>"}: once an answer to that ask has named the
//     first app on screen, the other comes on, as a viewer switching apps would (once);
//   - "mute_delay": secs, or {"on": secs, "off": secs}: setMute answers at once but takes effect
//     later, as a busy TV may: a mute held longer than the unmute sent after it lands last
//     (#132). Setting "muted" drops the changes still on their way;
//   - "dial_reattach": false: a DIAL POST to a YouTube started over SSAP doesn't give it a screen
//     id (only a fresh start does); "dial_screens": false: YouTube never names one over DIAL, an
//     app stuck starting; "dial_stop_refused": true: DIAL's DELETE answers 403;
//   - "dial_stop_race": true: YouTube exits on its own immediately before the next DELETE,
//     so that DELETE answers 404;
//   - "dial_errors": N: the next N DIAL requests answer 503; "dial_garbled": N: they get a reply
//     that isn't HTTP; "standby_dial": false: in Quick Start+ standby DIAL's connections are
//     dropped, while SSAP answers;
//   - "devmode_token": "<token>": the Developer Mode session token LG's server accepts;
//     "devmode_echo": true: its refusal says the token back, as sent and as the link spelled it;
//   - "name" and "model": the ones in its descriptions;
//   - "dismiss_alert": an open alert ID the viewer dismisses with OK;
//   - "forget": true: every client it knew is a new one; "clear": true: what clients did goes.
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
	st, more := s.st, s.more
	st.Inputs = maps.Clone(st.Inputs)
	var power, app, dismissedAlert string
	var forget, clearLog bool
	for _, k := range changes.Keys {
		var err error
		v := changes.Get(k)
		switch k {
		case "power":
			power, _ = v.(string)
			if !slices.Contains([]string{off, "on", active, screenOff, activeStandby}, power) {
				err = errors.New(`power: "off", "on", "Active", "Screen Off" or "Active Standby"`)
			}
		case "volume":
			err = simkit.SetInt(k, v, &st.Volume)
		case "muted":
			err = simkit.SetBool(k, v, &st.Muted)
		case "app":
			if err = simkit.SetText(k, v, &app); err == nil && app == "" {
				err = errors.New("app is the id of an app")
			}
		case "keyboard":
			err = simkit.SetBool(k, v, &st.Keyboard)
		case "text":
			err = simkit.SetText(k, v, &st.Text)
		case "pairing":
			st.Pairing, _ = v.(string)
			err = checkPairing(st.Pairing)
		case "sound_output":
			err = simkit.SetText(k, v, &st.SoundOutput)
		case "inputs":
			err = setInputs(v, st.Inputs)
		case "quick_start":
			err = simkit.SetBool(k, v, &st.QuickStart)
		case "screenshot":
			more.screen, err = screenFrom(v)
		case "errors":
			more.errors, err = errorTexts(v)
		case "unanswered":
			st.Unanswered, err = uris(v)
		case "stall_handshakes":
			err = count(k, v, &st.StallHandshakes)
		case "launch_delay":
			err = seconds(v, &st.LaunchDelay, "launch_delay: seconds")
		case "button_delay":
			err = seconds(v, &more.buttonDelay, "button_delay: seconds")
		case "foreground_delay":
			err = seconds(v, &more.foregroundDelay, "foreground_delay: seconds")
		case "leave_once_seen":
			more.leaveOnceSeen, err = appToApp(v)
		case "mute_delay":
			st.MuteDelay, err = muteDelay(v)
		case "dial_reattach":
			err = simkit.SetBool(k, v, &st.DIAL.Reattach)
		case "dial_screens":
			err = simkit.SetBool(k, v, &st.DIAL.Screens)
		case "dial_stop_refused":
			err = simkit.SetBool(k, v, &st.DIAL.StopRefused)
		case "dial_stop_race":
			err = simkit.SetBool(k, v, &more.dialStopRace)
		case "dial_errors":
			err = count(k, v, &st.DIAL.Errors)
		case "dial_garbled":
			err = count(k, v, &st.DIAL.Garbled)
		case "standby_dial":
			err = simkit.SetBool(k, v, &st.DIAL.Standby)
		case "devmode_install_mode":
			err = simkit.SetText(k, v, &more.devInstallMode)
		case "devmode_token":
			err = simkit.SetText(k, v, &more.devToken)
		case "devmode_echo":
			err = simkit.SetBool(k, v, &more.devEcho)
		case "name":
			err = simkit.SetText(k, v, &more.name)
		case "model":
			err = simkit.SetText(k, v, &more.model)
		case "dismiss_alert":
			if err = simkit.SetText(k, v, &dismissedAlert); err == nil {
				at := slices.IndexFunc(st.Alerts, func(alert Alert) bool { return alert.ID == dismissedAlert })
				if at < 0 {
					err = errors.New("dismiss_alert: unknown open alert")
				} else {
					st.Alerts = slices.Delete(slices.Clone(st.Alerts), at, at+1)
				}
			}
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
	// Volume or mute changed at the TV itself (its own remote) is said to their subscribers,
	// as webOS does; as is a new sound output
	heard := st.Volume != s.st.Volume || st.Muted != s.st.Muted || changes.Has("sound_output")
	s.st, s.more = st, more
	if dismissedAlert != "" {
		if s.dismissedAlerts == nil {
			s.dismissedAlerts = make(map[string]bool)
		}
		s.dismissedAlerts[dismissedAlert] = true
	}
	if changes.Has("muted") {
		s.muting++
	}
	if heard {
		s.notifyVolume()
	}
	if changes.Has("keyboard") {
		s.notify(remoteKeyboard)
	}
	if app != "" {
		s.foreground(app)
	}
	switch {
	case power == "" || power == s.st.Power: // a repeat changes nothing, and says nothing
	case power == off:
		s.turnOff()
	default:
		s.wake()
		// A wake that couldn't listen (a port in use) leaves it off, so a later one tries again
		if power != "on" && s.st.Power != off && s.st.Power != power {
			s.setPower(power)
		}
	}
	if forget {
		clear(s.keys)
	}
	if clearLog {
		s.clear()
	}
	return nil
}

// count is simkit.SetInt for how many: none, when it's less.
func count(name string, v any, to *int) error {
	err := simkit.SetInt(name, v, to)
	*to = max(*to, 0)
	return err
}

func seconds(v any, to *Seconds, usage string) error {
	n, ok := v.(py.Number)
	if f := n.Float(); ok && f >= 0 && f < 1e6 {
		*to = Seconds(f)
		return nil
	}
	return errors.New(usage)
}

// appToApp is leave_once_seen's {"<app>": "<other app>"}.
func appToApp(v any) (pair [2]string, err error) {
	o := py.AsObject(v)
	if o == nil || len(o.Keys) != 1 {
		return pair, errors.New(`leave_once_seen: {"<app>": "<other app>"}`)
	}
	to, ok := o.Get(o.Keys[0]).(string)
	if o.Keys[0] == "" || !ok || to == "" {
		return pair, errors.New(`leave_once_seen: {"<app>": "<other app>"}`)
	}
	return [2]string{o.Keys[0], to}, nil
}

func muteDelay(v any) (d MuteDelay, err error) {
	const usage = `mute_delay: seconds, or {"on": seconds, "off": seconds}`
	o := py.AsObject(v)
	if o == nil {
		err = seconds(v, &d.On, usage)
		d.Off = d.On
		return d, err
	}
	for _, k := range o.Keys {
		switch {
		case k == "on" && err == nil:
			err = seconds(o.Get(k), &d.On, usage)
		case k == "off" && err == nil:
			err = seconds(o.Get(k), &d.Off, usage)
		default:
			err = errors.New(usage)
		}
	}
	return d, err
}

func setInputs(v any, to map[string]Input) error {
	bad := errors.New(`inputs is {"HDMI_1": {"connected": true, "hdmiPlugIn": true}, ...}`)
	o := py.AsObject(v)
	if o == nil {
		return bad
	}
	for _, id := range o.Keys {
		in, ok := to[id]
		flags := py.AsObject(o.Get(id))
		if !ok || flags == nil {
			return bad
		}
		for _, k := range flags.Keys {
			b, ok := flags.Get(k).(bool)
			switch {
			case k == "connected" && ok:
				in.Connected = b
			case k == "hdmiPlugIn" && ok:
				in.HDMIPlugIn = b
			default:
				return bad
			}
		}
		to[id] = in
	}
	return nil
}

func errorTexts(v any) (*py.Object, error) {
	o := py.AsObject(v)
	ok := o != nil
	if ok {
		for _, k := range o.Keys {
			_, isText := o.Get(k).(string)
			ok = ok && isText
		}
	}
	if !ok {
		return nil, errors.New(`errors is {"ssap://...": "401 insufficient permissions", ...}`)
	}
	return o, nil
}

// uris is a list of them, sorted, each once.
func uris(v any) ([]string, error) {
	l, ok := v.([]any)
	var out []string
	for _, x := range l {
		uri, isText := x.(string)
		out, ok = append(out, uri), ok && isText
	}
	if !ok {
		return nil, errors.New(`unanswered is ["ssap://...", ...]`)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// screenFrom is the image [r, g, b], or a base64 JPEG or PNG, asks for.
func screenFrom(v any) (string, error) {
	switch v := v.(type) {
	case []any:
		var rgb [3]int
		ok := len(v) == 3
		for i := 0; ok && i < 3; i++ {
			ok = simkit.SetInt("", v[i], &rgb[i]) == nil
		}
		if ok {
			return solidJPEG(rgb[0], rgb[1], rgb[2]), nil
		}
	case string:
		b, err := base64.StdEncoding.DecodeString(v)
		if err == nil && !strings.ContainsAny(v, "\r\n") && imageType(string(b)) != "" {
			return string(b), nil
		}
	}
	return "", errors.New("screenshot: [r, g, b] or a base64 JPEG or PNG")
}

// ----- power (s.mu held) -----

// turnOff is the TV off: gone from the network, or with Quick Start+ still there.
func (s *Sim) turnOff() {
	if s.st.Power == off {
		return
	}
	// What a real TV's power subscribers hear on the way down
	s.tell(powerState, "state", active, "processing", "Request Power Off")
	s.tell(powerState, "state", activeStandby)
	if s.opts.Demo != nil || s.st.QuickStart {
		// A demo never gives up its authenticated session endpoints on a
		// simulated power transition.
		s.standby()
		return
	}
	s.st.Power = off
	if s.ssdp != nil {
		s.ssdp.Enable(false)
	}
	for ws := range s.sockets {
		ws.Close()
		delete(s.sockets, ws)
	}
	s.goOff()
	s.tv.Stop()
}

// standby is Quick Start+'s Active Standby, which has no app on screen: a real LG tells its
// app subscribers appId "" right after the power change (#632).
func (s *Sim) standby() {
	s.st.Power = activeStandby
	s.notify(foregroundApp)
}

// setPower moves it between Active, Screen Off and Active Standby, and tells subscribers.
// Into Active Standby, appId "" comes after the power. Out of it, the app it had comes
// before the power: a real LG's wake was captured doing that (#632). The screen requests
// out of standby weren't captured; they do as a wake does.
func (s *Sim) setPower(power string) {
	was := s.st.Power
	s.st.Power = power
	if was == activeStandby && power != activeStandby {
		s.notify(foregroundApp)
	}
	s.notify(powerState)
	if power == activeStandby && was != activeStandby {
		s.notify(foregroundApp)
	}
}

// wake turns it on, if it's off or in standby.
func (s *Sim) wake() {
	if s.st.Power == activeStandby {
		s.audioReadyAt = time.Now().Add(s.opts.AudioWakeDelay)
		s.setPower(active)
	}
	if s.st.Power != off || s.closed {
		return
	}
	if err := s.serve(); err != nil { // still off; the next wake tries again
		fmt.Fprintln(os.Stderr, "couldn't wake:", err)
		return
	}
	s.st.Power = active
	s.dlnaReadyAt = time.Now().Add(s.opts.DLNAWakeDelay)
	s.audioReadyAt = time.Now().Add(s.opts.AudioWakeDelay)
	if s.ssdp != nil {
		s.ssdp.Enable(true)
	}
}

// rendererReady is checked with s.mu held; SSAP may already answer during the delay.
func (s *Sim) rendererReady() bool {
	return s.opts.DLNA && s.st.Power != off && !time.Now().Before(s.dlnaReadyAt)
}

// ----- apps (s.mu held) -----

func (s *Sim) foreground(app string) {
	s.running[app] = true
	if app != s.st.App {
		s.st.App = app
		s.notify(foregroundApp)
	}
}

// stopApp closes an app: the TV shows its launcher if it was on screen, not what was on before.
func (s *Sim) stopApp(app string) {
	if app == s.st.App {
		s.foreground(homeApp)
	}
	delete(s.running, app)
	if app == youTube {
		s.forgetYouTube()
	}
}
