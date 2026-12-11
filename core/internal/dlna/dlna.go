// Package dlna is the dlna tool: a small UPnP/DLNA client and HTTP Range server, the Go
// port of the Python dlna (.local/share/beam/dlna.py). Its output, exit codes and what
// it sends the TV are the Python one's, held to it by tests/contract/test_dlna.py.
package dlna

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

// The services Beam uses.
const (
	AVT = "urn:schemas-upnp-org:service:AVTransport:1"
	RC  = "urn:schemas-upnp-org:service:RenderingControl:1"
)

const usage = `dlna — talk to any DLNA/UPnP TV (LG, Samsung, ...). Used by lgtv and samsungtv.

  dlna cast <host> <file> [subs.srt]
                               serve a local video file and play it on the TV; Ctrl-C stops.
                               A subtitle file next to the video (same name, .srt) is found
                               on its own. Prints "position <secs> <total>" while it plays
                               and exits when the TV stops playing it.
  dlna seek <host> <secs|H:MM:SS>  jump to a point in what the TV is playing
  dlna state <host>            the TV's player state (PLAYING, STOPPED, ...); fails if it doesn't answer
  dlna volume <host> [N]       show or set the volume (RenderingControl)
  dlna mute <host> on|off

The TV fetches the file from this machine on TCP port $DLNA_PORT (default 8765) and
answers discovery on UDP to the same port, so a firewall must allow both:
  sudo ufw allow from <tv-ip> to any port 8765      (or just: beam firewall)
`

// port is $DLNA_PORT or the setting, 8765 by default: the TCP port the TV fetches from
// and the UDP port discovery replies come back to.
var port int

var stdout io.Writer = os.Stdout

// die prints "dlna: msg" and exits 1, as the Python one's sys.exit(f"dlna: {msg}").
func die(msg string) {
	fmt.Fprintf(os.Stderr, "dlna: %s\n", msg)
	os.Exit(1)
}

// Main runs dlna with its arguments (without the program name) and returns the exit code.
func Main(args []string) int {
	p, err := readPort()
	if err != nil {
		die(err.Error())
	}
	port = p
	a := args
	switch {
	case (len(a) == 3 || len(a) == 4) && a[0] == "cast":
		subs := ""
		if len(a) == 4 {
			subs = a[3]
		}
		return cast(a[1], a[2], subs)
	case len(a) == 2 && a[0] == "state":
		fmt.Fprintln(stdout, transportState(findService(a[1], AVT)))
	case len(a) == 3 && a[0] == "seek":
		seek(a[1], a[2])
	case len(a) >= 1 && a[0] == "volume" && (len(a) == 2 || len(a) == 3 && py.IsDigits(a[2])):
		if len(a) == 3 {
			setVolume(a[1], a[2])
		} else {
			getVolume(a[1])
		}
	case len(a) == 3 && a[0] == "mute" && (a[2] == "on" || a[2] == "off"):
		mute(a[1], a[2] == "on")
	default:
		fmt.Fprint(stdout, usage)
		if len(a) > 0 && (a[0] == "-h" || a[0] == "--help") {
			return 0
		}
		return 2
	}
	return 0
}

func readPort() (int, error) {
	v, err := config.Setting("DLNA_PORT", "8765")
	if err != nil {
		return 0, err
	}
	n, ok := pyInt(v)
	if !ok {
		return 0, fmt.Errorf("DLNA_PORT isn't a number: %s", py.Repr(v))
	}
	if n < 0 || n > 65535 {
		return 0, fmt.Errorf("DLNA_PORT must be 0-65535, not %d", n)
	}
	return int(n), nil
}

// pyInt is int(s) for a str: whitespace around it, a sign, decimal digits (any script),
// single underscores between digits. ok is false where Python raises ValueError.
func pyInt(s string) (int64, bool) {
	s = py.Strip(s)
	neg := false
	if s != "" && (s[0] == '+' || s[0] == '-') {
		neg, s = s[0] == '-', s[1:]
	}
	if s == "" || s[0] == '_' || s[len(s)-1] == '_' || strings.Contains(s, "__") {
		return 0, false
	}
	var n int64
	for _, r := range strings.ReplaceAll(s, "_", "") {
		d := py.DigitValue(r)
		if d < 0 {
			return 0, false
		}
		if n > (1<<62)/10 {
			n = 1 << 62 // far out of any range used here
			continue
		}
		n = n*10 + int64(d)
	}
	if neg {
		n = -n
	}
	return n, true
}

// digitsValue is int() of a string of decimal digits, saturating far beyond any use.
func digitsValue(s string) int64 {
	n, _ := pyInt(s)
	return n
}

// ---------- finding the TV's services ----------

// hostAddresses is the set of addresses host (a name or an IP) stands for, with host
// itself; just host when it doesn't resolve.
func hostAddresses(host string) map[string]bool {
	out := map[string]bool{host: true}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if ips, err := net.DefaultResolver.LookupIPAddr(ctx, host); err == nil {
		for _, ip := range ips {
			s := ip.IP.String()
			if ip.Zone != "" {
				s += "%" + ip.Zone
			}
			out[s] = true
		}
	}
	return out
}

// tvURL is url when it's http(s) on the TV itself, else "" (a reply can't send us to a
// file or another machine).
func tvURL(url string, addrs map[string]bool) string {
	u, err := py.SplitURL(url)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	host := u.Hostname()
	if host == "" {
		return ""
	}
	for a := range addrs {
		if py.Lower(a) == host {
			return url
		}
	}
	return ""
}

// location finds re.search(r"(?im)^location:\s*(\S+)", data).
func location(data string) (string, bool) {
	rs := []rune(data)
	word := []rune("location:")
	for start := 0; start < len(rs); start++ {
		if start > 0 && rs[start-1] != '\n' {
			continue
		}
		if start+len(word) > len(rs) {
			break
		}
		ok := true
		for k, w := range word {
			c := rs[start+k]
			if !(c == w || c >= 'A' && c <= 'Z' && c|0x20 == w || w == 'i' && (c == 0x130 || c == 0x131)) {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		i := start + len(word)
		for i < len(rs) && py.IsSpace(rs[i]) {
			i++
		}
		j := i
		for j < len(rs) && !py.IsSpace(rs[j]) {
			j++
		}
		if j > i {
			return string(rs[i:j]), true
		}
	}
	return "", false
}

// between finds every non-overlapping open...close, shortest first (re's (.*?), with
// re.S unless sameLine).
func between(s, open, close string, sameLine bool, all bool) []string {
	var out []string
	for i := 0; i < len(s); {
		k := strings.Index(s[i:], open)
		if k < 0 {
			break
		}
		start := i + k + len(open)
		end := strings.Index(s[start:], close)
		if end < 0 {
			break
		}
		inner := s[start : start+end]
		if sameLine && strings.Contains(inner, "\n") {
			i = i + k + 1
			continue
		}
		out = append(out, inner)
		if !all {
			break
		}
		i = start + end + len(close)
	}
	return out
}

// findService asks the TV for its description with unicast SSDP (a stateful firewall
// lets the reply in), then returns the control URL of service st.
func findService(host, st string) string {
	addrs := hostAddresses(host)
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{Port: port})
	if err != nil { // in use (e.g. another dlna run); a random port works when the firewall allows it
		if conn, err = net.ListenUDP("udp4", nil); err != nil {
			die(fmt.Sprintf("can't open a UDP socket: %v", err))
		}
	}
	defer conn.Close()
	dst, err := net.ResolveUDPAddr("udp4", net.JoinHostPort(host, "1900"))
	if err != nil {
		die(fmt.Sprintf("can't find %s: %s", host, reasonFor(err)))
	}
	req := "M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\n" +
		"MX: 2\r\nST: " + st + "\r\n\r\n"
	if _, err := conn.WriteToUDP([]byte(req), dst); err != nil {
		die(fmt.Sprintf("can't reach %s: %s", host, reasonFor(err)))
	}
	deadline := time.Now().Add(3 * time.Second)
	buf := make([]byte, 4096)
	var raw []byte
	for { // only the TV's reply counts; anything else on the LAN can send to this port
		conn.SetReadDeadline(deadline)
		n, src, err := conn.ReadFromUDP(buf)
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				die(host + " didn't answer DLNA discovery. Is the TV on? If it is, the firewall is\n" +
					"probably dropping the reply. Fix it once with:  beam firewall")
			}
			continue
		}
		if addrs[src.IP.String()] {
			raw = buf[:n]
			break
		}
	}
	loc0, ok := location(py.DecodeIgnore(raw))
	if !ok {
		die("DLNA reply had no description URL")
	}
	loc := tvURL(loc0, addrs)
	if loc == "" {
		die(fmt.Sprintf("the TV's description URL isn't on %s: %s", host, py.Head(loc0, 200)))
	}
	data, err := fetch("GET", loc, nil, nil, 5*time.Second, replyLimit)
	if err != nil {
		die(fmt.Sprintf("couldn't read the TV's description at %s (%v)", py.Head(loc, 200), err))
	}
	xml := py.DecodeIgnore(data)
	for _, svc := range between(xml, "<service>", "</service>", false, true) {
		if !strings.Contains(svc, st) {
			continue
		}
		ctrls := between(svc, "<controlURL>", "</controlURL>", true, false)
		if len(ctrls) == 0 {
			die("the TV's description has a service with no controlURL")
		}
		ctrl := py.Strip(ctrls[0])
		joined, err := py.Join(loc, ctrl)
		if err != nil {
			die(fmt.Sprintf("the TV's control URL isn't on %s: %s", host, py.Head(ctrl, 200)))
		}
		url := tvURL(joined, addrs)
		if url == "" {
			die(fmt.Sprintf("the TV's control URL isn't on %s: %s", host, py.Head(ctrl, 200)))
		}
		return url
	}
	parts := strings.Split(st, ":")
	name := st
	if len(parts) >= 2 {
		name = parts[len(parts)-2]
	}
	die("the TV doesn't offer " + name)
	return ""
}

// ---------- SOAP ----------

type arg struct{ k, v string }

// soap sends one UPnP action and returns the reply. err is what the Python one's die()
// would say: "TV rejected X: <body>" or "TV didn't answer X: <why>".
func soap(ctrl, service, action string, args []arg, timeout time.Duration) (string, error) {
	var body strings.Builder
	for _, a := range args {
		fmt.Fprintf(&body, "<%s>%s</%s>", a.k, a.v, a.k)
	}
	env := `<?xml version="1.0" encoding="utf-8"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" ` +
		`s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body>` +
		"<u:" + action + ` xmlns:u="` + service + `">` + body.String() + "</u:" + action + "></s:Body></s:Envelope>"
	data, err := fetch("POST", ctrl, []byte(env), map[string]string{
		"Content-Type": `text/xml; charset="utf-8"`, "Soapaction": `"` + service + "#" + action + `"`,
	}, timeout, replyLimit)
	if err != nil {
		var he *httpError
		if errors.As(err, &he) {
			return "", fmt.Errorf("TV rejected %s: %s", action, py.Head(py.DecodeIgnore(he.body), 300))
		}
		return "", fmt.Errorf("TV didn't answer %s: %v", action, err)
	}
	return py.DecodeIgnore(data), nil
}

func mustSoap(ctrl, service, action string, args []arg) string {
	out, err := soap(ctrl, service, action, args, 10*time.Second)
	if err != nil {
		die(err.Error())
	}
	return out
}

var (
	stateRE    = regexp.MustCompile(`<CurrentTransportState>([^<]*)</CurrentTransportState>`)
	volumeRE   = regexp.MustCompile(`<CurrentVolume>([^<]*)</CurrentVolume>`)
	relTimeRE  = regexp.MustCompile(`<RelTime>([^<]*)</RelTime>`)
	durationRE = regexp.MustCompile(`<TrackDuration>([^<]*)</TrackDuration>`)
)

// firstMatch is re.search(open + "(" + class + "+)" + close): the first open...close whose
// inside is one or more characters that pass ok.
func firstMatch(re *regexp.Regexp, s string, ok func(rune) bool) (string, bool) {
	for _, m := range re.FindAllStringSubmatch(s, -1) {
		if m[1] == "" {
			continue
		}
		good := true
		for _, r := range m[1] {
			if !ok(r) {
				good = false
				break
			}
		}
		if good {
			return m[1], true
		}
	}
	return "", false
}

func transportState(ctrl string) string {
	xml, _ := soap(ctrl, AVT, "GetTransportInfo", []arg{{"InstanceID", "0"}}, 5*time.Second)
	if s, ok := firstMatch(stateRE, xml, py.IsWordChar); ok {
		return s
	}
	return "?"
}

func hms(secs int64) string {
	return fmt.Sprintf("%d:%02d:%02d", secs/3600, secs/60%60, secs%60)
}

// secs reads "1:02:03" or "62" (or "62.5"); ok is false when the TV says NOT_IMPLEMENTED
// or similar.
func secs(t string) (int64, bool) {
	whole, frac, dotted := strings.Cut(t, ".")
	if py.IsDigits(whole) && (!dotted || py.IsDigits(frac)) {
		f, err := strconv.ParseFloat(py.ASCIIDigits(t), 64)
		if err == nil && f < 9.2e18 {
			return int64(f), true
		}
		return 1<<63 - 1, true
	}
	s := py.Strip(t)
	if i := strings.IndexByte(s, '.'); i >= 0 {
		if !py.IsDigits(s[i+1:]) {
			return 0, false
		}
		s = s[:i]
	}
	parts := strings.Split(s, ":")
	if len(parts) != 3 || !py.IsDigits(parts[0]) || !twoDigits(parts[1]) || !twoDigits(parts[2]) {
		return 0, false
	}
	h := digitsValue(parts[0])
	if h > (1<<63-1-59*60-59)/3600 { // hours that would wrap: as long as an int64 of seconds goes
		return 1<<63 - 1, true
	}
	return h*3600 + digitsValue(parts[1])*60 + digitsValue(parts[2]), true
}

func twoDigits(s string) bool {
	return py.IsDigits(s) && len([]rune(s)) == 2
}

// position is (elapsed, total) in seconds; ok false where unknown.
func position(ctrl string) (pos int64, posOK bool, total int64, totalOK bool) {
	xml, _ := soap(ctrl, AVT, "GetPositionInfo", []arg{{"InstanceID", "0"}}, 5*time.Second)
	get := func(re *regexp.Regexp) string {
		if m := re.FindStringSubmatch(xml); m != nil {
			return m[1]
		}
		return ""
	}
	pos, posOK = secs(get(relTimeRE))
	total, totalOK = secs(get(durationRE))
	return
}

// ---------- the commands ----------

func seek(host, to string) {
	t, ok := secs(to)
	if !ok {
		die(fmt.Sprintf("can't read %s as a time; use seconds or H:MM:SS", py.Repr(to)))
	}
	mustSoap(findService(host, AVT), AVT, "Seek", []arg{{"InstanceID", "0"}, {"Unit", "REL_TIME"}, {"Target", hms(t)}})
}

func getVolume(host string) {
	xml := mustSoap(findService(host, RC), RC, "GetVolume", []arg{{"InstanceID", "0"}, {"Channel", "Master"}})
	if v, ok := firstMatch(volumeRE, xml, func(r rune) bool { return py.DigitValue(r) >= 0 }); ok {
		fmt.Fprintln(stdout, v)
	} else {
		fmt.Fprintln(stdout, "?")
	}
}

func setVolume(host, level string) {
	ctrl := findService(host, RC)
	v := digitsValue(level)
	if v > 100 {
		v = 100
	}
	mustSoap(ctrl, RC, "SetVolume", []arg{{"InstanceID", "0"}, {"Channel", "Master"},
		{"DesiredVolume", strconv.FormatInt(v, 10)}})
}

func mute(host string, on bool) {
	v := "0"
	if on {
		v = "1"
	}
	mustSoap(findService(host, RC), RC, "SetMute", []arg{{"InstanceID", "0"}, {"Channel", "Master"}, {"DesiredMute", v}})
}
