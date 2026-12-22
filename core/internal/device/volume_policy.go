package device

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

// AudioTarget identifies the destination after routing. A TV's linked speaker
// is a speaker target, and an address override identifies its new destination.
type AudioTarget struct {
	Output string // tv or speaker
	Info
	Channel string // a MusicCast zone or a HEOS player ID
}

func canonicalAudioHost(host string) string {
	host = strings.TrimSuffix(strings.ToLower(strings.Trim(host, "[]")), ".")
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Unmap().String()
	}
	return host
}

func (target AudioTarget) lockName() string {
	// Serialise all outputs on the same device, including aliases for that
	// device. Use a hash so addresses never become filenames.
	sum := sha256.Sum256([]byte(target.Output + "\x00" + target.Kind + "\x00" + canonicalAudioHost(target.Host)))
	return fmt.Sprintf("volume-%x.lock", sum)
}

func (target AudioTarget) records(settings *config.Dict) map[string]*config.Dict {
	if target.Output == "speaker" {
		_, records := config.Speakers(settings)
		return records
	}
	_, records := config.TVs(settings)
	return records
}

func (target AudioTarget) matches(record *config.Dict) bool {
	if target.Kind != record.Value("kind") || canonicalAudioHost(target.Host) != canonicalAudioHost(record.Value("host")) {
		return false
	}
	switch target.Kind {
	case "musiccast":
		zone := record.Value("zone")
		if zone == "" {
			zone = "main"
		}
		return zone == target.Channel
	case "heos":
		// An implicit player is resolved by the driver. Apply its configured
		// cap conservatively if there's no saved player ID to distinguish it.
		pid := record.Value("pid")
		return pid == "" || target.Channel == "" || pid == target.Channel
	default:
		return true
	}
}

func (target AudioTarget) cap(settings *config.Dict, now time.Time) (int, bool) {
	limits := settings.VolumeLimits()
	cap, active := 0, false
	for name, record := range target.records(settings) {
		if !target.matches(record) {
			continue
		}
		if maximum, ok := limits.Cap(target.Output, name, now); ok && (!active || maximum < cap) {
			cap, active = maximum, true
		}
	}
	return cap, active
}

func (target AudioTarget) guarded(ctx context.Context, mutate func(cap int, active bool) error) error {
	settings, err := config.Settings()
	if err != nil {
		return err
	}
	if settings.VolumeLimits() == nil {
		return mutate(0, false)
	}
	unlock, err := config.LockState(ctx, target.lockName())
	if err != nil {
		return err
	}
	defer unlock()
	// Read again under the lock; the user's rules may have changed while
	// this operation was waiting. Compute time at the point of mutation.
	settings, err = config.Settings()
	if err != nil {
		return err
	}
	cap, active := target.cap(settings, time.Now())
	return mutate(cap, active)
}

type volumeReader func(context.Context) (Volume, error)

func capRefusal(cap int) error {
	return Errorf(ErrCantDo, fmt.Sprintf("volume limit is %d right now", cap))
}

func unknownVolume(cap int) error {
	return Errorf(ErrCantDo, fmt.Sprintf("volume limit is %d right now; can't safely increase or unmute without a known level", cap))
}

func knownLevel(ctx context.Context, read volumeReader, cap int) (int, error) {
	vol, err := read(ctx)
	if err != nil || !vol.Known || vol.Level < 0 || vol.Level > 100 {
		return 0, unknownVolume(cap)
	}
	return vol.Level, nil
}

// ChangeVolume serialises the check and write for the actual output. points
// maps a positive relative change to an exact absolute change. Zero means
// that the driver's volume can only be stepped and no upward bound is known.
func (target AudioTarget) ChangeVolume(ctx context.Context, change VolumeChange, points int, read volumeReader, send func(VolumeChange, int, bool) error) error {
	return target.guarded(ctx, func(cap int, active bool) error {
		if !active || change.Step < 0 {
			return send(change, cap, active)
		}
		to := max(0, min(100, change.To))
		if change.Step == 0 && to > cap {
			return capRefusal(cap)
		}
		if change.Step == 0 && points > 0 {
			return send(change, cap, active)
		}
		level, err := knownLevel(ctx, read, cap)
		if err != nil {
			return err
		}
		if points == 0 {
			if change.Step != 0 || to > level {
				return Errorf(ErrCantDo, fmt.Sprintf("volume limit is %d right now; this output has no safely bounded volume increase", cap))
			}
			return send(change, cap, active)
		}
		// Avoid overflow even for direct callers with unbounded step values.
		if change.Step > (cap-level)/points || level > cap {
			return capRefusal(cap)
		}
		return send(VolumeChange{To: level + change.Step*points}, cap, active)
	})
}

// MuteVolume allows explicit muting regardless of the current cap. Unmuting
// requires a known level at or below an active cap.
func (target AudioTarget) MuteVolume(ctx context.Context, on bool, read volumeReader, send func() error) error {
	return target.guarded(ctx, func(cap int, active bool) error {
		if !active || on {
			return send()
		}
		level, err := knownLevel(ctx, read, cap)
		if err != nil {
			return err
		}
		if level > cap {
			return capRefusal(cap)
		}
		return send()
	})
}
