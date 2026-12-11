// Package lgtv is the lgtv tool: control of LG webOS TVs over SSAP (the TV's WebSocket API),
// the Go port of the Python lgtv (.local/share/beam/lgtv.py) with its letter-grid typing
// (lggrid.py) and YouTube lounge (ytlounge.py). Its output, exit codes and what it sends
// the TV are the Python one's, held to it by tests/contract/test_lg*.py.
package lgtv

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

//go:embed help.txt
var help string

const homeApp = "com.webos.app.home"

// cleanups run before an interrupted lgtv exits (Ctrl+C, or killed): mpv closed, the
// terminal put back.
var (
	cleanupMu sync.Mutex
	cleanups  []func()
)

func atInterrupt(fn func()) func() {
	cleanupMu.Lock()
	defer cleanupMu.Unlock()
	cleanups = append(cleanups, fn)
	i := len(cleanups) - 1
	return func() {
		cleanupMu.Lock()
		defer cleanupMu.Unlock()
		cleanups[i] = nil
	}
}

// Main runs lgtv with its arguments (without the program name) and returns the exit code.
func Main(args []string) int {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sig
		cleanupMu.Lock()
		for i := len(cleanups) - 1; i >= 0; i-- {
			if cleanups[i] != nil {
				cleanups[i]()
			}
		}
		os.Exit(130)
	}()
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Print(help)
		return 0
	}
	cmd, args := args[0], args[1:]
	switch cmd {
	case "on":
		cmdOn(args)
		return 0
	case "cast":
		cmdCast(args)
		return 0
	case "devmode":
		cmdDevmode(args)
		return 0
	case "youtube", "yt":
		cmdYoutube(args)
		return 0
	case "ytsearch":
		cmdYtsearch(args)
		return 0
	case "host":
		fmt.Println(tvHost())
		return 0
	}
	fn, ok := commands[cmd]
	if !ok {
		die(fmt.Sprintf("unknown command %s; see: lgtv --help", py.Repr(cmd)))
	}
	tv := newTV("", cmd == "pair")
	tv.open()
	err := fn(tv, args)
	tv.close()
	if err != nil {
		var te tvError
		var lost errLost
		switch {
		case errors.As(err, &te):
			die(fmt.Sprintf("%s failed: %s", cmd, te.text))
		case errors.Is(err, errNoAnswer):
			die(fmt.Sprintf("%s failed: the TV didn't answer", cmd))
		case errors.As(err, &lost):
			die(fmt.Sprintf("%s failed: lost the connection to the TV", cmd))
		default:
			die(fmt.Sprintf("%s failed: %v", cmd, err))
		}
	}
	return 0
}

type command func(tv *TV, args []string) error

var commands map[string]command

func init() {
	commands = map[string]command{
		"status": cmdStatus, "vol": cmdVol, "volume": cmdVol,
		"mute":   func(tv *TV, a []string) error { return cmdMute(tv, true) },
		"unmute": func(tv *TV, a []string) error { return cmdMute(tv, false) },
		"off":    cmdOff, "screen": cmdScreen, "input": cmdInput, "hdmi": cmdInput,
		"apps": cmdApps, "app": cmdApp, "close": cmdClose, "foreground": cmdForeground, "open": cmdOpen,
		"notify": cmdNotify, "shot": cmdShot, "peek": cmdPeek, "key": cmdKey, "type": cmdType, "gridtype": cmdGridtype,
		"remote": cmdRemote, "pipe": cmdPipe, "pair": func(tv *TV, a []string) error { fmt.Println("paired."); return nil },
	}
	for name, action := range media {
		action := action
		commands[name] = func(tv *TV, a []string) error {
			_, err := tv.call("ssap://media.controls/"+action, nil)
			return err
		}
	}
}

var media = map[string]string{"play": "play", "pause": "pause", "stop": "stop", "ff": "fastForward", "rew": "rewind"}

// strOr is d.get(key, def) printed with str().
func strOr(d *py.Object, key, def string) string {
	if d.Has(key) {
		return py.Str(d.Get(key))
	}
	return def
}

func cmdStatus(tv *TV, args []string) error {
	p, err := tv.call("ssap://com.webos.service.tvpower/power/getPowerState", nil)
	var te tvError
	switch {
	case err == nil:
		fmt.Println("power:  ", strOr(p, "state", "?"))
	case !errors.As(err, &te):
		return err
	}
	app, err := tv.call("ssap://com.webos.applicationManager/getForegroundAppInfo", nil)
	if err != nil {
		return err
	}
	id := "?"
	if py.Truthy(app.Get("appId")) {
		id = py.Str(app.Get("appId"))
	}
	fmt.Println("app:    ", id)
	return cmdVol(tv, nil)
}

func cmdVol(tv *TV, args []string) error {
	var err error
	switch {
	case len(args) == 0:
		var v *py.Object
		if v, err = tv.call("ssap://audio/getVolume", nil); err != nil {
			return err
		}
		st := v
		if v.Has("volumeStatus") {
			if st = py.AsObject(v.Get("volumeStatus")); st == nil {
				return fmt.Errorf("the TV's volumeStatus isn't an object")
			}
		}
		var muted any = false
		if st.Has("muteStatus") {
			muted = st.Get("muteStatus")
		} else if st.Has("muted") {
			muted = st.Get("muted")
		}
		mark := ""
		if py.Truthy(muted) {
			mark = "(muted)"
		}
		fmt.Println("volume: ", strOr(st, "volume", "?"), mark)
	case args[0] == "up" || args[0] == "+":
		_, err = tv.call("ssap://audio/volumeUp", nil)
	case args[0] == "down" || args[0] == "-":
		_, err = tv.call("ssap://audio/volumeDown", nil)
	case py.IsDigits(args[0]):
		_, err = tv.call("ssap://audio/setVolume", map[string]any{"volume": clampVolume(args[0])})
	default:
		die("usage: lgtv vol [N|up|down]")
	}
	return err
}

// clampVolume is max(0, min(100, int(s))) for a string of digits.
func clampVolume(s string) int {
	n := 0
	for _, r := range s {
		d := py.DigitValue(r)
		if d < 0 {
			die("usage: lgtv vol [N|up|down]")
		}
		n = n*10 + d
		if n > 100 {
			return 100
		}
	}
	return n
}

func cmdMute(tv *TV, on bool) error {
	_, err := tv.call("ssap://audio/setMute", map[string]any{"mute": on})
	return err
}

func cmdOff(tv *TV, args []string) error {
	_, err := tv.call("ssap://system/turnOff", nil)
	return err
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

// ljust is f"{s:<n}".
func ljust(s string, n int) string {
	if k := len([]rune(s)); k < n {
		return s + strings.Repeat(" ", n-k)
	}
	return s
}

// inputConnected: something is plugged into this input. `connected` follows the signal,
// not the cable: a real LG reports the input you're watching as connected: false with
// hdmiPlugIn: true (#92).
func inputConnected(d *py.Object) bool {
	return py.Truthy(d.Get("connected")) || py.Truthy(d.Get("hdmiPlugIn"))
}

func cmdInput(tv *TV, args []string) error {
	p, err := tv.call("ssap://tv/getExternalInputList", nil)
	if err != nil {
		return err
	}
	var devices []*py.Object
	if list, ok := p.Get("devices").([]any); ok {
		for _, d := range list {
			if o := py.AsObject(d); o != nil {
				devices = append(devices, o)
			}
		}
	}
	if len(args) == 0 {
		for _, d := range devices {
			mark := ""
			if !inputConnected(d) {
				mark = "   (nothing connected)"
			}
			fmt.Printf("%s %s%s\n", ljust(py.Str(d.Get("id")), 12), strOr(d, "label", ""), mark)
		}
		return nil
	}
	q := args[0]
	want := q
	if py.IsDigits(q) {
		want = "HDMI_" + q
	}
	for _, d := range devices {
		id := py.Str(d.Get("id"))
		label := strOr(d, "label", "")
		if py.Lower(id) == py.Lower(want) || strings.Contains(py.Lower(label), py.Lower(q)) {
			if _, err := tv.call("ssap://tv/switchInput", map[string]any{"inputId": d.Get("id")}); err != nil {
				return err
			}
			fmt.Printf("switched to %s (%s)\n", id, label)
			return nil
		}
	}
	die(fmt.Sprintf("no input matching %s; see: lgtv input", py.Repr(q)))
	return nil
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

func cmdApps(tv *TV, args []string) error {
	apps, err := listApps(tv)
	if err != nil {
		return err
	}
	if len(args) == 1 && args[0] == "--json" {
		list := []any{}
		for _, a := range apps {
			list = append(list, py.NewObject().Set("id", a.id).Set("name", a.title))
		}
		fmt.Println(py.Dumps(list, false))
		return nil
	}
	for _, a := range apps {
		fmt.Printf("%s %s\n", ljust(a.title, 28), a.id)
	}
	return nil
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

// findApp is the installed app best matching args (apps: listApps's, if asked already).
func findApp(tv *TV, args []string, apps []app) (app, error) {
	q := py.Lower(strings.Join(args, " "))
	if py.Strip(q) == "" {
		die("no app named; see: lgtv apps")
	}
	if apps == nil {
		var err error
		if apps, err = listApps(tv); err != nil {
			return app{}, err
		}
	}
	for _, a := range apps {
		if py.Lower(a.id) == q || py.Lower(a.title) == q {
			return a, nil
		}
	}
	for _, a := range apps {
		if strings.Contains(py.Lower(a.title), q) || strings.Contains(py.Lower(a.id), q) {
			return a, nil
		}
	}
	if strings.Contains(q, ".") && !strings.Contains(q, " ") { // an exact id the list leaves out
		return app{q, appLabel(q, apps)}, nil
	}
	die(fmt.Sprintf("no app matching %s; see: lgtv apps", py.Repr(q)))
	return app{}, nil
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

func cmdApp(tv *TV, args []string) error {
	if len(args) == 0 {
		return cmdApps(tv, args)
	}
	var params json.RawMessage
	sendParams := false
	for i, a := range args {
		if a != "--params" {
			continue
		}
		bad := "--params needs a JSON object, e.g. --params '{\"key\": 1}'"
		if i+1 >= len(args) {
			die(bad)
		}
		v, err := py.Load([]byte(args[i+1]))
		if err != nil {
			die(bad)
		}
		params, sendParams = json.RawMessage(py.Dumps(v, true)), py.Truthy(v)
		args = append(append([]string(nil), args[:i]...), args[i+2:]...)
		break
	}
	if len(args) == 0 { // an empty name would match the first app installed
		die("usage: lgtv app <name|id> [--params JSON]")
	}
	a, err := findApp(tv, args, nil)
	if err != nil {
		return err
	}
	before, err := foregroundOrBlank(tv, 2*time.Second)
	if err != nil {
		return err
	}
	payload := map[string]any{"id": a.id}
	if sendParams {
		payload["params"] = params
	}
	r, err := tv.call("ssap://system.launcher/launch", payload)
	if err != nil {
		return err
	}
	opened := a.id
	if py.Truthy(r.Get("id")) {
		opened = py.Str(r.Get("id"))
	}
	noteLaunch(opened, before)
	fmt.Printf("launched %s\n", a.title)
	return nil
}

func cmdClose(tv *TV, args []string) error {
	home := false
	var rest []string
	for _, a := range args {
		if a == "--home" {
			home = true
		} else {
			rest = append(rest, a)
		}
	}
	if len(rest) == 0 {
		die("usage: lgtv close [--home] <name|id>")
	}
	apps, err := listApps(tv)
	if err != nil {
		return err
	}
	if apps == nil {
		apps = []app{}
	}
	a, err := findApp(tv, rest, apps)
	if err != nil {
		return err
	}
	onScreen, err := foregroundOrBlank(tv, 2*time.Second)
	if err != nil {
		return err
	}
	if _, err := tv.call("ssap://system.launcher/close", map[string]any{"id": a.id}); err != nil {
		return err
	}
	fmt.Printf("closed %s\n", a.title)
	prev := takePrevious(a.id)
	// webOS shows Home when the app on screen closes; one closed in the background changes nothing
	if home || onScreen != a.id || prev == "" || prev == a.id || prev == homeApp {
		return nil
	}
	label := appLabel(prev, apps)
	goBack := func() error {
		for i := 0; i < 12; i++ { // let the close land first (about 2 s at most)
			fg, err := foregroundOrBlank(tv, 2*time.Second)
			if err != nil {
				return err
			}
			if fg != a.id {
				break
			}
			time.Sleep(150 * time.Millisecond)
		}
		_, err := tv.call("ssap://system.launcher/launch", map[string]any{"id": prev})
		return err
	}
	if err := goBack(); err != nil { // the close worked; going back is a bonus
		why := err.Error()
		var te tvError
		if errors.As(err, &te) {
			why = te.text
		} else if errors.Is(err, errNoAnswer) {
			why = "TimeoutError"
		}
		if why == "" {
			why = "RuntimeError"
		}
		fmt.Fprintf(os.Stderr, "lgtv: couldn't go back to %s (%s); the TV stays where it went\n", label, why)
		return nil
	}
	fmt.Printf("back to %s\n", label)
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

func cmdOpen(tv *TV, args []string) error {
	target := valueArg(args, "usage: lgtv open <url> | --stdin", false)
	before, err := foregroundOrBlank(tv, 2*time.Second)
	if err != nil {
		return err
	}
	r, err := tv.call("ssap://system.launcher/open", map[string]any{"target": target})
	if err != nil {
		return err
	}
	opened := ""
	if r.Has("id") {
		opened = py.Str(r.Get("id"))
	}
	noteLaunch(opened, before) // the browser, usually
	return nil
}

func cmdNotify(tv *TV, args []string) error {
	if len(args) == 0 {
		die("usage: lgtv notify <message>")
	}
	_, err := tv.call("ssap://system.notifications/createToast", map[string]any{"message": strings.Join(args, " ")})
	return err
}

func cmdKey(tv *TV, args []string) error {
	if len(args) == 0 {
		die("usage: lgtv key UP|DOWN|LEFT|RIGHT|ENTER|BACK|HOME|EXIT|MENU|INFO|VOLUMEUP|... (several allowed)")
	}
	sock, err := tv.buttons()
	if err != nil {
		return err
	}
	defer closeSock(sock)
	for _, k := range args {
		if err := press(sock, strings.ToUpper(k)); err != nil {
			return errLost{err}
		}
		time.Sleep(150 * time.Millisecond)
	}
	return nil
}

const noKeyboard = "the TV's system keyboard isn't open. Apps like Plex, YouTube, Prime Video and Shahid draw " +
	"their own letter grid, which only takes arrow keys; typing reaches the grey " +
	"webOS keyboard (Web Browser, home search, some apps). For Plex, Prime Video " +
	"and Shahid use: lgtv gridtype <text>; for YouTube: lgtv ytsearch / lgtv youtube."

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

func cmdType(tv *TV, args []string) error {
	enter := false
	var words []string
	for _, a := range args {
		if a == "--enter" {
			enter = true
		} else {
			words = append(words, a)
		}
	}
	text := strings.Join(words, " ")
	if text == "" && !enter {
		die("usage: lgtv type [--enter] <text>   (with the TV's keyboard open)")
	}
	open, err := tvKeyboardOpen(tv)
	if err != nil {
		return err
	}
	if !open {
		fmt.Fprintf(os.Stderr, "lgtv: warning: %s\n", noKeyboard)
	}
	if text != "" {
		if _, err := tv.call("ssap://com.webos.service.ime/insertText", map[string]any{"text": text, "replace": 0}); err != nil {
			return err
		}
	}
	if enter {
		_, err = tv.call("ssap://com.webos.service.ime/sendEnterKey", nil)
	}
	return err
}

func cmdGridtype(tv *TV, args []string) error {
	if len(args) == 0 {
		die("usage: lgtv gridtype [--replace] <text>   (Plex, Prime Video or Shahid, search open)")
	}
	replace := args[0] == "--replace"
	if replace {
		args = args[1:]
	}
	fg, err := foregroundApp(tv)
	if err != nil {
		return err
	}
	ga := gridApp(fg)
	if ga == nil {
		var titles []string
		for _, g := range gridApps {
			titles = append(titles, g.title)
		}
		shown := fg
		if shown == "" {
			shown = "none"
		}
		die(fmt.Sprintf("the app on screen (%s) isn't one whose letter grid I know: %s", shown, strings.Join(titles, ", ")))
	}
	sock, err := tv.buttons()
	if err != nil {
		return err
	}
	var ops []op
	if replace {
		ops = append(ops, op{kind: "clear"})
	}
	ops = append(ops, op{kind: "text", text: strings.Join(args, " ")})
	units := gridUnits(ops)
	msg, err := gridType(tvCaller(tv), sock, fg, &units, nil)
	closeSock(sock)
	if err != nil {
		return err
	}
	if msg != "" {
		die(msg)
	}
	return nil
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
			s, err := stdinLine()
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

const stdinLineMax = 16 * 1024

// stdinLine is tvcommon.stdin_line: the first line of stdin, trimmed, at most 16 KB.
func stdinLine() (string, error) {
	var buf []byte
	one := make([]byte, 1)
	for len(buf) < stdinLineMax+2 {
		n, err := os.Stdin.Read(one)
		if n == 1 {
			buf = append(buf, one[0])
			if one[0] == '\n' {
				break
			}
		}
		if err != nil {
			break
		}
	}
	line := strings.TrimRight(string(buf), "\r\n")
	if len(line) > stdinLineMax {
		return "", fmt.Errorf("the line on stdin is longer than %d KB", stdinLineMax/1024)
	}
	if !utf8Valid(line) {
		return "", errors.New("what came on stdin isn't UTF-8 text")
	}
	text := py.Strip(line)
	if text == "" {
		return "", errors.New("nothing came on stdin")
	}
	return text, nil
}

func itoa(n int) string { return strconv.Itoa(n) }
