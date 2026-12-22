// Package dlnatv is the driver for a TV set up for casting only (kind dlna: any DLNA/UPnP
// renderer), over internal/dlna. It's a port of the bash beam's function for it (dlna_tv),
// which ran the dlna tool: status, vol, mute, unmute and host, said as it said them.
// Everything else such a TV can't do, which beam words as that function did (the dlna voice
// in cli); beam cast is the caster's.
package dlnatv

import (
	"context"
	"os"
	"strings"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/dlna"
	"github.com/eyadsibai/beam-tv/core/internal/py"
)

func init() { device.Register("dlna", New) }

// Driver is one TV, as set up.
type Driver struct {
	name, host string
}

// New is the driver for a TV set up as BEAM_TV_<name>="dlna <host>". CAST_HOST, when set, is
// its address instead (as the bash beam took it).
func New(c device.Config) device.Driver {
	host := os.Getenv("CAST_HOST")
	if host == "" {
		host = c.Host
	}
	return &Driver{name: c.Name, host: host}
}

// Info says which TV it drives; Host is the address it reaches (CAST_HOST's, if set).
func (d *Driver) Info() device.Info { return device.Info{Kind: "dlna", Name: d.name, Host: d.host} }

// Host is that address too (device.Locator: beam tv host).
func (d *Driver) Host(context.Context) (string, error) { return d.host, nil }

// Connect connects to nothing: DLNA has no connection to hold, and each request finds the
// TV's service again, as the dlna tool did.
func (d *Driver) Connect(ctx context.Context, mode device.PairMode) (device.Session, error) {
	if d.host == "" {
		return nil, device.Errorf(device.ErrCantDo, "no address set up for the TV")
	}
	return &session{host: d.host}, nil
}

// toolErr is the dlna library's failure, said as the dlna tool said it ("dlna: ...").
func toolErr(err error) error {
	if err == nil {
		return nil
	}
	return &device.ToolError{Tool: "dlna", Err: err}
}

type session struct{ host string }

func (s *session) Close() error { return nil }

// Status is what dlna_tv said: the TV is on while its player answers (many TVs answer volume
// only while playing), the app is the player's state, lowercased, and the volume as the TV
// says it. A volume it didn't answer is left unanswered: still a TV that answered.
func (s *session) Status(ctx context.Context) (device.Status, error) {
	state, err := dlna.State(ctx, s.host)
	if err != nil {
		return device.Status{}, toolErr(err)
	}
	st := device.Status{Power: "Active", App: strings.ToLower(state), Answered: device.Answered{Power: true, App: true}}
	if text, err := dlna.VolumeText(ctx, s.host); err == nil {
		st.Volume, st.Answered.Volume = level(text), true
	}
	return st, nil
}

// level is the volume the dlna tool printed: its digits, or "?" when the TV didn't say.
func level(text string) device.Volume {
	if text == "?" || !py.IsDigits(text) {
		return device.Volume{}
	}
	n := 0
	for _, r := range text {
		n = min(n*10+py.DigitValue(r), 1<<30)
	}
	return device.Volume{Level: n, Known: true}
}

func (s *session) Volume(ctx context.Context) (device.Volume, error) {
	text, err := dlna.VolumeText(ctx, s.host)
	if err != nil {
		return device.Volume{}, toolErr(err)
	}
	return level(text), nil
}

// SetVolume sets a level, held to 0-100; the dlna tool had no steps.
func (s *session) SetVolume(ctx context.Context, ch device.VolumeChange) error {
	if ch.Step != 0 {
		return device.Unsupported("step its volume")
	}
	return s.audioTarget().ChangeVolume(ctx, ch, 1, s.policyVolume, func(change device.VolumeChange, _ int, _ bool) error {
		return toolErr(dlna.SetVolume(ctx, s.host, change.To))
	})
}

func (s *session) Mute(ctx context.Context, on bool) error {
	return s.audioTarget().MuteVolume(ctx, on, s.policyVolume, func(_ int, _ bool) error {
		return toolErr(dlna.SetMute(ctx, s.host, on))
	})
}

// The rest a TV set up for casting only can't do: beam says so before asking (the dlna
// voice's wrapper), so these are never reached from beam's commands.
func (s *session) Power(context.Context, bool) error     { return device.Unsupported("turn on or off") }
func (s *session) Key(context.Context, device.Key) error { return device.Unsupported("press keys") }
func (s *session) Apps(context.Context) ([]device.App, error) {
	return nil, device.Unsupported("list its apps")
}
func (s *session) Launch(context.Context, device.App, device.Params) error {
	return device.Unsupported("open apps")
}
func (s *session) Quit(context.Context, device.App) error { return device.Unsupported("close apps") }
func (s *session) Foreground(context.Context) (device.App, error) {
	return device.App{}, device.Unsupported("say what's on screen")
}
func (s *session) Inputs(context.Context) ([]device.Input, error) {
	return nil, device.Unsupported("list its inputs")
}
func (s *session) SetInput(context.Context, device.Input) error {
	return device.Unsupported("switch inputs")
}

func (s *session) audioTarget() device.AudioTarget {
	return device.AudioTarget{Output: "tv", Info: device.Info{Kind: "dlna", Host: s.host}}
}

func (s *session) policyVolume(ctx context.Context) (device.Volume, error) {
	vol, err := dlna.VolumeForPolicy(ctx, s.host)
	return vol, toolErr(err)
}
