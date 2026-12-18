package mpris

import (
	"encoding/json"
	"path/filepath"
	"strings"
)

// Calls are what pausing for a call on this computer is set to: on unless CallPause is off.
// Apps, when given, are the only ones that count; otherwise any app using a microphone does,
// but for Ignore and those in quietApps.
type Calls struct {
	Off    bool
	Apps   []string
	Ignore []string
}

// quietApps use the microphone without anyone being on a call: dictation, level meters,
// audio effects and recorders. A word matches an app's name or program (any case, part of it).
var quietApps = []string{
	"voxtype", "superwhisper", "whisper", "nerd-dictation", "hyprwhspr", "speech-dispatcher",
	"pavucontrol", "pwvucontrol", "volume control", "wiremix", "easyeffects", "noisetorch",
	"quickshell", "obs", "cava", "audacity",
}

// CallWords is a setting's list: words split at spaces and commas, lowercased.
func CallWords(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return r == ' ' || r == ',' || r == '\t' })
}

// CallOff is whether a BEAM_CALL_PAUSE value turns it off.
func CallOff(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "off", "0", "no", "false":
		return true
	}
	return false
}

// micUser is an app capturing a microphone.
type micUser struct{ name, binary string }

// matches is whether one of words is part of the app's name or its program's.
func (u micUser) matches(words []string) bool {
	name, bin := strings.ToLower(u.name), strings.ToLower(filepath.Base(u.binary))
	for _, w := range words {
		if w != "" && (strings.Contains(name, w) || bin != "" && strings.Contains(bin, w)) {
			return true
		}
	}
	return false
}

// onCall is whether any of the apps using a microphone is on a call, as c has it.
func (c Calls) onCall(users []micUser) bool {
	for _, u := range users {
		if len(c.Apps) > 0 {
			if u.matches(c.Apps) {
				return true
			}
			continue
		}
		if !u.matches(quietApps) && !u.matches(c.Ignore) {
			return true
		}
	}
	return false
}

// paStream is what's read of a pactl -f json list source-outputs entry, and of a sources one.
type paStream struct {
	Index      int               `json:"index"`
	Name       string            `json:"name"`
	Source     int               `json:"source"`
	Corked     bool              `json:"corked"`
	Properties map[string]string `json:"properties"`
}

// micUsers are the apps recording from a microphone: pactl's source outputs that are
// running, on a source that isn't a monitor (what the speakers play, which a recorder or a
// visualiser takes, isn't a call).
func micUsers(outputs, sources []byte) ([]micUser, error) {
	var outs, srcs []paStream
	if err := json.Unmarshal(outputs, &outs); err != nil {
		return nil, err
	}
	if len(outs) == 0 {
		return nil, nil
	}
	if err := json.Unmarshal(sources, &srcs); err != nil {
		return nil, err
	}
	monitor := map[int]bool{}
	for _, s := range srcs {
		monitor[s.Index] = s.Properties["device.class"] == "monitor" || strings.HasSuffix(s.Name, ".monitor")
	}
	var users []micUser
	for _, o := range outs {
		if o.Corked || monitor[o.Source] {
			continue
		}
		users = append(users, micUser{name: o.Properties["application.name"], binary: o.Properties["application.process.binary"]})
	}
	return users, nil
}

// How many looks in a row make a call start, and end: a microphone opened for a moment
// (a voice message, a device switch inside the call app) doesn't move the TV.
const (
	callStartLooks = 2
	callEndLooks   = 3
)

// callWatch follows looks at the microphone, and says when a call starts and ends.
type callWatch struct {
	on         bool
	busy, idle int
}

// look takes one look (whether a call app is on the microphone) and says "start", "end" or "".
func (w *callWatch) look(onCall bool) string {
	if onCall {
		w.busy, w.idle = w.busy+1, 0
		if !w.on && w.busy >= callStartLooks {
			w.on = true
			return "start"
		}
		return ""
	}
	w.busy, w.idle = 0, w.idle+1
	if w.on && w.idle >= callEndLooks {
		w.on = false
		return "end"
	}
	return ""
}

// callPause is what pausing for a call did: whether it paused, and what was playing then, so
// the call's end resumes only that, and only if nobody touched it since.
type callPause struct {
	paused bool
	what   string
}

// playing is what a view plays, to tell it from what plays later: the cast's track, or the
// app in front on the TV.
func playing(v *view, app string) string {
	if v == nil {
		return ""
	}
	if v.source == "cast" {
		return "cast " + v.track
	}
	return "tv " + app
}
