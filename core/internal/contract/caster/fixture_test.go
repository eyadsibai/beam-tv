//go:build linux || darwin

// Package caster exercises the installed Beam and its cast compatibility command,
// a real background service, and native loopback receivers. The only stand-ins are
// the media tools and the service's calls to the beam command on PATH.
package caster

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	castsim "github.com/eyadsibai/beam-tv/core/internal/sim/cast"
	dlnasim "github.com/eyadsibai/beam-tv/core/internal/sim/dlna"
	"github.com/eyadsibai/beam-tv/core/internal/sim/simkit"
)

type object = map[string]any

const (
	offHost     = "127.250.250.250"
	youtubeLink = "https://www.youtube.com/watch?v=dQw4w9WgXcQ"
)

var idle = object{"state": "idle", "message": "", "index": -1, "title": "", "queue": []any{}, "position": 0, "duration": 0}

func TestMain(m *testing.M) {
	contract.Main(m, contract.Programs{
		"ffprobe": mediaTool("ffprobe"), "ffmpeg": mediaTool("ffmpeg"), "yt-dlp": mediaTool("yt-dlp"),
		"old-caster": oldCaster,
	})
}

type fixture struct {
	*contract.Home
	t            *testing.T
	tv           *dlnasim.Sim
	tvs          map[string]*dlnasim.Sim
	port         int
	metaMu       sync.Mutex
	lastMetadata string
}

type tvConfig struct{ name, kind, host string }

func bareFixture(t *testing.T) *fixture {
	t.Helper()
	port := reserveCasterPort(t)
	h := contract.New(t).With("DLNA_PORT="+strconv.Itoa(port), "CAST_HWENC=off")
	f := &fixture{Home: h, t: t, port: port, tvs: map[string]*dlnasim.Sim{}}
	f.installMediaTools()
	must(t, os.MkdirAll(f.Path("tv-hosts"), 0o700))
	// Calls the daemon makes for TV addressing, wake and app playback. The public
	// command itself is always the installed executable (Home.Beam or Home.Run("cast")).
	f.Home = f.Home.With("BEAM_SELF=" + f.Path("bin/beam"))
	f.Stub("beam", `printf '%s|%s\n' "${BEAM_TV-}" "$*" >> "$HOME/beam-runs"
if [ "$*" = "tv host" ]; then cat "$HOME/tv-hosts/${BEAM_TV:-current}" 2>/dev/null; exit; fi
[ "$*" != "tv youtube --stdin" ] || cat >> "$HOME/beam-runs"
[ ! -e "$HOME/beam-exit" ] || exit "$(cat "$HOME/beam-exit")"`)
	return f
}

func newFixture(t *testing.T, names ...string) *fixture {
	t.Helper()
	if len(names) == 0 {
		names = []string{"living"}
	}
	if len(names) > 1 && contract.OneLoopback() {
		t.Skip(contract.TwoSimulators)
	}
	f := bareFixture(t)
	var rows []tvConfig
	for _, name := range names {
		host := contract.Loopback(t, 1900)
		tv, err := dlnasim.Start(dlnasim.Options{Host: host, Name: name + " TV", AfterSOAP: func(action, body string) {
			if action == "SetAVTransportURI" {
				f.metaMu.Lock()
				f.lastMetadata = html.UnescapeString(simkit.Arg(body, "CurrentURIMetaData"))
				f.metaMu.Unlock()
			}
		}})
		must(t, err)
		t.Cleanup(func() { must(t, tv.Close()) })
		f.tvs[name] = tv
		if f.tv == nil {
			f.tv = tv
		}
		rows = append(rows, tvConfig{name, "dlna", tv.Host()})
	}
	f.configure(rows...)
	t.Cleanup(f.end) // stop the actual daemon before its receivers and home go away
	return f
}

func newCastFixture(t *testing.T) (*fixture, *contract.Sim) {
	t.Helper()
	f := bareFixture(t)
	host := contract.Loopback(t, castsim.CastPort, castsim.HTTPSPort, castsim.HTTPPort)
	sim := contract.NewSim(t, func() (contract.Simulator, error) { return castsim.Start(castsim.Options{Host: host}) })
	f.Home = f.With("NO_PROXY="+sim.Host(), "no_proxy="+sim.Host())
	f.configure(tvConfig{"kitchen", "chromecast", sim.Host()})
	t.Cleanup(f.end)
	return f, sim
}

// Reserve the same non-ephemeral port range as the previous Python harness. The
// per-port flock is held through daemon cleanup; another test cannot select it
// between checking the TCP/UDP ports and the daemon binding them.
func reserveCasterPort(t *testing.T) int {
	t.Helper()
	dir := filepath.Join(filepath.Dir(os.TempDir()), fmt.Sprintf("beam-test-ports-%d", os.Getuid()))
	must(t, os.MkdirAll(dir, 0o700))
	for range 200 {
		port := 20000 + rand.IntN(32768-20000)
		path := filepath.Join(dir, strconv.Itoa(port))
		file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
			file.Close()
			continue
		}
		ours, aerr := file.Stat()
		there, berr := os.Stat(path)
		if aerr != nil || berr != nil || !os.SameFile(ours, there) {
			file.Close()
			continue
		}
		if !portAvailable(port) {
			os.Remove(path)
			file.Close()
			continue
		}
		t.Cleanup(func() { os.Remove(path); file.Close() })
		return port
	}
	t.Fatal("no free port for the caster")
	return 0
}

func portAvailable(port int) bool {
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	tcp, err := net.Listen("tcp4", addr)
	if err != nil {
		return false
	}
	defer tcp.Close()
	udp, err := net.ListenPacket("udp4", addr)
	if err != nil {
		return false
	}
	udp.Close()
	return true
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func jsonEqual(got, want any) bool {
	a, ae := json.Marshal(got)
	b, be := json.Marshal(want)
	return ae == nil && be == nil && string(a) == string(b)
}

func equal(t testing.TB, got, want any) {
	t.Helper()
	if !jsonEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
}

func obj(v any) object { o, _ := v.(map[string]any); return o }

func list(v any) []any { l, _ := v.([]any); return l }

func text(v any) string { s, _ := v.(string); return s }

func num(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case float64:
		return int(n)
	default:
		return 0
	}
}

func inRange(v any, first, limit int) bool {
	switch v.(type) {
	case int, float64:
		n := num(v)
		return n >= first && n < limit
	default:
		return false
	}
}

func stringsOf(v any) []string {
	rows := list(v)
	s := make([]string, len(rows))
	for i, row := range rows {
		s[i] = text(row)
	}
	return s
}

func subset(v object, keys ...string) object {
	out := object{}
	for _, k := range keys {
		if x, ok := v[k]; ok {
			out[k] = x
		}
	}
	return out
}

func idleFields(v object) object {
	return subset(v, "state", "message", "index", "title", "queue", "position", "duration")
}

func (f *fixture) configure(rows ...tvConfig) {
	f.t.Helper()
	must(f.t, os.RemoveAll(f.Path("tv-hosts")))
	must(f.t, os.MkdirAll(f.Path("tv-hosts"), 0o700))
	var lines []string
	if len(rows) > 0 {
		lines = append(lines, "default = "+contract.TOMLString(rows[0].name))
	}
	for _, row := range rows {
		lines = append(lines, fmt.Sprintf("[tv.%s]\nkind = %s", contract.TOMLKey(row.name), contract.TOMLString(row.kind)))
		if row.host != "" {
			lines = append(lines, "host = "+contract.TOMLString(row.host))
			f.File("tv-hosts/"+row.name, row.host+"\n", 0o600)
		}
	}
	f.ConfigTOML(strings.Join(lines, "\n") + "\n")
}

func (f *fixture) metadata() string {
	f.metaMu.Lock()
	defer f.metaMu.Unlock()
	return f.lastMetadata
}

// Keep the previous suite's 45-second condition deadline; short-lived command
// and socket operations remain separately bounded by the contract harness.
func (f *fixture) Until(what string, cond func() bool) {
	f.t.Helper()
	f.Home.Within(45*time.Second, what, cond)
}

func (f *fixture) cast(args ...string) *contract.Result { return f.Run("cast", args...) }

func (f *fixture) beamCast(args ...string) *contract.Result {
	return f.Beam(append([]string{"cast"}, args...)...)
}

func (f *fixture) ok(args ...string) { f.t.Helper(); f.cast(args...).Want(0, "", "") }

func (f *fixture) fails(err string, args ...string) {
	f.t.Helper()
	f.cast(args...).Want(1, "", "cast: "+err+"\n")
}

func (f *fixture) status() object {
	f.t.Helper()
	r := f.cast("status", "--json")
	r.Want(0, r.Out, "")
	var st object
	must(f.t, json.Unmarshal([]byte(r.Out), &st))
	return st
}

func (f *fixture) connect() *net.UnixConn {
	f.t.Helper()
	c, err := f.tryConnect()
	must(f.t, err)
	return c
}

func (f *fixture) tryConnect() (*net.UnixConn, error) {
	conn, err := net.DialTimeout("unix", f.Path("run/cast/control.sock"), 2*time.Second)
	if err != nil {
		return nil, err
	}
	c := conn.(*net.UnixConn)
	c.SetDeadline(time.Now().Add(30 * time.Second))
	return c, nil
}

func (f *fixture) ask(req object) object {
	f.t.Helper()
	b, err := json.Marshal(req)
	must(f.t, err)
	return f.askRaw(append(b, '\n'))
}

func (f *fixture) askRaw(req []byte) object {
	f.t.Helper()
	c := f.connect()
	defer c.Close()
	_, err := c.Write(req)
	must(f.t, err)
	line, err := bufio.NewReader(c).ReadBytes('\n')
	must(f.t, err)
	var reply object
	must(f.t, json.Unmarshal(line, &reply))
	return reply
}

func (f *fixture) until(want object) object { f.t.Helper(); return f.untilFor(45*time.Second, want) }

func (f *fixture) untilFor(timeout time.Duration, want object) object {
	f.t.Helper()
	var last object
	for end := time.Now().Add(timeout); ; time.Sleep(50 * time.Millisecond) {
		last = obj(f.ask(object{"cmd": "status"})["state"])
		match := true
		for k, w := range want {
			switch predicate := w.(type) {
			case func(any) bool:
				match = match && predicate(last[k])
			default:
				match = match && jsonEqual(last[k], w)
			}
		}
		if match {
			return last
		}
		if time.Now().After(end) {
			f.t.Fatalf("waited %v for %v; last status %v\ndaemon.log:\n%s", timeout, want, last, f.daemonLog())
		}
	}
}

func (f *fixture) play(args ...string) object {
	f.t.Helper()
	f.ok(append([]string{"play"}, args...)...)
	return f.until(object{"state": "playing"})
}

func (f *fixture) playWant(want object, args ...string) object {
	f.t.Helper()
	f.ok(append([]string{"play"}, args...)...)
	want["state"] = "playing"
	return f.until(want)
}

func (f *fixture) actions(tvs ...*dlnasim.Sim) []string {
	tv := f.tv
	if len(tvs) > 0 {
		tv = tvs[0]
	}
	return slices.DeleteFunc(tv.State().Actions, func(s string) bool { return strings.HasPrefix(s, "Get") })
}

func (f *fixture) clockStands() { f.tv.ClockStands(true) }

func (f *fixture) setTV(tv *dlnasim.Sim, changes object) { f.t.Helper(); must(f.t, tv.Set(changes)) }

func (f *fixture) saved(name string) object {
	f.t.Helper()
	b, err := os.ReadFile(f.Path("state/cast", name))
	if os.IsNotExist(err) {
		return nil
	}
	must(f.t, err)
	var out object
	must(f.t, json.Unmarshal(b, &out))
	return out
}

func (f *fixture) read(name string) string {
	f.t.Helper()
	b, err := os.ReadFile(f.Path(name))
	if os.IsNotExist(err) {
		return ""
	}
	must(f.t, err)
	return string(b)
}

func (f *fixture) daemonLog() string { return f.read("state/cast/daemon.log") }

func (f *fixture) beamText() string { return f.read("state/beam/beam.log") }

func (f *fixture) beamRuns() []string {
	var rows []string
	for line := range strings.Lines(f.read("beam-runs")) {
		line = strings.TrimSuffix(line, "\n")
		if !strings.HasSuffix(line, "|tv host") {
			rows = append(rows, line)
		}
	}
	return rows
}

func (f *fixture) titles() []string {
	var titles []string
	for _, row := range list(f.status()["queue"]) {
		titles = append(titles, text(obj(row)["title"]))
	}
	return titles
}

func (f *fixture) upgraded() {
	f.t.Helper()
	path := f.Path("install/bin/beam")
	data, err := os.ReadFile(path)
	must(f.t, err)
	// Home's normal executable may be a hardlink to the common artifact. Replace
	// only this private installation; never write through that hardlink.
	f.File("install/bin/beam.new", string(data)+"\n# upgraded\n", 0o755)
	must(f.t, os.Rename(path+".new", path))
}

func (f *fixture) pid() int {
	c, err := f.tryConnect()
	if err != nil {
		return 0
	}
	defer c.Close()
	return peerPID(c)
}

func (f *fixture) signal(sig syscall.Signal) int {
	f.t.Helper()
	c := f.connect()
	defer c.Close()
	pid := peerPID(c)
	if pid <= 0 {
		f.t.Fatal("the socket's peer is unknown")
	}
	// Hold the kernel's process identity (pidfd on Linux) before checking the
	// fixture ownership. A dead/reused PID must never reach the signal.
	p, err := os.FindProcess(pid)
	must(f.t, err)
	defer p.Release()
	if !f.ownsDaemon(pid) {
		f.t.Fatal("the socket's peer isn't this fixture's daemon")
	}
	must(f.t, p.Signal(sig))
	return pid
}

func (f *fixture) services() []int {
	var pids []int
	for pid := range f.ownedDaemons() {
		pids = append(pids, pid)
	}
	slices.Sort(pids)
	return pids
}

func (f *fixture) ownsDaemon(pid int) bool { _, ok := f.ownedDaemons()[pid]; return ok }

func (f *fixture) socketOpen() bool {
	c, err := f.tryConnect()
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func (f *fixture) end() {
	// Use the home socket, which cannot be a user's socket. Don't invoke CLI setup
	// again during cleanup (a failed test may have left intentionally bad state).
	if c, err := f.tryConnect(); err == nil {
		c.SetDeadline(time.Now().Add(5 * time.Second))
		io.WriteString(c, "{\"cmd\":\"quit\"}\n")
		io.Copy(io.Discard, c)
		c.Close()
	}
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(40 * time.Millisecond) {
		left := f.services()
		if len(left) == 0 && !f.socketOpen() {
			return
		}
		if time.Now().After(end) {
			f.t.Errorf("caster daemons left after quit: %v", left)
			for _, pid := range left {
				if p, err := os.FindProcess(pid); err == nil {
					if f.ownsDaemon(pid) {
						if err := p.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
							f.t.Errorf("couldn't stop fixture daemon %d: %v", pid, err)
						}
					}
					p.Release()
				}
			}
			// Don't remove the receiver or its media/home while a daemon is still
			// exiting. The common watchdog can't discover detached daemons on Mac.
			f.Home.Within(5*time.Second, "fixture daemons to be gone after cleanup", func() bool { return len(f.services()) == 0 && !f.socketOpen() })
			return
		}
	}
}
