// Package musiccast is Beam's driver for a Yamaha MusicCast speaker or receiver: a zone's
// volume and mute, over Yamaha's Extended Control API (JSON over HTTP). It is a
// port of the MusicCast half of speaker.py, the Python Beam had for it, and says what that
// said byte for byte.
//
//	Yamaha Corporation, "Yamaha Extended Control API Specification (Basic)", Rev. 1.10
//	(2016): section 3 for the base URL and response_code, 4.2 getFeatures, 5.1 getStatus,
//	5.5 setVolume, 5.6 setMute.
package musiccast

import (
	"context"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/drivers/speaker"
	"github.com/eyadsibai/rimokon/core/internal/shared/jsonv"
	"github.com/eyadsibai/rimokon/core/internal/shared/textfmt"
)

func init() {
	device.RegisterSpeaker("musiccast", device.SpeakerKind{New: New, Port: defaultPort, ID: ID, Search: "urn:schemas-upnp-org:device:MediaRenderer:1"})
}

const defaultPort = 80

// timeout is for a whole command, every request of it included (a var, for tests).
var timeout = 4 * time.Second

// zones are MusicCast's (spec 5.1).
var zones = map[string]bool{"main": true, "zone2": true, "zone3": true, "zone4": true}

// Speaker is one zone of a MusicCast device.
type Speaker struct {
	info device.Info
	host string // as set up, which some messages say; a request says it in its usual form
	port int
	zone string
	same bool // it was followed to host, so it's the one of its name (SpeakerConfig.Found)
}

// New is the MusicCast device at c.Host, with its port= and zone= (the main zone without
// one). Its error is a port that can't be used.
func New(c device.SpeakerConfig) (device.Speaker, error) {
	port, err := speaker.Port(c, defaultPort)
	if err != nil {
		return nil, err
	}
	zone := c.Field("zone")
	if zone == "" {
		zone = "main"
	}
	return &Speaker{info: device.Info{Kind: "musiccast", Name: c.Name, Host: c.Host}, host: c.Host, port: port, zone: zone, same: c.Found}, nil
}

// longestID is far more than the 12 characters a device_id has.
const longestID = 64

// ID asks the device at c.Host for its device_id: "" for one from before there was one (API 1.17), and false
// when it doesn't answer as a MusicCast does.
func ID(ctx context.Context, c device.SpeakerConfig) (id string, said bool) {
	port, err := speaker.Port(c, defaultPort)
	if err != nil {
		return "", false
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	info, err := (&Speaker{host: c.Host, port: port}).get(ctx, "system/getDeviceInfo")
	if err != nil {
		return "", false
	}
	if id, _ = info.Get("device_id").(string); len(id) > longestID {
		id = ""
	}
	return id, true
}

func (s *Speaker) Info() device.Info { return s.info }

// begin checks the zone, and starts the one deadline all of a command's requests share.
func (s *Speaker) begin(ctx context.Context) (context.Context, context.CancelFunc, error) {
	if !zones[s.zone] {
		return nil, nil, speaker.Fail(device.ErrCantDo,
			fmt.Sprintf("not a MusicCast zone: %s (main, zone2, zone3 or zone4)", textfmt.Repr(s.zone)), nil)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	return ctx, cancel, nil
}

// scale is a zone's own volume range: it differs by model (0-60, 0-100, 0-161, ...).
type scale struct{ lo, hi, step *big.Int }

// sane says whether the numbers fit the arithmetic below, which is done in floats as
// Python does it: a float ends at 2 to the 1024th, and the volume is multiplied by 100 first.
func sane(numbers ...*big.Int) bool {
	for _, n := range numbers {
		if n.BitLen() > 1000 {
			return false
		}
	}
	return true
}

// percent is raw on the scale, as 0-100.
func (r scale) percent(raw *big.Int) int {
	part := new(big.Int).Sub(raw, r.lo)
	return clamp(roundQuo(part.Mul(part, big.NewInt(100)), new(big.Int).Sub(r.hi, r.lo)))
}

// raw is percent on the scale, to the nearest of its steps.
func (r scale) raw(percent int) *big.Int {
	part := new(big.Int).Sub(r.hi, r.lo)
	part.Mul(part, big.NewInt(int64(max(0, min(100, percent)))))
	n := roundFloat(quo(part, big.NewInt(100)) / float(r.step))
	n.Mul(n, r.step).Add(n, r.lo)
	if n.Cmp(r.hi) > 0 { // rounded up past it
		return r.hi
	}
	return n
}

// quo is a/b as Python divides ints: the float nearest to it.
func quo(a, b *big.Int) float64 {
	f, _ := new(big.Rat).SetFrac(a, b).Float64()
	return f
}

func float(n *big.Int) float64 {
	f, _ := new(big.Float).SetInt(n).Float64()
	return f
}

// roundFloat is Python's round(): to the nearest whole number, a half to the even one.
func roundFloat(f float64) *big.Int {
	n, _ := big.NewFloat(math.RoundToEven(f)).Int(nil)
	return n
}

func roundQuo(a, b *big.Int) *big.Int { return roundFloat(quo(a, b)) }

func clamp(n *big.Int) int {
	if n.Sign() < 0 {
		return 0
	}
	if n.Cmp(big.NewInt(100)) > 0 {
		return 100
	}
	return int(n.Int64())
}

// scale is the zone's range, from getFeatures' range_step (spec 4.2), else from 0 to its
// status's max_volume.
func (s *Speaker) scale(ctx context.Context, status *jsonv.Object) (scale, error) {
	features, err := s.get(ctx, "system/getFeatures")
	if err != nil {
		return scale{}, err
	}
	zoneList, err := s.list(features.Get("zone"), "zone")
	if err != nil {
		return scale{}, err
	}
	for _, v := range zoneList {
		z := jsonv.AsObject(v)
		if z.Get("id") != any(s.zone) {
			continue
		}
		ranges, err := s.list(z.Get("range_step"), "range_step")
		if err != nil {
			return scale{}, err
		}
		for _, v := range ranges {
			r := jsonv.AsObject(v)
			if r.Get("id") != any("volume") {
				continue
			}
			lo, ok1 := toInt(r, "min", 0)
			hi, ok2 := toInt(r, "max", -1)
			step, ok3 := toInt(r, "step", 1)
			if !ok1 || !ok2 || !ok3 || !r.Has("max") || !sane(lo, hi, step) {
				break
			}
			if step.Sign() < 1 {
				step = big.NewInt(1)
			}
			if hi.Cmp(lo) > 0 {
				return scale{lo, hi, step}, nil
			}
		}
	}
	if hi, _, ok := wholeNumber(status.Get("max_volume")); ok && hi.Sign() > 0 && sane(hi) {
		return scale{new(big.Int), hi, big.NewInt(1)}, nil
	}
	return scale{}, speaker.Fail(device.ErrBadReply, s.host+" didn't say its volume range (MusicCast)", nil)
}

// list is a JSON list (missing or null: empty), else a malformed answer.
func (s *Speaker) list(v any, what string) ([]any, error) {
	if v == nil {
		return nil, nil
	}
	l, ok := v.([]any)
	if !ok {
		return nil, speaker.Fail(device.ErrBadReply,
			fmt.Sprintf("%s answered getFeatures with a %s that isn't a list (MusicCast)", s.host, what), nil)
	}
	return l, nil
}

// volume is the zone's volume, with its status and its range.
func (s *Speaker) volume(ctx context.Context) (int, *jsonv.Object, scale, error) {
	status, err := s.get(ctx, s.zone+"/getStatus")
	if err != nil {
		return 0, nil, scale{}, err
	}
	r, err := s.scale(ctx, status)
	if err != nil {
		return 0, nil, scale{}, err
	}
	raw, isBool, ok := wholeNumber(status.Get("volume"))
	if !ok || isBool || !sane(raw) {
		return 0, nil, scale{}, speaker.Fail(device.ErrBadReply, s.host+" answered getStatus without a volume (MusicCast)", nil)
	}
	return r.percent(raw), status, r, nil
}

func (s *Speaker) set(ctx context.Context, percent int, r scale) error {
	_, err := s.get(ctx, fmt.Sprintf("%s/setVolume?volume=%s", s.zone, r.raw(percent)))
	return err
}

// Volume is the zone's volume as a percentage of its range.
func (s *Speaker) Volume(ctx context.Context) (device.Volume, error) {
	ctx, cancel, err := s.begin(ctx)
	if err != nil {
		return device.Volume{}, err
	}
	defer cancel()
	level, status, _, err := s.volume(ctx)
	if err != nil {
		return device.Volume{}, err
	}
	return device.Volume{Level: level, Known: true, Muted: status.Get("mute") == any(true)}, nil
}

func (s *Speaker) AudioOutput(context.Context) (device.AudioTarget, device.Speaker, error) {
	return s.audioTarget(), s, nil
}

func (s *Speaker) audioTarget() device.AudioTarget {
	return device.AudioTarget{Output: "speaker", Info: s.info, Channel: s.zone, ConfirmedName: s.same}
}

// SetVolume sets the zone's volume to a percentage of its range, or moves it by Step.
func (s *Speaker) SetVolume(ctx context.Context, change device.VolumeChange) error {
	return s.audioTarget().ChangeVolumeViaAbsolute(ctx, change, 1, s.Volume, func(ch device.VolumeChange, cap int, active bool) error {
		return s.setVolume(ctx, ch, cap, active)
	})
}

func (s *Speaker) setVolume(ctx context.Context, change device.VolumeChange, cap int, active bool) error {
	ctx, cancel, err := s.begin(ctx)
	if err != nil {
		return err
	}
	defer cancel()
	if change.Step != 0 {
		now, _, r, err := s.volume(ctx)
		if err != nil {
			return err
		}
		return s.set(ctx, now+change.Step, r)
	}
	status, err := s.get(ctx, s.zone+"/getStatus")
	if err != nil {
		return err
	}
	r, err := s.scale(ctx, status)
	if err != nil {
		return err
	}
	if active && r.percent(r.raw(change.To)) > cap {
		return device.Errorf(device.ErrCantDo, fmt.Sprintf("volume limit is %d right now; this output would round the requested level above it", cap))
	}
	return s.set(ctx, change.To, r)
}

// Mute is setMute.
func (s *Speaker) Mute(ctx context.Context, on bool) error {
	return s.audioTarget().MuteVolume(ctx, on, s.Volume, func(_ int, _ bool) error {
		return s.mute(ctx, on)
	})
}

func (s *Speaker) mute(ctx context.Context, on bool) error {
	ctx, cancel, err := s.begin(ctx)
	if err != nil {
		return err
	}
	defer cancel()
	_, err = s.get(ctx, s.zone+"/setMute?enable="+strconv.FormatBool(on))
	return err
}

// Status is the volume and the mute; when either is missing there's no status at all, as
// with speaker.py. What plays is per input (netusb, tuner, ...), which the zone doesn't say.
func (s *Speaker) Status(ctx context.Context) (device.SpeakerStatus, error) {
	ctx, cancel, err := s.begin(ctx)
	if err != nil {
		return device.SpeakerStatus{}, err
	}
	defer cancel()
	level, status, _, err := s.volume(ctx)
	if err != nil {
		return device.SpeakerStatus{}, err
	}
	muted, err := s.muted(status)
	if err != nil {
		return device.SpeakerStatus{}, err
	}
	return device.SpeakerStatus{Volume: device.Volume{Level: level, Known: true, Muted: muted},
		Answered: device.SpeakerAnswered{Volume: true, Mute: true}}, nil
}

func (s *Speaker) muted(status *jsonv.Object) (bool, error) {
	on, ok := status.Get("mute").(bool)
	if !ok {
		return false, speaker.Fail(device.ErrBadReply, s.host+" answered getStatus without its mute (MusicCast)", nil)
	}
	return on, nil
}

// Muted is the zone's mute.
func (s *Speaker) Muted(ctx context.Context) (bool, error) {
	ctx, cancel, err := s.begin(ctx)
	if err != nil {
		return false, err
	}
	defer cancel()
	status, err := s.get(ctx, s.zone+"/getStatus")
	if err != nil {
		return false, err
	}
	return s.muted(status)
}

// Playback is always "": the zone doesn't say what plays (Status), so nothing is asked.
func (s *Speaker) Playback(ctx context.Context) (string, error) {
	_, cancel, err := s.begin(ctx)
	if err != nil {
		return "", err
	}
	cancel()
	return "", nil
}
