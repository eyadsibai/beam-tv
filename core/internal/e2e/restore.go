//go:build linux || darwin

package e2e

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// TV is a status read from beam, including whether an otherwise off TV still
// answers (Quick Start+). Screen Off means the set is on with its panel dark.
type TV struct {
	Reachable bool   `json:"reachable"`
	Power     string `json:"power"`
	Volume    *int   `json:"volume"`
	Muted     *bool  `json:"muted"`
	App       string `json:"app"`
}

const lgHome = "com.webos.app.home"

var standby = regexp.MustCompile(`(?i)standby|suspend|^off$`)

func (tv TV) IsOn() bool { return tv.Reachable && !standby.MatchString(tv.Power) }

type SpeakerState struct {
	Volume int  `json:"volume"`
	Muted  bool `json:"muted"`
}
type SavedTV struct {
	On        bool   `json:"on"`
	ScreenOff bool   `json:"screen_off"`
	Volume    *int   `json:"volume"`
	Muted     *bool  `json:"muted"`
	App       string `json:"app"`
}

// Control is the harness's directed, scratch-installed beam runner. The
// Speaker operations must use their own scratch profile with the selected
// speaker's saved address. StopRuns must kill and reap all in-flight journey
// groups before restoration commands can start.
type Control interface {
	Status(context.Context) (TV, error)
	Run(context.Context, ...string) error
	Speaker(context.Context, ...string) (string, error)
	UnlinkSpeaker() error
	StopRuns() error
}

type RestoreOptions struct {
	HasSpeaker bool
	AllowWake  bool
	MAC        string
	Poll       time.Duration
	Wait       time.Duration
	LateBoot   time.Duration
}

type Restorer struct {
	control    Control
	options    RestoreOptions
	mu         sync.Mutex
	saved      *SavedTV
	speaker    *SpeakerState
	restored   bool
	restoreErr error
}

func NewRestorer(control Control, opts RestoreOptions) *Restorer {
	if opts.Poll <= 0 {
		opts.Poll = 2 * time.Second
	}
	if opts.Wait <= 0 {
		opts.Wait = 90 * time.Second
	}
	if opts.LateBoot <= 0 {
		opts.LateBoot = time.Minute
	}
	return &Restorer{control: control, options: opts}
}

func (r *Restorer) Saved() (*SavedTV, *SpeakerState) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var tv *SavedTV
	var speaker *SpeakerState
	if r.saved != nil {
		snapshot := *r.saved
		if snapshot.Volume != nil {
			volume := *snapshot.Volume
			snapshot.Volume = &volume
		}
		if snapshot.Muted != nil {
			muted := *snapshot.Muted
			snapshot.Muted = &muted
		}
		tv = &snapshot
	}
	if r.speaker != nil {
		copy := *r.speaker
		speaker = &copy
	}
	return tv, speaker
}

// Save refuses before any speaker changes if the TV is not already on in
// real-Sonos mode. An off TV can only be woken with the explicit wake opt-in
// and a saved MAC. Saved state is retained even if later setup fails.
func (r *Restorer) Save(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.saved != nil || r.speaker != nil || r.restored {
		return errors.New("the acceptance target already has saved state")
	}
	tv, err := r.control.Status(ctx)
	if err != nil {
		return fmt.Errorf("beam status --json failed: can't save the TV's state, so no test runs: %w", err)
	}
	if r.options.HasSpeaker && !tv.IsOn() {
		power := tv.Power
		if power == "" {
			power = "off"
		}
		return fmt.Errorf("real-Sonos mode stopped before any test: the TV is %s; turn it on first (waking it, and turning it off again, would reach a soundbar over HDMI-CEC)", power)
	}
	if !tv.IsOn() && !r.options.AllowWake {
		return errors.New("real LG mode needs the TV on, or RIMOKON_E2E_WOL=1 to wake it explicitly")
	}
	if r.options.HasSpeaker {
		speaker, err := r.readSpeaker(ctx)
		if err != nil {
			return err
		}
		r.speaker = &speaker
	}
	r.saved = &SavedTV{On: tv.IsOn(), ScreenOff: tv.Power == "Screen Off", Volume: tv.Volume, App: tv.App}
	if tv.Reachable {
		r.saved.Muted = tv.Muted
	}
	if r.saved.ScreenOff {
		if err = r.control.Run(ctx, "tv", "screen", "on"); err != nil {
			return fmt.Errorf("real mode stopped before any test: turn the screen on: %w", err)
		}
	}
	if !r.saved.On {
		if r.options.MAC == "" {
			return errors.New("real mode stopped before any test: the TV is off and its MAC isn't saved, so it can't be woken (turn it on)")
		}
		if err = r.wake(ctx); err != nil {
			return fmt.Errorf("real mode stopped before any test: %w", err)
		}
		tv, err = r.waitOn(ctx, true, r.options.Wait)
		if err != nil {
			return fmt.Errorf("real mode stopped before any test: %w", err)
		}
		r.saved.Volume, r.saved.Muted, r.saved.App = tv.Volume, tv.Muted, tv.App
	}
	if r.saved.Volume == nil || r.saved.App == "" || r.saved.Muted == nil {
		return errors.New("real mode stopped before any test: the TV didn't say its volume, mute and app, so they couldn't be put back")
	}
	return nil
}

func (r *Restorer) readSpeaker(ctx context.Context) (SpeakerState, error) {
	v, err := r.control.Speaker(ctx, "volume")
	if err != nil {
		return SpeakerState{}, err
	}
	volume, err := strconv.Atoi(v)
	if err != nil || volume < 0 || volume > 100 {
		return SpeakerState{}, fmt.Errorf("the speaker's volume: %q", v)
	}
	m, err := r.control.Speaker(ctx, "mute")
	if err != nil {
		return SpeakerState{}, err
	}
	if m != "on" && m != "off" {
		return SpeakerState{}, fmt.Errorf("the speaker's mute: %q", m)
	}
	return SpeakerState{volume, m == "on"}, nil
}

func (r *Restorer) restoreSpeaker(ctx context.Context) error {
	if r.speaker == nil {
		return nil
	}
	_, vErr := r.control.Speaker(ctx, "volume", strconv.Itoa(r.speaker.Volume))
	_, mErr := r.control.Speaker(ctx, "mute", onOff(r.speaker.Muted))
	return errors.Join(vErr, mErr)
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

func (r *Restorer) wake(ctx context.Context) error {
	if r.options.HasSpeaker || !r.options.AllowWake || r.options.MAC == "" {
		return errors.New("the TV cannot be woken without an explicit LG wake and a saved MAC, with no speaker")
	}
	return r.control.Run(ctx, "on")
}

func (r *Restorer) onNow(ctx context.Context) (bool, error) {
	for i := 0; i < 3; i++ {
		tv, err := r.control.Status(ctx)
		if err == nil {
			return tv.IsOn(), nil
		}
		if i < 2 {
			if err = waitPoll(ctx, r.options.Poll); err != nil {
				return false, err
			}
		}
	}
	return false, errors.New("beam status --json failed 3 times, so the TV's power couldn't be checked")
}

func waitPoll(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (r *Restorer) waitOn(ctx context.Context, want bool, limit time.Duration) (TV, error) {
	deadline, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	for deadline.Err() == nil {
		tv, err := r.control.Status(deadline)
		if err == nil && tv.IsOn() == want {
			return tv, nil
		}
		if waitPoll(deadline, r.options.Poll) != nil {
			break
		}
	}
	action := "turn off"
	if want {
		action = "come on"
	}
	return TV{}, fmt.Errorf("the TV didn't %s within %v", action, limit)
}

func (r *Restorer) putBack(ctx context.Context, s *SavedTV) error {
	// Never send TV volume or mute while a journey's speaker link might
	// still be in the scratch profile.
	if err := r.control.UnlinkSpeaker(); err != nil {
		return fmt.Errorf("unlinking the speaker, so the TV's volume and mute weren't put back: %w", err)
	}
	deadline, cancel := context.WithTimeout(ctx, r.options.Wait)
	defer cancel()
	// Give app restoration a bounded head start. If the app is no
	// longer available, reserve time to restore audio independently.
	appDeadline, cancelApp := context.WithTimeout(deadline, r.options.Wait/2)
	defer cancelApp()
	var appErr, lastErr error
	appRequested := false
	for deadline.Err() == nil {
		tv, err := r.control.Status(deadline)
		if err != nil || !tv.IsOn() {
			if err != nil {
				lastErr = err
			}
		} else if s.App != "" && tv.App != s.App && appDeadline.Err() == nil {
			if !appRequested || appErr != nil {
				args := []string{"tv", "app", s.App}
				if s.App == lgHome {
					// Not every LG lists its Home screen, and `tv app` then opens another app
					args = []string{"tv", "key", "HOME"}
				} else if strings.HasPrefix(s.App, "com.webos.app.hdmi") {
					args = []string{"tv", "input", "HDMI_" + strings.TrimPrefix(s.App, "com.webos.app.hdmi")}
				}
				appErr = r.control.Run(appDeadline, args...)
				appRequested = true
			}
		} else {
			// After waking or changing inputs, the LG may report its
			// foreground app before the audio service accepts writes.
			// Read back each field first, retry only different values, and
			// require the expected state even after a successful command.
			volumeMatches := s.Volume == nil || tv.Volume != nil && *tv.Volume == *s.Volume
			muteMatches := s.Muted == nil || tv.Muted != nil && *tv.Muted == *s.Muted
			if (s.App == "" || tv.App == s.App) && volumeMatches && muteMatches {
				return nil
			}
			var volumeErr, muteErr error
			if !volumeMatches && tv.Volume != nil {
				volumeErr = r.control.Run(deadline, "vol", strconv.Itoa(*s.Volume))
			}
			if !muteMatches && tv.Muted != nil {
				cmd := "unmute"
				if *s.Muted {
					cmd = "mute"
				}
				muteErr = r.control.Run(deadline, cmd)
			}
			if volumeErr != nil || muteErr != nil {
				lastErr = errors.Join(volumeErr, muteErr)
			}
		}
		if waitPoll(deadline, r.options.Poll) != nil {
			break
		}
	}
	return errors.Join(errors.New("the saved app, volume and mute weren't read back"), appErr, lastErr)
}

// RestoreSome puts back the speaker first and last, with the TV's state
// restored while the speaker is unlinked, even if an earlier step fails.
func (r *Restorer) RestoreSome(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.restored {
		return r.restoreErr
	}
	if err := r.control.StopRuns(); err != nil {
		return fmt.Errorf("stopping journey processes before restoration: %w", err)
	}
	first := r.restoreSpeaker(ctx)
	var tvErr error
	if r.saved != nil {
		on, err := r.onNow(ctx)
		if err == nil && !on {
			err = r.wake(ctx)
			if err == nil {
				_, err = r.waitOn(ctx, true, r.options.Wait)
			}
		}
		if err == nil {
			tvErr = r.putBack(ctx, r.saved)
		} else {
			tvErr = fmt.Errorf("after the test, couldn't wake the TV: %w", err)
		}
	}
	last := r.restoreSpeaker(ctx)
	return errors.Join(first, tvErr, last)
}

func (r *Restorer) restoreTV(ctx context.Context) error {
	if r.saved == nil {
		return nil
	}
	s := r.saved
	failed := []error{r.control.Run(ctx, "tv", "off", "--cancel"), r.control.Run(ctx, "cast", "quit")}
	on, err := r.onNow(ctx)
	if err != nil {
		return errors.Join(append(failed, err)...)
	}
	if s.On {
		if !on {
			err = r.wake(ctx)
			if err == nil {
				_, err = r.waitOn(ctx, true, r.options.Wait)
			}
			if err != nil {
				return errors.Join(append(failed, err)...)
			}
		}
		failed = append(failed, r.putBack(ctx, s))
		if s.ScreenOff {
			failed = append(failed, r.control.Run(ctx, "tv", "screen", "off"))
			deadline, cancel := context.WithTimeout(ctx, r.options.Wait)
			defer cancel()
			for deadline.Err() == nil {
				tv, err := r.control.Status(deadline)
				if err == nil && tv.Power == "Screen Off" {
					return errors.Join(failed...)
				}
				if waitPoll(deadline, r.options.Poll) != nil {
					break
				}
			}
			failed = append(failed, errors.New("Screen Off wasn't read back"))
		}
	} else {
		// Never wake a TV that was initially off in order to restore it.
		// A wake from the journey may still be booting, so wait briefly
		// for that before turning it off again.
		if !on {
			_, err = r.waitOn(ctx, true, r.options.LateBoot)
			if err == nil {
				on = true
			} else {
				// A timeout can mean every status request failed. Check
				// the actual power again before declaring it restored.
				on, err = r.onNow(ctx)
				if err != nil {
					return errors.Join(append(failed, err)...)
				}
			}
		}
		if on {
			failed = append(failed, r.putBack(ctx, s), r.control.Run(ctx, "off"))
			_, err = r.waitOn(ctx, false, 30*time.Second)
			failed = append(failed, err)
		}
	}
	return errors.Join(failed...)
}

// Restore is final and serialized. Stop every tracked journey group
// before sending restoration commands. A second caller waits for the first
// to finish and receives its result, rather than interrupting restoration.
func (r *Restorer) Restore(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.restored {
		return r.restoreErr
	}
	r.restored = true
	if err := r.control.StopRuns(); err != nil {
		r.restoreErr = fmt.Errorf("stopping journey processes before restoration: %w", err)
		return r.restoreErr
	}
	first := r.restoreSpeaker(ctx)
	tvErr := r.restoreTV(ctx)
	last := r.restoreSpeaker(ctx)
	r.restoreErr = errors.Join(first, tvErr, last)
	return r.restoreErr
}
