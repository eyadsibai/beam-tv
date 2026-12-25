package roku

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

var keys = func() map[string]string {
	out := map[string]string{}
	for _, key := range []string{"Home", "Rev", "Fwd", "Play", "Select", "Left", "Right", "Down", "Up", "Back", "InstantReplay", "Info", "Backspace", "Search", "Enter", "FindRemote", "VolumeDown", "VolumeMute", "VolumeUp", "PowerOff", "PowerOn", "Power", "ChannelUp", "ChannelDown", "InputTuner", "InputAV1", "InputHDMI1", "InputHDMI2", "InputHDMI3", "InputHDMI4"} {
		out[strings.ToUpper(key)] = key
	}
	for k, v := range map[string]string{"OK": "Select", "ENTER": "Select", "RETURN": "Back", "MENU": "Info", "FF": "Fwd", "REW": "Rev", "MUTE": "VolumeMute", "PLAYPAUSE": "Play", "POWER_ON": "PowerOn", "POWER_OFF": "PowerOff", "VOLUME_UP": "VolumeUp", "VOLUME_DOWN": "VolumeDown", "VOLUME_MUTE": "VolumeMute"} {
		out[k] = v
	}
	return out
}()

func keyName(key device.Key) (string, error) {
	if name, ok := keys[strings.ToUpper(strings.TrimSpace(string(key)))]; ok {
		return name, nil
	}
	return "", device.Errorf(device.ErrCantDo, fmt.Sprintf("no such Roku key %q", key))
}
func (d *Driver) CheckKeys(ks []device.Key) error {
	for _, k := range ks {
		if _, err := keyName(k); err != nil {
			return err
		}
	}
	return nil
}
func (s *session) press(ctx context.Context, action, key string) error {
	return s.withinLimits(ctx, key, func() error { return s.checkedKey(ctx, action, key) })
}

// checkedKey sends key to the receiver this session began with, whatever the volume limits.
func (s *session) checkedKey(ctx context.Context, action, key string) error {
	if _, err := s.currentReceiver(ctx); err != nil {
		return err
	}
	return s.pressKey(ctx, action, key)
}

func (s *session) pressKey(ctx context.Context, action, key string) error {
	return s.request(ctx, http.MethodPost, "/"+action+"/"+url.PathEscape(key), nil, nil)
}
func (s *session) Key(ctx context.Context, key device.Key) error {
	name, err := keyName(key)
	if err != nil {
		return err
	}
	return s.press(ctx, "keypress", name)
}

func (d *Driver) HoldKey(ctx context.Context, key device.Key, duration time.Duration) error {
	name, err := keyName(key)
	if err != nil {
		return err
	}
	opened, err := d.Connect(ctx, device.PairNever)
	if err != nil {
		return err
	}
	defer opened.Close()
	s := opened.(*session)
	if _, err := s.currentReceiver(ctx); err != nil {
		return err
	}
	if err := s.mayHold(ctx, name); err != nil {
		return err
	}
	downErr := s.withinLimits(ctx, name, func() error { return s.pressKey(ctx, "keydown", name) })
	// An explicit refusal says the key was not accepted. A lost response is
	// ambiguous, so still release on the same ECP origin.
	if downErr != nil && !errors.Is(downErr, device.ErrUnreachable) && ctx.Err() == nil {
		return downErr
	}
	if downErr == nil {
		timer := time.NewTimer(duration)
		defer timer.Stop()
		select {
		case <-ctx.Done():
		case <-timer.C:
		}
	}
	release, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	upErr := s.checkedKey(release, "keyup", name)
	if downErr != nil {
		return downErr
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return upErr
}

func levelUnavailable() error {
	return device.Errorf(device.ErrCantDo, "Roku doesn't report its volume level; use vol up or vol down")
}
func (s *session) Volume(context.Context) (device.Volume, error) {
	return device.Volume{}, levelUnavailable()
}
func (s *session) SetVolume(ctx context.Context, change device.VolumeChange) error {
	switch change.Step {
	case 1:
		return s.press(ctx, "keypress", "VolumeUp")
	case -1:
		return s.press(ctx, "keypress", "VolumeDown")
	default:
		return levelUnavailable()
	}
}
func (s *session) Mute(ctx context.Context, on bool) error {
	if on {
		return s.press(ctx, "keypress", "VolumeMute")
	}
	return s.withinLimits(ctx, "VolumeUp", func() error {
		if err := s.checkedKey(ctx, "keypress", "VolumeUp"); err != nil {
			return err
		}
		return s.checkedKey(ctx, "keypress", "VolumeDown")
	})
}

func (s *session) Media(ctx context.Context, action string) error {
	switch action {
	case "ff":
		return s.press(ctx, "keypress", "Fwd")
	case "rew":
		return s.press(ctx, "keypress", "Rev")
	case "play", "pause":
		var p struct {
			XMLName xml.Name `xml:"player"`
			State   string   `xml:"state,attr"`
			Error   string   `xml:"error,attr"`
		}
		if err := s.request(ctx, http.MethodGet, "/query/media-player", nil, &p); err != nil {
			return err
		}
		if (p.Error != "" && p.Error != "false") || (p.State != "play" && p.State != "pause") {
			return device.Errorf(device.ErrCantDo, "the Roku didn't report media playing or paused")
		}
		if p.State == action {
			return nil
		}
		return s.press(ctx, "keypress", "Play")
	default:
		return device.Unsupported(action)
	}
}

func (s *session) Type(ctx context.Context, text string, enter bool) error {
	for _, ch := range text {
		if err := s.press(ctx, "keypress", "Lit_"+string(ch)); err != nil {
			return err
		}
	}
	if enter {
		return s.press(ctx, "keypress", "Enter")
	}
	return nil
}
func (d *Driver) TypeText(ctx context.Context, text string, enter, asKeys bool) error {
	if asKeys {
		return device.Unsupported("type through ADB")
	}
	opened, err := d.Connect(ctx, device.PairNever)
	if err != nil {
		return err
	}
	defer opened.Close()
	return opened.(*session).Type(ctx, text, enter)
}
