//go:build linux || darwin

package lg

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"math"
	"math/big"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
)

// The URIs whose subscribers hear of changes.
const (
	getVolume      = "ssap://audio/getVolume"
	getStatus      = "ssap://audio/getStatus"
	getSoundOutput = "ssap://com.webos.service.apiadapter/audio/getSoundOutput"
	powerState     = "ssap://com.webos.service.tvpower/power/getPowerState"
	foregroundApp  = "ssap://com.webos.applicationManager/getForegroundAppInfo"
	remoteKeyboard = "ssap://com.webos.service.ime/registerRemoteKeyboard"
)

type app struct{ id, title string }

// launchPoints are the apps the user sees in the launcher (a few real webOS app ids).
var launchPoints = []app{
	{youTube, "YouTube"}, {"netflix", "Netflix"}, {"amazon", "Prime Video"}, {"cdp-30", "Plex"}, {browser, "Web Browser"},
}

// systemApps are those a real TV launches and lists in listApps but leaves out of its launch
// points: Home, Live TV, the inputs and the built-in media player.
var systemApps = []app{
	{homeApp, "Home"}, {liveTV, "Live TV"}, {"com.webos.app.hdmi1", "HDMI 1"}, {"com.webos.app.hdmi2", "HDMI 2"},
	{"com.webos.app.hdmi3", "HDMI 3"}, {"com.webos.app.hdmi4", "HDMI 4"}, {"com.webos.app.mediadiscovery", "Media Player"},
}

// services are what ssap://api/getServiceList names on a real TV, each at version 1.
var services = []string{"api", "audio", "config", "externalpq", "media.controls", "media.viewer", "pairing", "settings",
	"system", "system.launcher", "system.notifications", "timer", "tv", "user", "webapp"}

var inputs = []struct {
	id, label string
	Input
	cec int // CEC devices on it
}{
	{"HDMI_1", "Game Console", Input{false, true}, 1}, {"HDMI_2", "PC", Input{true, true}, 0},
	{"HDMI_3", "HDMI 3", Input{false, false}, 0}, {"HDMI_4", "HDMI 4", Input{false, false}, 0},
}

// inputApp is the app that shows an input.
func inputApp(id string) string {
	return "com.webos.app." + strings.ReplaceAll(strings.ToLower(id), "_", "")
}

func (s *Sim) launchPoints() []app {
	points := launchPoints
	if s.opts.Moonlight {
		points = append(slices.Clip(points), app{"com.limelight.webos", "Moonlight"})
	}
	if s.opts.HomeDashboard {
		points = append(slices.Clip(points), app{"com.webos.app.homeconnect", "Home Dashboard"})
	}
	if s.opts.DottedAppName {
		points = append(slices.Clip(points), app{"com.example.watcha.tv.extra", "Another app"}, app{"com.example.watcha", "Watcha.TV Films"})
	}
	return points
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func sessionID() string {
	b := make([]byte, 12)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// response is a good answer to message id: payload's keys and values follow returnValue.
func response(id any, kv ...any) *py.Object {
	return simkit.Dict("type", "response", "id", id, "payload", simkit.Dict(append([]any{"returnValue", true}, kv...)...))
}

func failure(id any, text string) *py.Object {
	return simkit.Dict("type", "error", "id", id, "error", text, "payload", py.NewObject())
}

// socket is a WebSocket the TV serves while it's on, with messages up to max (see
// simkit.Server.Accept). client is what a new connection does with each: false drops it.
func (s *Sim) socket(max int, client func() func(ws *simkit.WS, msg string) bool) func(http.ResponseWriter, *http.Request, string) {
	return func(w http.ResponseWriter, r *http.Request, _ string) {
		s.mu.Lock()
		power, stall, goneOff := s.st.Power, s.st.StallHandshakes > 0, s.turnedOn
		if power != off && stall {
			s.st.StallHandshakes--
			s.st.Stalled++
		}
		s.mu.Unlock()
		if power == off {
			simkit.Error(w, http.StatusServiceUnavailable)
			return
		}
		if stall { // until the client gives up, or a minute passes
			conn, buffered, end, err := s.tv.Hijack(w)
			if err != nil {
				return
			}
			defer end()
			conn.SetReadDeadline(time.Now().Add(time.Minute))
			over := make(chan struct{})
			go func() {
				defer close(over)
				io.Copy(io.Discard, buffered)
			}()
			select {
			case <-over:
			case <-goneOff.Done():
			}
			return
		}
		ws := s.tv.Accept(w, r, max)
		if ws == nil {
			return
		}
		defer ws.Finish()
		s.mu.Lock()
		if s.st.Power == off { // it went off meanwhile
			s.mu.Unlock()
			return
		}
		s.sockets[ws] = r.URL.Path
		s.mu.Unlock()
		defer func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			delete(s.sockets, ws)
			s.subs = slices.DeleteFunc(s.subs, func(sub subscription) bool { return sub.ws == ws })
		}()
		for on := client(); ; {
			msg, err := ws.Recv()
			if err != nil {
				return
			}
			if !on(ws, msg) {
				ws.Drop()
				return
			}
		}
	}
}

// ----- SSAP -----

// ssap is one client's SSAP connection. A message the Python simulator broke on, one that isn't
// an object or has a value of the wrong type in it, drops the connection, as it did.
func (s *Sim) ssap() func(ws *simkit.WS, msg string) bool {
	registered := false
	return func(ws *simkit.WS, msg string) bool {
		v, err := py.Load([]byte(msg))
		if err != nil {
			ws.SendJSON(failure("", "500 invalid json"))
			return true
		}
		req := py.AsObject(v)
		if req == nil {
			return false
		}
		payload := py.AsObject(req.Get("payload"))
		payloadOK := payload != nil || !py.Truthy(req.Get("payload"))
		var id any = ""
		if req.Has("id") {
			id = req.Get("id")
		}
		uri, uriOK := req.Get("uri").(string)
		uriOK = uriOK || !req.Has("uri")
		kind := req.Get("type")
		if kind == "register" {
			registered, payloadOK = s.register(ws, id, payload, payloadOK)
			return payloadOK
		}
		if !registered {
			ws.SendJSON(failure(id, "401 insufficient permissions (not registered)"))
			return true
		}
		if kind == "request" && uri == foregroundApp {
			s.mu.Lock()
			delay := s.more.foregroundDelay
			s.mu.Unlock()
			if !s.wait(delay) { // a slow answer, with what's on screen by then
				return true
			}
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		switch kind {
		case "subscribe":
			if !uriOK {
				return false
			}
			now := s.says(uri)
			if now == nil {
				ws.SendJSON(failure(id, "404 no such service or method"))
				return true
			}
			s.subs = append(s.subs, subscription{ws, id, uri})
			ws.SendJSON(subscribed(id, now))
		case "unsubscribe":
			s.subs = slices.DeleteFunc(s.subs, func(sub subscription) bool {
				return sub.ws == ws && py.Dumps(sub.id, true) == py.Dumps(id, true)
			})
		case "request":
			return uriOK && s.request(ws, id, uri, payload, payloadOK)
		default:
			ws.SendJSON(failure(id, "500 unknown message type "+py.Str(kind)))
		}
		return true
	}
}

// register says whether the client is in: at once with a key the TV gave out, or once the
// person at the TV has said so. ok is false for a payload, or a key, that's no kind of one.
func (s *Sim) register(ws *simkit.WS, id any, payload *py.Object, isObject bool) (in, ok bool) {
	said := payload.Get("client-key")
	key, _ := said.(string)
	s.mu.Lock()
	s.st.Registrations++
	if !isObject || unhashable(said) && py.Truthy(said) {
		s.mu.Unlock()
		return false, false
	}
	// Pairing is automatic for an isolated demo. Telling the visitor to
	// accept a prompt would send them looking for a physical screen.
	if s.opts.Demo != nil && s.opts.Demo.AutoPair && !s.keys[key] {
		key = randomHex(16)
		s.keys[key] = true
	}
	if s.keys[key] && !py.Truthy(payload.Get("forcePairing")) {
		s.mu.Unlock()
		ws.SendJSON(simkit.Dict("type", "registered", "id", id, "payload", simkit.Dict("client-key", key)))
		return true, true
	}
	// A new client: the TV asks on screen, and says so first
	s.st.Prompts++
	s.mu.Unlock()
	ws.SendJSON(response(id, "pairingType", "PROMPT"))
	select {
	case <-time.After(s.opts.PromptTime):
	case <-s.done:
		return false, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, connected := s.sockets[ws]; !connected { // the TV went off meanwhile, and the prompt with it
		return false, false
	}
	if s.st.Pairing == "timeout" { // the prompt stays, and nothing's said
		return false, true
	}
	if s.st.Pairing != "accept" {
		ws.SendJSON(failure(id, "403 User denied access"))
		return false, true
	}
	key = randomHex(16)
	s.keys[key] = true
	ws.SendJSON(simkit.Dict("type", "registered", "id", id, "payload", simkit.Dict("client-key", key)))
	return true, true
}

// unhashable is a value Python can't look for in a set.
func unhashable(v any) bool {
	_, isList := v.([]any)
	return isList || py.AsObject(v) != nil
}

// whole is int(v).
func whole(v any) (int, bool) {
	var n *big.Int
	switch v := v.(type) {
	case bool:
		if v {
			return 1, true
		}
		return 0, true
	case py.Number:
		if v.IsFloat() {
			f := v.Float()
			return int(max(-1e15, min(f, 1e15))), !math.IsInf(f, 0)
		}
		n, _ = new(big.Int).SetString(string(v), 10)
	case string:
		n, _ = py.Int(v)
	}
	if n == nil {
		return 0, false
	}
	if !n.IsInt64() { // more than any volume or text
		return n.Sign() * 1e15, true
	}
	return int(max(-1e15, min(n.Int64(), 1e15))), true
}

// takesPayload are the requests that look at theirs.
var takesPayload = []string{"ssap://audio/setVolume", "ssap://audio/setMute", "ssap://system.launcher/launch",
	"ssap://system.launcher/close", "ssap://system.launcher/open", "ssap://tv/switchInput",
	"ssap://system.notifications/createToast", "ssap://system.notifications/createAlert",
	"ssap://system.notifications/closeAlert", "ssap://com.webos.service.ime/insertText",
	"ssap://com.webos.service.ime/deleteCharacters"}

// request answers one, or returns false to drop the connection (s.mu held).
func (s *Sim) request(ws *simkit.WS, id any, uri string, p *py.Object, isObject bool) bool {
	ok := func(kv ...any) bool {
		ws.SendJSON(response(id, kv...))
		return true
	}
	refuse := func(code int, text string) bool {
		ws.SendJSON(simkit.Dict("type", "response", "id", id,
			"payload", simkit.Dict("returnValue", false, "errorCode", code, "errorText", text)))
		return true
	}
	fail := func(text string) bool {
		ws.SendJSON(failure(id, text))
		return true
	}
	if slices.Contains(s.st.Unanswered, uri) {
		s.lastUnanswered = uri
		return true
	}
	if s.more.errors.Has(uri) {
		return fail(s.more.errors.Get(uri).(string))
	}
	if time.Now().Before(s.audioReadyAt) {
		switch uri {
		case "ssap://audio/setVolume", "ssap://audio/volumeUp", "ssap://audio/volumeDown":
			return fail("19 Invalid setVolume Parameters requested")
		case "ssap://audio/setMute":
			return fail("19 Invalid muteVolume Parameters requested")
		}
	}
	if !isObject && slices.Contains(takesPayload, uri) {
		return false
	}
	switch uri {
	case getVolume, getStatus, getSoundOutput, powerState:
		return ok(s.says(uri)...)
	case foregroundApp:
		ok(s.says(uri)...)
		if seen := s.more.leaveOnceSeen; seen[0] != "" && seen[0] == s.st.App { // the viewer switches
			s.more.leaveOnceSeen = [2]string{}
			s.foreground(seen[1])
		}
		return true
	case "ssap://audio/setVolume":
		volume := s.st.Volume
		if p.Has("volume") {
			var isNumber bool
			if volume, isNumber = whole(p.Get("volume")); !isNumber {
				return false
			}
		}
		s.setVolume(volume)
		return ok()
	case "ssap://audio/volumeUp":
		s.setVolume(s.st.Volume + 1)
		return ok()
	case "ssap://audio/volumeDown":
		s.setVolume(s.st.Volume - 1)
		return ok()
	case "ssap://audio/setMute":
		mute := py.Truthy(p.Get("mute"))
		delay := s.st.MuteDelay.Off
		if mute {
			delay = s.st.MuteDelay.On
		}
		due := time.Now().Add(delay.Duration())
		if delay == 0 {
			s.setMute(mute)
			s.muteDue = due
			return ok()
		}
		ok() // now; it's applied later, and maybe after a later request
		sent := s.muting
		time.AfterFunc(delay.Duration(), func() {
			s.mu.Lock()
			if sent == s.muting && !due.Before(s.muteDue) {
				s.setMute(mute)
				s.muteDue = due
			}
			landed := s.muteLanded
			s.mu.Unlock()
			if landed != nil {
				landed()
			}
		})
		return true
	case "ssap://com.webos.service.tvpower/power/turnOffScreen":
		s.setPower(screenOff)
		return ok()
	case "ssap://com.webos.service.tvpower/power/turnOnScreen":
		s.setPower(active)
		return ok()
	case "ssap://system/turnOff":
		ok()
		s.turnOff()
		return true
	case "ssap://com.webos.applicationManager/listLaunchPoints":
		list := []any{}
		for n, a := range s.launchPoints() {
			list = append(list, s.launchPoint(n, a))
		}
		return ok("subscribed", false, "caseDetail", simkit.Dict("change", []any{}), "launchPoints", list)
	case "ssap://com.webos.applicationManager/listApps":
		list := []any{}
		for _, a := range append(slices.Clip(s.launchPoints()), systemApps...) {
			system, vendor := a.id == browser || slices.Contains(systemApps, a), "Example"
			if system {
				vendor = "LGE"
			}
			list = append(list, simkit.Dict("id", a.id, "title", a.title, "version", "1.0.0", "vendor", vendor, "type", "web",
				"systemApp", system, "visible", !system || a.id == browser, "removable", !system))
		}
		return ok("subscribed", false, "apps", list)
	case "ssap://system.launcher/launch":
		var asked any = ""
		if p.Has("id") {
			asked = p.Get("id")
		}
		if unhashable(asked) {
			return false
		}
		app, _ := asked.(string)
		if !s.has(app) {
			return refuse(-101, `"`+py.Str(asked)+`" was not found OR Unsupported Application Type`)
		}
		s.launch(app, p.Get("params"))
		if id, _ := p.Get("contentId").(string); id != "" {
			s.st.Launches[len(s.st.Launches)-1].ContentID = id
		}
		return ok("id", app, "sessionId", sessionID())
	case "ssap://system.launcher/close":
		if unhashable(p.Get("id")) {
			return false
		}
		app, _ := p.Get("id").(string)
		if app == youTube && s.running[youTube] && s.st.DIAL.Started {
			// A real TV refuses to close over SSAP what DIAL launched (#147)
			return fail("403 access denied")
		}
		s.stopApp(app)
		return ok()
	case "ssap://system.launcher/open":
		s.note(browser, simkit.Dict("target", p.Get("target")))
		s.foreground(browser)
		return ok("id", browser, "sessionId", sessionID())
	case "ssap://tv/executeOneShot":
		s.st.Shots++
		path := "/resources/" + randomHex(20) + "/capture.jpg"
		// A later screenshot setting doesn't change this one; the last ten are there to fetch
		s.captures = append(s.captures, capture{path, s.more.screen})
		s.captures = s.captures[max(0, len(s.captures)-10):]
		return ok("imageUri", s.url(path))
	case "ssap://system/getSystemInfo":
		return ok("features", simkit.Dict("dvr", false), "receiverType", "dvb", "modelName", s.more.model,
			"serialNumber", "SIM000000000", "programMode", false)
	case "ssap://api/getServiceList":
		list := []any{}
		for _, name := range services {
			list = append(list, simkit.Dict("name", name, "version", 1))
		}
		return ok("services", list)
	case "ssap://com.webos.service.update/getCurrentSWInformation":
		// Firmware now refuses this to third-party clients, READ_UPDATE_INFO or not
		return fail("401 insufficient permissions")
	case "ssap://tv/getExternalInputList":
		list := []any{}
		for n := range inputs {
			list = append(list, s.inputDevice(n))
		}
		return ok("devices", list)
	case "ssap://tv/switchInput":
		asked := p.Get("inputId")
		if unhashable(asked) {
			return false
		}
		for _, in := range inputs {
			if asked == in.id {
				s.foreground(inputApp(in.id))
				return ok()
			}
		}
		return refuse(-1, "Invalid inputId")
	case "ssap://system.notifications/createToast":
		text, isText := p.Get("message").(string)
		if !isText && p.Has("message") {
			return false
		}
		s.st.Toasts = append(s.st.Toasts, text)
		return ok("toastId", fmt.Sprintf("com.webos.service.apiadapter-%d", len(s.st.Toasts)))
	case "ssap://system.notifications/createAlert":
		alert, valid := alertPayload(p)
		if !valid {
			return refuse(-1, "Invalid alert payload")
		}
		s.alertSerial++
		alert.ID = fmt.Sprintf("com.webos.service.apiadapter-%d", s.alertSerial)
		s.st.Alerts = append(s.st.Alerts, alert)
		return ok("alertId", alert.ID)
	case "ssap://system.notifications/closeAlert":
		alertID, isText := p.Get("alertId").(string)
		if !isText || len(p.Keys) != 1 {
			return refuse(-1, "Invalid alert identifier")
		}
		at := slices.IndexFunc(s.st.Alerts, func(alert Alert) bool { return alert.ID == alertID })
		if at < 0 {
			if s.dismissedAlerts[alertID] {
				return ok() // as the real LG (webOS 6, 2026-12-23)
			}
			return refuse(-1, "Unknown alert")
		}
		s.st.Alerts = slices.Delete(s.st.Alerts, at, at+1)
		return ok()
	case "ssap://com.webos.service.ime/insertText":
		text, isText := p.Get("text").(string)
		if !isText && p.Has("text") {
			return false
		}
		if !py.Truthy(p.Get("replace")) {
			text = s.st.Text + text
		}
		s.st.Text = text
		return ok()
	case "ssap://com.webos.service.ime/deleteCharacters":
		n := 1
		if p.Has("count") {
			var isNumber bool
			if n, isNumber = whole(p.Get("count")); !isNumber {
				return false
			}
		}
		text := []rune(s.st.Text)
		s.st.Text = string(text[:max(0, min(len(text), len(text)-n))])
		return ok()
	case "ssap://com.webos.service.ime/sendEnterKey":
		s.st.Keys = append(s.st.Keys, "ENTER")
		return ok()
	case "ssap://com.webos.service.networkinput/getPointerInputSocket":
		if s.opts.Demo != nil {
			return ok("socketPath", fmt.Sprintf("wss://%s:%d%s", s.opts.Host, s.endpoints.TLS, s.pointer))
		}
		return ok("socketPath", "ws"+strings.TrimPrefix(s.url(s.pointer), "http"))
	}
	if strings.HasPrefix(uri, "ssap://media.controls/") {
		s.st.Media = append(s.st.Media, uri[strings.LastIndexByte(uri, '/')+1:])
		return ok()
	}
	return fail("404 no such service or method")
}

// url is a path on port 3000.
func (s *Sim) url(path string) string {
	return fmt.Sprintf("http://%s:%d%s", s.opts.Host, s.endpoints.SSAP, path)
}

func (s *Sim) has(id string) bool {
	named := func(a app) bool { return a.id == id }
	return slices.ContainsFunc(s.launchPoints(), named) || slices.ContainsFunc(systemApps, named)
}

// note is a launch in the state.
func (s *Sim) note(app string, params any) {
	l := Launch{ID: app, said: params}
	if o := py.AsObject(params); o != nil {
		l.Params = plain(o).(map[string]any)
	}
	s.st.Launches = append(s.st.Launches, l)
}

// plain is v as encoding/json would have read it.
func plain(v any) any {
	switch v := v.(type) {
	case *py.Object:
		m := map[string]any{}
		for _, k := range v.Keys {
			m[k] = plain(v.Get(k))
		}
		return m
	case []any:
		l := []any{}
		for _, x := range v {
			l = append(l, plain(x))
		}
		return l
	case py.Number:
		return v.Float()
	}
	return v
}

func (s *Sim) launch(app string, params any) {
	s.note(app, params)
	if app == youTube && s.running[youTube] {
		s.relaunchYouTube(params)
	}
	if delay := s.st.LaunchDelay; delay > 0 && !s.running[app] { // a slow start: on screen later
		time.AfterFunc(delay.Duration(), func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.foreground(app)
		})
		return
	}
	s.foreground(app)
}

// relaunchYouTube is the YouTube app, already started, launched again: a leanback search link as
// its contentTarget opens that search's results, as the real app does. A launch that starts the
// app is taken as only starting it: the real one's isn't known to do more.
func (s *Sim) relaunchYouTube(params any) {
	target, ok := py.AsObject(params).Get("contentTarget").(string)
	u, err := py.SplitURL(target)
	if !ok || err != nil || u.Scheme != "https" || u.Netloc != "www.youtube.com" || u.Path != "/tv" {
		return
	}
	query := map[string][]string{}
	for _, kv := range strings.Split(u.Query, "&") {
		k, v, _ := strings.Cut(strings.ReplaceAll(kv, "+", " "), "=")
		if v != "" {
			query[py.Unquote(k)] = append(query[py.Unquote(k)], py.Unquote(v))
		}
	}
	if slices.Equal(query["launch"], []string{"search"}) {
		s.st.YouTubeSearch, s.searched = append(query["q"], "")[0], true
	}
}

// launchPoint is one listLaunchPoints entry, with the fields real firmware sends (generic values).
func (s *Sim) launchPoint(n int, a app) *py.Object {
	res, system := s.url("/resources/apps/"+a.id), strings.HasPrefix(a.id, "com.webos.")
	return simkit.Dict("id", a.id, "title", a.title, "launchPointId", a.id+"_default", "removable", !system,
		"systemApp", system, "relaunch", false, "unmovable", false, "lptype", "default", "params", py.NewObject(),
		"icon", res+"/icon.png", "largeIcon", res+"/largeIcon.png",
		"mediumLargeIcon", res+"/mediumLargeIcon.png", "extraLargeIcon", res+"/extraLargeIcon.png",
		"bgImage", res+"/bg.png", "bgImages", []any{}, "bgColor", "#202020", "iconColor", "#202020",
		"miniicon", res+"/miniicon.png", "favicon", "", "imageForRecents", "", "userData", "",
		"appDescription", "", "tileSize", "normal", "installTime", 1700000000+n*86400)
}

// inputDevice is one getExternalInputList device, with the fields real firmware sends.
func (s *Sim) inputDevice(n int) *py.Object {
	in := inputs[n]
	now := s.st.Inputs[in.id]
	subs := []any{}
	for k := 0; now.HDMIPlugIn && k < in.cec; k++ {
		subs = append(subs, simkit.Dict("id", fmt.Sprintf("CEC_%s_%d", in.id, k), "serviceType", "cec", "connectedInput", in.id,
			"brandName", "", "labelName", "Playback device", "detectedMethod", "cec", "isMainSTB", false,
			"priorityOverCEC", false, "hasPowerKey", true))
	}
	return simkit.Dict("id", in.id, "label", in.label, "port", n+1, "connected", now.Connected, "appId", inputApp(in.id),
		"icon", s.url("/resources/"+strings.ToLower(in.id)+".png"), "modified", in.label != fmt.Sprintf("HDMI %d", n+1),
		"favorite", false, "forceIcon", false, "lastUniqueId", -1, "hdmiPlugIn", now.HDMIPlugIn,
		"subCount", len(subs), "subList", subs)
}

// capture is the image an executeOneShot imageUri points at.
func (s *Sim) capture(w http.ResponseWriter, r *http.Request, _ string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := slices.IndexFunc(s.captures, func(c capture) bool { return c.path == r.URL.Path })
	if s.st.Power == off || n < 0 {
		simkit.Error(w, http.StatusNotFound)
		return
	}
	s.st.Fetches++
	image := s.captures[n].image
	w.Header().Set("Content-Type", imageType(image))
	w.Header().Set("Content-Length", fmt.Sprint(len(image)))
	io.WriteString(w, image)
}

// ----- what subscribers hear (s.mu held) -----

// says is what the TV answers a subscription to uri, as keys and values; nil when there's no
// such thing to subscribe to.
func (s *Sim) says(uri string) []any {
	volume := []any{"callerId", "secondscreen.client", "volumeStatus", simkit.Dict(
		"activeStatus", true, "adjustVolume", true, "maxVolume", 100, "muteStatus", s.st.Muted,
		"volume", s.st.Volume, "mode", "normal", "soundOutput", s.st.SoundOutput)}
	switch {
	case strings.HasSuffix(uri, "getForegroundAppInfo"):
		app := s.st.App
		if s.st.Power == activeStandby { // a real LG in Quick Start+'s standby has none on screen (#628)
			app = ""
		}
		return []any{"appId", app, "processId", "", "windowId", ""}
	case strings.HasSuffix(uri, "getPowerState"):
		return []any{"state", s.st.Power}
	case strings.HasSuffix(uri, "registerRemoteKeyboard"):
		n := len([]rune(s.st.Text))
		return []any{"currentWidget", simkit.Dict("focus", s.st.Keyboard, "contentType", "text", "cursorPosition", n,
			"hasSurroundingText", n > 0, "isHiddenText", false, "surroundingTextLength", n)}
	case uri == getVolume: // webOS 5 and later; older TVs answered volume and muted at the top level
		return volume
	case uri == getStatus: // the older call: the same volumeStatus, and volume and mute (not muted) on top
		return append([]any{"callerId", "com.webos.service.apiadapter"}, append(volume[2:], "volume", s.st.Volume, "mute", s.st.Muted)...)
	case uri == getSoundOutput:
		return []any{"soundOutput", s.st.SoundOutput}
	}
	return nil
}

func subscribed(id any, says []any) *py.Object {
	return response(id, append([]any{"subscribed", true}, says...)...)
}

// notify tells uri's subscribers what it says now.
func (s *Sim) notify(uri string) { s.tell(uri, s.says(uri)...) }

func (s *Sim) tell(uri string, says ...any) {
	for _, sub := range s.subs {
		if sub.uri == uri {
			sub.ws.SendJSON(subscribed(sub.id, says))
		}
	}
}

func (s *Sim) notifyVolume() {
	s.notify(getVolume)
	s.notify(getStatus)
	s.notify(getSoundOutput)
}

func (s *Sim) setVolume(v int) {
	s.st.Volume = max(0, min(v, 100))
	s.notifyVolume()
}

func (s *Sim) setMute(mute bool) {
	s.st.Muted = mute
	s.notifyVolume()
}

// wait waits this long, unless the simulator closes first: whether it didn't.
func (s *Sim) wait(d Seconds) bool {
	t := time.NewTimer(d.Duration())
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-s.done:
		return false
	}
}

// ----- the pointer input socket -----

// pointerInput takes "type:button\nname:UP\n\n", "type:move\ndx:3\ndy:0\ndown:0\n\n", "type:click\n\n", ...
func (s *Sim) pointerInput() func(ws *simkit.WS, msg string) bool {
	return func(_ *simkit.WS, msg string) bool {
		fields := pointerFields(msg)
		field := func(name string) string { v, _ := fields.Get(name).(string); return v }
		s.mu.Lock()
		delay := s.more.buttonDelay
		s.mu.Unlock()
		if field("type") == "button" && delay > 0 && !s.wait(delay) { // a slow socket: what's on others goes first
			return true
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if field("type") != "button" {
			s.st.Pointer = append(s.st.Pointer, Pointer{field("type"), field("dx"), field("dy"), field("down"), fields})
			return true
		}
		name := field("name")
		s.st.Keys = append(s.st.Keys, name)
		switch name {
		case "VOLUMEUP":
			s.setVolume(s.st.Volume + 1)
		case "VOLUMEDOWN":
			s.setVolume(s.st.Volume - 1)
		case "MUTE":
			s.setMute(!s.st.Muted)
		case "HOME":
			s.foreground(homeApp)
		}
		return true
	}
}

func pointerFields(msg string) *py.Object {
	fields := py.NewObject()
	for _, line := range strings.Split(msg, "\n") {
		if k, v, ok := strings.Cut(line, ":"); ok {
			fields.Set(k, v)
		}
	}
	return fields
}

// abort ends a connection as a TV that has gone does: a reset, and nothing said.
func (s *Sim) abort(w http.ResponseWriter) {
	conn, _, end, err := s.tv.Hijack(w)
	if err != nil {
		return
	}
	if c, ok := conn.(*net.TCPConn); ok {
		c.SetLinger(0)
	}
	end()
}

// The simulator models the one-button, action-free SSAP form used by Beam.
// Additional actions and fields are refused: a title too, which the real LG takes but doesn't show.
func alertPayload(p *py.Object) (Alert, bool) {
	var a Alert
	if !p.Has("message") || !p.Has("buttons") {
		return a, false
	}
	for _, key := range p.Keys {
		if key != "message" && key != "buttons" {
			return a, false
		}
	}
	var ok bool
	a.Message, ok = p.Get("message").(string)
	if !ok || a.Message == "" {
		return a, false
	}
	buttons, ok := p.Get("buttons").([]any)
	if !ok || len(buttons) != 1 {
		return a, false
	}
	button := py.AsObject(buttons[0])
	if button == nil || len(button.Keys) != 1 {
		return a, false
	}
	a.Button, ok = button.Get("label").(string)
	return a, ok && (a.Button == "OK" || a.Button == "موافق")
}
