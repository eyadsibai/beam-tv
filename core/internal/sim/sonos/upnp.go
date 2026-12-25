//go:build linux || darwin

package sonos

import (
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
)

const (
	rc   = "urn:schemas-upnp-org:service:RenderingControl:1"
	avt  = "urn:schemas-upnp-org:service:AVTransport:1"
	zgt  = "urn:schemas-upnp-org:service:ZoneGroupTopology:1"
	dp   = "urn:schemas-upnp-org:service:DeviceProperties:1"
	soap = `text/xml; charset="utf-8"`
)

// service is one of the speaker's UPnP services.
type service struct{ path, name, urn string }

// services, in the order the device description lists them.
var services = []service{
	{"/MediaRenderer/RenderingControl/Control", "RenderingControl", rc},
	{"/MediaRenderer/AVTransport/Control", "AVTransport", avt},
	{"/ZoneGroupTopology/Control", "ZoneGroupTopology", zgt},
	{"/DeviceProperties/Control", "DeviceProperties", dp},
}

// action is one of a service's, as its SCPD lists it: its arguments in and out.
type action struct {
	name    string
	in, out []string
}

var ch = []string{"InstanceID", "Channel"}

// actions are each service's, in their SCPD's order.
var actions = map[string][]action{
	"RenderingControl": {
		{"GetVolume", ch, []string{"CurrentVolume"}}, {"SetVolume", append(slices.Clone(ch), "DesiredVolume"), nil},
		{"SetRelativeVolume", append(slices.Clone(ch), "Adjustment"), []string{"NewVolume"}},
		{"GetMute", ch, []string{"CurrentMute"}}, {"SetMute", append(slices.Clone(ch), "DesiredMute"), nil}},
	"AVTransport": {
		{"Play", []string{"InstanceID", "Speed"}, nil}, {"Pause", []string{"InstanceID"}, nil}, {"Stop", []string{"InstanceID"}, nil},
		{"GetTransportInfo", []string{"InstanceID"}, []string{"CurrentTransportState", "CurrentTransportStatus", "CurrentSpeed"}},
		{"GetPositionInfo", []string{"InstanceID"}, []string{"Track", "TrackDuration", "TrackMetaData", "TrackURI", "RelTime",
			"AbsTime", "RelCount", "AbsCount"}},
		{"GetMediaInfo", []string{"InstanceID"}, []string{"NrTracks", "MediaDuration", "CurrentURI", "CurrentURIMetaData", "NextURI",
			"NextURIMetaData", "PlayMedium", "RecordMedium", "WriteStatus"}}},
	"ZoneGroupTopology": {
		{"GetZoneGroupState", nil, []string{"ZoneGroupState"}},
		{"GetZoneGroupAttributes", nil, []string{"CurrentZoneGroupName", "CurrentZoneGroupID",
			"CurrentZonePlayerUUIDsInGroup", "CurrentMuseHouseholdId"}}},
	"DeviceProperties": {
		{"GetHouseholdID", nil, []string{"CurrentHouseholdID"}},
		{"GetZoneAttributes", nil, []string{"CurrentZoneName", "CurrentIcon", "CurrentConfiguration", "CurrentTargetRoomName"}},
		{"GetZoneInfo", nil, []string{"SerialNumber", "SoftwareVersion", "DisplaySoftwareVersion", "HardwareVersion",
			"IPAddress", "MACAddress", "CopyrightInfo", "ExtraInfo", "HTAudioIn", "Flags"}}},
}

func findAction(svc, name string) (action, bool) {
	for _, a := range actions[svc] {
		if a.name == name {
			return a, true
		}
	}
	return action{}, false
}

// The one track it always has loaded.
const (
	trackTitle    = "Beam test tone"
	trackArtist   = "Beam"
	trackAlbum    = "e2e"
	trackDuration = "0:03:20"
	trackURI      = "x-file-cifs://beam/e2e/test-tone.flac"
)

// silence is how long a silent answer waits: longer than any client does.
const silence = 30 * time.Second

// upnpError is a UPnP fault, by its code.
type upnpError struct{ code string }

func (e upnpError) Error() string { return "UPnP error " + e.code }

func fault(code int) error { return upnpError{strconv.Itoa(code)} }

// errNotJSON is /_sim/set's answer to a body JSON doesn't read, or that isn't an object. (The
// Python one said what its parser said, for one it didn't read.)
var errNotJSON = errors.New("send a JSON object")

// ServeHTTP is the speaker's UPnP, and the endpoints for tests, as the Python one's
// http.server answered them.
func (s *Sim) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.demo && r.URL.Path == "/MediaRenderer/AVTransport/Event" {
		reply(w, 404, "", soap)
		return
	}
	if r.URL.Path == "/MediaRenderer/AVTransport/Event" && s.trackEvent(w, r) {
		return
	}
	if r.Method != "GET" && r.Method != "POST" {
		simkit.Unsupported(w, r.Method, server)
		return
	}
	// http.server read the request line as Latin-1, and made one / of any at its start
	path := simkit.Latin1(r.RequestURI)
	if strings.HasPrefix(path, "//") {
		path = "/" + strings.TrimLeft(path, "/")
	}
	if s.demo && strings.HasPrefix(path, "/_sim/") {
		reply(w, 404, "", soap)
		return
	}
	if r.Method == "GET" {
		s.get(w, path)
		return
	}
	var data []byte
	if r.ContentLength > 0 { // (http.server read no chunked body)
		data, _ = io.ReadAll(r.Body)
	}
	if path == "/_sim/set" {
		s.mu.Lock()
		defer s.mu.Unlock()
		if len(data) == 0 {
			data = []byte("null")
		}
		err := errNotJSON
		if v, lerr := py.Load(data); lerr == nil && utf8.Valid(data) {
			err = s.set(py.AsObject(v))
		}
		if err != nil {
			reply(w, 400, py.Dumps(py.NewObject().Set("error", err.Error()), true), "application/json")
			return
		}
		reply(w, 200, s.stateJSON(), "application/json")
		return
	}
	i := slices.IndexFunc(services, func(svc service) bool { return svc.path == path })
	if i < 0 {
		reply(w, 404, "", soap)
		return
	}
	svc := services[i]
	urn, name, ok := soapAction(simkit.Latin1(r.Header.Get("SOAPACTION")))
	if !ok || urn != svc.urn {
		reply(w, 500, "", soap)
		return
	}
	args := arguments(py.DecodeReplace(data), name)
	agent := simkit.Latin1(r.Header.Get("User-Agent"))
	if how := s.misbehaves(name); how != "" {
		s.mu.Lock()
		s.actions = append(s.actions, Action{svc.name, name, args, agent})
		s.mu.Unlock()
		s.misbehave(w, how)
		return
	}
	out, err := s.act(svc.name, name, args, agent)
	var e upnpError
	if errors.As(err, &e) {
		reply(w, 500, envelope(`<s:Fault><faultcode>s:Client</faultcode><faultstring>UPnPError</faultstring><detail>`+
			`<UPnPError xmlns="urn:schemas-upnp-org:control-1-0">`+
			`<errorCode>`+e.code+`</errorCode></UPnPError></detail></s:Fault>`), soap)
		return
	}
	var inner strings.Builder
	for _, a := range out {
		fmt.Fprintf(&inner, "<%s>%s</%s>", a.Name, simkit.EscapeXML(a.Value), a.Name)
	}
	reply(w, 200, envelope(fmt.Sprintf(`<u:%sResponse xmlns:u="%s">%s</u:%sResponse>`, name, svc.urn, inner.String(), name)), soap)
}

// get is a GET's answer.
func (s *Sim) get(w http.ResponseWriter, path string) {
	switch {
	case path == "/_sim/state":
		s.mu.Lock()
		defer s.mu.Unlock()
		reply(w, 200, s.stateJSON(), "application/json")
	case path == "/xml/device_description.xml":
		s.mu.Lock()
		defer s.mu.Unlock()
		reply(w, 200, s.description(), soap)
	default:
		if name, ok := strings.CutPrefix(path, "/xml/"); ok {
			if name, ok = strings.CutSuffix(name, "1.xml"); ok && name != "" && allWord(name) && actions[name] != nil {
				reply(w, 200, scpd(name), soap)
				return
			}
		}
		reply(w, 404, "", soap)
	}
}

// reply answers as the Python one's reply did: always a content type.
func reply(w http.ResponseWriter, status int, body, contentType string) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.Header().Set("Server", server)
	w.WriteHeader(status)
	io.WriteString(w, body)
}

// misbehaves is how name is answered when it isn't answered properly: "silent", one of
// garbled's kinds, or "".
func (s *Sim) misbehaves(name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if slices.Contains(s.silent, name) || slices.Contains(s.silent, "*") {
		return "silent"
	}
	how, _ := s.garbled.Get(name).(string)
	return how
}

func (s *Sim) misbehave(w http.ResponseWriter, how string) {
	switch how {
	case "http503":
		reply(w, 503, garbled[how], "text/plain")
		return
	case "junk", "huge":
		reply(w, 200, garbled[how], soap)
		return
	}
	conn, _, end, err := s.server.Hijack(w)
	if err != nil {
		panic(http.ErrAbortHandler)
	}
	defer end()
	if how == "silent" { // it never answers: the client gives up first
		select {
		case <-time.After(silence):
		case <-s.done:
		}
		return
	}
	io.WriteString(conn, garbled[how])
}

// act carries out a SOAP action: its answer's arguments, or a UPnP error.
func (s *Sim) act(svc, name string, args Args, agent string) (Args, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.actions = append(s.actions, Action{svc, name, args, agent})
	if code, ok := s.errors.Get(name).(py.Number); ok {
		return nil, upnpError{string(code)}
	}
	a, ok := findAction(svc, name)
	if !ok {
		s.unknown = append(s.unknown, svc+"#"+name)
		return nil, fault(401)
	}
	// As a real one does: an action that takes an InstanceID refuses one missing or not 0
	if instance, sent := args.lookup("InstanceID"); slices.Contains(a.in, "InstanceID") && (!sent || instance != "0") {
		return nil, fault(402)
	}
	return s.carryOut(svc+"#"+name, args)
}

func (s *Sim) carryOut(which string, args Args) (Args, error) {
	master := func() error {
		if args.Get("Channel") != "Master" || args.Get("InstanceID") != "0" {
			return fault(402)
		}
		return nil
	}
	if strings.HasPrefix(which, "RenderingControl#") {
		if err := master(); err != nil {
			return nil, err
		}
	}
	switch which {
	case "RenderingControl#GetVolume":
		return Args{{"CurrentVolume", strconv.Itoa(s.volume)}}, nil
	case "RenderingControl#SetVolume":
		n, err := intArg(args, "DesiredVolume")
		if err != nil || n.Sign() < 0 || n.Cmp(big.NewInt(100)) > 0 {
			return nil, fault(402)
		}
		s.volume = int(n.Int64())
		return nil, nil
	case "RenderingControl#SetRelativeVolume":
		n, err := intArg(args, "Adjustment")
		if err != nil {
			return nil, err
		}
		n.Add(n, big.NewInt(int64(s.volume)))
		switch {
		case n.Sign() < 0:
			s.volume = 0
		case n.Cmp(big.NewInt(100)) > 0:
			s.volume = 100
		default:
			s.volume = int(n.Int64())
		}
		return Args{{"NewVolume", strconv.Itoa(s.volume)}}, nil
	case "RenderingControl#GetMute":
		mute := "0"
		if s.muted {
			mute = "1"
		}
		return Args{{"CurrentMute", mute}}, nil
	case "RenderingControl#SetMute":
		mute, _ := args.lookup("DesiredMute")
		if mute != "0" && mute != "1" {
			return nil, fault(402)
		}
		s.muted = mute == "1"
		return nil, nil
	case "AVTransport#Play":
		s.playback = "PLAYING"
		return nil, nil
	case "AVTransport#Pause":
		if s.playback != "PLAYING" {
			return nil, fault(701)
		}
		s.playback = "PAUSED_PLAYBACK"
		return nil, nil
	case "AVTransport#Stop":
		s.playback = "STOPPED"
		return nil, nil
	case "AVTransport#GetTransportInfo":
		return Args{{"CurrentTransportState", s.playback}, {"CurrentTransportStatus", "OK"}, {"CurrentSpeed", "1"}}, nil
	case "AVTransport#GetPositionInfo":
		if t := s.track; t != nil {
			return Args{{"Track", t.Number}, {"TrackDuration", t.Duration}, {"TrackMetaData", t.Metadata}, {"TrackURI", t.URI},
				{"RelTime", t.Position}, {"AbsTime", "NOT_IMPLEMENTED"}, {"RelCount", "2147483647"}, {"AbsCount", "2147483647"}}, nil
		}
		meta := `<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/" ` +
			`xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" ` +
			`xmlns:r="urn:schemas-rinconnetworks-com:metadata-1-0/" ` +
			`xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/">` +
			`<item id="-1" parentID="-1" restricted="true"><res protocolInfo="x-file-cifs:*:audio/flac:*" ` +
			`duration="` + trackDuration + `">` + simkit.EscapeXML(trackURI) + `</res><upnp:class>object.item.audioItem.musicTrack` +
			`</upnp:class><dc:title>` + simkit.EscapeXML(trackTitle) + `</dc:title><dc:creator>` + simkit.EscapeXML(trackArtist) +
			`</dc:creator><upnp:album>` + simkit.EscapeXML(trackAlbum) + `</upnp:album></item></DIDL-Lite>`
		return Args{{"Track", "1"}, {"TrackDuration", trackDuration}, {"TrackMetaData", meta}, {"TrackURI", trackURI},
			{"RelTime", "0:00:42"}, {"AbsTime", "NOT_IMPLEMENTED"}, {"RelCount", "2147483647"}, {"AbsCount", "2147483647"}}, nil
	case "AVTransport#GetMediaInfo":
		if t := s.track; t != nil {
			return Args{{"NrTracks", "1"}, {"MediaDuration", "NOT_IMPLEMENTED"}, {"CurrentURI", t.MediaURI},
				{"CurrentURIMetaData", t.MediaMetadata}, {"NextURI", ""}, {"NextURIMetaData", ""}, {"PlayMedium", "NETWORK"},
				{"RecordMedium", "NOT_IMPLEMENTED"}, {"WriteStatus", "NOT_IMPLEMENTED"}}, nil
		}
		return Args{{"NrTracks", "1"}, {"MediaDuration", "NOT_IMPLEMENTED"}, {"CurrentURI", "x-rincon-queue:" + s.uid + "#0"},
			{"CurrentURIMetaData", ""}, {"NextURI", ""}, {"NextURIMetaData", ""}, {"PlayMedium", "NETWORK"},
			{"RecordMedium", "NOT_IMPLEMENTED"}, {"WriteStatus", "NOT_IMPLEMENTED"}}, nil
	case "ZoneGroupTopology#GetZoneGroupState":
		return Args{{"ZoneGroupState", s.zoneGroupState()}}, nil
	case "ZoneGroupTopology#GetZoneGroupAttributes":
		if len(s.group) > 0 {
			var names, uids []string
			for _, room := range s.group {
				names = append(names, room.name)
				uids = append(uids, room.uid)
			}
			return Args{{"CurrentZoneGroupName", strings.Join(names, ", ")}, {"CurrentZoneGroupID", s.group[0].uid + ":1"},
				{"CurrentZonePlayerUUIDsInGroup", strings.Join(uids, ",")}, {"CurrentMuseHouseholdId", household + ".0"}}, nil
		}
		return Args{{"CurrentZoneGroupName", s.name}, {"CurrentZoneGroupID", s.uid + ":1"},
			{"CurrentZonePlayerUUIDsInGroup", s.uid}, {"CurrentMuseHouseholdId", household + ".0"}}, nil
	case "DeviceProperties#GetHouseholdID":
		return Args{{"CurrentHouseholdID", household}}, nil
	case "DeviceProperties#GetZoneAttributes":
		return Args{{"CurrentZoneName", s.name}, {"CurrentIcon", "x-rincon-roomicon:living"},
			{"CurrentConfiguration", "1"}, {"CurrentTargetRoomName", s.name}}, nil
	case "DeviceProperties#GetZoneInfo":
		return Args{{"SerialNumber", s.serial}, {"SoftwareVersion", "80.1-55014"}, {"DisplaySoftwareVersion", "16.4"},
			{"HardwareVersion", "1.20.1.6-2.0"}, {"IPAddress", s.host}, {"MACAddress", s.macAddress()},
			{"CopyrightInfo", ""}, {"ExtraInfo", ""}, {"HTAudioIn", "0"}, {"Flags", "0"}}, nil
	}
	return nil, fault(401) // (every action of actions is above)
}

// intArg is an integer argument, as Python's int() reads it; one missing or not a number is
// refused (402), as a real speaker refuses it.
func intArg(args Args, name string) (*big.Int, error) {
	v, ok := args.lookup(name)
	if !ok {
		return nil, fault(402)
	}
	n, ok := py.Int(v)
	if !ok {
		return nil, fault(402)
	}
	return n, nil
}

func (s *Sim) macAddress() string {
	return strings.ReplaceAll(strings.SplitN(s.serial, ":", 2)[0], "-", ":")
}

func (s *Sim) zoneGroupState() string {
	group := s.group
	if len(group) == 0 {
		group = []groupMember{{s.host, s.uid, s.name, s.port, false}}
	}
	var members strings.Builder
	for _, room := range group {
		paired := ""
		if room.paired {
			paired = ` Invisible="1"`
		}
		members.WriteString(fmt.Sprintf(`<ZoneGroupMember UUID="%s" Location="http://%s:%d/xml/device_description.xml" `, room.uid, room.host, room.port) +
			`ZoneName=` + simkit.XMLQuoteAttr(room.name) + ` Icon="" Configuration="1" SoftwareVersion="80.1-55014" ` +
			`SWGen="2" MinCompatibleVersion="79.0-00000" LegacyCompatibleVersion="58.0-00000" ` +
			`BootSeq="42" TVConfigurationError="0" HdmiCecAvailable="0" WirelessMode="0" ` +
			`WirelessLeafOnly="0" ChannelFreq="2412" BehindWifiExtender="0" WifiEnabled="1" ` +
			`EthLink="1" Orientation="0" RoomCalibrationState="4" SecureRegState="3" ` +
			`VoiceConfigState="0" MicEnabled="0" AirPlayEnabled="0" IdleState="0" ` +
			`MoreInfo="" SSLPort="1443" HHSSLPort="1843"` + paired + `/>`)
	}
	return fmt.Sprintf(`<ZoneGroupState><ZoneGroups><ZoneGroup Coordinator="%s" ID="%s:1">`, group[0].uid, group[0].uid) +
		members.String() + `</ZoneGroup></ZoneGroups><VanishedDevices></VanishedDevices></ZoneGroupState>`
}

// description is the device description (s.mu held).
func (s *Sim) description() string {
	var list strings.Builder
	for _, svc := range services {
		fmt.Fprintf(&list, "<service><serviceType>%s</serviceType><serviceId>urn:upnp-org:serviceId:%s</serviceId>"+
			"<controlURL>%s</controlURL><eventSubURL>%s</eventSubURL><SCPDURL>/xml/%s1.xml</SCPDURL></service>",
			svc.urn, svc.name, svc.path, strings.ReplaceAll(svc.path, "Control", "Event"), svc.name)
	}
	return `<?xml version="1.0" encoding="utf-8" ?>` +
		`<root xmlns="urn:schemas-upnp-org:device-1-0"><specVersion><major>1</major><minor>0</minor></specVersion>` +
		`<device><deviceType>urn:schemas-upnp-org:device:ZonePlayer:1</deviceType>` +
		`<friendlyName>` + simkit.EscapeXML(s.host) + ` - Sonos One - ` + s.uid + `</friendlyName>` +
		`<manufacturer>Sonos, Inc.</manufacturer><manufacturerURL>http://www.sonos.com</manufacturerURL>` +
		`<modelNumber>S18</modelNumber><modelDescription>Sonos One</modelDescription>` +
		`<modelName>Sonos One</modelName><modelURL>http://www.sonos.com/products/zoneplayers/S18</modelURL>` +
		`<softwareVersion>80.1-55014</softwareVersion><swGen>2</swGen><hardwareVersion>1.20.1.6-2.0</hardwareVersion>` +
		`<serialNum>` + s.serial + `</serialNum><MACAddress>` + s.macAddress() + `</MACAddress>` +
		`<UDN>uuid:` + s.uid + `</UDN><iconList><icon><id>0</id><mimetype>image/png</mimetype><width>48</width>` +
		`<height>48</height><depth>24</depth><url>/img/icon-S18.png</url></icon></iconList>` +
		`<minCompatibleVersion>79.0-00000</minCompatibleVersion><displayVersion>16.4</displayVersion>` +
		`<roomName>` + simkit.EscapeXML(s.name) + `</roomName><displayName>One</displayName>` +
		`<serviceList>` + list.String() + `</serviceList></device></root>`
}

// scpd is a service's description: its actions and their arguments, every one a string.
func scpd(name string) string {
	args := func(names []string, direction string) string {
		var b strings.Builder
		for _, n := range names {
			fmt.Fprintf(&b, "<argument><name>%s</name><direction>%s</direction>"+
				"<relatedStateVariable>A_ARG_TYPE_%s</relatedStateVariable></argument>", n, direction, n)
		}
		return b.String()
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8" ?><scpd xmlns="urn:schemas-upnp-org:service-1-0">` +
		`<specVersion><major>1</major><minor>0</minor></specVersion><actionList>`)
	var names []string
	for _, a := range actions[name] {
		fmt.Fprintf(&b, "<action><name>%s</name><argumentList>%s%s</argumentList></action>", a.name, args(a.in, "in"), args(a.out, "out"))
		for _, n := range append(slices.Clone(a.in), a.out...) {
			if !slices.Contains(names, n) {
				names = append(names, n)
			}
		}
	}
	sort.Strings(names)
	b.WriteString("</actionList><serviceStateTable>")
	for _, n := range names {
		fmt.Fprintf(&b, `<stateVariable sendEvents="no"><name>A_ARG_TYPE_%s</name><dataType>string</dataType></stateVariable>`, n)
	}
	b.WriteString("</serviceStateTable></scpd>")
	return b.String()
}

func envelope(inner string) string {
	return `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" ` +
		`s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body>` + inner + `</s:Body></s:Envelope>`
}

// isWord is a character Python's \w matches in a str: a letter or a number of any script, or _.
func isWord(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r) }

func allWord(s string) bool {
	for _, r := range s {
		if !isWord(r) {
			return false
		}
	}
	return true
}

// wordLen is how many bytes of \w there are at the start of s.
func wordLen(s string) int {
	for i, r := range s {
		if !isWord(r) {
			return i
		}
	}
	return len(s)
}

// soapAction reads a SOAPACTION header as the Python one's '"?([^#"]+)#(\w+)"?' did, the whole
// of it, after Python's strip().
func soapAction(h string) (urn, name string, ok bool) {
	h = py.Strip(h)
	h = strings.TrimPrefix(h, `"`)
	urn, rest, found := strings.Cut(h, "#")
	if !found || urn == "" || strings.Contains(urn, `"`) {
		return "", "", false
	}
	name = strings.TrimSuffix(rest, `"`)
	if name == "" || !allWord(name) {
		return "", "", false
	}
	return urn, name, true
}

// arguments are a SOAP body's for the action name, as the Python one found them: the text of
// the first <[prefix:]name ...> up to the last </[prefix:]name> after it, and in it each
// <arg>value</arg> with no tag inside.
func arguments(text, name string) Args {
	inside, ok := element(text, name)
	if !ok {
		return Args{}
	}
	args := Args{}
	for i := 0; i < len(inside); {
		arg, value, end, ok := leaf(inside[i:])
		if !ok {
			_, size := utf8.DecodeRuneInString(inside[i:])
			i += size
			continue
		}
		if j := slices.IndexFunc(args, func(a Arg) bool { return a.Name == arg }); j >= 0 {
			args[j].Value = value
		} else {
			args = append(args, Arg{arg, value})
		}
		i += end
	}
	return args
}

// element is re.search(rf"<(?:\w+:)?{name}\b[^>]*>(.*)</(?:\w+:)?{name}>", text, re.S)[1].
func element(text, name string) (string, bool) {
	for i := 0; i < len(text); i++ {
		if text[i] != '<' {
			continue
		}
		for _, start := range openings(text[i+1:], name) {
			from := i + 1 + start
			if inside, ok := lastClosing(text[from:], name); ok {
				return inside, true
			}
		}
	}
	return "", false
}

// openings are where an opening tag for name, at the start of s (after its <), ends: after its
// >. With a prefix first, then without, as the regexp tries them.
func openings(s, name string) []int {
	var ends []int
	try := func(at int) {
		rest, ok := strings.CutPrefix(s[at:], name)
		if !ok {
			return
		}
		if r, _ := utf8.DecodeRuneInString(rest); rest != "" && isWord(r) { // \b
			return
		}
		if gt := strings.IndexByte(rest, '>'); gt >= 0 {
			ends = append(ends, len(s)-len(rest)+gt+1)
		}
	}
	if n := wordLen(s); n > 0 && n < len(s) && s[n] == ':' {
		try(n + 1)
	}
	try(0)
	return ends
}

// lastClosing is s up to the last closing tag for name in it.
func lastClosing(s, name string) (string, bool) {
	for j := strings.LastIndex(s, "</"); j >= 0; j = strings.LastIndex(s[:j], "</") {
		rest := s[j+2:]
		if n := wordLen(rest); n > 0 && n < len(rest) && rest[n] == ':' && strings.HasPrefix(rest[n+1:], name+">") {
			return s[:j], true
		}
		if strings.HasPrefix(rest, name+">") {
			return s[:j], true
		}
	}
	return "", false
}

// leaf is re.match(r"<(\w+)>([^<]*)</\1>", s): the tag, its text, and where it ends.
func leaf(s string) (tag, value string, end int, ok bool) {
	if !strings.HasPrefix(s, "<") {
		return "", "", 0, false
	}
	n := wordLen(s[1:])
	if n == 0 || 1+n >= len(s) || s[1+n] != '>' {
		return "", "", 0, false
	}
	tag = s[1 : 1+n]
	rest := s[2+n:]
	lt := strings.IndexByte(rest, '<')
	if lt < 0 {
		return "", "", 0, false
	}
	closing := "</" + tag + ">"
	if !strings.HasPrefix(rest[lt:], closing) {
		return "", "", 0, false
	}
	return tag, rest[:lt], 2 + n + lt + len(closing), true
}
