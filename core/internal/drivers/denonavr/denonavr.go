// Package denonavr implements Denon/Marantz AVR IP Control (TCP port 23).
// Commands and events use ASCII with a carriage return as the delimiter.
// See https://assets.denon.com/DocumentMaster/DE/IP_Protocol_AVR-Xx100.pdf.
package denonavr

import (
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/drivers/speaker"
	"github.com/eyadsibai/rimokon/core/internal/shared/netdial"
	"github.com/eyadsibai/rimokon/core/internal/shared/runtime"
)

const (
	DefaultPort      = 23
	gap              = 60 * time.Millisecond
	wakeGap          = time.Second // the AVR protocol requires this after PWON
	operationTimeout = 8 * time.Second
	lockWait         = 2 * time.Second
	replyTimeout     = 750 * time.Millisecond
	writeTimeout     = 5 * time.Second // status events may arrive later than query replies
)

// MatchesMaker limits protocol probes to manufacturers that implement IP Control.
func MatchesMaker(lower string) bool {
	return strings.Contains(lower, "denon") || strings.Contains(lower, "marantz")
}

func init() {
	device.RegisterSpeaker("denon-avr", device.SpeakerKind{New: New, Port: DefaultPort, NativeDB: true, ControlOnly: true,
		Probe: Probe, ProbeName: "Denon/Marantz AV receiver", ProbeMaker: MatchesMaker,
		ValidInput: ValidInput, ValidMode: ValidMode,
		Knock: Knock, Search: "urn:schemas-upnp-org:device:MediaRenderer:1"})
}

// Knock says whether a receiver takes a connection, and sends nothing. It waits its turn as a command does: one
// that another command is connected to is there.
func Knock(ctx context.Context, cfg device.SpeakerConfig) bool {
	sp, err := New(cfg)
	if err != nil {
		return false
	}
	err = sp.(*Speaker).withConn(ctx, func(*connection) error { return nil })
	return err == nil || errors.Is(err, device.ErrBusy)
}

type Speaker struct {
	info device.Info
	port int
}

func New(cfg device.SpeakerConfig) (device.Speaker, error) {
	host, err := speaker.CheckHost(cfg.Host)
	if err != nil {
		return nil, err
	}
	port, err := speaker.Port(cfg, DefaultPort)
	if err != nil {
		return nil, err
	}
	return &Speaker{info: device.Info{Name: cfg.Name, Kind: "denon-avr", Host: host}, port: port}, nil
}

func (s *Speaker) Info() device.Info { return s.info }

func (s *Speaker) address() string {
	return net.JoinHostPort(s.info.Host, strconv.Itoa(s.port))
}

func (s *Speaker) lock(ctx context.Context) (func(), error) {
	dir, err := runtime.Dir("beam-denon")
	if err != nil {
		return nil, err
	}
	key := sha256.Sum256([]byte(s.address()))
	unlock, err := runtime.LockContext(ctx, filepath.Join(dir, fmt.Sprintf("%x.lock", key)), lockWait)
	if errors.Is(err, runtime.ErrBusy) {
		return nil, device.Errorf(device.ErrBusy, "another Rimokon command is using the receiver's IP Control connection")
	}
	return unlock, err
}

var lookupReceiverIPs = netdial.LookupIPAddr
var dialReceiver = (netdial.Dialer{Timeout: replyTimeout}).DialContext

func exactAddress(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsValid() && !ip.IsUnspecified() && !ip.IsMulticast() && ip != netip.AddrFrom4([4]byte{255, 255, 255, 255})
}

// IPv6 scope names and their numeric interface indexes describe the same
// endpoint. Use the index consistently before locking or dialing.
func canonicalAddress(ip netip.Addr) (netip.Addr, bool) {
	ip = ip.Unmap()
	if !exactAddress(ip) {
		return netip.Addr{}, false
	}
	zone := ip.Zone()
	if zone == "" {
		if ip.Is6() && ip.IsLinkLocalUnicast() {
			return netip.Addr{}, false
		}
		return ip, true
	}
	iface, err := net.InterfaceByName(zone)
	if err != nil {
		index, parseErr := strconv.Atoi(zone)
		if parseErr != nil || index <= 0 {
			return netip.Addr{}, false
		}
		iface, err = net.InterfaceByIndex(index)
	}
	if err != nil {
		return netip.Addr{}, false
	}
	return ip.WithZone(strconv.Itoa(iface.Index)), true
}

// Resolve a name once, and use the same canonical literal endpoint for the
// lock and dial. IPv4-mapped and old numeric spellings
// must share the endpoint of their ordinary IPv4 address.
func (s *Speaker) endpoints(ctx context.Context) ([]netip.Addr, error) {
	if ip, ok := netdial.Literal(s.info.Host); ok {
		ip, ok = canonicalAddress(ip)
		if !ok {
			return nil, device.Errorf(device.ErrCantDo, "receiver needs an exact unicast address")
		}
		return []netip.Addr{ip}, nil
	}
	resolved, err := lookupReceiverIPs(ctx, s.info.Host)
	if err != nil {
		return nil, noAnswer(err)
	}
	var out []netip.Addr
	seen := make(map[netip.Addr]bool)
	for _, value := range resolved {
		ip, ok := netip.AddrFromSlice(value.IP)
		if !ok {
			continue
		}
		ip = ip.Unmap()
		if ip.Is6() {
			ip = ip.WithZone(value.Zone)
		}
		ip, ok = canonicalAddress(ip)
		if !ok {
			continue
		}
		if !seen[ip] {
			seen[ip] = true
			out = append(out, ip)
		}
	}
	if len(out) == 0 {
		return nil, noAnswer(errors.New("receiver name has no address"))
	}
	return out, nil
}

func (s *Speaker) pinned(ip netip.Addr) *Speaker {
	endpoint := *s
	endpoint.info.Host = ip.Unmap().String()
	return &endpoint
}

// A hostname may name both addresses of one receiver. Hold its candidate
// endpoint locks in a fixed order to avoid concurrent control of either
// endpoint. Try another address only when the TCP connection itself failed.
func (s *Speaker) withConn(ctx context.Context, fn func(*connection) error) error {
	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()
	ips, err := s.endpoints(ctx)
	if err != nil {
		return err
	}
	ordered := slices.Clone(ips)
	slices.SortFunc(ordered, netip.Addr.Compare)
	var unlocks []func()
	defer func() {
		for i := len(unlocks) - 1; i >= 0; i-- {
			unlocks[i]()
		}
	}()
	for _, ip := range ordered {
		unlock, err := s.pinned(ip).lock(ctx)
		if err != nil {
			return err
		}
		unlocks = append(unlocks, unlock)
	}
	var lastErr error
	for _, ip := range ips {
		if err := ctx.Err(); err != nil {
			return noAnswer(err)
		}
		opened, attemptErr := s.pinned(ip).connected(ctx, fn)
		if opened {
			return attemptErr
		}
		lastErr = attemptErr
	}
	return lastErr
}

// connected is called with the receiver's cross-process lock held. It releases
// the sole client socket before the final pacing interval and never holds a
// socket between commands.
func (s *Speaker) connected(ctx context.Context, fn func(*connection) error) (bool, error) {
	raw, err := dialReceiver(ctx, "tcp", s.address())
	if err != nil {
		return false, noAnswer(err)
	}
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	c := &connection{ctx: ctx, raw: raw, reader: bufio.NewReaderSize(raw, 1024)}
	defer func() {
		stop()
		raw.Close()
		time.Sleep(max(gap, time.Until(c.next)))
	}()
	return true, fn(c)
}

func noAnswer(err error) error {
	return device.Wrap(device.ErrNoAnswer, "receiver didn't answer IP Control; enable Network/IP Control (Always On) and close other control apps (some receivers allow only one client)", err)
}

type connection struct {
	ctx    context.Context
	raw    net.Conn
	reader *bufio.Reader
	next   time.Time
}

// exchange ignores asynchronous lines for other commands and verifies the exact
// response shape. It never retries a write whose effect could be ambiguous.
func (c *connection) exchange(command, prefix string, accept func(string) bool) (string, error) {
	if wait := time.Until(c.next); wait > 0 {
		select {
		case <-c.ctx.Done():
			return "", noAnswer(c.ctx.Err())
		case <-time.After(wait):
		}
	}
	if err := c.ctx.Err(); err != nil {
		return "", noAnswer(err)
	}
	timeout := replyTimeout
	if !strings.HasSuffix(command, "?") {
		timeout = writeTimeout
	}
	deadline := time.Now().Add(timeout)
	if end, ok := c.ctx.Deadline(); ok && end.Before(deadline) {
		deadline = end
	}
	if err := c.raw.SetDeadline(deadline); err != nil {
		return "", noAnswer(err)
	}
	// Wait after the response, not just after the send. The receiver can
	// process a delayed command immediately before returning its response.
	defer func() {
		c.next = time.Now().Add(gap)
		if command == "PWON" {
			c.next = time.Now().Add(wakeGap)
		}
	}()
	if _, err := fmt.Fprint(c.raw, command+"\r"); err != nil {
		return "", noAnswer(err)
	}
	wrong := false
	var readErr error
	for {
		data, err := c.reader.ReadSlice('\r')
		if err != nil {
			readErr = err
			break
		}
		line := strings.TrimLeft(strings.TrimSuffix(string(data), "\r"), "\n")
		// Maximum-volume and quick-select events are not master volume or
		// current surround mode replies.
		if prefix == "MV" && strings.HasPrefix(line, "MVMAX ") ||
			prefix == "MS" && strings.HasPrefix(line, "MSQUICK") {
			continue
		}
		value, ok := strings.CutPrefix(line, prefix)
		if !ok {
			continue
		}
		if accept(value) {
			return value, nil
		}
		wrong = true
	}
	if wrong {
		return "", device.Errorf(device.ErrBadReply, "receiver didn't confirm the requested "+description(prefix))
	}
	return "", noAnswer(readErr)
}

func description(prefix string) string {
	switch prefix {
	case "MV":
		return "volume"
	case "MU":
		return "mute"
	case "PW":
		return "power"
	case "SI":
		return "input"
	default:
		return "sound mode"
	}
}

func (c *connection) query(prefix string, valid func(string) bool) (string, error) {
	return c.exchange(prefix+"?", prefix, valid)
}

func (c *connection) change(prefix, wanted string, valid func(string) bool) error {
	current, err := c.query(prefix, valid)
	if err != nil || current == wanted {
		return err
	}
	_, err = c.exchange(prefix+wanted, prefix, func(v string) bool { return v == wanted })
	return err
}

// MV is an absolute native scale with 80 = 0 dB. MV00 denotes minimum;
// a third digit of 5 represents the half step.
func parseVolume(s string) (device.DecibelVolume, bool) {
	if len(s) != 2 && (len(s) != 3 || s[2] != '5') {
		return device.DecibelVolume{}, false
	}
	if s[0] < '0' || s[0] > '9' || s[1] < '0' || s[1] > '9' {
		return device.DecibelVolume{}, false
	}
	half := int(s[0]-'0')*20 + int(s[1]-'0')*2
	if len(s) == 3 {
		half++
	}
	if half > 196 {
		return device.DecibelVolume{}, false
	}
	return device.DecibelVolume{HalfDB: half - 160, Minimum: half == 0}, true
}

func wireVolume(v device.DecibelVolume) (string, error) {
	if v.Minimum {
		return "00", nil
	}
	if v.HalfDB < -159 || v.HalfDB > 36 {
		return "", device.Errorf(device.ErrCantDo, "volume must be minimum or -79.5 to +18 dB in half steps")
	}
	n := v.HalfDB + 160
	if n%2 == 1 {
		return fmt.Sprintf("%02d5", n/2), nil
	}
	return fmt.Sprintf("%02d", n/2), nil
}

func validVolume(s string) bool { _, ok := parseVolume(s); return ok }
func validMute(s string) bool   { return s == "ON" || s == "OFF" }
func validPower(s string) bool  { return s == "ON" || s == "STANDBY" }

// A value from SI or MS is a bounded, uppercase protocol label. Refuse
// arbitrary text and control sequences. Commands use a finite list below.
func validLabel(s string) bool {
	if len(s) == 0 || len(s) > 25 {
		return false
	}
	for _, r := range s {
		if !(r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune(" .+/-()", r)) {
			return false
		}
	}
	return true
}

func (c *connection) volume() (device.DecibelVolume, error) {
	value, err := c.query("MV", validVolume)
	v, _ := parseVolume(value)
	return v, err
}

func (s *Speaker) VolumeDB(ctx context.Context) (v device.DecibelVolume, err error) {
	err = s.withConn(ctx, func(c *connection) error {
		v, err = c.volume()
		return err
	})
	return
}

func (s *Speaker) audio() device.AudioTarget {
	return device.AudioTarget{Output: "speaker", Info: s.info}
}
func (s *Speaker) SetVolumeDB(ctx context.Context, v device.DecibelVolume) error {
	wanted, err := wireVolume(v)
	if err != nil {
		return err
	}
	send := func() error {
		return s.withConn(ctx, func(c *connection) error { return c.change("MV", wanted, validVolume) })
	}
	if v.Minimum {
		return send()
	}
	return s.audio().NativeVolumeWrite(ctx, send)
}

func (s *Speaker) StepVolumeDB(ctx context.Context, up bool) error {
	send := func() error {
		return s.withConn(ctx, func(c *connection) error {
			v, err := c.volume()
			if err != nil {
				return err
			}
			n := v.HalfDB
			if v.Minimum {
				n = -160
			}
			if up {
				n = min(n+1, 36)
			} else {
				n = max(n-1, -160)
			}
			if n == v.HalfDB {
				return nil
			}
			wanted, _ := wireVolume(device.DecibelVolume{HalfDB: n, Minimum: n == -160})
			_, err = c.exchange("MV"+wanted, "MV", func(v string) bool { return v == wanted })
			return err
		})
	}
	if !up {
		return send()
	}
	return s.audio().NativeVolumeWrite(ctx, send)
}

// The common Speaker API explicitly represents a 0–100 level. Never expose the
// receiver's mechanical scale as a percentage or let a percentage slider set dB.
func (s *Speaker) Volume(context.Context) (device.Volume, error) {
	return device.Volume{}, device.Unsupported("read a percentage volume; use the receiver's dB level")
}
func (s *Speaker) SetVolume(context.Context, device.VolumeChange) error {
	return device.Unsupported("set a percentage volume; use an explicit dB level")
}

func (s *Speaker) Mute(ctx context.Context, on bool) error {
	value := "OFF"
	if on {
		value = "ON"
	}
	send := func() error {
		return s.withConn(ctx, func(c *connection) error { return c.change("MU", value, validMute) })
	}
	if on {
		return send()
	}
	return s.audio().NativeVolumeWrite(ctx, send)
}

func (s *Speaker) Status(ctx context.Context) (st device.SpeakerStatus, err error) {
	st.Receiver = &device.ReceiverStatus{}
	err = s.withConn(ctx, func(c *connection) error {
		// A valid power answer confirms that this is a receiver. Report partial
		// status if a later query is refused; do not invent an answer.
		power, e := c.query("PW", validPower)
		if e != nil {
			return e
		}
		st.Receiver.Power = "off"
		if power == "ON" {
			st.Receiver.Power = "on"
		}
		if v, e := c.volume(); e == nil {
			st.Receiver.Volume = &v
			st.Answered.Volume = true
		}
		if mute, e := c.query("MU", validMute); e == nil {
			st.Volume.Muted = mute == "ON"
			st.Answered.Mute = true
		}
		if v, e := c.query("SI", validLabel); e == nil {
			st.Receiver.Input = v
		}
		if v, e := c.query("MS", validLabel); e == nil {
			st.Receiver.SoundMode = v
		}
		return nil
	})
	return
}

var inputs = strings.Fields("TV CD GAME BD DVD SAT/CBL CBL/SAT SAT VCR V.AUX AUX1 AUX2 AUX3 AUX4 AUX5 AUX6 AUX7 TUNER NET USB IPOD PHONO MPLAY BT HEOS")
var modes = []string{"DIRECT", "PURE DIRECT", "STEREO", "MCH STEREO", "STANDARD", "DOLBY DIGITAL", "DTS SURROUND", "VIRTUAL", "MONO MOVIE", "ROCK ARENA", "JAZZ CLUB", "MATRIX", "VIDEO GAME"}

func validChoice(value string, choices []string) bool {
	for _, choice := range choices {
		if value == choice {
			return true
		}
	}
	return false
}

func ValidInput(value string) bool { return validChoice(value, inputs) }
func ValidMode(value string) bool  { return validChoice(value, modes) }

// Probe recognizes an explicitly addressed AVR by its protocol, never merely
// an open telnet port. It performs no power or audio mutation.
func Probe(ctx context.Context, ip netip.Addr, port int) bool {
	s := &Speaker{info: device.Info{Host: ip.String(), Kind: "denon-avr"}, port: port}
	return s.withConn(ctx, func(c *connection) error {
		if _, err := c.query("PW", validPower); err != nil {
			return err
		}
		_, err := c.volume()
		return err
	}) == nil
}
