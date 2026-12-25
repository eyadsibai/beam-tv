//go:build linux || darwin

package real

import (
	"net/url"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

const (
	browserApp   = "com.webos.app.browser"
	youtubeApp   = "youtube.leanback.v4"
	hdmiApp      = "com.webos.app.hdmi"
	clipName     = "beam-e2e-clip.mp4"
	longClipName = "beam-e2e-long.mp4"
	// secondClipName follows it in the queue journey.
	secondClipName = "beam-e2e-long-b.mp4"
	searchText     = "nature documentary"
)

var appID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,255}$`)
var hdmiInput = regexp.MustCompile(`^((HDMI|hdmi)_)?[1-9]$`)

// The restorer turns an HDMI app ID into the exact "tv input HDMI_N"
// command. Check the suffix here before a snapshot can be saved.
func restorableApp(app string) bool {
	if suffix, ok := strings.CutPrefix(app, hdmiApp); ok {
		return len(suffix) == 1 && hdmiInput.MatchString(suffix)
	}
	return appID.MatchString(app)
}

func volumeArg(s string) bool {
	if s == "up" || s == "down" {
		return true
	}
	n, err := strconv.Atoi(s)
	return err == nil && n >= 0 && n <= 100 && s == strconv.Itoa(n)
}

func validPort(text string) bool {
	n, err := strconv.Atoi(text)
	return err == nil && n > 0 && n <= 65535 && text == strconv.Itoa(n)
}

func clipURL(text string) bool {
	u, err := url.Parse(text)
	return err == nil && u.Scheme == "http" && u.Hostname() == "127.0.0.1" && validPort(u.Port()) &&
		u.User == nil && u.Path == "/"+clipName && u.RawQuery == "" && u.Fragment == ""
}

func allowedArgs(r *runner, args []string) bool {
	if r.selection.Speaker != nil {
		return allowedSpeakerJourneyArgs(r, args)
	}
	if len(args) == 0 {
		return false
	}
	if r.intent.generic {
		if !r.intent.wake || r.selection.TV.MAC == "" {
			if args[0] == "off" || args[0] == "on" || slices.Equal(args, []string{"tv", "on"}) {
				return false
			}
		}
		if r.intent.optional.netflixMovie != "" && (slices.Equal(args, []string{"shows", "add", "checkfilm", "--kind", "movie"}) || slices.Equal(args, []string{"show", "checkfilm"})) {
			return true
		}
		if r.intent.optional.screenshot && (slices.Equal(args, []string{"tv", "shot"}) ||
			slices.Equal(args, []string{"tv", "shot", filepath.Join(r.root, "shot.png")}) ||
			len(args) == 3 && slices.Equal(args[:2], []string{"tv", "shot"}) && allowedShot(r, args[2]) ||
			slices.Equal(args, []string{"peek", "1"})) {
			return true
		}
		if optionalPublicDomain(r, args) != "" {
			return true
		}
		if allowedTiming(r, args) {
			return true
		}
		// The public video's pause and play, while YouTube plays it.
		if r.intent.optional.publicYouTube && (slices.Equal(args, []string{"tv", "pause"}) || slices.Equal(args, []string{"tv", "play"})) {
			return true
		}
	}
	// A sleep timer on Linux is a process in the scratch, which its watchdog
	// stops even if this run is killed. Elsewhere it could outlive the run.
	if runtime.GOOS == "linux" && slices.Equal(args, []string{"tv", "off", "--in", "2m"}) {
		return true
	}
	for _, fixed := range [][]string{
		{"status"}, {"status", "--json"}, {"tvs"}, {"apps"}, {"vol"}, {"mute"}, {"unmute"},
		{"off"}, {"on"}, {"tv", "on"}, {"wait-tv", "40"}, {"tv", "off", "--cancel"},
		{"tv", "input"}, {"tv", "apps"}, {"tv", "apps", "--json"}, {"tv", "remote"}, {"tv", "pipe"},
		{"tv", "key", "RIGHT", "LEFT", "UP", "DOWN"}, {"tv", "key", "HOME"}, {"tv", "key", "BACK"},
		{"tv", "notify", "beam e2e test"}, {"tv", "notify", arabicNotice},
		{"tv", "key", "RIGHT", "RIGHT"}, {"tv", "key", "LEFT", "LEFT"}, {"tv", "close", browserApp}, {"tv", "close", "youtube"},
		{"tv", "screen", "on"}, {"tv", "screen", "off"},
		{"youtube", "search", "--on-tv", searchText}, {"youtube", "search", "--on-tv", "--stdin"},
		{"seek", "30"}, {"seek", "+10"}, {"seek", "-5"},
		{"cast", "status", "--json"}, {"cast", "stop"}, {"cast", "quit"},
		{"cast", "next"}, {"cast", "prev"}, {"cast", "jump", "1"},
		{"cast", "pause"}, {"cast", "resume"}, {"cast", "resync"},
		{"tv", "vol"},
		{"-t", r.selection.TV.Name, "status"}, {"use", r.selection.TV.Name},
	} {
		if slices.Equal(args, fixed) {
			return true
		}
	}
	switch {
	case len(args) == 2 && args[0] == "vol":
		return volumeArg(args[1])
	case len(args) == 3 && slices.Equal(args[:2], []string{"tv", "input"}):
		return hdmiInput.MatchString(args[2])
	case len(args) == 3 && slices.Equal(args[:2], []string{"tv", "app"}):
		return appID.MatchString(args[2])
	case len(args) == 4 && args[0] == "-t" && args[2] == "vol":
		return args[1] != "" && strings.HasPrefix(r.selection.TV.Name, args[1]) && volumeArg(args[3])
	case len(args) == 2 && args[0] == "cast":
		return args[1] == filepath.Join(r.root, "Videos", clipName) || args[1] == filepath.Join(r.root, "Videos", longClipName) || clipURL(args[1])
	case len(args) == 3 && args[0] == "cast":
		return args[1] == filepath.Join(r.root, "Videos", longClipName) && args[2] == filepath.Join(r.root, "Videos", secondClipName)
	case len(args) == 4 && args[0] == "cast" && args[2] == "--to":
		return args[1] == filepath.Join(r.root, "Videos", longClipName) && args[3] == r.selection.TV.Name
	case len(args) == 5 && slices.Equal(args[:4], []string{"web", "--host", "127.0.0.1", "--port"}):
		return validPort(args[4])
	}
	return false
}

// allowedTiming are the timing journeys' own commands, in a run that asked for journeys by name.
func allowedTiming(r *runner, args []string) bool {
	if r.intent.run == nil || len(args) < 2 {
		return false
	}
	if slices.Equal(args, []string{"tv", "key", "PAUSE"}) {
		return true
	}
	if args[0] != "cast" {
		return false
	}
	if len(args) == 3 && args[1] == "seek" {
		n, err := strconv.Atoi(args[2])
		return err == nil && n >= 0 && n < timingClipSeconds && args[2] == strconv.Itoa(n)
	}
	return len(args) == 2 && args[1] == filepath.Join(r.root, "Videos", timingClipName)
}

// nearSpeaker is the same bounded two-point move as the real Sonos journey.
func nearSpeaker(volume int) int {
	if volume <= 98 {
		return volume + 2
	}
	return volume - 2
}

func speakerJourneyVolume(r *runner, value string) bool {
	return r.savedSpeaker != nil && (value == strconv.Itoa(r.savedSpeaker.Volume) ||
		value == strconv.Itoa(nearSpeaker(r.savedSpeaker.Volume)))
}

func allowedSpeakerJourneyArgs(r *runner, args []string) bool {
	name := r.selection.Speaker.Name
	for _, fixed := range [][]string{
		{"status"}, {"status", "--json"}, {"vol"},
	} {
		if slices.Equal(args, fixed) {
			return true
		}
	}
	if r.speakerLink == "" {
		if slices.Equal(args, []string{"tv", "off", "--cancel"}) || slices.Equal(args, []string{"cast", "quit"}) {
			return true
		}
		// Save may turn on a dark screen before capturing its returned
		// snapshot. No linked speaker journey may change the panel.
		if (r.savedTV == nil || r.savedTV.ScreenOff) && slices.Equal(args, []string{"tv", "screen", "on"}) {
			return true
		}
		// TV audio/input writes are only the known saved values during
		// restoration, while the selected speaker is unlinked.
		if r.savedTV != nil {
			saved := r.savedTV
			if saved.Volume != nil && slices.Equal(args, []string{"vol", strconv.Itoa(*saved.Volume)}) {
				return true
			}
			if saved.Muted != nil && ((*saved.Muted && slices.Equal(args, []string{"mute"})) ||
				(!*saved.Muted && slices.Equal(args, []string{"unmute"}))) {
				return true
			}
			if saved.ScreenOff && slices.Equal(args, []string{"tv", "screen", "off"}) {
				return true
			}
			if strings.HasPrefix(saved.App, "com.webos.app.hdmi") {
				if slices.Equal(args, []string{"tv", "input", "HDMI_" + strings.TrimPrefix(saved.App, "com.webos.app.hdmi")}) {
					return true
				}
			} else if saved.App == "com.webos.app.home" {
				if slices.Equal(args, []string{"tv", "key", "HOME"}) {
					return true
				}
			} else if slices.Equal(args, []string{"tv", "app", saved.App}) {
				return true
			}
		}
	} else {
		for _, fixed := range [][]string{
			{"mute"}, {"unmute"}, {"sonos"}, {"sonos", "volume"}, {"sonos", "mute"},
			{"sonos", "playback"}, {"sonos", "mute", "on"}, {"sonos", "mute", "off"},
			{"sonos", "relative_volume", "2"}, {"sonos", "relative_volume", "+2"},
			{"sonos", "relative_volume", "-2"},
			// These exact invalid invocations are already tested by the
			// legacy speaker journey, including refusal and unchanged state.
			{"sonos", "volume", "-5"}, {"sonos", "relative_volume", "x"}, {"sonos", "mute", "maybe"},
		} {
			if slices.Equal(args, fixed) {
				return true
			}
		}
		if len(args) == 2 && args[0] == "vol" && speakerJourneyVolume(r, args[1]) {
			return true
		}
		if len(args) == 3 && slices.Equal(args[:2], []string{"sonos", "volume"}) && speakerJourneyVolume(r, args[2]) {
			return true
		}
	}
	if len(args) == 4 && args[0] == "-s" && args[2] == "vol" &&
		(args[1] == name || args[1] == "no-such-speaker") {
		return speakerJourneyVolume(r, args[3])
	}
	if len(args) == 3 && args[0] == "--speaker="+name && args[1] == "vol" {
		return speakerJourneyVolume(r, args[2])
	}
	return false
}

// optionalPublicDomain applies only after the exact journey command and
// selected profile have passed their guards. Ordinary commands retain
// the dead proxy, even in a run with these optional journeys enabled.
func optionalPublicDomain(r *runner, args []string) string {
	if r.intent.generic && r.selection.Speaker == nil {
		if r.intent.optional.publicYouTube && (slices.Equal(args, []string{"tv", "youtube", publicYouTubeID}) ||
			slices.Equal(args, []string{"youtube", publicYouTubeID})) {
			return "www.youtube.com"
		}
		if r.intent.optional.publicYouTube && slices.Equal(args, []string{"cast", publicShortLink}) ||
			r.intent.optional.fourK && slices.Equal(args, []string{"cast", public4KLink}) {
			return publicLinkDomains
		}
		if r.intent.optional.devmode && slices.Equal(args, []string{"devmode", "status"}) {
			return "developer.lge.com"
		}
	}
	return ""
}
