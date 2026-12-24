// Package remotecontrol decides the contextual strip from existing device
// reports. It never connects to a TV, polls, wakes a device or sends a key. The
// base remote's fixed navigation, power and routed audio controls are separate.
package remotecontrol

import (
	"slices"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/apps"
)

type Output string

const (
	TV      Output = "tv"
	Speaker Output = "speaker"
)

// Target identifies the bound device, including its resolved endpoint. Endpoint
// is internal evidence and must not be exposed in a public UI or log. A caller
// that cannot identify the device reached (e.g. an unresolved address override)
// should leave the binding empty rather than manufacture a match.
type Target struct {
	Output     Output
	Name, Kind string
	Endpoint   string `json:"-"`
}

func (t Target) valid() bool {
	return (t.Output == TV || t.Output == Speaker) && t.Name != "" && t.Kind != "" && t.Endpoint != ""
}

type Mode string

const (
	Basic       Mode = "basic"
	YouTube     Mode = "youtube"
	HDMI        Mode = "hdmi"
	SpeakerOnly Mode = "speaker"
)

type Action string

const (
	Search     Action = "search_youtube"
	Inputs     Action = "inputs"
	Play       Action = "play"
	Pause      Action = "pause"
	VolumeUp   Action = "volume_up"
	VolumeDown Action = "volume_down"
	Mute       Action = "mute"
	Unmute     Action = "unmute"
)

// Controls are in display order.
type Control struct {
	Action  Action `json:"action"`
	Enabled bool   `json:"enabled"`
}

// Strip names the device that owns the playback controls. A cast stays
// on its own card until it can be tied to a device and a session.
type Strip struct {
	Mode   Mode   `json:"mode"`
	Target string `json:"target"`
	Route  string `json:"route,omitempty"`

	Instance string    `json:"instance,omitempty"` // distinguishes a new server from a late reply
	Source   string    `json:"source,omitempty"`   // web binding for a particular room and foreground app
	Controls []Control `json:"controls"`

	Volume *int `json:"volume,omitempty"`

	Sequence uint64 `json:"sequence,omitempty"`
}

// SpeakerTarget uses the speaker selected for this status read.
func SpeakerTarget(s device.Speaker) Target {
	i := s.Info()
	return Target{Speaker, i.Name, i.Kind, i.Host}
}

type SpeakerReport struct {
	target    Target
	status    device.SpeakerStatus
	transport bool
}

func ObserveSpeaker(s device.Speaker, st device.SpeakerStatus) *SpeakerReport {
	target := SpeakerTarget(s)
	_, transport := s.(device.SonosCommander)
	return &SpeakerReport{target, st, target.Kind == "sonos" && transport}
}

type Report struct {
	Target  Target
	TV      *device.Status
	Speaker *SpeakerReport
}

func basic(target Target) Strip {
	return Strip{Mode: Basic, Target: target.Name, Controls: []Control{}}
}

func (s *Strip) add(a Action) { s.Controls = append(s.Controls, Control{Action: a, Enabled: true}) }

// Decide uses an already collected status. Reports without proof of the
// selected device, app or playback capability leave just the fixed controls.
func Decide(r Report) Strip {
	s := basic(r.Target)
	if !r.Target.valid() {
		return s
	}
	if r.Target.Output == Speaker {
		if r.Speaker != nil && r.Speaker.target == r.Target {
			return speakerStrip(s, *r.Speaker)
		}
		return s
	}
	tv := r.TV
	if tv == nil || tv.Endpoint != r.Target.Endpoint || !tv.Answered.Power || !on(tv.Power) || !tv.Answered.App {
		return s
	}
	// The app identifies a source. It does not establish that the active
	// session handles playback commands or has a known clock.
	switch {
	case youtube(r.Target.Kind, tv.App):
		s.Mode, s.Route = YouTube, "tv"
		s.add(Search)
	case hdmi(r.Target.Kind, tv.App):
		s.Mode, s.Route = HDMI, "tv"
		s.add(Inputs)
	}
	return s
}

func on(power string) bool {
	switch strings.ToLower(power) {
	case "active", "on", "screen off":
		return true
	}
	return false
}

func youtube(kind, id string) bool {
	// Only these drivers identify the foreground app by ID.
	if kind != "lg" && kind != "androidtv" {
		return false
	}
	a := apps.Find("YouTube")
	return a != nil && slices.Contains(a.IDs(kind), id)
}

func hdmi(kind, id string) bool {
	if kind != "lg" {
		return false
	}
	return slices.Contains([]string{"com.webos.app.hdmi1", "com.webos.app.hdmi2", "com.webos.app.hdmi3", "com.webos.app.hdmi4"}, id)
}

func speakerStrip(s Strip, sp SpeakerReport) Strip {
	st := sp.status
	if !st.Answered.Volume && !st.Answered.Mute && !(st.Answered.Playback && sp.transport) {
		return s
	}
	s.Mode, s.Route = SpeakerOnly, "speaker"
	if st.Answered.Volume {
		s.add(VolumeUp)
		s.add(VolumeDown)
		if st.Volume.Known && st.Volume.Level >= 0 && st.Volume.Level <= 100 {
			level := st.Volume.Level
			s.Volume = &level
		}
	}
	if st.Answered.Mute {
		if st.Volume.Muted {
			s.add(Unmute)
		} else {
			s.add(Mute)
		}
	}
	if sp.transport {
		switch {
		case st.Answered.Playback && st.Playback == "PLAYING":
			s.add(Pause)
		case st.Answered.Playback && (st.Playback == "PAUSED_PLAYBACK" || st.Playback == "STOPPED"):
			s.add(Play)
		default:
			s.add(Play)
			s.add(Pause)
		}
	}
	return s
}
