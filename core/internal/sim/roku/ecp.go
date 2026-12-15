//go:build linux || darwin

package roku

import (
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

// icon is /query/icon's PNG: one pixel of Roku purple, byte for byte the Python one's.
var icon, _ = hex.DecodeString("89504e470d0a1a0a0000000d4948445200000001000000010802000000907753de0000000c4944415478" +
	"9c6348d39d080002210125cf2a89ce0000000049454e44ae426082")

// The methods the Python one's server had a handler for. Any other got http.server's 501.
var methods = map[string]bool{"GET": true, "POST": true, "HEAD": true, "PUT": true, "DELETE": true}

var (
	iconPath   = regexp.MustCompile(`^/query/icon/([^/]+)$`)
	keyPath    = regexp.MustCompile(`^/(keypress|keydown|keyup)/(.+)$`)
	launchPath = regexp.MustCompile(`^/launch/([^/]+)$`)
)

// ServeHTTP is ECP, and the endpoints for tests, as Python's http.server answered them.
func (s *Sim) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !methods[r.Method] {
		unsupported(w, r.Method)
		return
	}
	// http.server read the request line as Latin-1, and made one / of any at its start
	target := latin1(r.RequestURI)
	if strings.HasPrefix(target, "//") {
		target = "/" + strings.TrimLeft(target, "/")
	}
	u, err := py.SplitURL(target)
	if err != nil {
		panic(http.ErrAbortHandler) // urlsplit's ValueError ended the Python one's handler, and the connection
	}
	path, method := u.Path, r.Method
	var data []byte
	if n, err := strconv.Atoi(r.Header.Get("Content-Length")); err == nil && n > 0 {
		data, _ = io.ReadAll(io.LimitReader(r.Body, int64(n)))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if path == "/_sim/state" && method == "GET" {
		reply(w, r, 200, s.stateJSON(), "application/json")
		return
	}
	if path == "/_sim/set" && method == "POST" {
		if len(data) == 0 {
			data = []byte("null")
		}
		var err error
		if v, lerr := py.Load(data); lerr != nil || !utf8.Valid(data) {
			err = errNotJSON
		} else {
			err = s.set(py.AsObject(v))
		}
		if err != nil {
			reply(w, r, 400, py.Dumps(py.NewObject().Set("error", err.Error()), true), "application/json")
			return
		}
		reply(w, r, 200, s.stateJSON(), "application/json")
		return
	}
	s.requests = append(s.requests, method+" "+target)
	if !s.allowed(path) {
		s.forbidden++
		body := ""
		if s.control == "limited" {
			body = limited
		}
		reply(w, r, 403, body, "text/plain; charset=utf-8")
		return
	}
	status, body, contentType := s.route(method, path, u.Query)
	if contentType == "" {
		contentType = "text/xml; charset=utf-8"
	}
	reply(w, r, status, body, contentType)
}

// errNotJSON is /_sim/set's answer to a body JSON doesn't read. (The Python one said what its
// parser said.)
var errNotJSON = fmt.Errorf("send a JSON object")

func (s *Sim) allowed(path string) bool {
	if strings.HasPrefix(path, "/_sim/") || s.control == "enabled" {
		return true
	}
	return s.control == "limited" && slices.Contains(s.limitedAllow, path)
}

// route is an ECP request's status, body and content type ("": XML).
func (s *Sim) route(method, path, query string) (int, string, string) {
	get := method == "GET" || method == "HEAD"
	switch {
	case path == "/" && get:
		return 200, s.description(), ""
	case path == "/query/device-info" && get:
		return 200, s.deviceInfo(), ""
	case path == "/query/apps" && get:
		var rows []string
		for _, a := range s.apps() {
			rows = append(rows, fmt.Sprintf("\t<app id=%s type=%s version=%s>%s</app>", quoteAttr(a.ID), quoteAttr(a.Type),
				quoteAttr(a.Version), escape(a.Name)))
		}
		return 200, xmlDoc("apps", strings.Join(rows, "\n")), ""
	case path == "/query/active-app" && get:
		return 200, s.activeApp(), ""
	case path == "/query/media-player" && get:
		return 200, s.mediaPlayer(), ""
	}
	if m := iconPath.FindStringSubmatch(path); m != nil {
		if !get {
			return 405, "", ""
		}
		if _, ok := s.find(py.Unquote(m[1])); !ok {
			return 404, "", ""
		}
		return 200, string(icon), "image/png"
	}
	if m := keyPath.FindStringSubmatch(path); m != nil {
		if method != "POST" {
			return 405, "", ""
		}
		return s.key(m[1], m[2]), "", ""
	}
	if m := launchPath.FindStringSubmatch(path); m != nil {
		if method != "POST" {
			return 405, "", ""
		}
		return s.launch(py.Unquote(m[1]), parseQS(query)), "", ""
	}
	if path == "/input" {
		if method != "POST" {
			return 405, "", ""
		}
		s.inputs = append(s.inputs, parseQS(query))
		return 200, "", ""
	}
	return 404, "", ""
}

// key is a keypress, keydown or keyup, and the status it gets.
func (s *Sim) key(action, raw string) int {
	key := py.Unquote(raw)
	var char *string
	if rest, ok := strings.CutPrefix(key, "Lit_"); ok && rest != "" {
		char = &rest
	} else if !keys[key] {
		return 400
	}
	if action == "keypress" {
		s.keys = append(s.keys, key)
	} else {
		s.keys = append(s.keys, strings.TrimPrefix(action, "key")+":"+key)
	}
	if action == "keyup" {
		return 200
	}
	tv := s.kind == "tv"
	switch key {
	case "PowerOff", "Power", "PowerOn":
		if tv {
			if key == "PowerOn" || key == "Power" && s.power != "PowerOn" {
				s.power = "PowerOn"
			} else {
				s.power = "DisplayOff"
			}
		}
		return 200
	}
	if s.power != "PowerOn" {
		return 200 // a TV in standby: the screen is off, so nothing else happens
	}
	switch {
	case char != nil:
		s.text += *char
	case key == "Backspace":
		if _, n := utf8.DecodeLastRuneInString(s.text); n > 0 {
			s.text = s.text[:len(s.text)-n]
		}
	case key == "Home":
		s.app, s.playing, s.screensaver = "", nil, false
	case key == "VolumeUp":
		s.volume, s.muted = min(100, s.volume+1), false
	case key == "VolumeDown":
		s.volume, s.muted = max(0, s.volume-1), false
	case key == "VolumeMute":
		s.muted = !s.muted
	case inputKeys[key] != "" && tv:
		s.app, s.playing = inputKeys[key], nil
	case key == "Play" && s.playing != nil:
		if s.playing.State == "play" {
			s.playing.State = "pause"
		} else {
			s.playing.State = "play"
		}
	}
	return 200
}

func (s *Sim) launch(id string, params Params) int {
	if _, ok := s.find(id); !ok {
		return 404
	}
	s.launches = append(s.launches, Launch{id, params})
	s.power, s.screensaver = "PowerOn", false // launching wakes a Roku TV
	s.app, s.playing = id, nil
	if content := params.Get("contentId"); content != "" {
		s.playing = &Playing{App: id, ContentID: content, MediaType: params.Get("mediaType"), State: "play"}
	}
	return 200
}

func (s *Sim) deviceInfo() string {
	m, tv := s.model(), s.kind == "tv"
	name := s.theName()
	type field struct {
		name  string
		value any
	}
	fields := []field{
		{"udn", udn}, {"serial-number", serial}, {"device-id", "S00000SIM001"}, {"vendor-name", "Roku"},
		{"model-name", m.modelName}, {"model-number", m.modelNumber}, {"model-region", "US"}, {"is-tv", tv},
		{"is-stick", !tv},
	}
	if tv {
		fields = append(fields, field{"screen-size", 55}, field{"panel-id", 1}, field{"tuner-type", "ATSC"})
	}
	fields = append(fields, field{"supports-ethernet", tv}, field{"wifi-mac", "02:00:00:00:00:40"})
	if tv {
		fields = append(fields, field{"ethernet-mac", "02:00:00:00:00:41"})
	}
	fields = append(fields, []field{
		{"network-type", "wifi"}, {"network-name", "TestNet"},
		{"friendly-device-name", name}, {"friendly-model-name", m.friendly},
		{"default-device-name", m.friendly + " - " + serial}, {"user-device-name", name},
		{"user-device-location", m.location},
		{"build-number", "EHB.10E04232A"}, {"software-version", rokuOS}, {"software-build", "4232"},
		{"secure-device", true}, {"language", "en"}, {"country", "US"}, {"locale", "en_US"},
		{"time-zone-auto", true}, {"time-zone", "US/Eastern"}, {"time-zone-name", "United States/Eastern"},
		{"time-zone-tz", "America/New_York"}, {"time-zone-offset", -300}, {"clock-format", "12-hour"},
		{"uptime", 86400}, {"power-mode", s.power}, {"supports-suspend", tv},
		{"supports-find-remote", true}, {"find-remote-is-possible", false}, {"supports-audio-guide", true},
		{"supports-rva", true}, {"developer-enabled", false}, {"keyed-developer-id", ""},
		{"search-enabled", true}, {"search-channels-enabled", true}, {"voice-search-enabled", true},
		{"notifications-enabled", true}, {"notifications-first-use", false},
		{"supports-private-listening", true}, {"headphones-connected", false},
	}...)
	if tv {
		fields = append(fields, field{"supports-warm-standby", true})
	}
	fields = append(fields, []field{
		{"supports-ecs-textedit", true}, {"supports-ecs-microphone", true}, {"supports-wake-on-wlan", tv},
		{"supports-airplay", true}, {"has-play-on-roku", true}, {"has-mobile-screensaver", true},
		{"support-url", "roku.com/support"}, {"grandcentral-version", "11.3.25"},
		{"trc-version", "3.0"}, {"trc-channel-version", "9.3.10"}, {"davinci-version", "2.8.20"},
		{"av-sync-calibration-enabled", "3.0"},
	}...)
	var lines []string
	for _, f := range fields {
		v := fmt.Sprint(f.value)
		if v == "" {
			lines = append(lines, "\t<"+f.name+"/>")
		} else {
			lines = append(lines, "\t<"+f.name+">"+escape(v)+"</"+f.name+">")
		}
	}
	return xmlDoc("device-info", strings.Join(lines, "\n"))
}

func (s *Sim) description() string {
	m := s.model()
	return `<?xml version="1.0" encoding="UTF-8" ?>
<root xmlns="urn:schemas-upnp-org:device-1-0">
<specVersion><major>1</major><minor>0</minor></specVersion>
<device>
<deviceType>urn:roku-com:device:player:1-0</deviceType>
<friendlyName>` + escape(s.theName()) + `</friendlyName>
<manufacturer>Roku</manufacturer>
<manufacturerURL>http://www.roku.com/</manufacturerURL>
<modelDescription>Roku Streaming Player Network Media</modelDescription>
<modelName>` + escape(m.modelName) + `</modelName>
<modelNumber>` + m.modelNumber + `</modelNumber>
<modelURL>http://www.roku.com/</modelURL>
<serialNumber>` + serial + `</serialNumber>
<UDN>uuid:` + udn + `</UDN>
<serviceList>
<service>
<serviceType>urn:roku-com:service:ecp:1</serviceType>
<serviceId>urn:roku-com:serviceId:ecp1-0</serviceId>
<controlURL/>
<eventSubURL/>
<SCPDURL>ecp_SCPD.xml</SCPDURL>
</service>
</serviceList>
</device>
</root>
`
}

func (s *Sim) appXML(tag, id string) string {
	a, ok := s.find(id)
	if !ok {
		return "\t<" + tag + ">Roku</" + tag + ">"
	}
	return fmt.Sprintf("\t<%s id=%s type=%s version=%s>%s</%s>", tag, quoteAttr(a.ID), quoteAttr(a.Type), quoteAttr(a.Version),
		escape(a.Name), tag)
}

func (s *Sim) activeApp() string {
	lines := []string{s.appXML("app", s.app)}
	if s.screensaver {
		lines = append(lines, "\t<screensaver id=\"55545\" type=\"ssvr\" version=\"2.0.1\">Default screensaver</screensaver>")
	}
	return xmlDoc("active-app", strings.Join(lines, "\n"))
}

func (s *Sim) mediaPlayer() string {
	p := s.playing
	if p == nil || p.App != s.app {
		return "<?xml version=\"1.0\" encoding=\"UTF-8\" ?>\n<player error=\"false\" state=\"close\"/>\n"
	}
	a, _ := s.find(p.App)
	live := "false"
	if p.MediaType == "live" {
		live = "true"
	}
	return "<?xml version=\"1.0\" encoding=\"UTF-8\" ?>\n<player error=\"false\" state=\"" + p.State + "\">\n" +
		"\t<plugin bandwidth=\"20000000 bps\" id=" + quoteAttr(p.App) + " name=" + quoteAttr(a.Name) + "/>\n" +
		"\t<format audio=\"aac_adts\" captions=\"none\" container=\"hls\" drm=\"none\" video=\"mpeg4_10b\"/>\n" +
		"\t<position>12000 ms</position>\n\t<duration>212000 ms</duration>\n" +
		"\t<is_live>" + live + "</is_live>\n</player>\n"
}

func xmlDoc(root, body string) string {
	return "<?xml version=\"1.0\" encoding=\"UTF-8\" ?>\n<" + root + ">\n" + body + "\n</" + root + ">\n"
}

// escape is xml.sax.saxutils.escape.
func escape(s string) string {
	return strings.NewReplacer("&", "&amp;", ">", "&gt;", "<", "&lt;").Replace(s)
}

// quoteAttr is xml.sax.saxutils.quoteattr: escaped, quoted with " unless it has one and no '.
func quoteAttr(s string) string {
	s = strings.NewReplacer("&", "&amp;", ">", "&gt;", "<", "&lt;", "\n", "&#10;", "\r", "&#13;", "\t", "&#9;").Replace(s)
	if strings.Contains(s, `"`) {
		if strings.Contains(s, "'") {
			return `"` + strings.ReplaceAll(s, `"`, "&quot;") + `"`
		}
		return "'" + s + "'"
	}
	return `"` + s + `"`
}

// parseQS is {k: v[-1] for k, v in urllib.parse.parse_qs(query).items()}: pairs split at &,
// + a space, %XX decoded, and a pair with no = or an empty value left out.
func parseQS(query string) Params {
	ps := Params{}
	for _, pair := range strings.Split(query, "&") {
		name, value, ok := strings.Cut(pair, "=")
		if !ok || value == "" {
			continue
		}
		name, value = py.Unquote(strings.ReplaceAll(name, "+", " ")), py.Unquote(strings.ReplaceAll(value, "+", " "))
		i := 0
		for i < len(ps) && ps[i].Name != name {
			i++
		}
		if i == len(ps) {
			ps = append(ps, Param{Name: name})
		}
		ps[i].Value = value
	}
	return ps
}

// latin1 is b read as ISO-8859-1, a character a byte.
func latin1(b string) string {
	r := make([]rune, len(b))
	for i := range len(b) {
		r[i] = rune(b[i])
	}
	return string(r)
}

// reply answers as the Python one's send did: a content type only with a body, and no body to
// HEAD.
func reply(w http.ResponseWriter, r *http.Request, status int, body, contentType string) {
	if body != "" {
		w.Header().Set("Content-Type", contentType)
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		io.WriteString(w, body)
	}
}

// unsupported is http.server's 501 for a method it has no handler for, as Python 3.14 writes it:
// the reason is its own, and it hangs up.
func unsupported(w http.ResponseWriter, method string) {
	conn, brw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		panic(http.ErrAbortHandler)
	}
	defer conn.Close()
	message := "Unsupported method (" + py.Repr(method) + ")"
	body := fmt.Sprintf(errorPage, 501, escape(message), 501, "Server does not support this operation")
	fmt.Fprintf(brw, "HTTP/1.1 501 %s\r\nServer: %s\r\nConnection: close\r\nContent-Type: text/html;charset=utf-8\r\n"+
		"Content-Length: %d\r\n\r\n%s", message, server, len(body), body)
	brw.Flush()
}

const errorPage = `<!DOCTYPE HTML>
<html lang="en">
    <head>
        <meta charset="utf-8">
        <style type="text/css">
            :root {
                color-scheme: light dark;
            }
        </style>
        <title>Error response</title>
    </head>
    <body>
        <h1>Error response</h1>
        <p>Error code: %d</p>
        <p>Message: %s.</p>
        <p>Error code explanation: %d - %s.</p>
    </body>
</html>
`
