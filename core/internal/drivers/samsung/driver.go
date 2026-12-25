// Package samsung is the driver for Samsung Tizen TVs (2016 and newer): the Go port of
// the Python samsungtv, which beam ran for them before. It talks to the TV as
// samsungtvws did:
//
//   - REST on the TV's port 8001 for what it is and whether it's on (no pairing needed),
//     and on 8002 (HTTPS) for an app's status and to open one;
//   - the remote control WebSocket on 8002 (wss), which pairs on first use (a prompt on
//     the TV, then a token saved in keys/<tv>.samsung-token), for keys and the app list;
//   - DLNA's RenderingControl on 9197 for the volume and mute, as samsungtv ran dlna.
//
// A session is lazy: status, volume and power need no WebSocket, so they never make the
// pairing prompt appear; a key, the app list or a launch opens it when first needed.
//
// Until every driver is in Go, it says what samsungtv said, but for the commands its hints
// name (cli's voice table holds the "samsungtv: " prefix and its usage lines);
// core/internal/contract/samsung holds it to that. Of what the TV sends, its
// errors repeat only an event's name in a known shape and an HTTP status code (remote.go's
// said), and dlna's what DLNA answered; the TV's tokens are taken out of all that's said on
// stderr or logged (rimokonlog.NoteSecret).
package samsung

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/dlna"
	"github.com/eyadsibai/rimokon/core/internal/shared/follow"
	"github.com/eyadsibai/rimokon/core/internal/shared/jsonv"
	"github.com/eyadsibai/rimokon/core/internal/shared/keypress"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
	"github.com/eyadsibai/rimokon/core/internal/shared/wol"
)

func init() {
	device.Register("samsung", device.Kind{New: New, PairWords: pairWords, WakeOnLAN: true, Ports: []int{8002, 8001}, InfoPort: 8001,
		Name: "Samsung", SetupWords: "Samsung: full control", Key: tokenKey,
		Remote: true, MediaKeys: true, OpensApps: true, AppID: appID, ListsApps: true, YouTube: true})
}

// appID is an app's ID on Tizen: a number, or the package's and the app's names.
var appID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// The TV's ports: REST over HTTP, and REST and the remote WebSocket over TLS.
const (
	infoPort = "8001"
	tlsPort  = "8002"
)

// wakeNote is what on says once the wake packet is out: the TV setting it needs.
const wakeNote = "wake packet sent (needs TV setting: General > Network > Expert Settings > Power On with Mobile)"

// Driver is a Samsung TV as set up (BEAM_TV_<name>="samsung <host> mac=..."), or the one
// SAMSUNGTV_HOST names for this command.
type Driver struct {
	info   device.Info
	name   string // its name in the settings; "" for none (its token is then samsung.samsung-token)
	host   string // its address as set up
	mac    string // its MAC address as set up (Wake-on-LAN)
	sdb    bool   // use an already connected Tizen developer bridge to list apps
	pinned bool   // device.Config.Pinned
	// The TV's ports (tests change them)
	infoPort, tlsPort string
	// The volume and mute, over DLNA (tests change them)
	volume    func(ctx context.Context, host string) (level int, known bool, err error)
	setVolume func(ctx context.Context, host string, level int) error
	setMute   func(ctx context.Context, host string, on bool) error
	// silent: the last PrepareAppLaunch found nothing answering at the TV's address, and had
	// no way to wake it: the launch says it can't reach the TV without asking it again. Set
	// by every PrepareAppLaunch, so a TV that's back is asked. 1 for silent; read and written
	// atomically, for a shared driver (an int32, not an atomic.Bool: PairAt copies the driver).
	silent int32
	at     *spot // where the TV was found
}

// New is the driver for a Samsung TV as set up.
func New(c device.Config) device.Driver {
	return &Driver{info: device.Info{Kind: "samsung", Name: c.Name, Host: c.Host}, name: c.Name, host: c.Host,
		mac: c.Field("mac"), pinned: c.Pinned, sdb: config.FlagOn(c.Field("sdb")), infoPort: infoPort, tlsPort: tlsPort,
		volume: dlna.Volume, setVolume: dlna.SetVolume, setMute: dlna.SetMute, at: &spot{}}
}

// Info says which TV this is.
func (d *Driver) Info() device.Info { return d.info }

// override is SAMSUNGTV_HOST: a Samsung TV given by address, for this command.
func override() string { return config.OtherAddress("samsung") }

// elsewhere says whether SAMSUNGTV_HOST points at another TV than the one set up.
func (d *Driver) elsewhere() bool { return override() != "" && override() != d.host }

// address is the TV to talk to: SAMSUNGTV_HOST, else the one set up.
func (d *Driver) address() (string, error) {
	if h := override(); h != "" {
		return h, nil
	}
	if d.host == "" {
		return "", device.Errorf(device.ErrCantDo, "no TV set up yet. Run: rimokon setup")
	}
	return d.host, nil
}

// Host is the TV's address (device.Locator).
func (d *Driver) Host(ctx context.Context) (string, error) { return d.where(ctx) }

// opened is this TV for what's saved of it.
func (d *Driver) opened() config.OpenedTV {
	return config.OpenedTV{Kind: "samsung", Name: d.name, Host: d.host, MAC: d.mac, At: d.now()}
}

// keep writes the TV's token to file, or does save what takes it away: not once the TV is gone from the
// settings. One for another TV that SAMSUNGTV_HOST names, and a pairing's own, have files of their own.
func (d *Driver) keep(file string, save func() error) (kept bool, err error) {
	if file != d.mainToken() || d.elsewhere() {
		err = save()
		return err == nil, err
	}
	return config.KeepKey(d.opened(), save)
}

// errGone is a pairing whose TV was removed or changed in the settings meanwhile.
var errGone = device.Errorf(device.ErrCantDo, "the TV was removed or changed in the settings meanwhile, so nothing was saved")

// remember saves the TV's address and the MAC address its REST info gives, unless
// SAMSUNGTV_HOST is in use: that one command is about another TV, which mustn't replace
// or add to the one set up.
func (d *Driver) remember(dev *jsonv.Object) {
	if override() != "" {
		return
	}
	mac, _ := dev.Get("wifiMac").(string)
	if err := config.LearnTV(d.opened(), d.host, mac); err != nil && !rimokonlog.NotSaved("samsung", err) {
		rimokonlog.LogSafe("beam-core", "DEBUG", "samsung: couldn't save the TV's address and MAC", osText(err))
	}
}

// Connect opens a session. PairNever checks the saved token on the remote WebSocket.
// Other modes are lazy, so a TV that's off says so in the first request's words.
func (d *Driver) Connect(ctx context.Context, mode device.PairMode) (device.Session, error) {
	d.tighten()
	s := &session{d: d, mode: mode, audioSettings: device.KeptAudioSettings()}
	if mode == device.PairNever {
		if _, err := s.open(ctx); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// Wake turns the TV on with Wake-on-LAN, unless it says it's on already: a TV in standby
// still answers REST, but only Wake-on-LAN (or its remote) wakes it.
func (d *Driver) Wake(ctx context.Context) (string, error) {
	d.tighten()
	h, err := d.address()
	if err != nil {
		return "", err
	}
	// The packet goes by the MAC address, so it's no matter that another TV has the address now
	if in, ok := d.deviceInfo(ctx, h, 2*time.Second); ok && in.dev.Get("PowerState") == "on" && !d.anotherAt(h, in) {
		return "already on", nil
	}
	if err := d.sendWake(h); err != nil {
		return "", err
	}
	return wakeNote, nil
}

func (d *Driver) sendWake(h string) error {
	if d.elsewhere() {
		return device.Errorf(device.ErrCantDo, fmt.Sprintf("the TV at %s isn't on, and Wake-on-LAN needs its MAC "+
			"address, which is only saved for the configured TV (SAMSUNGTV_HOST points elsewhere)", h))
	}
	if d.mac == "" {
		return device.Errorf(device.ErrCantDo, "no MAC address saved yet; run rimokon status once while the TV is on")
	}
	if err := wol.Send(d.mac, h); err != nil {
		return device.Wrap(device.ErrCantDo, err.Error(), err)
	}
	return nil
}

// TurnOff sends the power key, which toggles: so only to a TV whose REST info says it's
// on (one that doesn't answer, or says standby, is "already off"), and never on an answer
// that isn't a device description, which can't say.
func (d *Driver) TurnOff(ctx context.Context) (string, error) {
	return d.turnOff(ctx, device.PairIfNeeded)
}

// TurnOffPaired keeps the already-off check while forbidding a pairing prompt
// from an unattended power-off action.
func (d *Driver) TurnOffPaired(ctx context.Context) (string, error) {
	return d.turnOff(ctx, device.PairNever)
}

func (d *Driver) turnOff(ctx context.Context, mode device.PairMode) (string, error) {
	d.tighten()
	h, err := d.where(ctx)
	if err != nil {
		return "", err
	}
	in, ok := d.deviceInfo(ctx, h, 2*time.Second)
	if !ok {
		return "already off", nil
	}
	if !in.described {
		return "", device.Errorf(device.ErrRefused, fmt.Sprintf("the TV at %s sent an answer that isn't a device "+
			"description, so the power key wasn't sent", h))
	}
	if !poweredOn(in.dev) {
		return "already off", nil
	}
	s := &session{d: d, mode: mode}
	defer s.Close()
	return "", s.press(ctx, "KEY_POWER")
}

// poweredOn says whether a device description says the TV is on. Older TVs leave
// PowerState out, but they answer at all only while they're on.
func poweredOn(dev *jsonv.Object) bool {
	if !dev.Has("PowerState") {
		return true
	}
	return dev.Get("PowerState") == "on"
}

// session is a lazy connection to the TV: the remote WebSocket opens at the first
// request that needs it, and stays open for the rest of the command.
type session struct {
	d       *Driver
	mode    device.PairMode
	ch      *channel
	lastKey time.Time // when the last key went, for the gap the TV needs between keys
	asked   string    // what the user called the app Resolve found, for Launch's failure
	// pairInto is where a pairing saves the token the TV issues ("": the TV's token file)
	pairInto string
	// audioSettings keeps the volume limits while config.toml is being saved
	audioSettings *device.AudioPolicySettings
}

// notReachable is a TV none of whose ports answered.
func notReachable(host string) error {
	return device.Errorf(device.ErrUnreachable, fmt.Sprintf("TV at %s not reachable. Is it on? Try: rimokon on", host))
}

// Status is the TV's name and model and its power state, from REST, then its volume, from
// DLNA. A TV in standby answers REST; its status is then those two lines and ErrOff,
// before the volume (which DLNA wouldn't answer), as samsungtv exited 1 there. It's asked every few
// seconds, so the TV is never looked for at another address here.
func (s *session) Status(ctx context.Context) (device.Status, error) {
	var st device.Status
	h, err := s.d.address()
	if err != nil {
		return st, err
	}
	in, ok := s.d.deviceInfo(ctx, h, 3*time.Second)
	if !ok || !poweredOn(in.dev) { // it starts anew, so a silence before says nothing any more
		pair.Answered(s.d.savedToken(h))
	}
	if !ok {
		return st, notReachable(h)
	}
	if s.d.anotherAt(h, in) {
		return st, follow.ErrAnother
	}
	if config.NormMAC(s.d.mac) == "" { // the one saved is what tells this TV from another
		s.d.remember(in.dev)
	}
	name, model := any("?"), any("")
	if in.dev.Has("name") {
		name = in.dev.Get("name")
	}
	if in.dev.Has("modelName") {
		model = in.dev.Get("modelName")
	}
	st.NotPaired = s.d.notPaired(h, in.dev)
	st.Name = jsonv.Str(name) + " " + jsonv.Str(model)
	var power any = "on"
	if in.dev.Has("PowerState") {
		power = in.dev.Get("PowerState")
	}
	st.Power, st.Answered.Power = jsonv.Str(power), true
	if power != "on" {
		return st, device.Errorf(device.ErrOff, "the TV at "+h+" isn't on")
	}
	if st.Volume, err = s.volumeAt(ctx, h); err != nil {
		return st, err
	}
	st.Answered.Volume = true
	return st, nil
}

// Power turns the TV on (Wake-on-LAN) or off (the power key, checked first).
func (s *session) Power(ctx context.Context, on bool) error {
	var err error
	if on {
		_, err = s.d.Wake(ctx)
	} else {
		_, err = s.d.TurnOff(ctx)
	}
	return err
}

// dlnaErr is the dlna library's failure, said as the dlna tool said it ("dlna: ..."), as
// samsungtv let dlna's own words through.
func dlnaErr(err error) error {
	if err == nil {
		return nil
	}
	return &device.ToolError{Tool: "dlna", Err: err}
}

// Volume is the TV's level, over DLNA. Samsung's remote can't say whether it's muted.
func (s *session) Volume(ctx context.Context) (device.Volume, error) {
	h, err := s.d.where(ctx)
	if err != nil {
		return device.Volume{}, err
	}
	return s.volumeAt(ctx, h)
}

func (s *session) volumeAt(ctx context.Context, h string) (device.Volume, error) {
	level, known, err := s.d.volume(ctx, h)
	if err != nil {
		return device.Volume{}, dlnaErr(err)
	}
	return device.Volume{Level: level, Known: known}, nil
}

// SetVolume sets the level over DLNA, or steps it with the volume keys.
func (s *session) SetVolume(ctx context.Context, c device.VolumeChange) error {
	switch {
	case c.Step > 0:
		return s.arrived(ctx, s.press(ctx, "KEY_VOLUP"))
	case c.Step < 0:
		return s.arrived(ctx, s.press(ctx, "KEY_VOLDOWN"))
	}
	h, err := s.d.where(ctx)
	if err != nil {
		return err
	}
	return s.audioTarget(h).ChangeVolume(ctx, c, 1, s.policyVolume, func(ch device.VolumeChange, _ int, _ bool) error {
		return dlnaErr(s.d.setVolume(ctx, h, ch.To))
	})
}

// Mute mutes or unmutes over DLNA: KEY_MUTE would toggle.
func (s *session) Mute(ctx context.Context, on bool) error {
	h, err := s.d.where(ctx)
	if err != nil {
		return err
	}
	return s.audioTarget(h).MuteVolume(ctx, on, s.policyVolume, func(_ int, _ bool) error {
		return dlnaErr(s.d.setMute(ctx, h, on))
	})
}

// Key presses a remote key: the shared names, or a Samsung KEY_ code.
func (s *session) Key(ctx context.Context, k device.Key) error {
	return s.arrived(ctx, s.press(ctx, keyCode(string(k))))
}

// arrived is err, how sending a key went, or that the TV never had it, when it's a press's. (A single
// command's isn't waited for.)
func (s *session) arrived(ctx context.Context, err error) error {
	if err != nil || s.ch == nil || !keypress.IsPress(ctx) {
		return err
	}
	if err := s.ch.link.Arrived(ctx); err != nil {
		return device.Wrap(device.ErrUnreachable, err.Error(), err)
	}
	return nil
}

// HoldKey lets the TV do its own repeat while the key is down.
func (d *Driver) HoldKey(ctx context.Context, key device.Key, duration time.Duration) error {
	d.tighten()
	s := &session{d: d, mode: device.PairIfNeeded, audioSettings: device.KeptAudioSettings()}
	defer s.Close()
	code := keyCode(string(key))
	return s.policyKey(ctx, code, true, func() error {
		return s.holdKey(ctx, code, duration)
	})
}

func (s *session) holdKey(ctx context.Context, code string, duration time.Duration) error {
	if err := s.checkHeldAudioKey(ctx, code); err != nil {
		return err
	}
	c, err := s.sendKey(ctx, "Press", code)
	if err != nil {
		return s.keyErr(err)
	}
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	}
	// Release even if interrupted, and never reconnect just to release a key.
	err = c.send(remoteKey("Release", code))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	select {
	case <-c.done: // a write to a connection the TV has left can still succeed
		err = errors.Join(err, c.err)
	default:
	}
	if err != nil {
		return device.Wrap(device.ErrUnreachable, "the connection to the TV closed before Rimokon let go of the key", err)
	}
	return nil
}

// Inputs can't be listed: a Samsung TV's remote API has no list of them.
func (s *session) Inputs(ctx context.Context) ([]device.Input, error) {
	return nil, device.Unsupported("list its inputs")
}

// SetInput switches to HDMI n, by its key: the input's ID is "HDMI_<n>".
func (s *session) SetInput(ctx context.Context, in device.Input) error {
	n, ok := cutPrefix(in.ID, "HDMI_")
	if !ok {
		return device.Unsupported("switch to an input by name")
	}
	return s.press(ctx, "KEY_HDMI"+n)
}

// InputMenu opens the TV's source menu (device.InputMenu).
func (s *session) InputMenu(ctx context.Context) error { return s.press(ctx, "KEY_SOURCE") }

// Foreground can't be asked: the remote API doesn't say which app is on screen.
func (s *session) Foreground(ctx context.Context) (device.App, error) {
	return device.App{}, device.Unsupported("say which app is on screen")
}

// Quit isn't in the Go driver yet (samsungtv had no close).
func (s *session) Quit(ctx context.Context, a device.App) error {
	return device.Unsupported("close an app")
}

// NoQuit: beam close says Samsung can't before it asks the TV anything (device.NoQuit).
func (s *session) NoQuit() {}

// Close hangs up the remote WebSocket, if it was opened.
func (s *session) Close() error {
	if s.ch != nil {
		s.ch.close()
		s.ch = nil
	}
	return nil
}

func cutPrefix(s, prefix string) (string, bool) {
	if len(s) > len(prefix) && s[:len(prefix)] == prefix {
		return s[len(prefix):], true
	}
	return "", false
}
