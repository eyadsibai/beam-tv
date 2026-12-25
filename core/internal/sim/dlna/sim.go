//go:build linux || darwin

// Package dlna is a generic MediaRenderer for testing casting and broadcasts.
// It serves the SSDP, description and SOAP interfaces of tests/sim/dlna_sim.py.
// Test-only: nothing shipped uses it.
package dlna

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
)

const (
	defaultName   = "DLNA TV"
	ssdpPort      = 1900
	mediaRenderer = "urn:schemas-upnp-org:device:MediaRenderer:1"
	serverName    = "Linux UPnP/1.0 dlna_sim/1.0"
	avPath        = "/dmr/control/AVTransport"
	rcPath        = "/dmr/control/RenderingControl"
)

// Options chooses a renderer and where it runs. Empty Host selects a loopback
// address with a free SSDP port. AfterSOAP is optional and may be called by
// concurrent requests; it observes the action and raw body after it is handled.
// Name's empty value selects DLNA TV unless NameSet is true.
type Options struct {
	Host      string
	Name      string
	NameSet   bool
	AfterSOAP func(action, body string)
}

// State is what the TV is showing and what the caster has asked it to play.
type State struct {
	Name   string `json:"name"`
	Power  string `json:"power"`
	Volume int    `json:"volume"`
	Muted  bool   `json:"muted"`
	simkit.PlayerState
}

// Sim is a running generic MediaRenderer.
type Sim struct {
	host      string
	port      int
	udn       string
	name      string
	base      string
	afterSOAP func(action, body string)
	player    *simkit.Player
	server    simkit.Server
	udp       net.PacketConn
	ssdpWG    sync.WaitGroup
	close     sync.Once

	mu                              sync.Mutex
	power                           string
	volume                          int
	muted                           bool
	transitionFrom, transitionUntil int
	ignoreStop                      bool
	loading                         string                  // what it says while it plays (SaysLoading)
	names                           func(uri string) string // how it names what's on (Names)
}

// Start binds all of the renderer's ports before returning. SSDP is exclusive
// on the renderer's address, as it was with the old Python fixture; HTTP takes
// a free port. No multicast is joined, and the address must be loopback.
func Start(opts Options) (*Sim, error) {
	if opts.Name == "" && !opts.NameSet {
		opts.Name = defaultName
	}
	if opts.Host != "" {
		if err := simkit.CheckHost(opts.Host, false); err != nil {
			return nil, err
		}
		return start(opts)
	}
	var sim *Sim
	err := simkit.OwnHost(func(host string) (err error) {
		opts.Host = host
		sim, err = start(opts)
		return err
	})
	return sim, err
}

func start(opts Options) (*Sim, error) {
	// Do not share UDP 1900: caster tests allocate several renderers by this
	// port being free on their own loopback addresses.
	udp, err := net.ListenPacket("udp4", net.JoinHostPort(opts.Host, strconv.Itoa(ssdpPort)))
	if err != nil {
		return nil, err
	}
	l, err := simkit.Listen(opts.Host, 0)
	if err != nil {
		udp.Close()
		return nil, err
	}
	port := l.Addr().(*net.TCPAddr).Port
	s := &Sim{host: opts.Host, port: port, name: opts.Name, udn: "uuid:" + simkit.UUID("dlna-sim-"+opts.Host),
		base: "http://" + l.Addr().String(), afterSOAP: opts.AfterSOAP, udp: udp,
		player: simkit.NewPlayer(opts.Host), power: "on", volume: 20}
	s.server.ServeHandler(l, nil, s)
	s.ssdpWG.Add(1)
	go s.ssdp()
	return s, nil
}

func (s *Sim) Host() string     { return s.host }
func (s *Sim) Port() int        { return s.port }
func (s *Sim) ControlPort() int { return s.port }

func (s *Sim) Close() error {
	s.close.Do(func() {
		s.udp.Close()
		s.ssdpWG.Wait()
		s.server.Close()
		s.player.Close()
	})
	return nil
}

func (s *Sim) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return State{Name: s.name, Power: s.power, Volume: s.volume, Muted: s.muted, PlayerState: s.player.State()}
}

// Set changes the renderer as /_sim/set would. Like the previous Renderer,
// unknown control keys and invalid power changes are ignored.
func (s *Sim) Set(changes map[string]any) error {
	o, err := simkit.Changes(changes)
	if err != nil {
		return err
	}
	s.set(o)
	return nil
}

func (s *Sim) set(changes *py.Object) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if power, ok := changes.Get("power").(string); ok && (power == "on" || power == "off") {
		s.power = power
	}
	if changes.Has("refuse") {
		s.player.Refuse(py.Truthy(changes.Get("refuse")))
	}
	if py.Truthy(changes.Get("clear")) {
		s.player.Clear()
	}
}

// ClockStands freezes playback at its base position; it can be restored with
// false. This is the in-process test control used to assert exact resume times.
func (s *Sim) ClockStands(on bool) { s.player.ClockStands(on) }

// ReportTransitionBetween makes GetTransportInfo say TRANSITIONING over a
// range of playback seconds while the underlying player and RelTime run on.
func (s *Sim) ReportTransitionBetween(from, until int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.transitionFrom, s.transitionUntil = from, until
}

// Ends tells the player to stop by itself, without recording a Stop action.
func (s *Sim) Ends(near int) { s.player.Ends(near) }

// GoesOnLate has the clock of the video that's playing go on from where it is d from now.
func (s *Sim) GoesOnLate(d time.Duration) { s.player.GoesOnLate(d) }

// ReportsOnly suppresses the media request while the transport reports playback.
func (s *Sim) ReportsOnly(on bool) { s.player.ReportsOnly(on) }

// IgnoreStop leaves the session playing and refuses the stop.
func (s *Sim) IgnoreStop(on bool) { s.mu.Lock(); s.ignoreStop = on; s.mu.Unlock() }

// SaysLoading has it play what it is given while it says it is still loading: state, such as
// TRANSITIONING or an LG's LG_TRANSITIONING, instead of PLAYING, with its clock at 0:00 all
// along. It fetches the video all the same. An LG fed a 4K60 stream does that (#308). "" ends it.
func (s *Sim) SaysLoading(state string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loading = state
}

// Names has it name what's on another way than it was told: uri is that, "" for nothing. Some TVs may
// give an address back in another form, or none.
func (s *Sim) Names(as func(uri string) string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.names = as
}

var (
	playingState = regexp.MustCompile(`<CurrentTransportState>PLAYING</CurrentTransportState>`)
	relTime      = regexp.MustCompile(`<RelTime>[^<]*</RelTime>`)
	namedURI     = regexp.MustCompile(`<(CurrentURI|TrackURI)>[^<]*</`)
)

// Do applies an AVTransport action as on the TV's own remote. It works like
// the previous renderer's in-process AVTransport.soap.
func (s *Sim) Do(action, body string) (int, string) {
	if action == "Stop" {
		s.mu.Lock()
		ignore := s.ignoreStop
		s.mu.Unlock()
		if ignore {
			return 500, simkit.Fault(501, "no reply")
		}
	}
	status, response := s.player.Do(action, body)
	if action == "GetTransportInfo" {
		s.mu.Lock()
		from, until := s.transitionFrom, s.transitionUntil
		s.mu.Unlock()
		if until > from {
			state := s.player.State()
			if state.State == "PLAYING" && state.Position >= from && state.Position < until {
				response = strings.Replace(response, "<CurrentTransportState>PLAYING</CurrentTransportState>", "<CurrentTransportState>TRANSITIONING</CurrentTransportState>", 1)
			}
		}
	}
	s.mu.Lock()
	loading := s.loading
	names := s.names
	s.mu.Unlock()
	if names != nil && status == 200 && (action == "GetMediaInfo" || action == "GetPositionInfo") {
		uri := simkit.EscapeXML(names(s.player.State().URI))
		response = namedURI.ReplaceAllStringFunc(response, func(was string) string {
			return was[:strings.IndexByte(was, '>')+1] + uri + "</"
		})
	}
	if loading != "" && status == 200 {
		switch action {
		case "GetTransportInfo":
			response = playingState.ReplaceAllLiteralString(response, "<CurrentTransportState>"+simkit.EscapeXML(loading)+"</CurrentTransportState>")
		case "GetPositionInfo":
			response = relTime.ReplaceAllLiteralString(response, "<RelTime>0:00:00</RelTime>")
		}
	}
	if s.afterSOAP != nil {
		s.afterSOAP(action, body)
	}
	return status, response
}

func (s *Sim) on() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.power == "on"
}

var searchTarget = regexp.MustCompile(`(?im)^st:\s*(\S+)`)

func (s *Sim) ssdp() {
	defer s.ssdpWG.Done()
	buf := make([]byte, 4096)
	for {
		n, from, err := s.udp.ReadFrom(buf)
		if err != nil {
			return
		}
		if !s.on() {
			continue
		}
		text := py.DecodeIgnore(buf[:n])
		if !strings.HasPrefix(text, "M-SEARCH") {
			continue
		}
		match := searchTarget.FindStringSubmatch(text)
		if len(match) != 2 {
			continue
		}
		target := match[1]
		switch target {
		case "ssdp:all", "upnp:rootdevice":
			target = simkit.AVTransport
		case simkit.AVTransport, simkit.RenderingControl, mediaRenderer:
		default:
			continue
		}
		s.udp.WriteTo(fmt.Appendf(nil, "HTTP/1.1 200 OK\r\nCACHE-CONTROL: max-age=1800\r\nEXT:\r\n"+
			"LOCATION: %s/dmr.xml\r\nSERVER: %s\r\nST: %s\r\nUSN: %s::%s\r\n\r\n", s.base, serverName, target, s.udn, target), from)
	}
}

func (s *Sim) description() string {
	service := func(typ, name string) string {
		return "<service><serviceType>" + typ + "</serviceType><serviceId>urn:upnp-org:serviceId:" + name + "</serviceId>" +
			"<SCPDURL>/dmr/" + name + ".xml</SCPDURL><controlURL>/dmr/control/" + name + "</controlURL>" +
			"<eventSubURL>/dmr/event/" + name + "</eventSubURL></service>"
	}
	return `<?xml version="1.0" encoding="utf-8"?><root xmlns="urn:schemas-upnp-org:device-1-0">` +
		"<device><deviceType>" + mediaRenderer + "</deviceType><friendlyName>" + simkit.EscapeXML(s.name) + "</friendlyName>" +
		"<UDN>" + s.udn + "</UDN><serviceList>" + service(simkit.AVTransport, "AVTransport") + service(simkit.RenderingControl, "RenderingControl") +
		"</serviceList></device></root>"
}

// volume interprets an unsigned decimal volume and clamps it at 100. Avoid
// integer overflow even when a client sends many decimal digits.
func volume(text string) (int, bool) {
	if text == "" {
		return 0, false
	}
	n := 0
	for _, digit := range text {
		value, ok := decimalValue(digit)
		if !ok {
			return 0, false
		}
		if n < 100 {
			n = min(100, n*10+value)
		}
	}
	return n, true
}

// decimalValue accepts Unicode decimal digits, as Python's int does. The
// Unicode Digit ranges divide into consecutive groups of ten decimal values.
func decimalValue(r rune) (int, bool) {
	if r >= '0' && r <= '9' {
		return int(r - '0'), true
	}
	for _, span := range unicode.Digit.R16 {
		if r >= rune(span.Lo) && r <= rune(span.Hi) && (r-rune(span.Lo))%rune(span.Stride) == 0 {
			return int((r-rune(span.Lo))/rune(span.Stride)) % 10, true
		}
	}
	for _, span := range unicode.Digit.R32 {
		if r >= rune(span.Lo) && r <= rune(span.Hi) && (r-rune(span.Lo))%rune(span.Stride) == 0 {
			return int((r-rune(span.Lo))/rune(span.Stride)) % 10, true
		}
	}
	return 0, false
}

func (s *Sim) renderingControl(action, body string) (int, string) {
	if s.afterSOAP != nil {
		defer s.afterSOAP(action, body)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := ""
	switch action {
	case "GetVolume":
		out = "<CurrentVolume>" + strconv.Itoa(s.volume) + "</CurrentVolume>"
	case "SetVolume":
		if n, ok := volume(simkit.Arg(body, "DesiredVolume")); ok {
			s.volume = n
		} else {
			return 500, simkit.Fault(401, "Invalid Action")
		}
	case "GetMute":
		n := "0"
		if s.muted {
			n = "1"
		}
		out = "<CurrentMute>" + n + "</CurrentMute>"
	case "SetMute":
		switch simkit.Arg(body, "DesiredMute") {
		case "0", "false":
			s.muted = false
		case "1", "true":
			s.muted = true
		default:
			return 500, simkit.Fault(401, "Invalid Action")
		}
	default:
		return 500, simkit.Fault(401, "Invalid Action")
	}
	return 200, simkit.Response(simkit.RenderingControl, action, out)
}

// reply matches http.server's content type and length (no charset is added).
func reply(w http.ResponseWriter, status int, ctype, body string) {
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	io.WriteString(w, body)
}

func (s *Sim) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.RequestURI()
	switch r.Method {
	case http.MethodGet:
		if path == "/_sim/state" {
			reply(w, 200, "application/json", simkit.JSON(s.State()))
			return
		}
		if !s.on() {
			reply(w, 503, "text/xml", "")
			return
		}
		if path == "/dmr.xml" {
			reply(w, 200, "text/xml", s.description())
			return
		}
	case http.MethodPost:
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return // the peer did not send a complete request
		}
		text := py.DecodeReplace(body)
		if path == "/_sim/set" {
			v, err := py.Load([]byte(text))
			o := py.AsObject(v)
			if err != nil || o == nil {
				reply(w, 400, "application/json", simkit.JSON(simkit.Dict("error", "send a JSON object")))
				return
			}
			s.set(o)
			reply(w, 200, "application/json", simkit.JSON(s.State()))
			return
		}
		if !s.on() {
			reply(w, 503, "text/xml", "")
			return
		}
		switch path {
		case avPath:
			status, text := s.Do(simkit.SOAPAction(r), text)
			reply(w, status, "text/xml", text)
			return
		case rcPath:
			status, text := s.renderingControl(simkit.SOAPAction(r), text)
			reply(w, status, "text/xml", text)
			return
		}
	default:
		simkit.Unsupported(w, r.Method, "BaseHTTP/0.6 Python/3.14.0")
		return
	}
	reply(w, 404, "text/xml", "")
}
