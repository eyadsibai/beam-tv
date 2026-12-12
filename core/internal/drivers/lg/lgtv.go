// Package lg is beam's driver for LG webOS TVs: SSAP (the TV's WebSocket API) on port
// 3001, pairing with a prompt on the TV, the pointer socket for keys, and Wake-on-LAN.
// It's the Go port of the Python lgtv, with its letter-grid typing (lggrid.py) and
// YouTube lounge (ytlounge.py): what it prints and sends the TV are the Python one's.
//
// driver.go is the device.Driver beam uses, with pipe.go, remote.go, grid.go, screen.go
// and local.go (devmode) behind it. What's left of lgtv's commands (screen and foreground
// in this file, youtube and ytsearch in youtube.go) is ported as it was, and comes into
// beam in the rest of Go beam step 2.
package lg

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

const homeApp = "com.webos.app.home"

type command func(tv *TV, args []string) error

// commands are lgtv's commands that aren't in beam yet, ported from the Python lgtv as
// they were: screen and foreground. Go beam step 2 brings them into beam (and the
// session), with youtube and ytsearch (youtube.go), which run without a connection. Those
// in beam already (cli, on the session) are gone from here.
var commands = map[string]command{"screen": cmdScreen, "foreground": cmdForeground}

// media are the media controls (beam play, ...), as webOS names them.
var media = map[string]string{"play": "play", "pause": "pause", "stop": "stop", "ff": "fastForward", "rew": "rewind"}

// strOr is d.get(key, def) printed with str().
func strOr(d *py.Object, key, def string) string {
	if d.Has(key) {
		return py.Str(d.Get(key))
	}
	return def
}

func cmdScreen(tv *TV, args []string) error {
	if len(args) == 0 || args[0] != "on" && args[0] != "off" {
		die("usage: lgtv screen off|on")
	}
	verb := "turnOnScreen"
	if args[0] == "off" {
		verb = "turnOffScreen"
	}
	_, err := tv.callAny([]string{"ssap://com.webos.service.tvpower/power/" + verb,
		"ssap://com.webos.service.tv.power/" + verb}, map[string]any{"standbyMode": "active"})
	return err
}

// inputConnected: something is plugged into this input. `connected` follows the signal,
// not the cable: a real LG reports the input you're watching as connected: false with
// hdmiPlugIn: true (#92).
func inputConnected(d *py.Object) bool {
	return py.Truthy(d.Get("connected")) || py.Truthy(d.Get("hdmiPlugIn"))
}

type app struct{ id, title string }

func listApps(tv *TV) ([]app, error) {
	p, err := tv.call("ssap://com.webos.applicationManager/listLaunchPoints", nil)
	if err != nil {
		return nil, err
	}
	var apps []app
	if list, ok := p.Get("launchPoints").([]any); ok {
		for _, lp := range list {
			o := py.AsObject(lp)
			apps = append(apps, app{py.Str(o.Get("id")), strOr(o, "title", "")})
		}
	}
	sort.SliceStable(apps, func(i, j int) bool { return py.Lower(apps[i].title) < py.Lower(apps[j].title) })
	return apps, nil
}

// Apps the TV opens but leaves out of its launch points, by the name it shows
var systemTitles = map[string]string{"com.webos.app.livetv": "Live TV", homeApp: "Home"}

var hdmiApp = regexp.MustCompile(`^com\.webos\.app\.hdmi(\d+)$`)

// appLabel is how to name an app or input to the user: its title, or HDMI N.
func appLabel(id string, apps []app) string {
	if m := hdmiApp.FindStringSubmatch(id); m != nil {
		return "HDMI " + m[1]
	}
	for i := len(apps) - 1; i >= 0; i-- { // dict(apps): the last one with this id
		if apps[i].id == id {
			if apps[i].title != "" {
				return apps[i].title
			}
			break
		}
	}
	if t := systemTitles[id]; t != "" {
		return t
	}
	return id
}

func foregroundApp(tv *TV) (string, error) {
	p, err := tv.call("ssap://com.webos.applicationManager/getForegroundAppInfo", nil)
	if err != nil {
		return "", err
	}
	if p.Has("appId") {
		return py.Str(p.Get("appId")), nil
	}
	return "", nil
}

// foregroundOrBlank is the app on screen, or "" when the TV won't say, or doesn't answer
// within wait: commands ask it on the side, and mustn't stall or fail over it.
func foregroundOrBlank(tv *TV, wait time.Duration) (string, error) {
	p, err := tv.callWait("ssap://com.webos.applicationManager/getForegroundAppInfo", nil, wait)
	var te tvError
	if errors.As(err, &te) || errors.Is(err, errNoAnswer) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if p.Has("appId") {
		return py.Str(p.Get("appId")), nil
	}
	return "", nil
}

// closeApp is SSAP's close; for an app DIAL launched (YouTube, by lgtv youtube or a phone's
// cast button), which the TV won't let SSAP close ("403 access denied"), DIAL's stop (#147).
// When DIAL can't stop it either, the error is SSAP's.
func closeApp(tv *TV, id string) error {
	_, err := tv.call("ssap://system.launcher/close", map[string]any{"id": id})
	var te tvError
	name, dial := dialApps[id]
	if err == nil || !dial || !errors.As(err, &te) || !strings.HasPrefix(te.text, "403") {
		return err
	}
	if dialStop(tv.host, name, 5*time.Second) != nil {
		return err
	}
	return nil
}

func cmdForeground(tv *TV, args []string) error {
	fg, err := foregroundApp(tv)
	if err != nil {
		return err
	}
	fmt.Println(fg)
	return nil
}

// keyboardFocus is the TV keyboard's focus in a registerRemoteKeyboard message, and
// whether the message says.
func keyboardFocus(msg message, id string) (focus, ok bool) {
	if msg.Get("id") != id {
		return false, false
	}
	w := py.AsObject(payloadOf(msg).Get("currentWidget"))
	if w == nil || !w.Has("focus") {
		return false, false
	}
	return py.Truthy(w.Get("focus")), true
}

// tvKeyboardOpen says whether the webOS system keyboard has focus right now.
func tvKeyboardOpen(tv *TV) (bool, error) {
	if err := tv.subscribe("kbdcheck", "ssap://com.webos.service.ime/registerRemoteKeyboard"); err != nil {
		return false, errLost{err}
	}
	for {
		msg, _ := tv.next(800 * time.Millisecond)
		if msg == nil {
			return false, nil
		}
		if focus, ok := keyboardFocus(msg, "kbdcheck"); ok {
			return focus, nil
		}
	}
}

// tvCaller is tv.call as the screenshots and grid typing take it.
func tvCaller(tv *TV) caller {
	return func(uri string) (*py.Object, error) { return tv.call(uri, nil) }
}

// valueArg is the link or search a command takes: its arguments (joined with spaces
// when join, else exactly one), or with --stdin alone, stdin's first line.
func valueArg(args []string, usage string, join bool) string {
	for _, a := range args {
		if a == "--stdin" {
			if len(args) != 1 {
				die(usage)
			}
			s, err := py.StdinLine(os.Stdin, false)
			if err != nil {
				die(err.Error())
			}
			return s
		}
	}
	if len(args) == 0 || !join && len(args) != 1 {
		die(usage)
	}
	if join {
		return strings.Join(args, " ")
	}
	return args[0]
}

func itoa(n int) string { return strconv.Itoa(n) }
