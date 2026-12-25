//go:build linux || darwin

package lg

import (
	"context"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/netdial"
	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
)

// ----- DIAL: how a phone's cast button starts the YouTube app -----

// dial is a handler for YouTube, the one app DIAL knows, when it answers at all: "standby_dial",
// "dial_garbled" and "dial_errors" are what it does instead, and a request that waited while
// the TV went off is reset. h runs with s.mu held.
func (s *Sim) dial(h func(http.ResponseWriter)) func(http.ResponseWriter, *http.Request, string) {
	return func(w http.ResponseWriter, r *http.Request, app string) {
		if app != "YouTube" {
			simkit.Error(w, http.StatusNotFound)
			return
		}
		io.Copy(io.Discard, r.Body)
		s.mu.Lock()
		defer s.mu.Unlock()
		dial := &s.st.DIAL
		switch {
		case s.st.Power == off, s.st.Power == activeStandby && !dial.Standby:
			s.abort(w)
		case dial.Garbled > 0:
			dial.Garbled--
			if conn, _, end, err := s.tv.Hijack(w); err == nil {
				io.WriteString(conn, "NOT HTTP AT ALL\r\n\r\n")
				end()
			}
		case dial.Errors > 0:
			dial.Errors--
			simkit.Reply(w, http.StatusServiceUnavailable, "text/plain", "Service Unavailable")
		default:
			h(w)
		}
	}
}

// dialApp is the app's state, and its screen id once DIAL launched it.
func (s *Sim) dialApp(w http.ResponseWriter) {
	state, extra := "stopped", ""
	if s.running[youTube] {
		if s.st.DIAL.Screen != "" {
			extra = "<screenId>" + s.st.DIAL.Screen + "</screenId>"
		}
		state, extra = "running", `<link rel="run" href="run"/><additionalData>`+extra+`</additionalData>`
	}
	simkit.Reply(w, 200, "text/xml", `<?xml version="1.0" encoding="UTF-8"?>`+"\n"+
		`<service xmlns="urn:dial-multiscreen-org:schemas:dial" dialVer="1.7">`+
		`<name>YouTube</name><options allowStop="true"/>`+
		`<state>`+state+`</state>`+extra+`</service>`)
}

// dialLaunch starts the app (or brings the started one up) the way a phone does.
func (s *Sim) dialLaunch(w http.ResponseWriter) {
	dial := &s.st.DIAL
	dial.Log = append(dial.Log, "POST")
	if !s.running[youTube] {
		s.fresh = true
	}
	s.foreground(youTube)
	// One DIAL started names its screen; one started over SSAP only when it re-attaches,
	// however many POSTs it gets
	if dial.Screens && dial.Screen == "" && (s.fresh || dial.Reattach) {
		dial.Screen = randomHex(13)
	}
	dial.Started = true
	w.Header().Set("Location", fmt.Sprintf("http://%s:%d/apps/YouTube/run", s.opts.Host, s.endpoints.DIAL))
	w.WriteHeader(http.StatusCreated)
}

// dialStop stops the app, however it was started.
func (s *Sim) dialStop(w http.ResponseWriter) {
	dial := &s.st.DIAL
	dial.Log = append(dial.Log, "DELETE")
	if s.more.dialStopRace {
		s.more.dialStopRace = false
		s.stopApp(youTube)
	}
	switch {
	case dial.StopRefused:
		simkit.Reply(w, http.StatusForbidden, "text/plain", "Forbidden")
	case !s.running[youTube]:
		simkit.Error(w, http.StatusNotFound)
	default:
		s.stopApp(youTube)
		w.WriteHeader(200)
	}
}

// ----- developer.lge.com's Developer Mode session -----

// devMode answers as LG's server does: the hours left, for the token it was told of.
func (s *Sim) devMode(reset bool) func(http.ResponseWriter, *http.Request, string) {
	return func(w http.ResponseWriter, r *http.Request, _ string) {
		s.mu.Lock()
		defer s.mu.Unlock()
		token := r.URL.Query().Get("sessionToken")
		if s.more.devToken == "" || token != s.more.devToken {
			why := "Invalid session token"
			if s.more.devEcho {
				why += fmt.Sprintf(" %s (%s)", token, r.URL.RawQuery)
			}
			simkit.ReplyJSON(w, 200, simkit.Dict("result", "fail", "errorMsg", why))
			return
		}
		left := "512:00:00"
		if reset {
			s.st.DevMode.Resets++
			left = "999:59:59"
		} else {
			s.st.DevMode.Checks++
		}
		simkit.ReplyJSON(w, 200, simkit.Dict("result", "success", "errorMsg", left))
	}
}

// ----- discovery -----

const secondScreen = "urn:lge-com:service:webos-second-screen:1"

func (s *Sim) udn(kind string) string { return "uuid:" + simkit.UUID(kind+s.opts.Host) }

func (s *Sim) description(w http.ResponseWriter, _ *http.Request, _ string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	simkit.Reply(w, 200, "text/xml", fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<root xmlns="urn:schemas-upnp-org:device-1-0"><specVersion><major>1</major><minor>0</minor></specVersion>
<device><deviceType>urn:schemas-upnp-org:device:Basic:1</deviceType>
<friendlyName>%s</friendlyName><manufacturer>LG Electronics</manufacturer>
<modelName>%s</modelName><UDN>%s</UDN>
<serviceList><service><serviceType>%s</serviceType><serviceId>urn:lge-com:serviceId:webos-second-screen-3000-3001</serviceId>
<SCPDURL>/webos-second-screen.xml</SCPDURL><controlURL>/</controlURL><eventSubURL></eventSubURL></service></serviceList>
</device></root>`, simkit.EscapeXML(s.more.name), simkit.EscapeXML(s.more.model), s.udn("lg-"), secondScreen))
}

// ----- DLNA -----

func (s *Sim) dmr(w http.ResponseWriter, _ *http.Request, _ string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.rendererReady() {
		simkit.Error(w, http.StatusNotFound)
		return
	}
	services := ""
	for _, st := range []struct{ urn, name string }{{simkit.AVTransport, "AVTransport"}, {simkit.RenderingControl, "RenderingControl"}} {
		services += fmt.Sprintf("<service><serviceType>%[1]s</serviceType><serviceId>urn:upnp-org:serviceId:%[2]s</serviceId>"+
			"<SCPDURL>/dmr/%[2]s.xml</SCPDURL><controlURL>/dmr/control/%[2]s</controlURL>"+
			"<eventSubURL>/dmr/event/%[2]s</eventSubURL></service>", st.urn, st.name)
	}
	simkit.Reply(w, 200, "text/xml", fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<root xmlns="urn:schemas-upnp-org:device-1-0"><specVersion><major>1</major><minor>0</minor></specVersion>
<device><deviceType>urn:schemas-upnp-org:device:MediaRenderer:1</deviceType>
<friendlyName>%s</friendlyName><manufacturer>LG Electronics</manufacturer>
<modelName>%s</modelName><UDN>%s</UDN><serviceList>%s</serviceList></device></root>`,
		simkit.EscapeXML(s.more.name), simkit.EscapeXML(s.more.model), s.udn("lg-dmr-"), services))
}

func (s *Sim) dmrControl(w http.ResponseWriter, r *http.Request, service string) {
	b, _ := io.ReadAll(r.Body)
	action, body := simkit.SOAPAction(r), string(b)
	s.mu.Lock()
	if !s.rendererReady() || service != "AVTransport" && service != "RenderingControl" {
		s.mu.Unlock()
		simkit.Error(w, http.StatusNotFound)
		return
	}
	s.actions = append(s.actions, action)
	if action == "SetAVTransportURI" && s.noLoads > 0 {
		s.noLoads--
		fault := s.loadFault
		s.mu.Unlock()
		if fault == PlayLost {
			panic(http.ErrAbortHandler)
		}
		simkit.Reply(w, 500, "text/xml", simkit.Fault(701, "Transition not available"))
		return
	}
	status, reply, slow := 0, "", time.Duration(0)
	if service == "AVTransport" {
		slow = s.loading.slow(s.opts.LoadTransition, time.Now())
		from := s.player.State().State
		starts := action == "Play" && from != "PAUSED_PLAYBACK" && from != "PLAYING"
		switch {
		case action == "Seek" && s.seekRefused(from), starts && s.opts.PlayFault == PlayRefused:
			status, reply = 500, simkit.Fault(701, "Transition not available")
		case starts && s.opts.PlayFault == PlayLost:
			s.mu.Unlock()
			panic(http.ErrAbortHandler)
		default:
			status, reply = s.player.Do(action, body)
		}
		s.transition(action, body, from, status, &reply)
		if starts && s.opts.PlayFault == PlayStops {
			time.AfterFunc(time.Second, func() { s.player.Ends(0) })
		}
		if held := s.opts.LoadTransition.Held; held > 0 && starts && status == 200 {
			slow, status, reply = held, 500, simkit.Fault(501, "Action Failed")
		}
	} else {
		status, reply = s.renderingControl(action, body)
	}
	s.mu.Unlock()
	select { // what it says as it's asked, though a TV busy loading takes a while to say it
	case <-time.After(slow):
	case <-s.done:
	}
	if status == 200 {
		w.Header()["EXT"] = []string{""}
	}
	simkit.Reply(w, status, "text/xml", reply)
}

// track is a video the renderer was given.
type track struct{ uri, duration string }

// loading is a load under way, as Options.LoadTransition has it go.
type loading struct {
	at          time.Time // the Play that began it (zero: none)
	stale       bool      // there was a video before, which it still answers for at first
	again       bool      // it has played this one before (Load.Again)
	resumed     time.Time // a Play while paused (Load.Resume; zero: none since)
	now, before track
}

// phase is what it says at now: "stale", "stopped", "unknown", "running"; for a video it has
// played before, "stopped" or "still"; or "" once it plays.
func (l *loading) phase(load Load, now time.Time) string {
	if l.at.IsZero() {
		return ""
	}
	in := now.Sub(l.at)
	if !l.stale && !l.again {
		in += load.Stale
	}
	type phase struct {
		name  string
		lasts time.Duration
	}
	phases := []phase{{"stale", load.Stale}, {"stopped", load.Stopped}, {"unknown", load.Unknown}, {"running", load.Running}}
	if l.again {
		phases = []phase{{"stopped", load.Again}, {"still", load.Still}}
	}
	for _, p := range phases {
		if in < p.lasts {
			return p.name
		}
		in -= p.lasts
	}
	return ""
}

// clock is how long after the Play its clock starts.
func (l *loading) clock(load Load) time.Duration {
	if l.again {
		return load.Again + load.Behind
	}
	d := load.Stopped + load.Unknown
	if l.stale {
		d += load.Stale
	}
	return d
}

// slow is how long a reply to what's asked at now takes: Slow from STOPPED to Settle after
// PLAYING, for a video it hasn't played before.
func (l *loading) slow(load Load, now time.Time) time.Duration {
	if l.at.IsZero() || l.again || now.Before(l.at.Add(l.clock(load)-load.Unknown-load.Stopped)) ||
		!now.Before(l.at.Add(l.clock(load)+load.Running+load.Settle)) {
		return 0
	}
	return load.Slow
}

// named is what a video it was given goes by, for Load.Again: a file's name, from a /file/
// address (/file/<token>/<name>); any other address, a conversion's say, as a whole.
func named(uri string) string {
	u, err := url.Parse(uri)
	if err != nil {
		return uri
	}
	if dir, name, ok := strings.Cut(strings.TrimPrefix(u.Path, "/"), "/"); ok && dir == "file" && strings.Contains(name, "/") {
		return name[strings.LastIndexByte(name, '/')+1:]
	}
	return uri
}

// transition has the renderer answer as Options.LoadTransition says while it loads a video it
// was told to play from its beginning, though it plays. from is the state before the action (s.mu
// held).
func (s *Sim) transition(action, body, from string, status int, reply *string) {
	load := s.opts.LoadTransition
	if !load.on() || status != 200 {
		return
	}
	l := &s.loading
	switch action {
	case "SetAVTransportURI":
		l.at, l.before, l.resumed = time.Time{}, l.now, time.Time{}
		l.now = track{uri: html.UnescapeString(simkit.Arg(body, "CurrentURI"))}
		if m := durationAttr.FindStringSubmatch(html.UnescapeString(simkit.Arg(body, "CurrentURIMetaData"))); m != nil {
			l.now.duration = m[1]
		}
		l.stale = l.before.uri != ""
		return
	case "Play":
		l.resumed = time.Time{}
		if from == "PAUSED_PLAYBACK" && load.Resume > 0 {
			l.resumed = time.Now()
			s.player.GoesOnWhole()
		}
		if from != "PAUSED_PLAYBACK" && from != "PLAYING" {
			name := named(l.now.uri)
			l.at, l.again = time.Now(), load.again() && s.played[name]
			s.played[name] = true
			s.player.StartsLate(l.clock(load))
		}
		return
	case "Stop", "Pause", "Seek":
		l.at, l.resumed = time.Time{}, time.Time{}
		if action == "Seek" && from == "PLAYING" {
			to := time.Duration(s.player.State().Position) * time.Second
			if load.Keyframes > 0 && to%load.Keyframes > 0 {
				s.player.LandsOn(to.Truncate(load.Keyframes), load.SeekBehind)
			} else if load.SeekBehind > 0 {
				s.player.GoesOnLate(load.SeekBehind)
			}
		}
		return
	}
	if action == "GetTransportInfo" && !l.resumed.IsZero() && time.Since(l.resumed) < load.Resume &&
		s.player.State().State == "PLAYING" { // as it resumes, its clock going on
		*reply = strings.Replace(*reply, "<CurrentTransportState>PLAYING</CurrentTransportState>",
			"<CurrentTransportState>TRANSITIONING</CurrentTransportState>", 1)
		return
	}
	phase := l.phase(load, time.Now())
	if phase == "" || s.player.State().State != "PLAYING" {
		return
	}
	said := map[string]string{"stale": "PLAYING", "stopped": "STOPPED", "still": "PLAYING"}[phase]
	if said == "" {
		said = "TRANSITIONING"
	}
	switch action {
	case "GetTransportInfo":
		*reply = strings.Replace(*reply, "<CurrentTransportState>PLAYING</CurrentTransportState>",
			"<CurrentTransportState>"+said+"</CurrentTransportState>", 1)
	case "GetPositionInfo":
		t := l.now
		switch phase {
		case "stale", "stopped":
			t = l.before
		case "unknown":
			t.duration = "0:00:00"
		case "still": // the new video's, at 0:00
		case "running":
			return // as it is: the duration known, the clock running
		}
		if t.duration == "" {
			t.duration = "NOT_IMPLEMENTED"
		}
		*reply = simkit.Response(simkit.AVTransport, action, "<Track>1</Track><TrackDuration>"+t.duration+
			"</TrackDuration><TrackURI>"+simkit.EscapeXML(t.uri)+"</TrackURI><RelTime>0:00:00</RelTime>")
	}
}

var durationAttr = regexp.MustCompile(`duration="([^"]+)"`)

var (
	digits      = regexp.MustCompile(`^[0-9]+$`)
	adjustments = regexp.MustCompile(`^[+-]?[0-9]+$`)
)

func (s *Sim) renderingControl(action, body string) (int, string) {
	out := ""
	arg := func(name string) string { return html.UnescapeString(simkit.Arg(body, name)) }
	bad := func() (int, string) { return 500, simkit.Fault(402, "Invalid Args") }
	switch action {
	case "GetVolume":
		out = fmt.Sprintf("<CurrentVolume>%d</CurrentVolume>", s.st.Volume)
	case "SetVolume":
		to := arg("DesiredVolume")
		if !digits.MatchString(to) {
			return bad()
		}
		n, _ := strconv.Atoi(to) // (the most an int holds, for more than that)
		s.setVolume(n)
	case "SetRelativeVolume":
		adjustment := arg("Adjustment")
		if !adjustments.MatchString(adjustment) {
			return bad()
		}
		by, _ := strconv.Atoi(adjustment)
		s.setVolume(s.st.Volume + max(-100, min(by, 100)))
		out = fmt.Sprintf("<NewVolume>%d</NewVolume>", s.st.Volume)
	case "GetMute":
		out = "<CurrentMute>0</CurrentMute>"
		if s.st.Muted {
			out = "<CurrentMute>1</CurrentMute>"
		}
	case "SetMute":
		to := arg("DesiredMute")
		if !slices.Contains([]string{"0", "1", "true", "false"}, to) {
			return bad()
		}
		s.setMute(to == "1" || to == "true")
	default:
		return 500, simkit.Fault(401, "Invalid Action")
	}
	return 200, simkit.Response(simkit.RenderingControl, action, out)
}

// fetchVideo is what a TV does with a video it's told to play: fetch it (its first bytes here).
func (s *Sim) fetchVideo(ctx context.Context, link string) int {
	wait := 20 * time.Second
	if s.opts.DLNAStreamReads {
		wait = time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", link, nil)
	if err != nil {
		return 0
	}
	if s.opts.Demo != nil && !s.demoMediaAllowed(req.URL) {
		return 0
	}
	if !s.opts.DLNAStreamReads {
		req.Header.Set("Range", "bytes=0-65535")
	}
	// No proxy, whatever the environment says: a TV has none
	// It asks from its own address, as a TV does: only that one is let in
	dial := netdial.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(s.opts.Host)}}
	c := http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: dial.DialContext}}
	if s.opts.Demo != nil {
		c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	resp, err := c.Do(req)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	var count int64
	if s.opts.DLNAStreamReads {
		count, err = io.Copy(io.Discard, resp.Body)
		if err != nil {
			return 0
		}
	} else {
		count, err = io.CopyN(io.Discard, resp.Body, 65536)
		if err != nil && err != io.EOF {
			return 0
		}
	}
	if s.opts.Demo != nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		s.demoBytes.Add(count)
	}
	return resp.StatusCode
}

// demoMediaAllowed rejects every address except explicit numeric loopback HTTP
// endpoints accepted by the owning demo. Never resolve a name for this policy.
func (s *Sim) demoMediaAllowed(u *url.URL) bool {
	if u == nil || u.Scheme != "http" || u.User != nil || u.Fragment != "" || u.Opaque != "" {
		return false
	}
	ip, err := netip.ParseAddr(u.Hostname())
	port, portErr := strconv.Atoi(u.Port())
	if err != nil || !ip.Is4() || !ip.IsLoopback() || portErr != nil || port < 1 || port > 65535 || u.Host != net.JoinHostPort(ip.String(), strconv.Itoa(port)) {
		return false
	}
	return s.opts.Demo != nil && s.opts.Demo.AllowMedia != nil && s.opts.Demo.AllowMedia(u)
}
