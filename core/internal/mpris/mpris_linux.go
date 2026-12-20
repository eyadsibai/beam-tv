//go:build linux

package mpris

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/beamlog"
	"github.com/eyadsibai/beam-tv/core/internal/shared/dbus"
	"github.com/eyadsibai/beam-tv/core/internal/shared/runtime"
)

// How often, and how long.
var (
	tvOnEvery    = 10 * time.Second // between looks at the TV while it's on
	tvOffBackoff = [2]float64{15, 120}
	castLook     = 2 * time.Second         // how often to look for the caster's service to appear
	nameRetry    = [2]float64{30, 600}     // first and longest wait before asking again for a name someone else holds
	settleWait   = 1500 * time.Millisecond // after a key or a cast's end, before asking the TV
	reapWait     = 2 * time.Second         // for a killed command's output to close
	statusWait   = 20 * time.Second        // for beam tv status
	commandWait  = 30 * time.Second        // for a key, a seek, beam vol
	castLineMax  = 4 << 20
	micLook      = 2 * time.Second // between looks at who's using a microphone
	micWait      = 5 * time.Second // for pactl
)

const (
	propsIface  = "org.freedesktop.DBus.Properties"
	rootIface   = "org.mpris.MediaPlayer2"
	playerIface = "org.mpris.MediaPlayer2.Player"
)

// Run is beam mpris, until a signal or the bus ends it.
func Run(args []string, o Options) int {
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
		fmt.Fprint(o.Stdout, Help)
		return 0
	}
	b := &bridge{o: o, assumed: "Playing", last: map[string]string{}, wake: make(chan struct{}, 1)}
	conn, err := dbus.Session()
	if err != nil {
		b.log(err.Error())
		return 1
	}
	defer conn.Close()
	b.conn = conn
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	got, err := conn.RequestName(ctx, lockName, dbus.NameDoNotQueue)
	cancel()
	if err != nil {
		b.log(err.Error())
		return 1
	}
	if got != dbus.NamePrimaryOwner {
		return 0 // another bridge is running
	}
	dir, err := runtime.Dir("cast") // the caster's, never started from here
	if err != nil {
		b.log(err.Error())
		return 1
	}
	b.castSock = filepath.Join(dir, "control.sock")

	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer signal.Stop(signals)
	b.ctx, b.stop = context.WithCancel(context.Background())
	b.name = b.ownName(conn)
	conn.Handle(b.handle)

	b.mu.Lock()
	b.update()
	b.mu.Unlock()
	b.work.Add(1)
	go b.watchCast()
	// A DLNA TV or a Chromecast has nothing to ask, and one over HDMI-CEC doesn't say what plays
	// (and asking every 10 s would keep its adapter busy)
	if !castOnly[o.Kind] && o.Kind != "cec" {
		b.work.Add(1)
		go b.watchTV()
	}
	if !o.Calls.Off {
		b.work.Add(1)
		go b.watchCalls()
	}
	select {
	case <-signals:
	case <-conn.Done():
	}
	b.name.close() // first: an update as it all ends gives the name up no more ("couldn't release")
	b.stop()
	b.work.Wait() // what it ran is killed, and waited for (reapWait)
	return 0
}

// bridge is the player on the bus.
type bridge struct {
	o        Options
	conn     *dbus.Conn
	name     *ownedName
	castSock string
	ctx      context.Context // ends at the end: what's running then is killed
	stop     context.CancelFunc
	work     sync.WaitGroup
	wake     chan struct{} // see what the TV is doing now
	errMu    sync.Mutex

	mu      sync.Mutex
	cast    castState
	tv      tvStatus
	assumed string // the TV's playback status, as the keys left it
	app     string // the app in front when last asked ("" before the TV was asked)
	view    *view
	posAt   time.Time         // when the view was made: the cast's position counts on from then
	moving  bool              // and whether it does: the caster said playing, then
	last    map[string]string // what each property was last said to be
	call    callPause         // what a call on this computer paused
}

// log is a note on stderr, and in beam's log (the note redacted).
func (b *bridge) log(note string) { b.logSafe(note, "", note) }

// logSafe is a note on stderr, and in beam's log: safe (Beam's own words) and detail (free
// text, redacted).
func (b *bridge) logSafe(note, safe, detail string) {
	b.errMu.Lock()
	fmt.Fprintln(b.o.Stderr, "beam mpris: "+note)
	b.errMu.Unlock()
	beamlog.LogSafe("mpris", "WARN", safe, detail)
}

// ownName is the player's name on the bus, held while there's something to control.
func (b *bridge) ownName(conn *dbus.Conn) *ownedName {
	asking, abort := context.WithCancel(b.ctx) // ended by close, before b.ctx is
	return &ownedName{name: busName, log: b.log, backoff: newBackoff(nameRetry[0], nameRetry[1]),
		clock: time.Now, schedule: afterFunc, abort: abort,
		request: func() (bool, error) {
			ctx, cancel := context.WithTimeout(asking, 30*time.Second)
			defer cancel()
			got, err := conn.RequestName(ctx, busName, dbus.NameDoNotQueue)
			return got == dbus.NamePrimaryOwner || got == dbus.NameAlreadyOwner, err
		},
		release: func() error {
			ctx, cancel := context.WithTimeout(asking, 30*time.Second)
			defer cancel()
			return conn.ReleaseName(ctx, busName)
		}}
}

// ---------- what's shown ----------

// update works the view out again, and says what changed. With mu held.
func (b *bridge) update() {
	prev := b.view
	app := ""
	if b.tv.known {
		app = "+" + b.tv.app
	}
	if app != b.app { // a new app in front: assume it's playing until a key says otherwise
		b.app, b.assumed = app, "Playing"
	}
	expected := b.position() // where the last report has it now (b.cast is already the next)
	v := decide(b.cast, b.tv, b.o.Kind, b.assumed, b.o.Speaker)
	b.view, b.posAt, b.moving = v, time.Now(), b.cast.state() == "playing"
	snap := b.snapshot()
	changed, said := map[string]dbus.Variant{}, map[string]string{}
	for _, k := range changing {
		said[k] = fmt.Sprintf("%s %#v", snap[k].Sig, snap[k].Value)
		if b.last[k] != said[k] {
			changed[k] = snap[k]
		}
	}
	// What's said is what was last sent: a change that couldn't be is sent with the next
	if len(changed) > 0 && b.conn.Emit(objectPath, propsIface, "PropertiesChanged", "sa{sv}as", playerIface, changed, []string{}) == nil {
		for k := range changed {
			b.last[k] = said[k]
		}
	}
	if v != nil && prev != nil && v.source == "cast" && prev.source == "cast" && v.track == prev.track &&
		abs(v.position-expected) > 3_000_000 {
		b.conn.Emit(objectPath, playerIface, "Seeked", "x", v.position)
	}
	b.name.want(v != nil)
}

func abs(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}

// changing are the properties whose changes are signalled.
var changing = []string{"PlaybackStatus", "Metadata", "CanGoNext", "CanGoPrevious", "CanPlay", "CanPause", "CanSeek", "Volume"}

// snapshot is the player's properties that change. With mu held.
func (b *bridge) snapshot() map[string]dbus.Variant {
	v := b.view
	status, volume := "Stopped", 1.0
	if v != nil {
		status = v.status
		if v.hasVol {
			volume = v.volume
		}
	}
	return map[string]dbus.Variant{
		"PlaybackStatus": {Sig: "s", Value: status},
		"Metadata":       {Sig: "a{sv}", Value: b.metadata()},
		"CanGoNext":      {Sig: "b", Value: v != nil && v.canNext},
		"CanGoPrevious":  {Sig: "b", Value: v != nil && v.canPrev},
		"CanPlay":        {Sig: "b", Value: v != nil},
		"CanPause":       {Sig: "b", Value: v != nil},
		"CanSeek":        {Sig: "b", Value: v != nil && v.canSeek},
		"Volume":         {Sig: "d", Value: volume},
	}
}

func (b *bridge) metadata() map[string]dbus.Variant {
	if b.view == nil {
		return map[string]dbus.Variant{"mpris:trackid": {Sig: "o", Value: dbus.ObjectPath(noTrack)}}
	}
	out := map[string]dbus.Variant{}
	for _, f := range metadataFields(b.view) {
		value := f.value
		if f.sig == "o" {
			value = dbus.ObjectPath(f.value.(string))
		}
		out[f.key] = dbus.Variant{Sig: dbus.Signature(f.sig), Value: value}
	}
	return out
}

// position is the cast's, counted on from its last report while it plays. With mu held.
func (b *bridge) position() int64 {
	v := b.view
	if v == nil || v.source != "cast" {
		return 0
	}
	pos := v.position
	if v.status == "Playing" && b.moving {
		pos += time.Since(b.posAt).Microseconds()
	}
	if v.length != 0 {
		return min(pos, v.length)
	}
	return pos
}

// props are a D-Bus interface's properties, now. With mu held.
func (b *bridge) props(iface string) (map[string]dbus.Variant, bool) {
	switch iface {
	case rootIface:
		identity := clean(b.tv.name)
		if identity == "" {
			identity = "Living room TV"
		}
		return map[string]dbus.Variant{
			"CanQuit": {Sig: "b", Value: false}, "CanRaise": {Sig: "b", Value: canRaise()},
			"HasTrackList": {Sig: "b", Value: false}, "Identity": {Sig: "s", Value: identity},
			"SupportedUriSchemes": {Sig: "as", Value: []string{"file", "http", "https"}},
			"SupportedMimeTypes":  {Sig: "as", Value: []string{"video/mp4", "video/x-matroska", "video/webm", "video/quicktime"}},
		}, true
	case playerIface:
		p := b.snapshot()
		p["Rate"], p["MinimumRate"], p["MaximumRate"] = dbus.Variant{Sig: "d", Value: 1.0}, dbus.Variant{Sig: "d", Value: 1.0}, dbus.Variant{Sig: "d", Value: 1.0}
		p["Position"] = dbus.Variant{Sig: "x", Value: b.position()}
		p["CanControl"] = dbus.Variant{Sig: "b", Value: true}
		return p, true
	}
	return nil, false
}

func canRaise() bool {
	_, err := exec.LookPath("omarchy-shell")
	return err == nil
}

// ---------- the bus's calls ----------

// methods are what each interface's methods take.
var methods = map[string]map[string]dbus.Signature{
	propsIface:                            {"Get": "ss", "GetAll": "s", "Set": "ssv"},
	"org.freedesktop.DBus.Introspectable": {"Introspect": ""},
	"org.freedesktop.DBus.Peer":           {"Ping": "", "GetMachineId": ""},
	rootIface:                             {"Raise": "", "Quit": ""},
	playerIface: {"Next": "", "Previous": "", "Pause": "", "PlayPause": "", "Stop": "", "Play": "", "Seek": "x",
		"SetPosition": "ox", "OpenUri": "s"},
}

const (
	errUnknownMethod    = "org.freedesktop.DBus.Error.UnknownMethod"
	errUnknownObject    = "org.freedesktop.DBus.Error.UnknownObject"
	errInvalidArgs      = "org.freedesktop.DBus.Error.InvalidArgs"
	errUnknownInterface = "org.freedesktop.DBus.Error.UnknownInterface"
	errUnknownProperty  = "org.freedesktop.DBus.Error.UnknownProperty"
	errReadOnly         = "org.freedesktop.DBus.Error.PropertyReadOnly"
)

func (b *bridge) handle(m *dbus.Message) {
	if m.Type != dbus.TypeCall {
		return
	}
	if m.Path != objectPath {
		if strings.HasPrefix(objectPath, string(m.Path)+"/") || m.Path == "/" {
			if m.Member == "Introspect" && (m.Interface == "" || m.Interface == "org.freedesktop.DBus.Introspectable") {
				b.reply(m, "s", parentXML(string(m.Path)))
				return
			}
		}
		b.conn.ReplyError(m, errUnknownObject, fmt.Sprintf("no object at %s", m.Path))
		return
	}
	iface := m.Interface
	if iface == "" { // the member alone: they're all different
		for i, ms := range methods {
			if _, ok := ms[m.Member]; ok {
				iface = i
			}
		}
	}
	want, ok := methods[iface][m.Member]
	if !ok {
		b.conn.ReplyError(m, errUnknownMethod, fmt.Sprintf("%s.%s isn't a method here", iface, m.Member))
		return
	}
	if m.Signature != want {
		b.conn.ReplyError(m, errInvalidArgs, fmt.Sprintf("%s takes %q, not %q", m.Member, want, m.Signature))
		return
	}
	switch iface {
	case propsIface:
		b.properties(m)
		return
	case "org.freedesktop.DBus.Introspectable":
		b.reply(m, "s", introspection)
		return
	case "org.freedesktop.DBus.Peer":
		if m.Member == "GetMachineId" {
			b.reply(m, "s", machineID())
		} else {
			b.reply(m, "")
		}
		return
	}
	switch m.Member {
	case "Raise":
		if canRaise() {
			b.spawn("omarchy-shell", "eyad.beam", "remote")
		}
	case "Quit":
	case "Seek":
		b.seek(m.Body[0].(int64))
	case "SetPosition":
		b.setPosition(string(m.Body[0].(dbus.ObjectPath)), m.Body[1].(int64))
	case "OpenUri":
		uri := m.Body[0].(string)
		target := uri
		if strings.HasPrefix(uri, "file://") {
			target = unquote(uri[len("file://"):])
		}
		if strings.HasPrefix(target, "/") || strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") {
			b.spawn(b.o.Cast, "play", target)
		}
	default:
		b.act(m.Member)
	}
	b.reply(m, "")
}

// reply answers a call. An answer that can't be sent (one the bus wouldn't take) is an error
// instead: never no answer, which a caller waits 25 s for.
func (b *bridge) reply(m *dbus.Message, sig dbus.Signature, args ...any) {
	if err := b.conn.Reply(m, sig, args...); err != nil {
		select {
		case <-b.conn.Done():
		default:
			b.conn.ReplyError(m, "org.freedesktop.DBus.Error.Failed", "beam mpris couldn't send its answer: "+clean(err.Error()))
		}
	}
}

func (b *bridge) properties(m *dbus.Message) {
	b.mu.Lock()
	all, ok := b.props(m.Body[0].(string))
	b.mu.Unlock()
	if !ok {
		b.conn.ReplyError(m, errUnknownInterface, fmt.Sprintf("no interface %s", m.Body[0]))
		return
	}
	switch m.Member {
	case "GetAll":
		b.reply(m, "a{sv}", all)
	case "Get":
		v, ok := all[m.Body[1].(string)]
		if !ok {
			b.conn.ReplyError(m, errUnknownProperty, fmt.Sprintf("no property %s", m.Body[1]))
			return
		}
		b.reply(m, "v", v)
	case "Set":
		name, value := m.Body[1].(string), m.Body[2].(dbus.Variant)
		if _, ok := all[name]; !ok {
			b.conn.ReplyError(m, errUnknownProperty, fmt.Sprintf("no property %s", name))
			return
		}
		if m.Body[0] != playerIface || name != "Volume" {
			b.conn.ReplyError(m, errReadOnly, name+" is read-only")
			return
		}
		level, ok := value.Value.(float64)
		if value.Sig != "d" || !ok {
			b.conn.ReplyError(m, errInvalidArgs, "Volume is a double (d)")
			return
		}
		b.mu.Lock()
		offered := b.view != nil && b.view.hasVol
		b.mu.Unlock()
		if offered && !math.IsNaN(level) {
			b.spawn(b.o.Beam, "vol", fmt.Sprint(int(math.RoundToEven(math.Max(0, math.Min(1, level))*100))))
		}
		b.reply(m, "")
	}
}

// act sends a key from the bus: to the caster while it plays, else to the TV. A key pressed
// during a call is the last word: the call's end doesn't undo it.
func (b *bridge) act(action string) {
	b.mu.Lock()
	b.call = callPause{}
	b.press(action)
	b.mu.Unlock()
}

// press sends a key. With mu held.
func (b *bridge) press(action string) {
	v := b.view
	switch {
	case v == nil:
	case v.source == "cast":
		b.spawn(b.o.Cast, castCommand[action])
	default:
		var verb string
		verb, b.assumed = tvCommand(action, b.assumed)
		b.spawn(b.o.Beam, "tv", verb)
		b.update()
		b.poke()
	}
}

func (b *bridge) seek(offset int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.view != nil && b.view.canSeek {
		b.spawn(b.o.Cast, "seek", fmt.Sprint(seekTo(b.position(), offset)))
	}
}

func (b *bridge) setPosition(track string, position int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if v := b.view; v != nil && v.canSeek && track == v.track && position >= 0 && position <= v.length {
		b.spawn(b.o.Cast, "seek", fmt.Sprint(position/1_000_000))
	}
}

// poke has the TV asked soon (after settleWait), to see what a key or a cast's end did.
func (b *bridge) poke() {
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

// ---------- what it runs ----------

// spawn runs a command in the background; a failure is noted. (It mustn't wait for mu.)
func (b *bridge) spawn(argv ...string) {
	if b.ctx.Err() != nil { // the end: nothing new
		return
	}
	b.work.Add(1)
	go func() {
		defer b.work.Done()
		var errs strings.Builder
		code, err := b.command(commandWait, io.Discard, &errs, argv...)
		what := what(argv)
		switch {
		case b.ctx.Err() != nil: // killed at the end, as asked
		case err != nil:
			b.logSafe(strings.Join(argv[1:], " ")+" failed: "+err.Error(), what+": failed", err.Error())
		case code != 0:
			lines := strings.Split(strings.TrimSpace(errs.String()), "\n")
			last := lines[len(lines)-1]
			// The log names the command by its verb (an OpenUri's file never)
			b.logSafe(strings.Join(argv[1:], " ")+" failed: "+last, fmt.Sprintf("%s: exit %d", what, code), last)
		}
	}()
}

// command runs argv in a session of its own, and kills all of that if it runs past wait or
// beam mpris ends first. It waits for the command's output to close only reapWait after that.
func (b *bridge) command(wait time.Duration, stdout, stderr io.Writer, argv ...string) (int, error) {
	ctx, cancel := context.WithTimeout(b.ctx, wait)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error {
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil { // all gone, or not its group
			return cmd.Process.Kill()
		}
		return nil
	}
	cmd.WaitDelay = reapWait
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil && b.ctx.Err() == nil:
		return -1, errors.New("it took too long")
	case errors.As(err, &exit):
		return exit.ExitCode(), nil
	case err != nil && !errors.Is(err, exec.ErrWaitDelay):
		return -1, err
	}
	return 0, nil
}

var commandWord = regexp.MustCompile(`^-{0,2}[a-z][a-z0-9-]{0,23}$`)

// what is a command for the log: its program's name and its first word, if that's a
// command word (as tvcommon.log_args has it).
func what(argv []string) string {
	words := append([]string{filepath.Base(argv[0])}, argv[1:min(2, len(argv))]...)
	for i, w := range words {
		if !commandWord.MatchString(w) {
			words[i] = "…"
		}
	}
	return strings.Join(words, " ")
}

// ---------- watching ----------

// watchCast follows the caster's service while it runs; it never starts it (that's cast
// watch's job).
func (b *bridge) watchCast() {
	defer b.work.Done()
	for b.ctx.Err() == nil {
		if _, err := os.Stat(b.castSock); err != nil {
			b.sleep(castLook)
			continue
		}
		c, err := net.Dial("unix", b.castSock)
		if err != nil {
			b.sleep(castLook)
			continue
		}
		stop := context.AfterFunc(b.ctx, func() { c.Close() })
		b.follow(c)
		stop()
		c.Close()
		b.mu.Lock()
		was := b.cast.active() // the caster went while it played, without saying it stopped
		b.cast = nil
		b.update()
		if was {
			b.poke() // see what the TV went back to
		}
		b.mu.Unlock()
		b.sleep(castLook)
	}
}

// follow reads the caster's state, a line each change, until the connection ends.
func (b *bridge) follow(c net.Conn) {
	if _, err := io.WriteString(c, `{"cmd": "watch"}`+"\n"); err != nil {
		return
	}
	r := bufio.NewScanner(c)
	r.Buffer(make([]byte, 64<<10), castLineMax)
	for r.Scan() {
		var said any
		if json.Unmarshal(r.Bytes(), &said) != nil {
			continue
		}
		cs, _ := said.(map[string]any)
		b.mu.Lock()
		was := b.cast.active()
		b.cast = cs
		b.update()
		if was && !b.cast.active() {
			b.poke() // see what the TV went back to
		}
		b.mu.Unlock()
	}
}

// watchTV asks the TV now and then: every 10 s while it's on, backing off to 2 min while
// it isn't.
func (b *bridge) watchTV() {
	defer b.work.Done()
	off := newBackoff(tvOffBackoff[0], tvOffBackoff[1])
	for b.ctx.Err() == nil {
		var out strings.Builder
		code, err := b.command(statusWait, &out, io.Discard, b.o.Beam, "tv", "status")
		if b.ctx.Err() != nil {
			return
		}
		if err != nil {
			code = 1
			var start *exec.Error
			var path *os.PathError
			if errors.As(err, &start) || errors.As(err, &path) {
				b.log("can't run beam: " + err.Error())
			}
		}
		st := parseTVStatus(out.String(), code)
		b.mu.Lock()
		b.tv = st
		b.update()
		b.mu.Unlock()
		wait := tvOnEvery
		if st.on {
			off.reset()
		} else {
			wait = time.Duration(off.next() * float64(time.Second))
		}
		select { // a wake that came while the TV was asked is spent
		case <-b.wake:
		default:
		}
		select {
		case <-b.wake:
			b.sleep(settleWait) // let a key or a cast settle before asking
		case <-time.After(wait):
		case <-b.ctx.Done():
		}
	}
}

// watchCalls looks at who's using a microphone every micLook, and pauses what's playing on
// the TV while this computer is on a call (Teams, Zoom, Meet, ...), resuming it after. Without
// pactl (PipeWire's or PulseAudio's) it says so once and stops looking.
func (b *bridge) watchCalls() {
	defer b.work.Done()
	pactl, err := exec.LookPath("pactl")
	if err != nil {
		beamlog.LogSafe("mpris", "INFO", "no pactl: the TV isn't paused for calls", "")
		return
	}
	var w callWatch
	failed := false
	for b.ctx.Err() == nil {
		users, err := b.micUsers(pactl)
		switch {
		case b.ctx.Err() != nil:
			return
		case err != nil:
			if !failed { // once, not every 2 s
				b.logSafe("can't see who's using the microphone: "+err.Error(), "pactl: failed", err.Error())
			}
			failed = true
		default:
			failed = false
			b.onCall(w.look(b.o.Calls.onCall(users)))
		}
		b.sleep(micLook)
	}
}

// micUsers asks pactl which apps are recording from a microphone.
func (b *bridge) micUsers(pactl string) ([]micUser, error) {
	var outs, srcs strings.Builder
	if code, err := b.command(micWait, &outs, io.Discard, pactl, "-f", "json", "list", "source-outputs"); err != nil || code != 0 {
		return nil, fmt.Errorf("pactl list source-outputs: exit %d %v", code, err)
	}
	if strings.TrimSpace(outs.String()) == "[]" {
		return nil, nil
	}
	if code, err := b.command(micWait, &srcs, io.Discard, pactl, "-f", "json", "list", "sources"); err != nil || code != 0 {
		return nil, fmt.Errorf("pactl list sources: exit %d %v", code, err)
	}
	return micUsers([]byte(outs.String()), []byte(srcs.String()))
}

// onCall acts on a call's start or end: a start pauses what's playing; an end resumes it, if
// the call paused it, it's still what's there, and it's still paused.
func (b *bridge) onCall(event string) {
	if event == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	switch event {
	case "start":
		if b.view != nil && b.view.status == "Playing" {
			b.call = callPause{paused: true, what: playing(b.view, b.app)}
			beamlog.LogSafe("mpris", "INFO", "a call started: pausing the TV", "")
			b.press("Pause")
		}
	case "end":
		was := b.call
		b.call = callPause{}
		if was.paused && b.view != nil && b.view.status == "Paused" && playing(b.view, b.app) == was.what {
			beamlog.LogSafe("mpris", "INFO", "the call ended: resuming the TV", "")
			b.press("Play")
		}
	}
}

func (b *bridge) sleep(d time.Duration) {
	select {
	case <-time.After(d):
	case <-b.ctx.Done():
	}
}

// ---------- introspection ----------

const introspection = `<!DOCTYPE node PUBLIC "-//freedesktop//DTD D-BUS Object Introspection 1.0//EN"
 "http://www.freedesktop.org/standards/dbus/1.0/introspect.dtd">
<node name="/org/mpris/MediaPlayer2">
  <interface name="org.freedesktop.DBus.Introspectable">
    <method name="Introspect"><arg direction="out" type="s"/></method>
  </interface>
  <interface name="org.freedesktop.DBus.Peer">
    <method name="Ping"/>
    <method name="GetMachineId"><arg direction="out" type="s"/></method>
  </interface>
  <interface name="org.freedesktop.DBus.Properties">
    <method name="Get"><arg direction="in" type="s"/><arg direction="in" type="s"/><arg direction="out" type="v"/></method>
    <method name="Set"><arg direction="in" type="s"/><arg direction="in" type="s"/><arg direction="in" type="v"/></method>
    <method name="GetAll"><arg direction="in" type="s"/><arg direction="out" type="a{sv}"/></method>
    <signal name="PropertiesChanged"><arg type="s"/><arg type="a{sv}"/><arg type="as"/></signal>
  </interface>
  <interface name="org.mpris.MediaPlayer2">
    <method name="Raise"/>
    <method name="Quit"/>
    <property name="CanQuit" type="b" access="read"/>
    <property name="CanRaise" type="b" access="read"/>
    <property name="HasTrackList" type="b" access="read"/>
    <property name="Identity" type="s" access="read"/>
    <property name="SupportedUriSchemes" type="as" access="read"/>
    <property name="SupportedMimeTypes" type="as" access="read"/>
  </interface>
  <interface name="org.mpris.MediaPlayer2.Player">
    <method name="Next"/>
    <method name="Previous"/>
    <method name="Pause"/>
    <method name="PlayPause"/>
    <method name="Stop"/>
    <method name="Play"/>
    <method name="Seek"><arg name="Offset" direction="in" type="x"/></method>
    <method name="SetPosition"><arg name="TrackId" direction="in" type="o"/><arg name="Position" direction="in" type="x"/></method>
    <method name="OpenUri"><arg name="Uri" direction="in" type="s"/></method>
    <signal name="Seeked"><arg name="Position" type="x"/></signal>
    <property name="PlaybackStatus" type="s" access="read"/>
    <property name="Rate" type="d" access="read"/>
    <property name="MinimumRate" type="d" access="read"/>
    <property name="MaximumRate" type="d" access="read"/>
    <property name="Metadata" type="a{sv}" access="read"/>
    <property name="Volume" type="d" access="readwrite"/>
    <property name="Position" type="x" access="read"/>
    <property name="CanGoNext" type="b" access="read"/>
    <property name="CanGoPrevious" type="b" access="read"/>
    <property name="CanPlay" type="b" access="read"/>
    <property name="CanPause" type="b" access="read"/>
    <property name="CanSeek" type="b" access="read"/>
    <property name="CanControl" type="b" access="read"/>
  </interface>
</node>
`

// parentXML is the introspection of a path above the player's: its next part, as a node.
func parentXML(path string) string {
	rest := strings.TrimPrefix(strings.TrimPrefix(objectPath, path), "/")
	child, _, _ := strings.Cut(rest, "/")
	return `<!DOCTYPE node PUBLIC "-//freedesktop//DTD D-BUS Object Introspection 1.0//EN"
 "http://www.freedesktop.org/standards/dbus/1.0/introspect.dtd">
<node name="` + path + `">
  <interface name="org.freedesktop.DBus.Introspectable">
    <method name="Introspect"><arg direction="out" type="s"/></method>
  </interface>
  <node name="` + child + `"/>
</node>
`
}

func machineID() string {
	for _, f := range []string{"/etc/machine-id", "/var/lib/dbus/machine-id"} {
		if b, err := os.ReadFile(f); err == nil {
			return strings.TrimSpace(string(b))
		}
	}
	return ""
}
