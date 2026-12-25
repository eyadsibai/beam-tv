//go:build linux || darwin

package simkit

import (
	"context"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The services of a TV's DLNA MediaRenderer.
const (
	AVTransport       = "urn:schemas-upnp-org:service:AVTransport:1"
	RenderingControl  = "urn:schemas-upnp-org:service:RenderingControl:1"
	ConnectionManager = "urn:schemas-upnp-org:service:ConnectionManager:1"
)

// Envelope is a SOAP reply with body.
func Envelope(body string) string {
	return `<?xml version="1.0" encoding="utf-8"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" ` +
		`s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body>` + body + `</s:Body></s:Envelope>`
}

// Fault is a SOAP reply with a UPnP error.
func Fault(code int, text string) string {
	return Envelope(`<s:Fault><faultcode>s:Client</faultcode><faultstring>UPnPError</faultstring><detail>` +
		`<UPnPError xmlns="urn:schemas-upnp-org:control-1-0"><errorCode>` + strconv.Itoa(code) + `</errorCode>` +
		`<errorDescription>` + text + `</errorDescription></UPnPError></detail></s:Fault>`)
}

// Response is the SOAP reply to service's action, with out in it.
func Response(service, action, out string) string {
	return Envelope(`<u:` + action + `Response xmlns:u="` + service + `">` + out + `</u:` + action + `Response>`)
}

// SOAPAction is the action a request is for: what follows the # in its SOAPAction header.
func SOAPAction(r *http.Request) string {
	a := strings.Trim(r.Header.Get("SOAPAction"), `"`)
	return a[strings.LastIndexByte(a, '#')+1:]
}

// Arg is the argument name of a SOAP request, as written.
func Arg(body, name string) string {
	if m := regexp.MustCompile(`<` + name + `>([^<]*)</` + name + `>`).FindStringSubmatch(body); m != nil {
		return m[1]
	}
	return ""
}

// EscapeXML is xml.sax.saxutils.escape.
func EscapeXML(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// PlayerState is a Player and what was done with it.
type PlayerState struct {
	State       string   `json:"state"`
	URI         string   `json:"uri"`
	Position    int      `json:"position"`
	Actions     []string `json:"actions"`
	ActionTimes [][2]any `json:"action_times"` // the action, and when (Monotonic)
	Fetches     []Fetch  `json:"fetches"`
	Refuse      bool     `json:"refuse"`
}

// Fetch is a video the TV fetched: the HTTP status (0: no answer), the bytes read, when it
// began (Monotonic), and whether it's over.
type Fetch struct {
	Status int     `json:"status"`
	Bytes  int64   `json:"bytes"`
	At     Seconds `json:"at"`
	Done   bool    `json:"done"`
}

// Player is a MediaRenderer's AVTransport, as a TV's DLNA player answers it: SetAVTransportURI,
// Play, Pause, Stop, Seek and the Get*Info actions. Playback follows a clock from Play, which
// stands still while paused. Play fetches the whole video, as a TV does, from the TV's own
// address, and reads an MP4's length from it: that one stops by itself at its end.
type Player struct {
	// Get, set before it's used, fetches a video instead, in a way of the TV's own. It returns
	// the HTTP status (0: no answer).
	Get func(ctx context.Context, link string) int

	host   string
	now    func() time.Time // playback's clock
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu                       sync.Mutex
	refuse                   bool // SetAVTransportURI fails
	reportsOnly              bool // acknowledges playback but never fetches the video
	clockStands              bool // test control: report the base instead of the clock
	transport, uri, duration string
	length                   time.Duration // the video's, from the video itself (0: not known)
	playedAt                 time.Time
	base                     time.Duration // where playback was when its clock last started
	asked                    time.Duration // where it says it is until its clock starts (LandsOn; 0: at base)
	actions                  []string
	times                    []Seconds
	fetches                  []*Fetch
}

// NewPlayer is a player with nothing loaded, on the TV at host.
func NewPlayer(host string) *Player {
	p := &Player{host: host, now: time.Now}
	p.ctx, p.cancel = context.WithCancel(context.Background())
	p.Clear()
	return p
}

// Close ends the fetches under way.
func (p *Player) Close() {
	p.cancel()
	p.wg.Wait()
}

// Closed is whether Close was called.
func (p *Player) Closed() bool { return p.ctx.Err() != nil }

// Clear empties it and its log; a fetch still running is left out of the new one.
func (p *Player) Clear() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.transport, p.uri, p.duration, p.length, p.base = "NO_MEDIA_PRESENT", "", "", 0, 0
	p.actions, p.times, p.fetches = nil, nil, nil
}

// Refuse has it refuse every video, or take them.
func (p *Player) Refuse(on bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.refuse = on
}

// ReportsOnly emulates a renderer whose local player cannot fetch the
// stream, while the transport reports that the video is playing.
func (p *Player) ReportsOnly(yes bool) { p.mu.Lock(); p.reportsOnly = yes; p.mu.Unlock() }

// ClockStands freezes playback's clock at its base position. It also lets
// in-process test callers read a stopped position set by Ends.
func (p *Player) ClockStands(on bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.clockStands = on
}

// Ends simulates the TV stopping near the end of playback without a Stop
// request from the caster. Its position is observable while ClockStands is on.
func (p *Player) Ends(near int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.transport, p.base = "STOPPED", time.Duration(near)*time.Second
}

// StartsLate has the clock of the video that's playing start d from now, at its beginning: as a
// TV that loads it first does.
func (p *Player) StartsLate(d time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.transport == "PLAYING" {
		p.base, p.playedAt = 0, p.now().Add(d)
	}
}

// GoesOnLate has the clock of the video that's playing go on from where it is d from now: as a
// TV that has just been taken there does (LG, #645).
func (p *Player) GoesOnLate(d time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.transport == "PLAYING" {
		p.base, p.playedAt = p.played(), p.now().Add(d)
	}
}

// LandsOn has the video that's playing go on from at, d from now, and say until then that it's where
// it was just taken: as an LG does whose Seek lands on the keyframe before (#781).
func (p *Player) LandsOn(at, d time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.transport == "PLAYING" {
		p.asked, p.base, p.playedAt = p.base, at, p.now().Add(d)
	}
}

// GoesOnWhole has the clock of the video that's playing go on from the start of the second it was
// at when its clock last started: as an LG's does after a resume.
func (p *Player) GoesOnWhole() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.transport == "PLAYING" {
		p.base = p.base.Truncate(time.Second)
	}
}

// State is a copy of its state.
func (p *Player) State() PlayerState {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.over()
	st := PlayerState{State: p.transport, URI: p.uri, Position: p.position(), Actions: append([]string{}, p.actions...),
		ActionTimes: [][2]any{}, Fetches: []Fetch{}, Refuse: p.refuse}
	for i, a := range p.actions {
		st.ActionTimes = append(st.ActionTimes, [2]any{a, p.times[i]})
	}
	for _, f := range p.fetches {
		st.Fetches = append(st.Fetches, *f)
	}
	return st
}

// position is where playback is, in whole seconds as a TV says it (p.mu held).
func (p *Player) position() int {
	if p.asked > 0 && p.transport == "PLAYING" && p.now().Before(p.playedAt) {
		return int(p.asked / time.Second)
	}
	return int(p.played() / time.Second)
}

// played is where playback is, up to the duration if the metadata gave one (p.mu held).
func (p *Player) played() time.Duration {
	at := p.base
	if !p.clockStands {
		if p.transport != "PLAYING" && p.transport != "PAUSED_PLAYBACK" {
			return 0
		}
		if played := p.now().Sub(p.playedAt); p.transport == "PLAYING" && played > 0 { // (it may start late)
			at += played
		}
	}
	if total := p.total(); total > 0 {
		at = min(at, total)
	}
	return at
}

// total is the video's length, from the video or else the metadata; 0 when neither says (p.mu held).
func (p *Player) total() time.Duration {
	if p.length > 0 {
		return p.length
	}
	s, _ := hmsSeconds(p.duration)
	return time.Duration(s) * time.Second
}

// over stops a video that has come to the end that's in it (p.mu held). A length that only the metadata
// gives holds the clock, as in the recorded conversations.
func (p *Player) over() {
	if p.length > 0 && p.transport == "PLAYING" && !p.clockStands && p.played() >= p.length {
		p.transport, p.base = "STOPPED", 0
	}
}

var hms = regexp.MustCompile(`^(\d+):(\d\d):(\d\d)(?:\.\d+)?$`)

// hmsSeconds is the seconds in "1:02:03" or "0:00:05.000"; false for anything else.
func hmsSeconds(s string) (int, bool) {
	m := hms.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0, false
	}
	h, err := strconv.Atoi(m[1])
	min, _ := strconv.Atoi(m[2])
	sec, _ := strconv.Atoi(m[3])
	return h*3600 + min*60 + sec, err == nil
}

var playerActions = []string{"SetAVTransportURI", "Play", "Pause", "Stop", "Seek", "GetTransportInfo", "GetPositionInfo",
	"GetMediaInfo"}

var durationAttr = regexp.MustCompile(`duration="([^"]+)"`)

// Do is the HTTP status and SOAP reply for one action, body being the request's.
func (p *Player) Do(action, body string) (int, string) {
	arg := func(name string) string { return html.UnescapeString(Arg(body, name)) }
	p.mu.Lock()
	defer p.mu.Unlock()
	p.over()
	p.actions, p.times = append(p.actions, action), append(p.times, Seconds(Monotonic()))
	if !slices.Contains(playerActions, action) {
		return 500, Fault(401, "Invalid Action")
	}
	if !strings.HasPrefix(action, "Get") {
		p.asked = 0
	}
	out := ""
	switch action {
	case "SetAVTransportURI":
		if p.refuse {
			return 500, Fault(714, "Illegal MIME-type")
		}
		p.uri, p.transport, p.base, p.duration, p.length = arg("CurrentURI"), "STOPPED", 0, "", 0
		if m := durationAttr.FindStringSubmatch(arg("CurrentURIMetaData")); m != nil {
			p.duration = m[1]
		}
	case "Play":
		if p.uri == "" {
			return 500, Fault(701, "Transition not available")
		}
		if p.transport != "PAUSED_PLAYBACK" { // from the start; a resume goes on from where it paused
			p.base = 0
			if !p.reportsOnly {
				f := &Fetch{At: Seconds(Monotonic())}
				p.fetches = append(p.fetches, f)
				p.wg.Add(1)
				go p.fetch(p.uri, f)
			}
		}
		if p.transport != "PLAYING" {
			p.playedAt = p.now()
		}
		p.transport = "PLAYING"
	case "Pause":
		if p.transport == "PLAYING" {
			p.base, p.transport = p.played(), "PAUSED_PLAYBACK"
		}
	case "Stop":
		p.transport, p.base = "STOPPED", 0
		if p.uri == "" {
			p.transport = "NO_MEDIA_PRESENT"
		}
	case "Seek":
		target, ok := hmsSeconds(arg("Target"))
		if arg("Unit") != "REL_TIME" {
			return 500, Fault(710, "Seek mode not supported")
		}
		if !ok || p.transport != "PLAYING" && p.transport != "PAUSED_PLAYBACK" {
			return 500, Fault(711, "Illegal seek target")
		}
		p.base, p.playedAt = time.Duration(target)*time.Second, p.now() // (position stops at the end)
	case "GetTransportInfo":
		out = "<CurrentTransportState>" + p.transport + "</CurrentTransportState>" +
			"<CurrentTransportStatus>OK</CurrentTransportStatus><CurrentSpeed>1</CurrentSpeed>"
	case "GetPositionInfo":
		duration, at := p.duration, p.position()
		if duration == "" {
			duration = "NOT_IMPLEMENTED"
		}
		out = fmt.Sprintf("<Track>1</Track><TrackDuration>%s</TrackDuration><TrackURI>%s</TrackURI><RelTime>%d:%02d:%02d</RelTime>",
			duration, EscapeXML(p.uri), at/3600, at/60%60, at%60)
	case "GetMediaInfo":
		tracks := 0
		if p.uri != "" {
			tracks = 1
		}
		out = fmt.Sprintf("<NrTracks>%d</NrTracks><CurrentURI>%s</CurrentURI>", tracks, EscapeXML(p.uri))
	}
	return 200, Response(AVTransport, action, out)
}

// fetch reads a whole video, over plain HTTP whatever its link says, and notes it in f.
func (p *Player) fetch(link string, f *Fetch) {
	defer p.wg.Done()
	defer func() {
		p.mu.Lock()
		f.Done = true
		p.mu.Unlock()
	}()
	if p.Get != nil {
		status := p.Get(p.ctx, link)
		p.mu.Lock()
		f.Status = status
		p.mu.Unlock()
		return
	}
	u, err := url.Parse(link)
	if err != nil || u.Hostname() == "" {
		return
	}
	port := u.Port()
	if port == "" {
		port = "80"
	}
	d := net.Dialer{Timeout: fetchStall, LocalAddr: &net.TCPAddr{IP: net.ParseIP(p.host)}}
	conn, err := d.DialContext(p.ctx, "tcp4", net.JoinHostPort(u.Hostname(), port))
	if err != nil {
		return
	}
	defer context.AfterFunc(p.ctx, func() { conn.Close() })()
	defer conn.Close()
	u.Scheme = "http"
	req := &http.Request{Method: "GET", URL: u, Host: u.Host, Header: http.Header{"Range": {"bytes=0-"}}}
	tr := &http.Transport{DisableKeepAlives: true, DisableCompression: true, Proxy: nil,
		DialContext: func(context.Context, string, string) (net.Conn, error) { return stallConn{conn}, nil }}
	resp, err := tr.RoundTrip(req) // RoundTrip: a TV's own player decides what to do with a redirect
	if err != nil {
		return
	}
	defer resp.Body.Close()
	p.mu.Lock()
	f.Status = resp.StatusCode
	p.mu.Unlock()
	body := counted{resp.Body, func(n int) {
		p.mu.Lock()
		defer p.mu.Unlock()
		f.Bytes += int64(n)
	}}
	length := mp4Length(body)
	p.mu.Lock()
	if p.uri == link && length > 0 {
		p.length = length
		if s := int(length / time.Second); p.duration == "" {
			p.duration = fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
		}
	}
	p.mu.Unlock()
	io.Copy(io.Discard, body)
}

// counted tells how much is read of it.
type counted struct {
	io.Reader
	add func(n int)
}

func (c counted) Read(b []byte) (int, error) {
	n, err := c.Reader.Read(b)
	c.add(n)
	return n, err
}

// fetchStall is how long a fetch waits for anything more to come.
const fetchStall = 30 * time.Second

type stallConn struct{ net.Conn }

func (c stallConn) Read(b []byte) (int, error) {
	c.SetReadDeadline(time.Now().Add(fetchStall))
	return c.Conn.Read(b)
}
