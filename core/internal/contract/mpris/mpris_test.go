//go:build linux

// Package mpris is beam's contract for beam mpris, the media keys: the TV as a media player
// on the session bus (MPRIS), for desktop media keys, playerctl and bar widgets. What the
// desktop sees there, and what its keys reach: the caster while it plays something, otherwise
// the TV's keys through beam tv.
//
// Every test has a session bus of its own (dbus-daemon, see dbustest), which beam is told of
// as a desktop session tells it: DBUS_SESSION_BUS_ADDRESS. The TV is the Android TV
// simulator, paired; the caster's background service is a stand-in on its socket (castStub
// below), which keeps what it was sent. The test looks at the player through its own
// connection to the bus, as playerctl would.
//
// This file is what the tests share. What the player shows and does while casting is in
// cast_test.go; while a TV app is in front, in tv_test.go; when it's on the bus, a second
// copy and how it ends, in life_test.go.
package mpris

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/drivers/androidtv/remotev2"
	"github.com/eyadsibai/beam-tv/core/internal/shared/dbus"
	"github.com/eyadsibai/beam-tv/core/internal/shared/dbus/dbustest"
	"github.com/eyadsibai/beam-tv/core/internal/sim/atvremote"
)

func TestMain(m *testing.M) {
	// What the Python media keys need: uv, and its cache, filled before the run (the tests have
	// no network). Asked here, while HOME is still yours
	if _, err := os.Stat(pythonMpris()); err == nil {
		for k, ask := range map[string][]string{"UV_CACHE_DIR": {"cache", "dir"}, "UV_PYTHON_INSTALL_DIR": {"python", "dir"}} {
			if out, err := exec.Command("uv", ask...).Output(); err == nil && os.Getenv(k) == "" {
				os.Setenv(k, strings.TrimSpace(string(out)))
			}
		}
	}
	contract.Main(m, contract.Programs{"cast-service": castStub})
}

// pythonMpris is the Python media keys, while they're there.
func pythonMpris() string { return filepath.Join(repoRoot(), ".local/share/beam/mpris.py") }

func repoRoot() string {
	dir, _ := os.Getwd()
	for d := dir; d != filepath.Dir(d); d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, "core", "go.mod")); err == nil {
			return d
		}
	}
	return dir
}

const (
	playerName  = "org.mpris.MediaPlayer2.beam_tv"
	bridgeName  = "io.github.beamtv.MprisBridge" // held for as long as it runs: one a session
	path        = dbus.ObjectPath("/org/mpris/MediaPlayer2")
	rootIface   = "org.mpris.MediaPlayer2"
	playerIface = "org.mpris.MediaPlayer2.Player"
	propsIface  = "org.freedesktop.DBus.Properties"

	tvName  = "living"
	netflix = "com.netflix.ninja"
	home    = "com.google.android.tvlauncher"

	// Android's key codes, as the simulator keeps them
	keyPlay   = 126
	keyPause  = 127
	keyStop   = 86
	keyFF     = 90
	keyRewind = 89
)

var strict = os.Getenv("BEAM_CONTRACT_STRICT") != ""

// desk is a test's home, with its bus, TV and caster.
type desk struct {
	*contract.Home
	t      *testing.T
	bus    *dbustest.Bus
	conn   *dbus.Conn // the test's own, as playerctl's
	tv     *contract.Sim
	caster string // the caster stand-in's state file
	// extraConfig is a line for the config, after the TV's
	extraConfig string
	casterProc  *contract.Process // the caster's stand-in, once it's started
}

// option is a way a test's home differs.
type option func(*settings)

type settings struct {
	kind    string // the TV's: androidtv (the simulator), or dlna
	app     string // in front on the TV at the start
	speaker bool   // a speaker is linked to the TV
	raise   bool   // omarchy-shell is there (CanRaise)
}

func dlnaTV(s *settings)      { s.kind = "dlna" }
func withSpeaker(s *settings) { s.speaker = true }
func withRaise(s *settings)   { s.raise = true }
func showing(app string) option {
	return func(s *settings) { s.app = app }
}

// newDesk is a home with an Android TV (the simulator, showing its home screen unless told
// otherwise), a session bus and the test's connection to it. Nothing runs beam mpris yet.
func newDesk(t *testing.T, opts ...option) *desk {
	t.Helper()
	t.Parallel()
	s := settings{kind: "androidtv", app: home}
	for _, o := range opts {
		o(&s)
	}
	contract.Need(t, dbustest.Daemon() != "", "no dbus-daemon, for a session bus of the test's own")
	h := contract.New(t)
	d := &desk{Home: h, t: t, caster: h.Path("cast-state.json")}

	// The session bus, where a desktop session says it is
	d.bus = dbustest.Start(t, h.Path("run/bus"), strict)
	c, err := dbus.Dial(d.bus.Address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	d.conn = c

	// beam's own tools, as an install has them beside beam: cast, and beam-core for the
	// bash beam a Python tool runs by its whole path
	must(t, os.Symlink(contract.Repo(".local/bin/cast"), h.Path("install/bin/cast")))
	d.Home = d.With("BEAM_CORE_BIN=" + h.Path("install/bin/beam-core"))
	if _, err := os.Stat(pythonMpris()); err == nil {
		d.pythonTools()
	}

	speaker := ""
	if s.speaker {
		// It's never asked: beam mpris only needs to know it's there
		speaker = " speaker=den"
		d.extraConfig = `BEAM_SPEAKER_den="heos 127.0.0.1 port=9"`
	}
	switch s.kind {
	case "androidtv":
		d.tv = d.androidTV(s.app, speaker)
	case "dlna":
		d.Config("BEAM_TV="+tvName, `BEAM_TV_`+tvName+`="dlna 127.0.0.1`+speaker+`"`, d.extraConfig)
	}
	if s.raise {
		d.Stub("omarchy-shell", `echo "$*" >>"$HOME/omarchy-shell-runs"`)
	}
	return d
}

// pythonTools puts uv on the PATH, with its cache (filled outside the run: no test has a
// network), for the Python media keys.
func (d *desk) pythonTools() {
	uv, err := exec.LookPath("uv")
	contract.Need(d.t, err == nil, "the Python media keys need uv")
	contract.Need(d.t, os.Getenv("UV_CACHE_DIR") != "", "uv's cache wasn't found")
	d.Stub("uv", "exec '"+uv+`' "$@"`)
	env := []string{"UV_CACHE_DIR=" + os.Getenv("UV_CACHE_DIR"), "UV_OFFLINE=1", "UV_NO_PROGRESS=1"}
	if dir := os.Getenv("UV_PYTHON_INSTALL_DIR"); dir != "" {
		env = append(env, "UV_PYTHON_INSTALL_DIR="+dir)
	}
	d.Home = d.With(env...)

	// mpris.py runs the cast beside its real file: a copy of it in the install's share/beam (the
	// rest linked) has it run the install's cast, as the Go beam does, which a test can stand in for
	share := d.Path("install/share/beam")
	must(d.t, os.Remove(share))
	must(d.t, os.Mkdir(share, 0o755))
	entries, err := os.ReadDir(filepath.Dir(pythonMpris()))
	must(d.t, err)
	for _, e := range entries {
		if e.Name() != "mpris.py" {
			must(d.t, os.Symlink(filepath.Join(filepath.Dir(pythonMpris()), e.Name()), filepath.Join(share, e.Name())))
		}
	}
	text, err := os.ReadFile(pythonMpris())
	must(d.t, err)
	must(d.t, os.WriteFile(filepath.Join(share, "mpris.py"), text, 0o755))
}

// stubCast puts a stand-in for cast beside beam, which keeps what it was run with (castRuns).
func (d *desk) stubCast() {
	must(d.t, os.Remove(d.Path("install/bin/cast")))
	// One write a run: runs at once don't mix their lines
	d.File("install/bin/cast", `#!/bin/sh
tab=$(printf '\t') line=run
for a; do line="$line$tab$a"; done
printf '%s\n' "$line" >>"$HOME/cast-runs"
`, 0o755)
}

// castRuns is what the stand-in cast was run with, a run a line.
func (d *desk) castRuns() []string {
	b, _ := os.ReadFile(d.Path("cast-runs"))
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if line != "" {
			out = append(out, strings.TrimPrefix(line, "run\t"))
		}
	}
	slices.Sort(out)
	return out
}

// androidTV is the simulator, paired with this home, as the only TV.
func (d *desk) androidTV(app, extra string) *contract.Sim {
	certPEM, keyPEM, err := remotev2.MakeIdentity("Beam")
	must(d.t, err)
	block, _ := pem.Decode(certPEM)
	cert, err := x509.ParseCertificate(block.Bytes)
	must(d.t, err)
	host := fmt.Sprintf("127.%d.%d.%d", rand.IntN(180)+64, rand.IntN(256), rand.IntN(254)+1)
	sim := contract.NewSim(d.t, func() (contract.Simulator, error) {
		return atvremote.Start(atvremote.Options{Host: host, Paired: []*x509.Certificate{cert}})
	})
	sim.Set(map[string]any{"app": app})
	s := sim.Simulator.(*atvremote.Sim)
	must(d.t, os.MkdirAll(d.Path("config/beam/keys"), 0o700))
	d.File("config/beam/keys/androidtv-cert.pem", string(certPEM), 0o600)
	d.File("config/beam/keys/androidtv-key.pem", string(keyPEM), 0o600)
	d.Config("BEAM_TV="+tvName, fmt.Sprintf(`BEAM_TV_%s="androidtv %s api_port=%d pair_port=%d mac=%s%s"`,
		tvName, host, s.APIPort(), s.PairPort(), atvremote.DefaultMAC, extra), d.extraConfig)
	return sim
}

// ---------- beam mpris ----------

// start runs beam mpris, and waits until it's on the bus (holds its lock).
func (d *desk) start() *contract.Process {
	d.t.Helper()
	p := d.Start("mpris")
	d.Until("beam mpris to be on the bus", func() bool { return d.owner(bridgeName) != "" || p.Ended() })
	if d.owner(bridgeName) == "" {
		d.t.Fatalf("beam mpris ended: exit %d, stdout %q, stderr %q", p.Wait().Code, p.Out(), p.Err())
	}
	return p
}

func (d *desk) owner(name string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	o, err := d.conn.NameOwner(ctx, name)
	if err != nil {
		d.t.Fatal(err)
	}
	return o
}

// shown is whether the player is on the bus.
func (d *desk) shown() bool { return d.owner(playerName) != "" }

// waitShown waits for the player to come, and for its PlaybackStatus to be status.
func (d *desk) waitShown(status string) {
	d.t.Helper()
	d.Until("the player, "+status, func() bool { return d.shown() && d.status() == status })
}

// waitGone waits for the player to leave the bus.
func (d *desk) waitGone() {
	d.t.Helper()
	d.Until("the player to leave the bus", func() bool { return !d.shown() })
}

// call calls one of the player's methods.
func (d *desk) call(iface, member string, sig dbus.Signature, args ...any) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := d.conn.Call(ctx, playerName, path, iface, member, sig, args...)
	return err
}

// press calls a method of the Player interface, as a media key does.
func (d *desk) press(member string, sig dbus.Signature, args ...any) {
	d.t.Helper()
	if err := d.call(playerIface, member, sig, args...); err != nil {
		d.t.Fatalf("%s: %v", member, err)
	}
}

// prop is one of the player's properties.
func (d *desk) prop(iface, name string) any {
	d.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	body, err := d.conn.Call(ctx, playerName, path, propsIface, "Get", "ss", iface, name)
	if err != nil {
		d.t.Fatalf("Get %s: %v", name, err)
	}
	return body[0].(dbus.Variant).Value
}

// all is every property of an interface.
func (d *desk) all(iface string) map[string]dbus.Variant {
	d.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	body, err := d.conn.Call(ctx, playerName, path, propsIface, "GetAll", "s", iface)
	if err != nil {
		d.t.Fatalf("GetAll %s: %v", iface, err)
	}
	out := map[string]dbus.Variant{}
	for k, v := range body[0].(map[any]any) {
		out[k.(string)] = v.(dbus.Variant)
	}
	return out
}

func (d *desk) status() string {
	s, _ := d.prop(playerIface, "PlaybackStatus").(string)
	return s
}

// metadata is the player's Metadata, its values without their types.
func (d *desk) metadata() map[string]any {
	d.t.Helper()
	out := map[string]any{}
	for k, v := range d.prop(playerIface, "Metadata").(map[any]any) {
		out[k.(string)] = v.(dbus.Variant).Value
	}
	return out
}

// signals is what the player says (PropertiesChanged and Seeked), from now on.
func (d *desk) signals() <-chan *dbus.Message {
	d.t.Helper()
	ch := make(chan *dbus.Message, 100)
	d.conn.Handle(func(m *dbus.Message) {
		if m.Type == dbus.TypeSignal && m.Path == path {
			select {
			case ch <- m:
			default:
			}
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	must(d.t, d.conn.AddMatch(ctx, "type='signal',path='"+string(path)+"'"))
	return ch
}

// ---------- the TV ----------

// tvState is what a test looks at in the simulator's.
type tvState struct {
	Volume *int `json:"volume"`
	Keys   []struct {
		Code int `json:"code"`
	} `json:"keys"`
}

// keys are the TV's key presses so far, by code: one a press, however it was sent.
func (d *desk) keys() []int {
	var st tvState
	d.tv.State(&st)
	var out []int
	for _, k := range st.Keys {
		out = append(out, k.Code)
	}
	return slices.Compact(out) // a press sent as down and up is one
}

// waitKey waits for the TV to get this key, after the ones it had.
func (d *desk) waitKey(had int, code int) {
	d.t.Helper()
	d.Until(fmt.Sprintf("the TV to get key %d", code), func() bool {
		k := d.keys()
		return len(k) > had && slices.Contains(k[had:], code)
	})
}

// ---------- the caster ----------

// cast is the caster's state, as its service says it (cast status --json).
type cast map[string]any

// casting is a video playing at 1:00 of 1:30:00, the first of two.
func casting(state string, changes ...any) cast {
	c := cast{"state": state, "index": 0, "title": "My Movie", "src": "/videos/My Movie.mkv", "position": 60,
		"duration": 5400, "queue": []any{map[string]any{"src": "/videos/My Movie.mkv"}, map[string]any{"src": "/videos/Next.mkv"}},
		"message": ""}
	for i := 0; i+1 < len(changes); i += 2 {
		c[changes[i].(string)] = changes[i+1]
	}
	return c
}

// startCaster starts the caster's stand-in service, in this state.
func (d *desk) startCaster(state cast) {
	d.t.Helper()
	d.setCast(state)
	d.Install("cast-service")
	must(d.t, os.MkdirAll(d.Path("run/cast"), 0o700))
	p := d.With("CAST_STUB_STATE="+d.caster, "CAST_STUB_LOG="+d.Path("cast-log")).Script("exec cast-service")
	d.casterProc = p
	d.Until("the caster's stand-in to listen", func() bool {
		_, err := os.Stat(d.Path("run/cast/control.sock"))
		return err == nil || p.Ended()
	})
}

// setCast changes what the caster says it's doing; it tells those watching.
func (d *desk) setCast(state cast) {
	d.t.Helper()
	b, err := json.Marshal(state)
	must(d.t, err)
	d.File("cast-state.json.new", string(b), 0o600)
	must(d.t, os.Rename(d.caster+".new", d.caster))
}

// castSent is what the caster was sent, a line each ("pause", "seek 90"), but for hello and watch.
func (d *desk) castSent() []string {
	var out []string
	for _, r := range readCastLog(d.Path("cast-log")) {
		if r.Cmd != "hello" && r.Cmd != "watch" {
			out = append(out, strings.TrimSpace(r.Cmd+" "+strings.Join(r.Args, " ")))
		}
	}
	return out
}

// waitCastSent waits for the caster to have been sent exactly these, in this order.
func (d *desk) waitCastSent(want ...string) {
	d.t.Helper()
	d.Until(fmt.Sprintf("the caster to be sent %q", want), func() bool { return slices.Equal(d.castSent(), want) })
}

// ---------- the rest ----------

// logged is the lines of beam's log.
func (d *desk) logged() string {
	b, _ := os.ReadFile(d.Path("state/beam/beam.log"))
	return string(b)
}

// quiet checks that, for a while, nothing changes.
func quiet(d time.Duration) { time.Sleep(d) }

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func approx(got, want, within int64) bool { return got >= want-within && got <= want+within }
