//go:build linux || darwin

package lg

import (
	"context"
	"fmt"
	"html"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/netdial"
	"github.com/eyadsibai/beam-tv/core/internal/sim/simkit"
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
	w.Header().Set("Location", fmt.Sprintf("http://%s:%d/apps/YouTube/run", s.opts.Host, dialPort))
	w.WriteHeader(http.StatusCreated)
}

// dialStop stops the app, however it was started.
func (s *Sim) dialStop(w http.ResponseWriter) {
	dial := &s.st.DIAL
	dial.Log = append(dial.Log, "DELETE")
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
	defer s.mu.Unlock()
	if !s.rendererReady() || service != "AVTransport" && service != "RenderingControl" {
		simkit.Error(w, http.StatusNotFound)
		return
	}
	s.actions = append(s.actions, action)
	status, reply := 0, ""
	if service == "AVTransport" {
		from := s.player.State().State
		status, reply = s.player.Do(action, body)
		s.transition(action, from, status, &reply)
	} else {
		status, reply = s.renderingControl(action, body)
	}
	if status == 200 {
		w.Header()["EXT"] = []string{""}
	}
	simkit.Reply(w, status, "text/xml", reply)
}

// transition has the renderer say TRANSITIONING for Options.LoadTransition after a video
// starts from its beginning, though it plays. from is the state before the action (s.mu held).
func (s *Sim) transition(action, from string, status int, reply *string) {
	if s.opts.LoadTransition <= 0 || status != 200 {
		return
	}
	switch {
	case action == "Play" && from != "PAUSED_PLAYBACK" && from != "PLAYING":
		s.loadedUntil = time.Now().Add(s.opts.LoadTransition)
	case action == "SetAVTransportURI" || action == "Stop":
		s.loadedUntil = time.Time{}
	case action == "GetTransportInfo" && time.Now().Before(s.loadedUntil):
		*reply = strings.Replace(*reply, "<CurrentTransportState>PLAYING</CurrentTransportState>",
			"<CurrentTransportState>TRANSITIONING</CurrentTransportState>", 1)
	}
}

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
	if !s.opts.DLNAStreamReads {
		req.Header.Set("Range", "bytes=0-65535")
	}
	// No proxy, whatever the environment says: a TV has none
	c := http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: netdial.Dialer{}.DialContext}}
	resp, err := c.Do(req)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	if s.opts.DLNAStreamReads {
		if _, err := io.Copy(io.Discard, resp.Body); err != nil {
			return 0
		}
	} else if _, err := io.CopyN(io.Discard, resp.Body, 65536); err != nil && err != io.EOF {
		return 0
	}
	return resp.StatusCode
}
