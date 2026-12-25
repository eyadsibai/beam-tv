// Package cec is the driver for a TV this computer is plugged into, over HDMI-CEC: power,
// volume, keys and switching the TV to this computer, through libcec's cec-client (Linux
// only), with no network. It's a port of cectv, and says what cectv said, byte for byte.
package cec

import (
	"context"
	"errors"
	"fmt"
	"io"
	goruntime "runtime"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/keypress"
	"github.com/eyadsibai/rimokon/core/internal/shared/textfmt"
)

func init() {
	device.Register("cec", device.Kind{New: New, NoNetwork: true, NoLevel: true, ExplicitTarget: ExplicitTarget,
		Name: "HDMI-CEC", SetupWords: "the TV this computer is plugged into: power, input, volume, keys",
		Remote: true, MediaKeys: true, QuickPipe: true})
}

// Driver is a TV over HDMI-CEC, as set up: BEAM_TV_<name>="cec <adapter> [addr=<0-14>]".
type Driver struct {
	info              device.Info
	addr              string // addr= as set up
	configuredAdapter bool   // inventory ignores the command-wide adapter override
	waits             waits
}

// New is the driver for a TV over HDMI-CEC as set up.
func New(c device.Config) device.Driver {
	return &Driver{info: device.Info{Kind: "cec", Name: c.Name, Host: c.Host}, addr: c.Field("addr"),
		waits: waitsNow()}
}

// Info says which TV this is.
func (d *Driver) Info() device.Info { return d.info }

// goos is the system this runs on: a variable for the tests alone.
var goos = goruntime.GOOS

// Supported is cectv's refusal off Linux (device.Supporter): libcec's cec-client is Linux only.
func (d *Driver) Supported() error {
	if goos != "linux" {
		return device.Errorf(device.ErrCantDo, "HDMI-CEC needs Linux (libcec's cec-client); it isn't supported on macOS")
	}
	return nil
}

// adapter is the port to open: CECTV_ADAPTER, else the TV's, else auto (the first one
// cec-client finds). One that isn't a port's name (or starts with "-") is refused.
func (d *Driver) adapter() (string, error) {
	a := ""
	if !d.configuredAdapter {
		a = config.OtherAddress("cec")
	}
	if a == "" {
		a = d.info.Host
	}
	if a == "" {
		a = "auto"
	}
	if !adapterRE.MatchString(a) {
		return "", device.Errorf(device.ErrCantDo, textfmt.Repr(a)+" isn't an adapter cec-client knows; see: rimokon adapters")
	}
	return a, nil
}

// tvAddress is the TV's CEC logical address (addr=, read as Python's int(a, 0)): 0, the
// TV, unless set.
func (d *Driver) tvAddress() (int, error) {
	a := d.addr
	if a == "" {
		a = "0"
	}
	n, ok := pyIntBase0(a)
	if !ok || n < 0 || n > 14 {
		return 0, device.Errorf(device.ErrCantDo, fmt.Sprintf("addr=%s isn't a CEC logical address (0-14; the TV is 0)", a))
	}
	return n, nil
}

// ExplicitTarget returns the same adapter and logical address used by the
// CEC power command. Coordinated receiver power requires an explicit adapter:
// auto can resolve to a different device between a wake and a standby.
func ExplicitTarget(host, addr string) (string, int, error) {
	d := Driver{info: device.Info{Host: host}, addr: addr}
	adapter, err := d.adapter()
	if err != nil {
		return "", 0, err
	}
	if strings.EqualFold(adapter, "auto") {
		return "", 0, device.Errorf(device.ErrCantDo, "linked AVR power needs an explicit CEC adapter")
	}
	logical, err := d.tvAddress()
	return adapter, logical, err
}

// pyIntBase0 is Python's int(s, 0): white space around, a sign, a 0x, 0o or 0b prefix (or
// none: decimal, without leading zeros), _ between digits.
func pyIntBase0(s string) (int, bool) {
	t := textfmt.Strip(s)
	neg := false
	if t != "" && (t[0] == '+' || t[0] == '-') {
		neg, t = t[0] == '-', t[1:]
	}
	base := 10
	if len(t) > 1 && t[0] == '0' {
		switch t[1] {
		case 'x', 'X':
			base = 16
		case 'o', 'O':
			base = 8
		case 'b', 'B':
			base = 2
		}
		if base != 10 {
			t = t[2:]
			t = strings.TrimPrefix(t, "_") // 0x_1f
		}
	}
	if t == "" || t[0] == '_' || t[len(t)-1] == '_' || strings.Contains(t, "__") {
		return 0, false
	}
	n, first, digits, zeros := 0, -1, 0, true
	for _, r := range t {
		if r == '_' {
			continue
		}
		v := -1
		switch {
		case base == 10:
			v = textfmt.DigitValue(r)
		case r >= '0' && r <= '9':
			v = int(r - '0')
		case r >= 'a' && r <= 'f':
			v = int(r-'a') + 10
		case r >= 'A' && r <= 'F':
			v = int(r-'A') + 10
		}
		if v < 0 || v >= base {
			return 0, false
		}
		if first < 0 {
			first = v
		}
		zeros = zeros && v == 0
		digits++
		if n < 1<<40 {
			n = n*base + v
		}
	}
	if base == 10 && digits > 1 && first == 0 && !zeros {
		return 0, false // 010: Python takes no leading zeros
	}
	if neg {
		n = -n
	}
	return n, true
}

// Wake turns the TV on (device.Waker), through `cec-client -s`.
func (d *Driver) Wake(ctx context.Context) (string, error) {
	tv, err := d.tvAddress()
	if err != nil {
		return "", err
	}
	if _, err := d.runOnce(ctx, fmt.Sprintf("on %x", tv), d.waits.command); err != nil {
		return "", err
	}
	return "asked the TV to turn on", nil
}

// TurnOff puts the TV in standby (device.PowerOff), through `cec-client -s`.
func (d *Driver) TurnOff(ctx context.Context) (string, error) {
	tv, err := d.tvAddress()
	if err != nil {
		return "", err
	}
	if _, err := d.runOnce(ctx, fmt.Sprintf("standby %x", tv), d.waits.command); err != nil {
		return "", err
	}
	return "asked the TV to go to standby", nil
}

// ActiveSource switches the TV to this computer (device.ActiveSourcer): over HDMI-CEC
// that's the only input there is to pick (design #102, Q4).
func (d *Driver) ActiveSource(ctx context.Context, args []string) (string, error) {
	if len(args) > 0 {
		return "", device.Errorf(device.ErrCantDo, "over HDMI-CEC, input switches the TV to this computer: rimokon input")
	}
	if _, err := d.runOnce(ctx, "as", d.waits.active); err != nil {
		return "", err
	}
	return "the TV is showing this computer", nil
}

// CheckKeys checks every key's name before any is sent (device.KeyChecker).
func (d *Driver) CheckKeys(ks []device.Key) error {
	for _, k := range ks {
		if _, err := keyCode(string(k)); err != nil {
			return err
		}
	}
	return nil
}

// Connect opens a session. It's lazy: cec-client starts (and takes the adapter) at the
// session's first command that needs the bus.
func (d *Driver) Connect(ctx context.Context, mode device.PairMode) (device.Session, error) {
	return &session{d: d, audioSettings: device.KeptAudioSettings()}, nil
}

// session is cec-client held open while a command needs it.
type session struct {
	// HDMI-CEC has no apps or inputs to list: beam says the TV can't (its own SetInput
	// switches the TV to this computer).
	device.NoApps
	device.NoInputs

	d *Driver
	b bus
	// audioSettings keeps the volume limits while config.toml is being saved
	audioSettings *device.AudioPolicySettings
}

// WarnOnInvalidConfig has beam's pipe told when config.toml can't be read (device.SettingsWarner).
func (s *session) WarnOnInvalidConfig(w io.Writer, prefix string) {
	s.audioSettings.WarnOnInvalidConfig(w, prefix)
}

// bus is the open bus, opened now if it isn't.
func (s *session) bus(ctx context.Context) (bus, error) {
	if s.b == nil {
		defer keypress.Opening(ctx)()
		c, err := s.d.open(ctx)
		if err != nil {
			return nil, err
		}
		s.b = c
	}
	return s.b, nil
}

// Close lets the adapter go.
func (s *session) Close() error {
	if s.b != nil {
		s.b.close()
		s.b = nil
	}
	return nil
}

const noAnswer = "the TV didn't answer over HDMI-CEC. Is it plugged into this computer, with CEC " +
	"(Anynet+, SimpLink, Bravia Sync, ...) on in its settings?"

const noLevel = "this TV doesn't report its volume over HDMI-CEC (only an audio system does); use vol up and vol down"

// Status is the TV's power, its name and the audio system's volume, asked in that order:
// all of it, or nothing and why. A TV that isn't on gives its status and an ErrOff that
// says nothing more (cectv status exited 1, which wait-tv relies on).
func (s *session) Status(ctx context.Context) (device.Status, error) {
	var st device.Status
	tv, err := s.d.tvAddress()
	if err != nil {
		return st, err
	}
	b, err := s.bus(ctx)
	if err != nil {
		return st, err
	}
	power, err := b.power(ctx, tv)
	if err != nil {
		return st, err
	}
	if power == "unknown" {
		return st, device.Errorf(device.ErrNoAnswer, noAnswer)
	}
	name, err := b.name(ctx, tv)
	if err != nil {
		return st, err
	}
	a, haveAudio, err := b.audio(ctx)
	if err != nil {
		return st, err
	}
	adapter, err := s.d.adapter()
	if err != nil {
		return st, err
	}
	st.Name = or(name, "TV") + " (HDMI-CEC, " + adapter + ")"
	st.Power, st.Answered.Power = power, true
	if haveAudio {
		st.Volume = device.Volume{Level: a.level, Known: true, Muted: a.muted}
		st.Answered.Volume = true
	}
	if power != "on" {
		return st, &device.Error{Kind: device.ErrOff, Msg: "the TV is " + power}
	}
	return st, nil
}

// Power turns the TV on or puts it in standby, on the held bus (beam's pipe's wake). A
// failure lets the adapter go, as press does: an answer that comes late mustn't be read
// as the next command's.
func (s *session) Power(ctx context.Context, on bool) error {
	tv, err := s.d.tvAddress()
	if err != nil {
		return err
	}
	b, err := s.bus(ctx)
	if err != nil {
		return err
	}
	if on {
		err = b.on(ctx, tv)
	} else {
		err = b.standby(ctx, tv)
	}
	if err != nil {
		s.Close()
	}
	return err
}

// level is the audio system's, or the error saying there's none to report.
func (s *session) level(ctx context.Context) (bus, audio, error) {
	b, err := s.bus(ctx)
	if err != nil {
		return nil, audio{}, err
	}
	a, ok, err := b.audio(ctx)
	if err != nil {
		return nil, a, err
	}
	if !ok {
		return nil, a, device.Errorf(device.ErrCantDo, noLevel)
	}
	return b, a, nil
}

// Volume is the audio system's: a TV reports none over HDMI-CEC.
func (s *session) Volume(ctx context.Context) (device.Volume, error) {
	_, a, err := s.level(ctx)
	if err != nil {
		return device.Volume{}, err
	}
	return device.Volume{Level: a.level, Known: true, Muted: a.muted}, nil
}

// SetVolume presses volume up or down once (Step), or steps to a level (To).
func (s *session) SetVolume(ctx context.Context, change device.VolumeChange) error {
	switch {
	case change.Step > 0:
		return s.policyPress(ctx, "VOLUMEUP")
	case change.Step < 0:
		return s.policyPress(ctx, "VOLUMEDOWN")
	}
	_, err := s.SetLevel(ctx, change.To)
	return err
}

// SetLevel steps the audio system's volume towards to, a press at a time (device.Leveler):
// at most 60 presses, giving up after 3 that change nothing, and stopping once past it.
func (s *session) SetLevel(ctx context.Context, to int) (int, error) {
	if _, err := s.bus(ctx); err != nil {
		return 0, err
	}
	var level int
	reached, err := s.audioTarget().ChangeVolumeByKeys(ctx, device.VolumeChange{To: to}, s.Volume, s.volumeKeys, func(ch device.VolumeChange, _ int, active bool) error {
		var err error
		level, err = s.setLevel(ctx, ch.To, active)
		return err
	})
	return max(level, reached), err
}

func (s *session) setLevel(ctx context.Context, to int, limited bool) (int, error) {
	b, a, err := s.level(ctx)
	if err != nil {
		return 0, err
	}
	want, now, steps, stuck := min(to, 100), a.level, 0, 0
	hasQuietHours, err := s.audioTarget().HasQuietHours(ctx)
	if err != nil {
		return 0, err
	}
	for now != want && steps < maxSteps && stuck < 3 {
		up := now < want
		if limited && up {
			break
		}
		if hasQuietHours && up {
			if err := s.audioTarget().CheckVolumeRetry(ctx, device.VolumeChange{Step: 1}); err != nil {
				return now, err
			}
		}
		got, ok, err := b.volStep(ctx, up)
		if err != nil {
			return 0, err
		}
		steps++
		if !ok || got.level == now {
			stuck++
			continue
		}
		now, stuck = got.level, 0
		if up && now >= want || !up && now <= want {
			break
		}
	}
	return now, nil
}

// Mute mutes or unmutes the audio system, toggling only when it isn't that way already;
// without one, it presses the TV's own Mute Function or Restore Volume Function key,
// which say which way to go, unlike the mute toggle.
func (s *session) Mute(ctx context.Context, on bool) error {
	if _, err := s.bus(ctx); err != nil {
		return err
	}
	return s.audioTarget().MuteVolumeWithFallback(ctx, on, s.Volume, func(_ int, _ bool) error {
		return s.mute(ctx, on)
	}, func(_ int, _ bool, lockErr error) error {
		b, err := s.bus(ctx)
		if err != nil {
			return err
		}
		_, hasAVR, err := b.audio(ctx)
		if err != nil {
			return err
		}
		if hasAVR {
			return lockErr // An AVR mute is a toggle.
		}
		return s.press(ctx, []string{"MUTEON"})
	})
}

func (s *session) mute(ctx context.Context, on bool) error {
	b, err := s.bus(ctx)
	if err != nil {
		return err
	}
	a, ok, err := b.audio(ctx)
	if err != nil {
		return err
	}
	if !on {
		// The AVR might have disappeared or changed since the guard's
		// first read. Never authorize a TV restore key with an AVR level.
		if err := s.audioTarget().CheckUnmuteRetry(ctx, func(context.Context) (device.Volume, error) {
			return device.Volume{Level: a.level, Known: ok, Muted: a.muted}, nil
		}); err != nil {
			return err
		}
	}
	switch {
	case !ok && on:
		return s.press(ctx, []string{"MUTEON"})
	case !ok:
		return s.press(ctx, []string{"MUTEOFF"})
	case a.muted != on:
		if err := keypress.Go(ctx); err != nil {
			return err
		}
		_, _, err = b.muteToggle(ctx)
	}
	return err
}

// Key presses a remote key.
func (s *session) Key(ctx context.Context, k device.Key) error {
	return s.policyPress(ctx, string(k))
}

// Media presses a media key: play, pause, stop, ff, rew, next or prev (device.MediaKeys).
func (s *session) Media(ctx context.Context, action string) error {
	k, ok := mediaKeys[action]
	if !ok {
		return device.Errorf(device.ErrCantDo, "no media key called "+action)
	}
	return s.press(ctx, []string{k})
}

// press presses and releases each key on the TV, or volume and mute on the audio system
// when there is one (libcec sends those only to an audio system, and says 7F without one).
// The bus is opened first, then every name is checked before any is sent, as cectv's
// press; a failure lets the adapter go.
func (s *session) press(ctx context.Context, names []string) error {
	b, err := s.bus(ctx)
	if err != nil {
		return err
	}
	err = s.pressOn(ctx, b, names)
	if errors.Is(err, keypress.ErrLate) {
		return err // nothing was sent, and nothing is wrong with the bus
	}
	if err != nil {
		s.Close() // as cectv's remote and pipe did: the next key opens the adapter again
		return err
	}
	return nil
}

func (s *session) pressOn(ctx context.Context, b bus, names []string) error {
	codes := make([]int, len(names))
	for i, n := range names {
		code, err := keyCode(n)
		if err != nil {
			return err
		}
		codes[i] = code
	}
	tv, err := s.d.tvAddress()
	if err != nil {
		return err
	}
	for i, n := range names {
		if cmd, ok := audioKeys[keyName(n)]; ok {
			if err := keypress.Go(ctx); err != nil {
				return err
			}
			var hasAudio bool
			switch cmd {
			case "volup", "voldown":
				_, hasAudio, err = b.volStep(ctx, cmd == "volup")
			default:
				_, hasAudio, err = b.muteToggle(ctx)
			}
			if err != nil {
				return err
			}
			if hasAudio {
				continue
			}
		}
		me, err := b.self(ctx)
		if err != nil {
			return err
		}
		hdr := fmt.Sprintf("%X%X", me, tv)
		if err := keypress.Go(ctx); err != nil { // (not for the release: that always follows its press)
			return err
		}
		if err := b.tx(ctx, fmt.Sprintf("%s:44:%02X", hdr, codes[i])); err != nil { // <User Control Pressed>
			return err
		}
		if err := b.tx(ctx, hdr+":45"); err != nil { // <User Control Released>
			return err
		}
	}
	return nil
}

// SetInput switches the TV to this computer, the one input HDMI-CEC can pick.
func (s *session) SetInput(ctx context.Context, input device.Input) error {
	_, err := s.d.ActiveSource(ctx, nil)
	return err
}

// PacesKeys says beam key adds no wait between keys (device.KeyPacer): cectv pressed them
// back to back, each a press and a release that cec-client has answered.
func (s *session) PacesKeys() {}

// PowerOn says whether the TV is on (device.PowerPoller), on the held bus: beam's pipe
// asks it every PollEvery. A TV that doesn't answer is in standby here, as in cectv pipe.
func (s *session) PowerOn(ctx context.Context) (bool, error) {
	tv, err := s.d.tvAddress()
	if err != nil {
		return false, err
	}
	b, err := s.bus(ctx)
	if err != nil {
		return false, err
	}
	power, err := b.power(ctx, tv)
	return power == "on", err
}

// PollEvery is how often beam's pipe asks the TV's power: 15 s, as cectv pipe did.
func (s *session) PollEvery() time.Duration { return s.d.waits.poll.dur() }

// IdleAfter and Release let the adapter go when the pipe hasn't used it for 3 s
// (device.Idler), as cectv's Link did; the next call opens it again.
func (s *session) IdleAfter() time.Duration { return idle }

// InfoKey is false (device.InfoKeyer): INFO is DISPLAY_INFORMATION (0x35), which no TV is
// documented to act on, so the remotes grey their (i). beam tv key info still sends it.
func (s *session) InfoKey() bool { return false }

func (s *session) Release() { s.Close() }
