// Package roku drives a Roku TV or streaming player over its local ECP HTTP API.
package roku

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/drivers/speaker"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/follow"
	"github.com/eyadsibai/rimokon/core/internal/shared/netdial"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
	"github.com/eyadsibai/rimokon/core/internal/shared/rokuecp"
	"github.com/eyadsibai/rimokon/core/internal/shared/textfmt"
	"github.com/eyadsibai/rimokon/core/internal/shared/wol"
)

const (
	defaultPort    = 8060
	requestTimeout = 4 * time.Second
	maxReply       = 256 << 10
	ControlHelp    = "enable Settings > System > Advanced system settings > Control by mobile apps on the Roku"
)

// Each session pins the first connected ECP endpoint. Subsequent HTTP
// connections cannot resolve the same hostname to a different receiver.
// Disable keep-alive and redirects to avoid replaying remote POST actions.
func newHTTPClient(dial func(context.Context, string, string) (net.Conn, error)) *http.Client {
	var mu sync.Mutex
	var pinned string
	return &http.Client{
		Timeout:       requestTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				mu.Lock()
				defer mu.Unlock()
				if pinned != "" {
					address = pinned
				}
				conn, err := dial(ctx, network, address)
				if err == nil {
					pinned = conn.RemoteAddr().String()
				}
				return conn, err
			},
			DisableKeepAlives:      true,
			DisableCompression:     true,
			MaxResponseHeaderBytes: 64 << 10,
		},
	}
}

type Driver struct {
	cfg   device.Config
	known *follow.Known
}

func init() {
	device.Register("roku", device.Kind{
		New: New, Name: "Roku", SetupWords: "Roku: control over ECP", Ports: []int{defaultPort}, PortFields: []string{"api_port"},
		Remote: true, MediaKeys: true, OpensApps: true, AppID: channelID, ListsApps: true, SaysApp: true, QuickPipe: true,
		YouTube: true, TitleLink: canLinkTitle, WakeOnLAN: true, ControlOnly: true, NoLevel: true, TypesText: true, ConfirmEndpoint: true,
		MissingAppList: "the Roku didn't list its installed channels",
		HDMIApps:       []string{"tvinput.hdmi1", "tvinput.hdmi2", "tvinput.hdmi3", "tvinput.hdmi4"},
		ScreenLabels:   map[string]string{"home": "Home", "tvinput.dtv": "Live TV", "tvinput.cvbs": "AV"},
	})
}
func New(c device.Config) device.Driver { return &Driver{cfg: c, known: known(c)} }
func (d *Driver) Info() device.Info {
	return device.Info{Kind: "roku", Name: d.cfg.Name, Host: d.cfg.Host}
}

func (d *Driver) Host(ctx context.Context) (string, error) { return d.where(ctx, true) }

func rokuHost(host string) (string, error) {
	valid, err := speaker.CheckHost(host)
	if err != nil {
		return "", device.Errorf(device.ErrCantDo, "Roku host must be a plain hostname or IP address")
	}
	return valid, nil
}

func (d *Driver) endpoint(ctx context.Context, look bool) (*session, error) {
	host, err := d.where(ctx, look)
	if err != nil {
		return nil, err
	}
	return d.endpointAt(host)
}

func (d *Driver) endpointAt(host string) (*session, error) {
	host, err := rokuHost(host)
	if err != nil {
		return nil, err
	}
	port := defaultPort
	if p := d.cfg.Field("api_port"); p != "" {
		port, err = strconv.Atoi(p)
		if err != nil || port < 1 || port > 65535 {
			return nil, device.Errorf(device.ErrCantDo, "Roku api_port must be from 1 to 65535")
		}
	}
	s := &session{
		d: d, host: host, audioSettings: device.KeptAudioSettings(),
		base: (&url.URL{Scheme: "http", Host: net.JoinHostPort(host, strconv.Itoa(port))}).String(),
	}
	s.client = newHTTPClient(func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := netdial.Dialer{Timeout: requestTimeout}.DialContext(ctx, network, address)
		if err == nil {
			at, _, _ := net.SplitHostPort(conn.RemoteAddr().String())
			s.reached.Store(at)
		}
		return conn, err
	})
	return s, nil
}

func (s *session) request(ctx context.Context, method, path string, query url.Values, target any) error {
	link := s.base + path
	if len(query) > 0 {
		link += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, link, nil)
	if err != nil {
		return device.Errorf(device.ErrCantDo, "invalid Roku request")
	}
	resp, err := s.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// A transport error can contain the full URL (literal text or video
		// IDs) or part of a malformed device reply. Keep the safe failure kind.
		return device.Errorf(device.ErrUnreachable, "the Roku at "+s.host+" didn't answer")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden {
		return device.Errorf(device.ErrRefused, ControlHelp)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return device.Errorf(device.ErrRefused, fmt.Sprintf("the Roku refused the request (HTTP %d)", resp.StatusCode))
	}
	if target == nil {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxReply+1))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || len(body) > maxReply || xml.Unmarshal(body, target) != nil {
		return device.Errorf(device.ErrBadReply, "the Roku sent an invalid reply")
	}
	return nil
}

func (s *session) readReceiver(ctx context.Context) (rokuecp.Info, error) {
	var r rokuecp.Info
	if err := s.request(ctx, http.MethodGet, "/query/device-info", nil, &r); err != nil {
		return r, err
	}
	if !r.Valid() {
		return r, device.Errorf(device.ErrBadReply, "the selected address did not identify a Roku receiver")
	}
	if saved := s.d.cfg.Field("mac"); saved != "" && !r.MatchesMAC(rokuecp.ValidMAC(saved)) {
		return r, device.Errorf(device.ErrCantDo, "the address belongs to a different Roku; run rimokon setup")
	}
	return r, nil
}

type session struct {
	d          *Driver
	host, base string
	info       rokuecp.Info
	client     *http.Client

	reached       atomic.Value // the address that answered, a string
	audioSettings *device.AudioPolicySettings
}

// WarnOnInvalidConfig has rimokon pipe told when config.toml can't be read (device.SettingsWarner).
func (s *session) WarnOnInvalidConfig(w io.Writer, prefix string) {
	s.audioSettings.WarnOnInvalidConfig(w, prefix)
}

func (d *Driver) Connect(ctx context.Context, _ device.PairMode) (device.Session, error) {
	return d.open(ctx, true)
}

func (d *Driver) open(ctx context.Context, look bool) (device.Session, error) {
	s, err := d.endpoint(ctx, look)
	if err != nil {
		return nil, err
	}
	s.info, err = s.readReceiver(ctx)
	if err != nil {
		return nil, err
	}
	return s, nil
}
func (s *session) Close() error {
	s.client.CloseIdleConnections()
	return nil
}

// currentReceiver refuses a replacement that no longer reports the identity
// observed at connect, even when a profile has not saved its MAC yet. ECP
// device-info is an unauthenticated claim, so this guards against accidental
// endpoint replacement, but does not authenticate the receiver. Without an
// initial claim there is no identity to compare before a remote action.
func (s *session) currentReceiver(ctx context.Context) (rokuecp.Info, error) {
	expected := s.info.MAC()
	if expected == "" {
		return rokuecp.Info{}, device.Errorf(device.ErrCantDo, "the Roku didn't report a valid MAC address; reconnect when it does")
	}
	r, err := s.readReceiver(ctx)
	if err != nil {
		return r, err
	}
	if !r.MatchesMAC(expected) {
		return r, device.Errorf(device.ErrCantDo, "the Roku identity changed; reconnect or run rimokon setup")
	}
	return r, nil
}

// Identity reads the actual receiver's MAC for setup, without using the prior
// occupant's saved MAC to hide the answer.
func (d *Driver) Identity(ctx context.Context) string {
	copy := *d
	// Preserve the configured ECP port while dropping only the prior identity.
	copy.cfg.Fields = map[string]string{"api_port": d.cfg.Field("api_port")}
	s, err := copy.endpointAt(copy.cfg.Host)
	if err != nil {
		return ""
	}
	defer s.Close()
	r, err := s.readReceiver(ctx)
	if err != nil {
		return ""
	}
	if saved := rokuecp.ValidMAC(d.cfg.Field("mac")); r.MatchesMAC(saved) {
		return saved
	}
	return r.MAC()
}

func (d *Driver) Pair(ctx context.Context, _ io.Writer) (string, error) {
	s, err := d.Connect(ctx, device.PairNever)
	if err != nil {
		return "", err
	}
	defer s.Close()
	return "Roku needs no pairing", nil
}

func (s *session) Status(ctx context.Context) (device.Status, error) {
	r := s.info
	name := textfmt.Printable(r.Name)
	if name == "" {
		name = textfmt.Printable(r.Friendly)
	}
	model := textfmt.Printable(r.Model)
	if name == "" {
		name = model
	} else if model != "" && !strings.Contains(strings.ToLower(name), strings.ToLower(model)) {
		name += " (" + model + ")"
	}
	st := device.Status{Name: name, Power: "on", Answered: device.Answered{Power: true}}
	// Never learn through an environment override to another address, and never
	// adopt an unconfigured receiver as a side effect of an ordinary status call.
	if s.d.cfg.Name != "" && !s.d.elsewhere() && s.d.cfg.Field("mac") == "" && r.MAC() != "" {
		if err := config.SaveEndpointMAC(s.d.cfg.Kind, s.d.cfg.Name, s.d.cfg.Host, s.d.cfg.Field("api_port"), r.MAC()); err != nil {
			rimokonlog.LogSafe("rimokon", "DEBUG", "roku: couldn't save the receiver's MAC address", "")
		}
	}
	if !r.On() {
		st.Power = "standby"
		return st, device.ErrOff
	}
	a, err := s.Foreground(ctx)
	if err != nil {
		return st, err
	}
	st.App, st.Answered.App = a.ID, true
	if st.App == "" {
		st.App = "home"
	}
	if r.IsTV() {
		if input, ok := inputByApp[a.ID]; ok {
			st.Input = input.Label
		}
	}
	return st, nil
}
func (s *session) PowerOn(ctx context.Context) (bool, error) {
	r, err := s.currentReceiver(ctx)
	return r.On(), err
}

// ConnectedEndpoint is the address of the Roku that answered, which can be another than the saved one.
func (s *session) ConnectedEndpoint() string {
	reached, _ := s.reached.Load().(string)
	if reached == "" {
		return ""
	}
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(s.base, "http://"))
	return net.JoinHostPort(reached, port)
}

func (s *session) PollEvery() time.Duration { return 2 * time.Second }

func (s *session) Power(ctx context.Context, on bool) error {
	if !s.info.IsTV() {
		if on {
			return nil
		}
		return device.Errorf(device.ErrCantDo, "a Roku streaming player has no power of its own")
	}
	key := "PowerOff"
	if on {
		key = "PowerOn"
	}
	return s.press(ctx, "keypress", key)
}

func (d *Driver) Wake(ctx context.Context) (string, error) {
	s, err := d.endpoint(ctx, true)
	if err != nil {
		return "", err
	}
	defer s.Close()
	s.info, err = s.readReceiver(ctx)
	if err == nil {
		if !s.info.IsTV() {
			return "this Roku streaming player is always on", nil
		}
		return "asked the TV to turn on", s.Power(ctx, true)
	}
	// Only a network failure permits WOL. A refusal or identity mismatch
	// must never turn into a broadcast to a possibly unrelated receiver.
	if !errors.Is(err, device.ErrUnreachable) || ctx.Err() != nil || d.elsewhere() {
		return "", err
	}
	mac := rokuecp.ValidMAC(d.cfg.Field("mac"))
	if mac == "" {
		return "", device.Errorf(device.ErrCantDo, "the Roku didn't answer and no MAC is saved; run rimokon setup while it is on")
	}
	if err := wol.Send(mac, s.host); err != nil {
		return "", device.Wrap(device.ErrCantDo, "couldn't send the Roku wake packet", err)
	}
	return "sent a wake packet to the Roku", nil
}

func (d *Driver) ToolCommand(ctx context.Context, verb string, args []string, out io.Writer) error {
	if verb != "find" {
		return device.Unsupported("run this Roku command")
	}
	asJSON := len(args) == 1 && args[0] == "--json"
	if len(args) != 0 && !asJSON {
		return device.Errorf(device.ErrCantDo, "usage: rimokon tv find [--json]")
	}
	nets, err := discover.Networks()
	if err != nil {
		return err
	}
	found, _, err := discover.Find(ctx, nets)
	if err != nil {
		return err
	}
	type entry struct {
		IP    string `json:"ip"`
		Name  string `json:"name"`
		Model string `json:"model"`
	}
	list := []entry{}
	for _, d := range found {
		if d.Kind == "roku" {
			list = append(list, entry{d.IP, d.Name, d.Model})
		}
	}
	if asJSON {
		return json.NewEncoder(out).Encode(list)
	}
	for _, d := range list {
		fmt.Fprintf(out, "%s  %s  %s\n", d.IP, d.Name, d.Model)
	}
	return nil
}
