// Package dlna is a small UPnP/DLNA client and HTTP Range server: a library for the
// drivers (Volume, SetVolume, GetMute, SetMute, State, Seek), and the dlna tool (Main), the
// Go port of the Python dlna, gone since, as is the copy the Python cast had (dlna.py).
//
// The library returns errors and never exits; an error's text is what the dlna tool says
// after "dlna: ". Main's output, exit codes and what it sends the TV are the Python one's,
// held to them by core/internal/contract/dlna.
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

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/netdial"
)

// The services Beam uses.
const (
	AVT = "urn:schemas-upnp-org:service:AVTransport:1"
	RC  = "urn:schemas-upnp-org:service:RenderingControl:1"
)

const usage = `dlna — talk to any DLNA/UPnP TV (LG, Samsung, ...).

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
  sudo ufw allow from <tv-ip> to any port 8765      (or just: rimokon firewall)
`

var stdout io.Writer = os.Stdout

// Main runs dlna with its arguments (without the program name) and returns the exit code.
// A failure is said as the Python one's sys.exit(f"dlna: {msg}"): "dlna: <msg>", exit 1.
func Main(args []string) int {
	if err := run(context.Background(), args); err != nil {
		if errors.Is(err, errUsage) {
			fmt.Fprint(stdout, usage)
			if len(args) > 0 && (args[0] == "-h" || args[0] == "--help") {
				return 0
			}
			return 2
		}
		fmt.Fprintf(os.Stderr, "dlna: %s\n", err)
		var legacy config.LegacyConfig
		if errors.As(err, &legacy) {
			return config.LegacyConfigExit
		}
		return 1
	}
	return 0
}

// errUsage is run's answer to arguments it doesn't take: Main prints the usage.
var errUsage = errors.New("usage")

func run(ctx context.Context, a []string) error {
	if len(a) > 0 && (a[0] == "-h" || a[0] == "--help") {
		return errUsage
	}
	// the port is read first, whatever the command, as the Python one reads it on import
	port, err := readPort()
	if err != nil {
		return err
	}
	switch {
	case (len(a) == 3 || len(a) == 4) && a[0] == "cast":
		subs := ""
		if len(a) == 4 {
			subs = a[3]
		}
		return cast(ctx, a[1], a[2], subs, port)
	case len(a) == 2 && a[0] == "state":
		ctrl, err := findService(ctx, a[1], AVT, port)
		if err != nil {
			return err
		}
		fmt.Fprintln(stdout, transportState(ctx, ctrl))
	case len(a) == 3 && a[0] == "seek":
		t, ok := secs(a[2])
		if !ok {
			return fmt.Errorf("can't read %s as a time; use seconds or H:MM:SS", py.Repr(a[2]))
		}
		return seek(ctx, a[1], t, port)
	case len(a) >= 1 && a[0] == "volume" && (len(a) == 2 || len(a) == 3 && py.IsDigits(a[2])):
		if len(a) == 3 {
			target := toolAudioTarget(a[1])
			change := device.VolumeChange{To: clampVolume(digitsValue(a[2]))}
			return target.ChangeVolume(ctx, change, 1, policyVolumeAt(a[1], port), func(ch device.VolumeChange, _ int, _ bool) error {
				return setVolume(ctx, a[1], ch.To, port)
			})
		}
		v, err := volumeText(ctx, a[1], port)
		if err != nil {
			return err
		}
		fmt.Fprintln(stdout, v)
	case len(a) == 3 && a[0] == "mute" && (a[2] == "on" || a[2] == "off"):
		target := toolAudioTarget(a[1])
		on := a[2] == "on"
		return target.MuteVolume(ctx, on, policyVolumeAt(a[1], port), func(_ int, _ bool) error {
			return setMute(ctx, a[1], on, port)
		})
	default:
		return errUsage
	}
	return nil
}

// Compatibility tool commands have their own direct entry point; guard
// those mutations too. Library operations remain under their driver's guard.
func toolAudioTarget(host string) device.AudioTarget {
	return device.AudioTarget{Output: "tv", Info: device.Info{Kind: "dlna", Host: host}}
}

func policyVolumeAt(host string, port int) func(context.Context) (device.Volume, error) {
	return func(ctx context.Context) (device.Volume, error) {
		text, err := volumeText(ctx, host, port)
		if err != nil || text == "?" {
			return device.Volume{}, err
		}
		n := digitsValue(text)
		return device.Volume{Level: int(n), Known: n >= 0 && n <= 100}, nil
	}
}

// readPort is $DLNA_PORT or the setting, 8765 by default: the TCP port the TV fetches
// from and the UDP port discovery replies come back to.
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
func hostAddresses(ctx context.Context, host string) map[string]bool {
	out := map[string]bool{host: true}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if ips, err := netdial.LookupIPAddr(ctx, host); err == nil {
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

// ErrDiscoveryTimeout is a missing SSDP reply, rather than an invalid description
// or a service the TV explicitly doesn't offer.
var ErrDiscoveryTimeout = errors.New("didn't answer DLNA discovery. Is the TV on? If it is, the firewall is\n" +
	"probably dropping the reply. Fix it once with:  rimokon firewall")

// cutShort is a step that failed as its time ran out: it says what the step said, and is the
// context's error for errors.Is.
type cutShort struct {
	why string
	ctx error
}

func (e *cutShort) Error() string { return e.why }
func (e *cutShort) Unwrap() error { return e.ctx }

// search asks a TV for its description, and gives its reply. Searches for several TVs run at
// once, on the one socket (see replies).
func search(ctx context.Context, host, st string, port int, addrs map[string]bool) ([]byte, error) {
	dst, err := netdial.ResolveUDP4(ctx, net.JoinHostPort(host, "1900")) // may take long
	if err != nil {
		why := fmt.Sprintf("can't find %s: %s", host, reasonFor(err))
		if ctx.Err() != nil { // the search's time was up: worded as the lookup's, it's still that
			return nil, &cutShort{why, ctx.Err()}
		}
		return nil, errors.New(why)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	a := &asking{addrs: addrs, st: st, got: make(chan []byte, 1)}
	conn, done, err := share(port, a)
	if err != nil {
		return nil, fmt.Errorf("can't open a UDP socket: %v", err)
	}
	defer done()
	req := "M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\n" +
		"MX: 2\r\nST: " + st + "\r\n\r\n"
	if _, err := conn.WriteToUDP([]byte(req), dst); err != nil {
		return nil, device.Wrap(device.ErrUnreachable, fmt.Sprintf("can't reach %s: %s", host, reasonFor(err)), err)
	}
	again, sent := repeats(ctx)
	defer again.Stop()
	wait := time.NewTimer(3 * time.Second)
	defer wait.Stop()
	for sent(); ; {
		select {
		case raw := <-a.got:
			return raw, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-wait.C:
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("%s %w", host, ErrDiscoveryTimeout)
		case <-again.C:
			if _, err := conn.WriteToUDP([]byte(req), dst); err == nil {
				sent()
			}
		}
	}
}

// findService asks the TV for its description with unicast SSDP (a stateful firewall
// lets the reply in), then returns the control URL of service st. The reply comes back to
// UDP port, or to any port when another program has that one.
func findService(ctx context.Context, host, st string, port int) (string, error) {
	addrs := hostAddresses(ctx, host)
	loc, err := searchDescription(ctx, host, st, port, addrs)
	if err != nil {
		return "", err
	}
	ctrl, _, err := readService(ctx, host, st, loc, addrs)
	return ctrl, err
}

func searchDescription(ctx context.Context, host, st string, port int, addrs map[string]bool) (string, error) {
	raw, err := search(ctx, host, st, port, addrs)
	if err != nil {
		return "", err
	}
	loc0, ok := location(py.DecodeIgnore(raw))
	if !ok {
		return "", errors.New("DLNA reply had no description URL")
	}
	loc := tvURL(loc0, addrs)
	if loc == "" {
		return "", fmt.Errorf("the TV's description URL isn't on %s: %s", host, py.Head(loc0, 200))
	}
	return loc, nil
}

// readService returns the description as well, so a caster can verify which
// renderer supplied the control URL without fetching the description twice.
func readService(ctx context.Context, host, st, loc string, addrs map[string]bool) (string, []byte, error) {
	data, err := fetch(ctx, "GET", loc, nil, nil, 5*time.Second, replyLimit)
	if err != nil {
		return "", nil, fmt.Errorf("couldn't read the TV's description at %s (%w)", py.Head(loc, 200), err)
	}
	xml := py.DecodeIgnore(data)
	for _, svc := range between(xml, "<service>", "</service>", false, true) {
		if !strings.Contains(svc, st) {
			continue
		}
		ctrls := between(svc, "<controlURL>", "</controlURL>", true, false)
		if len(ctrls) == 0 {
			return "", nil, errors.New("the TV's description has a service with no controlURL")
		}
		ctrl := py.Strip(ctrls[0])
		joined, err := py.Join(loc, ctrl)
		if err != nil {
			return "", nil, fmt.Errorf("the TV's control URL isn't on %s: %s", host, py.Head(ctrl, 200))
		}
		url := tvURL(joined, addrs)
		if url == "" {
			return "", nil, fmt.Errorf("the TV's control URL isn't on %s: %s", host, py.Head(ctrl, 200))
		}
		return url, data, nil
	}
	parts := strings.Split(st, ":")
	name := st
	if len(parts) >= 2 {
		name = parts[len(parts)-2]
	}
	return "", nil, errors.New("the TV doesn't offer " + name)
}

// ---------- SOAP ----------

type arg struct{ k, v string }

// soap sends one UPnP action and returns the reply. err is what the Python one's die()
// would say: "TV rejected X: <body>" or "TV didn't answer X: <why>".
func soap(ctx context.Context, ctrl, service, action string, args []arg, timeout time.Duration) (string, error) {
	var body strings.Builder
	for _, a := range args {
		fmt.Fprintf(&body, "<%s>%s</%s>", a.k, a.v, a.k)
	}
	env := `<?xml version="1.0" encoding="utf-8"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" ` +
		`s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body>` +
		"<u:" + action + ` xmlns:u="` + service + `">` + body.String() + "</u:" + action + "></s:Body></s:Envelope>"
	data, err := fetch(ctx, "POST", ctrl, []byte(env), map[string]string{
		"Content-Type": `text/xml; charset="utf-8"`, "Soapaction": `"` + service + "#" + action + `"`,
	}, timeout, replyLimit)
	if err != nil {
		var he *httpError
		if errors.As(err, &he) {
			return "", &rejected{fmt.Sprintf("TV rejected %s: %s", action, py.Head(py.DecodeIgnore(he.body), 300)), he}
		}
		return "", fmt.Errorf("TV didn't answer %s: %w", action, err)
	}
	return py.DecodeIgnore(data), nil
}

// call is one action on service st of the TV at host, found first: the reply, or what
// went wrong.
func call(ctx context.Context, host, st, action string, args []arg, port int) (string, error) {
	ctrl, err := findService(ctx, host, st, port)
	if err != nil {
		return "", err
	}
	return soap(ctx, ctrl, st, action, args, 10*time.Second)
}

var (
	stateRE    = regexp.MustCompile(`<CurrentTransportState>([^<]*)</CurrentTransportState>`)
	volumeRE   = regexp.MustCompile(`<CurrentVolume>([^<]*)</CurrentVolume>`)
	muteRE     = regexp.MustCompile(`<CurrentMute>\s*([^<\s]*)\s*</CurrentMute>`)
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

func transportState(ctx context.Context, ctrl string) string {
	xml, _ := soap(ctx, ctrl, AVT, "GetTransportInfo", []arg{{"InstanceID", "0"}}, 5*time.Second)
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
func position(ctx context.Context, ctrl string) (pos int64, posOK bool, total int64, totalOK bool) {
	xml, _ := soap(ctx, ctrl, AVT, "GetPositionInfo", []arg{{"InstanceID", "0"}}, 5*time.Second)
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

func seek(ctx context.Context, host string, t int64, port int) error {
	_, err := call(ctx, host, AVT, "Seek", []arg{{"InstanceID", "0"}, {"Unit", "REL_TIME"}, {"Target", hms(t)}}, port)
	return err
}

// volumeText is the volume as the TV wrote it (digits, in any script), "?" when its reply
// has none.
func volumeText(ctx context.Context, host string, port int) (string, error) {
	xml, err := call(ctx, host, RC, "GetVolume", []arg{{"InstanceID", "0"}, {"Channel", "Master"}}, port)
	if err != nil {
		return "", err
	}
	if v, ok := firstMatch(volumeRE, xml, func(r rune) bool { return py.DigitValue(r) >= 0 }); ok {
		return v, nil
	}
	return "?", nil
}

// clampVolume is a level as the TV is sent it: 0 to 100.
func clampVolume(v int64) int {
	return int(max(0, min(100, v)))
}

func setVolume(ctx context.Context, host string, level, port int) error {
	_, err := call(ctx, host, RC, "SetVolume", []arg{{"InstanceID", "0"}, {"Channel", "Master"},
		{"DesiredVolume", strconv.Itoa(level)}}, port)
	return err
}

func setMute(ctx context.Context, host string, on bool, port int) error {
	v := "0"
	if on {
		v = "1"
	}
	_, err := call(ctx, host, RC, "SetMute", []arg{{"InstanceID", "0"}, {"Channel", "Master"}, {"DesiredMute", v}}, port)
	return err
}

// ---------- the library ----------

// Volume is the TV's volume (RenderingControl's GetVolume); known is false when its
// reply has no level.
func Volume(ctx context.Context, host string) (level int, known bool, err error) {
	port, err := readPort()
	if err != nil {
		return 0, false, err
	}
	v, err := volumeText(ctx, host, port)
	if err != nil || v == "?" {
		return 0, false, err
	}
	return clampVolume(digitsValue(v)), true, nil
}

// VolumeForPolicy retains whether the device reported a valid 0-100 level.
// The ordinary Volume API clamps out-of-range replies for display compatibility.
func VolumeForPolicy(ctx context.Context, host string) (device.Volume, error) {
	port, err := readPort()
	if err != nil {
		return device.Volume{}, err
	}
	return policyVolumeAt(host, port)(ctx)
}

// VolumeText is the TV's volume as the dlna tool prints it: the digits of its
// CurrentVolume, or "?" when its reply has none.
func VolumeText(ctx context.Context, host string) (string, error) {
	port, err := readPort()
	if err != nil {
		return "", err
	}
	return volumeText(ctx, host, port)
}

// Usage is the dlna tool's help, which it prints for arguments it doesn't take.
func Usage() string { return usage }

// CheckPort is what the dlna tool says of DLNA_PORT before anything else, nil when it's
// a port.
func CheckPort() error {
	_, err := readPort()
	return err
}

// SetVolume sets the TV's volume to level, held to 0-100.
func SetVolume(ctx context.Context, host string, level int) error {
	port, err := readPort()
	if err != nil {
		return err
	}
	return setVolume(ctx, host, clampVolume(int64(level)), port)
}

// GetMute says whether the TV is muted (RenderingControl's GetMute).
func GetMute(ctx context.Context, host string) (bool, error) {
	port, err := readPort()
	if err != nil {
		return false, err
	}
	xml, err := call(ctx, host, RC, "GetMute", []arg{{"InstanceID", "0"}, {"Channel", "Master"}}, port)
	if err != nil {
		return false, err
	}
	return parseMute(xml)
}

func parseMute(xml string) (bool, error) {
	if m := muteRE.FindStringSubmatch(xml); m != nil {
		switch py.Lower(m[1]) {
		case "1", "true", "yes":
			return true, nil
		case "0", "false", "no":
			return false, nil
		}
	}
	return false, errors.New("the TV's GetMute reply has no CurrentMute")
}

// SetMute mutes the TV, or unmutes it.
func SetMute(ctx context.Context, host string, on bool) error {
	port, err := readPort()
	if err != nil {
		return err
	}
	return setMute(ctx, host, on, port)
}

// State is the TV's player state (PLAYING, STOPPED, ...), "?" when it doesn't say.
func State(ctx context.Context, host string) (string, error) {
	port, err := readPort()
	if err != nil {
		return "", err
	}
	ctrl, err := findService(ctx, host, AVT, port)
	if err != nil {
		return "", err
	}
	return transportState(ctx, ctrl), nil
}

// Seek jumps to a point in what the TV plays, in seconds from the start; a negative one
// is refused.
func Seek(ctx context.Context, host string, to time.Duration) error {
	if to < 0 {
		return fmt.Errorf("can't seek to %v, before the start", to)
	}
	port, err := readPort()
	if err != nil {
		return err
	}
	return seek(ctx, host, int64(to/time.Second), port)
}
