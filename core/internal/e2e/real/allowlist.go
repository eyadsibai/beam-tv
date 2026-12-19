//go:build linux || darwin

package real

import (
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	browserApp = "com.webos.app.browser"
	youtubeApp = "youtube.leanback.v4"
	hdmiApp    = "com.webos.app.hdmi"
	clipName   = "beam-e2e-clip.mp4"
	searchText = "nature documentary"
)

var appID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,255}$`)
var hdmiInput = regexp.MustCompile(`^(HDMI_)?[1-9]$`)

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
	if len(args) == 0 {
		return false
	}
	for _, fixed := range [][]string{
		{"status"}, {"status", "--json"}, {"tvs"}, {"apps"}, {"vol"}, {"mute"}, {"unmute"},
		{"off"}, {"on"}, {"tv", "on"}, {"wait-tv", "40"}, {"tv", "off", "--cancel"},
		{"tv", "input"}, {"tv", "apps"}, {"tv", "apps", "--json"}, {"tv", "remote"}, {"tv", "pipe"},
		{"tv", "key", "RIGHT", "LEFT", "UP", "DOWN"}, {"tv", "key", "HOME"}, {"tv", "key", "BACK"},
		{"tv", "notify", "beam e2e test"}, {"tv", "close", browserApp}, {"tv", "close", "youtube"},
		{"tv", "screen", "on"}, {"tv", "screen", "off"},
		{"youtube", "search", "--on-tv", searchText},
		{"cast", "status", "--json"}, {"cast", "stop"}, {"cast", "quit"},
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
		return args[1] == filepath.Join(r.root, "Videos", clipName) || clipURL(args[1])
	case len(args) == 5 && slices.Equal(args[:4], []string{"web", "--host", "127.0.0.1", "--port"}):
		return validPort(args[4])
	}
	return false
}
