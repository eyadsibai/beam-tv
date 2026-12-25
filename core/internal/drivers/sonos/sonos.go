// Package sonos is the Sonos speaker driver: a speaker's volume, mute and what it plays,
// over its own UPnP (SOAP on port 1400). It's a port of sonos.py, the Python Beam had for
// it, and says what that said, byte for byte. The extended native transport commands
// act through the Sonos group's coordinator, like soco-cli.
package sonos

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/demomode"
)

func init() {
	device.RegisterSpeaker("sonos", device.SpeakerKind{New: New, Port: defaultPort, ID: ID, Search: Search, ActivityAudio: true, Transport: true})
}

const defaultPort = 1400 // UPnP

// Speaker is one Sonos. It implements device.Speaker and device.SonosCommander.
type Speaker struct {
	info device.Info
	addr string // the host as a URL holds it: an IPv6 address in brackets
	port int
	same bool // it was followed to its address, so it's the one of its name (SpeakerConfig.Found)
}

// Port is the UPnP port: 1400, Sonos's own, or BEAM_SONOS_PORT (for tests; one port for
// every Sonos, as sonos.py had it).
func Port() (int, error) {
	if demo := demomode.Active(); demo != nil {
		return int(demo.Endpoints().Speaker.Port()), nil
	}
	v := os.Getenv("BEAM_SONOS_PORT")
	if v == "" {
		return defaultPort, nil
	}
	n, err := strconv.Atoi(py.Strip(v))
	if err != nil || n < 0 || n > 65535 {
		return 0, fmt.Errorf("BEAM_SONOS_PORT isn't a port: %s", py.Repr(v))
	}
	return n, nil
}

// New is the Sonos at c.Host. Its error is a BEAM_SONOS_PORT that isn't a port.
func New(c device.SpeakerConfig) (device.Speaker, error) {
	if demo := demomode.Active(); demo != nil && c.Host != demo.Endpoints().Speaker.Addr().String() {
		return nil, demomode.ErrOutside
	}
	port, err := Port()
	if err != nil {
		return nil, err
	}
	addr := c.Host
	if strings.Contains(addr, ":") && !strings.HasPrefix(addr, "[") {
		addr = "[" + addr + "]"
	}
	return &Speaker{info: device.Info{Kind: "sonos", Name: c.Name, Host: c.Host}, addr: addr, port: port, same: c.Found}, nil
}

func (s *Speaker) Info() device.Info { return s.info }

// ActivityIdentity deliberately identifies this physical endpoint rather
// than the transport group's current coordinator.
func (s *Speaker) ActivityIdentity(ctx context.Context) (string, error) {
	uid, err := s.uid(ctx)
	if err != nil {
		return "", err
	}
	if uid == "" {
		return "", errors.New("the speaker did not confirm its ID")
	}
	return strconv.Itoa(s.port) + "/" + uid, nil
}

// master is the arguments of a RenderingControl action on the speaker's own volume.
func master(more ...arg) []arg {
	return append([]arg{{"InstanceID", "0"}, {"Channel", "Master"}}, more...)
}

// Volume is GetVolume: the level only (Muted isn't asked; Muted does that).
func (s *Speaker) Volume(ctx context.Context) (device.Volume, error) {
	xml, err := s.call(ctx, renderingControl, "GetVolume", master())
	if err != nil {
		return device.Volume{}, err
	}
	n, err := number(xml, "CurrentVolume")
	if err != nil {
		return device.Volume{}, err
	}
	return device.Volume{Level: n, Known: true}, nil
}

func (s *Speaker) AudioOutput(context.Context) (device.AudioTarget, device.Speaker, error) {
	return s.audioTarget(), s, nil
}

func (s *Speaker) audioTarget() device.AudioTarget {
	return device.AudioTarget{Output: "speaker", Info: s.info, ConfirmedName: s.same}
}

// SetVolume is SetVolume, held to 0-100 as sonos.py held it, or SetRelativeVolume for a
// step.
func (s *Speaker) SetVolume(ctx context.Context, change device.VolumeChange) error {
	return s.audioTarget().ChangeVolume(ctx, change, 1, s.Volume, func(ch device.VolumeChange, _ int, _ bool) error {
		return s.setVolume(ctx, ch)
	})
}

func (s *Speaker) setVolume(ctx context.Context, change device.VolumeChange) error {
	if change.Step != 0 {
		return s.relativeVolume(ctx, change.Step)
	}
	level := max(0, min(100, change.To))
	_, err := s.call(ctx, renderingControl, "SetVolume", master(arg{"DesiredVolume", strconv.Itoa(level)}))
	return err
}

// RelativeVolume is SetRelativeVolume: the volume moved by step points (the speaker
// holds it to 0-100). Its reply must say the new volume.
func (s *Speaker) RelativeVolume(ctx context.Context, step int) error {
	if step == 0 {
		return s.relativeVolume(ctx, 0)
	}
	return s.audioTarget().ChangeVolume(ctx, device.VolumeChange{Step: step}, 1, s.Volume, func(ch device.VolumeChange, _ int, _ bool) error {
		return s.setVolume(ctx, ch)
	})
}

func (s *Speaker) relativeVolume(ctx context.Context, step int) error {
	xml, err := s.call(ctx, renderingControl, "SetRelativeVolume", master(arg{"Adjustment", strconv.Itoa(step)}))
	if err != nil {
		return err
	}
	_, err = number(xml, "NewVolume")
	return err
}

func (s *Speaker) Mute(ctx context.Context, on bool) error {
	return s.audioTarget().MuteVolume(ctx, on, s.Volume, func(_ int, _ bool) error {
		return s.mute(ctx, on)
	})
}

func (s *Speaker) mute(ctx context.Context, on bool) error {
	v := "0"
	if on {
		v = "1"
	}
	_, err := s.call(ctx, renderingControl, "SetMute", master(arg{"DesiredMute", v}))
	return err
}

// Muted is GetMute: whether the speaker says 1.
func (s *Speaker) Muted(ctx context.Context) (bool, error) {
	xml, err := s.call(ctx, renderingControl, "GetMute", master())
	if err != nil {
		return false, err
	}
	m, err := field(xml, "CurrentMute")
	return m == "1", err
}

// Playback is GetTransportInfo's state, as the speaker says it (made printable):
// PLAYING, PAUSED_PLAYBACK, STOPPED or TRANSITIONING.
func (s *Speaker) Playback(ctx context.Context) (string, error) {
	xml, err := s.call(ctx, avTransport, "GetTransportInfo", []arg{{"InstanceID", "0"}})
	if err != nil {
		return "", err
	}
	return field(xml, "CurrentTransportState")
}

// Status asks the volume, the mute and what plays at once, each on a connection of its
// own, as sonos.py's status did; a part that fails is left out.
func (s *Speaker) Status(ctx context.Context) (device.SpeakerStatus, error) {
	var (
		st                    device.SpeakerStatus
		wg                    sync.WaitGroup
		volErr, muteErr, pErr error
	)
	wg.Add(3)
	go func() {
		defer wg.Done()
		st.Volume, volErr = s.Volume(ctx)
	}()
	var muted bool
	go func() {
		defer wg.Done()
		muted, muteErr = s.Muted(ctx)
	}()
	go func() {
		defer wg.Done()
		st.Playback, pErr = s.Playback(ctx)
	}()
	wg.Wait()
	st.Answered = device.SpeakerAnswered{Volume: volErr == nil, Mute: muteErr == nil, Playback: pErr == nil}
	if st.Answered.Mute {
		st.Volume.Muted = muted
	}
	if volErr != nil {
		st.Volume.Level, st.Volume.Known = 0, false
	}
	if !st.Answered.Volume && !st.Answered.Mute && !st.Answered.Playback {
		return st, volErr
	}
	return st, nil
}
