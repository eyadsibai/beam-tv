package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// One activity never re-runs scene selection. In particular neither a new
// default speaker nor the TV selected by another window receives its undo.
type activityTarget struct {
	outputs      []device.AudioTarget
	tv           device.Driver
	session      device.Session
	audio        device.Speaker
	name, linked string
	settings     *config.Dict
}

func (d *activityTarget) preflight(ctx context.Context, steps []activityStep) error {
	for i := range steps {
		p := &steps[i]
		switch p.Field {
		case "app":
			apps, err := d.session.Apps(ctx)
			if err != nil {
				return err
			}
			var matches []string
			for _, app := range apps {
				if strings.EqualFold(app.ID, p.Wanted) {
					matches = []string{app.ID}
					break
				}
				if strings.EqualFold(app.Name, p.Wanted) {
					matches = append(matches, app.ID)
				}
			}
			if len(matches) != 1 {
				return fmt.Errorf("line %d: choose one installed app by its exact ID or full name", p.Line)
			}
			p.Wanted = matches[0]
			if d.settings.VolumeLimits().HasStartup(p.Wanted) {
				return errors.New("app startup volume rules would add an untracked write; use the plain scene")
			}
		case "input":
			matches, err := d.session.Inputs(ctx)
			if err != nil {
				return err
			}
			found := false
			for _, in := range matches {
				if in.ID == p.Wanted || "HDMI_"+p.Wanted == in.ID {
					p.Wanted = in.ID
					found = true
					break
				}
			}
			if !found {
				return fmt.Errorf("line %d: use an input listed by this TV", p.Line)
			}
		case "wait", "wait-tv":
			continue
		}
		if err := d.check(p.Field, p.Wanted); err != nil {
			return err
		}
		if _, err := d.read(ctx, p.Field); err != nil {
			return fmt.Errorf("cannot observe %s on line %d: %w", p.Field, p.Line, err)
		}
	}
	return nil
}

// Configuration alone does not detect a replacement at the same address.
func (d *activityTarget) identity(ctx context.Context, s *config.Dict, keys []string) string {
	if d.audio != nil {
		endpoint, ok := d.audio.(device.ActivityEndpoint)
		if !ok {
			return ""
		}
		uid, err := endpoint.ActivityIdentity(ctx)
		if err != nil || uid == "" {
			return ""
		}
		keys = append(slices.Clone(keys), uid)
	}
	return outputGeneration(d.name, s, keys)
}

func (d *activityTarget) ops(keys []string) activityIO {
	ops := activityIO{
		outputs: d.outputs,
		read:    d.read, write: d.write, check: d.check,
		generation: func() string {
			s, err := config.Settings()
			if err != nil || config.OtherAddress(d.tv.Info().Kind) != "" {
				return ""
			}
			check, stop := context.WithTimeout(context.Background(), 2*time.Second)
			defer stop()
			return d.identity(check, s, keys)
		},
	}
	// A TV revision cannot protect a separate speaker. A linked room
	// needs a conditional operation on each endpoint before enabling it.
	if driver, ok := d.session.(interface {
		RestoreIfUnchanged(context.Context, string, string, string) (bool, error)
	}); ok && d.audio == nil {
		ops.compare = driver.RestoreIfUnchanged
	}
	return ops
}

// check applies to both directions. Never resurrect an app's startup
// volume rule as an unrecorded side effect of manual recovery.
func (d *activityTarget) check(k, v string) error {
	field := strings.TrimPrefix(k, "tv.")
	switch field {
	case "volume":
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > 100 {
			return errors.New("the volume is outside 0 to 100")
		}
		which, name := "tv", d.name
		if field == k && d.audio != nil {
			which, name = "speaker", d.linked
		}
		if cap, ok := d.settings.VolumeLimits().Cap(which, name, time.Now()); ok && n > cap {
			return fmt.Errorf("%s volume %d is above the current limit of %d", name, n, cap)
		}
	case "mute":
		if v != "true" && v != "false" {
			return errors.New("invalid mute request")
		}
	case "power":
		if v != "on" && v != "off" {
			return errors.New("invalid power request")
		}
	case "app", "input":
		if v == "" {
			return errors.New("no confirmed app or input")
		}
		if d.settings.VolumeLimits().HasStartup(v) {
			return errors.New("this app has a startup volume rule; use a direct command")
		}
	default:
		return errors.New("unsupported activity property")
	}
	return nil
}

func (d *activityTarget) read(ctx context.Context, k string) (string, error) {
	switch k {
	case "app", "input":
		app, err := d.session.Foreground(ctx)
		if err != nil {
			return "", err
		}
		if app.ID == "" {
			return "", errors.New("TV did not say which app is open")
		}
		if k == "input" {
			if ctl, ok := d.session.(interface{ ActivityInput(string) string }); ok {
				if id := ctl.ActivityInput(app.ID); id != "" {
					return id, nil
				}
			}
		}
		if len(app.ID) > 512 || strings.ContainsAny(app.ID, "?#:!/") || strings.IndexFunc(app.ID, unicode.IsControl) >= 0 {
			return "", errors.New("unrecognized foreground identifier")
		}
		return app.ID, nil
	case "power":
		st, err := d.session.Status(ctx)
		if errors.Is(err, device.ErrOff) {
			return "off", nil
		}
		if err != nil || !st.Answered.Power || st.Power == "" {
			return "", errors.New("power state unknown")
		}
		if !powerOn(st.Power) {
			return "off", nil
		}
		return "on", nil
	}
	var v device.Volume
	var err error
	mute := strings.HasSuffix(k, "mute")
	if !strings.HasPrefix(k, "tv.") && d.audio != nil {
		if mute {
			if reader, ok := d.audio.(device.SpeakerReader); ok {
				on, err := reader.Muted(ctx)
				return strconv.FormatBool(on), err
			}
			state, err := d.audio.Status(ctx)
			if !state.Answered.Mute {
				return "", errors.New("linked speaker didn't report mute")
			}
			return strconv.FormatBool(state.Volume.Muted), err
		}
		v, err = d.audio.Volume(ctx)
	} else {
		if mute {
			if reader, yes := d.session.(interface {
				ObservedMute(context.Context) (bool, error)
			}); yes {
				muted, err := reader.ObservedMute(ctx)
				return strconv.FormatBool(muted), err
			}
			return "", errors.New("TV doesn't confirm mute")
		}
		v, err = d.session.Volume(ctx)
	}
	if err != nil {
		return "", err
	}
	if !v.Known {
		return "", errors.New("the device didn't report its level")
	}
	return strconv.Itoa(v.Level), nil
}

func (d *activityTarget) write(ctx context.Context, k, v string) error {
	// Quiet windows and limits may change between start and stop.
	current, err := config.Settings()
	if err != nil {
		return err
	}
	d.settings = current
	if err := d.check(k, v); err != nil {
		return err
	}
	useSpeaker := !strings.HasPrefix(k, "tv.") && d.audio != nil
	switch strings.TrimPrefix(k, "tv.") {
	case "mute":
		if useSpeaker {
			return d.audio.Mute(ctx, v == "true")
		}
		return d.session.Mute(ctx, v == "true")
	case "volume":
		level, err := strconv.Atoi(v)
		if err != nil {
			return err
		}
		delta := device.VolumeChange{To: level}
		target := d.outputs[0]
		if useSpeaker {
			target = d.outputs[1]
		}
		if err := target.CheckRequestedLevel(ctx, level); err != nil {
			return err
		}
		if useSpeaker {
			return d.audio.SetVolume(ctx, delta)
		}
		return d.session.SetVolume(ctx, delta)
	case "app", "input":
		if k == "input" {
			inputs, err := d.session.Inputs(ctx)
			if err != nil {
				return err
			}
			for _, in := range inputs {
				if in.ID == v {
					return d.session.SetInput(ctx, in)
				}
			}
		}

		if err := d.validForeground(ctx, v); err != nil {
			return err
		}
		return d.session.Launch(ctx, device.App{ID: v}, nil)
	case "power":
		if v == "on" {
			return errors.New("turn the TV on before an activity; ownership of standby is unknown")
		}
		return d.session.Power(ctx, false)
	}
	return errors.New("unsupported activity property")
}

// A foreground ID is observed data. A fresh restore only launches a
// known native ID without any parameters or content.
func (d *activityTarget) validForeground(ctx context.Context, id string) error {
	apps, err := d.session.Apps(ctx)
	if err != nil {
		return err
	}
	for _, app := range apps {
		if app.ID == id {
			return nil
		}
	}
	if driver, ok := d.session.(interface{ IsTVInput(string) bool }); ok && driver.IsTVInput(id) {
		return nil
	}
	return errors.New("previous app or input is unavailable")
}
