//go:build linux || darwin

package caster

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

const outOfDate = "cast: the background service is out of date (%s); it restarts at the next `cast play` or `cast add`\n"

func TestServiceFirstCommandStartsIt(t *testing.T) {
	f := newFixture(t)
	f.fails("nothing is playing", "pause")
	pid := f.pid()
	if pid == 0 {
		t.Fatal("no background service")
	}
	f.ok("stop")
	f.cast("status").Want(0, "nothing queued\n", "")
	equal(t, f.pid(), pid)
	for path, mode := range map[string]os.FileMode{"run/cast/control.sock": 0o600, "run/cast": 0o700, "state/cast/daemon.log": 0o600} {
		info, err := os.Stat(f.Path(path))
		must(t, err)
		equal(t, info.Mode().Perm(), mode)
	}
	pattern := fmt.Sprintf(`(?m)^\d\d:\d\d:\d\d cast daemon on :%d, control %s$`, f.port, regexp.QuoteMeta(f.Path("run/cast/control.sock")))
	if !regexp.MustCompile(pattern).MatchString(f.daemonLog()) {
		t.Errorf("daemon log: %s", f.daemonLog())
	}
}

func TestServiceOldLogIsPrivate(t *testing.T) {
	f := newFixture(t)
	must(t, os.MkdirAll(f.Path("state/cast"), 0o700))
	f.File("state/cast/daemon.log", "from before\n", 0o644)
	f.fails("nothing is playing", "pause")
	info, err := os.Stat(f.Path("state/cast/daemon.log"))
	must(t, err)
	equal(t, info.Mode().Perm(), os.FileMode(0o600))
	if !strings.HasPrefix(f.daemonLog(), "from before\n") {
		t.Error("old log was discarded")
	}
}

func TestServiceSeveralClientsStartOne(t *testing.T) {
	f := newFixture(t)
	var clients []*contract.Process
	for range 6 {
		clients = append(clients, f.Program("cast", "pause"))
	}
	for _, p := range clients {
		p.Wait().Want(1, "", "cast: nothing is playing\n")
	}
	pid := f.pid()
	if pid == 0 {
		t.Fatal("no service")
	}
	f.Within(45*time.Second, "other starting daemons to end", func() bool { return slices.Equal(f.services(), []int{pid}) })
	equal(t, f.pid(), pid)
	equal(t, strings.Count(f.daemonLog(), "cast daemon on :"), 1)
}

func TestServiceQuit(t *testing.T) {
	f := newFixture(t)
	film := f.video("a.mp4", nil, nil)
	f.play(film)
	f.ok("seek", "200")
	pid := f.pid()
	f.ok("quit")
	f.Within(45*time.Second, "service to end", func() bool { return !alive(pid) })
	equal(t, f.tv.State().State, "STOPPED")
	if p := obj(f.saved("positions.json")[film])["pos"]; !inRange(p, 200, 220) {
		t.Errorf("saved position %v", p)
	}
	f.cast("status").Want(0, "idle\n▶  1. a.mp4\n", "") // kept, for a resume (#788)
	if n := len(f.services()); n != 0 {
		t.Errorf("status left %d services running", n)
	}
}

func TestServiceSIGTERMIsQuit(t *testing.T) {
	f := newFixture(t)
	film := f.video("a.mp4", nil, nil)
	f.play(film)
	f.ok("seek", "200")
	pid := f.signal(syscall.SIGTERM)
	f.Within(45*time.Second, "service to end", func() bool { return !alive(pid) })
	equal(t, f.tv.State().State, "STOPPED")
	if p := obj(f.saved("positions.json")[film])["pos"]; !inRange(p, 200, 220) {
		t.Errorf("saved position %v", p)
	}
}

func TestServiceAfterCrash(t *testing.T) {
	f := newFixture(t)
	a, b := f.video("a.mp4", nil, nil), f.video("b.mp4", nil, nil)
	f.play(a, b)
	f.ok("next")
	f.until(object{"state": "playing", "title": "b.mp4"})
	pid := f.signal(syscall.SIGKILL)
	f.Within(45*time.Second, "service to be gone", func() bool { return !alive(pid) })
	must(t, os.Mkdir(f.Path("run/cast/item7"), 0o700))
	f.File("run/cast/item7/subs.srt", "x", 0o600)
	if !exists(f.Path("run/cast/control.sock")) {
		t.Error("crash did not leave socket")
	}
	st := f.status() // with no service
	equal(t, []any{st["state"], st["index"], f.titles()}, []any{"idle", 1, []string{"a.mp4", "b.mp4"}})
	f.ok("pause")
	st = f.status()
	equal(t, []any{st["state"], st["index"], f.titles()}, []any{"idle", 1, []string{"a.mp4", "b.mp4"}})
	if exists(f.Path("run/cast/item7")) {
		t.Error("abandoned preparation files still exist")
	}
	f.ok("resume")
	f.until(object{"state": "playing", "title": "b.mp4"})
}

func TestServiceInvalidQueueFile(t *testing.T) {
	f := newFixture(t)
	must(t, os.MkdirAll(f.Path("state/cast"), 0o700))
	for _, data := range []string{"not json", `{"items": [{"title": "no src"}, "x"], "index": 4}`} {
		f.File("state/cast/queue.json", data, 0o600)
		f.fails("nothing is playing", "pause")
		equal(t, idleFields(f.status()), idle)
		f.ok("quit")
	}
}

func TestServicePortTaken(t *testing.T) {
	f := newFixture(t)
	l, err := net.Listen("tcp4", fmt.Sprintf("0.0.0.0:%d", f.port))
	must(t, err)
	defer l.Close()
	if !l.Addr().(*net.TCPAddr).IP.IsUnspecified() {
		t.Fatalf("port-conflict listener must occupy every address: %s", l.Addr())
	}
	f.fails("nothing is playing", "pause")
	f.ok("play", f.video("a.mp4", nil, nil))
	pattern := regexp.MustCompile(fmt.Sprintf(`^can't listen on \S+ port %d \(.*\)[:;] .*, or set DLNA_PORT to a free port and run: cast quit; rimokon firewall$`, f.port))
	f.until(object{"state": "error", "message": func(v any) bool { return pattern.MatchString(text(v)) }})
}

func TestServiceSocket(t *testing.T) {
	f := newFixture(t)
	f.fails("nothing is playing", "pause")
	equal(t, f.askRaw([]byte("not json\n")), object{"error": "bad request"})
	equal(t, f.ask(object{"args": []any{}}), object{"error": "bad request"})
	hello := f.ask(object{"cmd": "hello"})
	equal(t, subset(hello, "ok", "state", "host", "tv", "via"), object{"ok": true, "state": "idle", "host": nil, "tv": nil, "via": "dlna"})
	equal(t, hello["pid"], f.pid())
	for _, key := range []string{"script", "build", "pid", "instance"} {
		if hello[key] == nil {
			t.Errorf("missing hello field %s", key)
		}
	}
	st := f.ask(object{"cmd": "status"})
	equal(t, []any{st["ok"], obj(st["state"])["state"]}, []any{true, "idle"})
	r := f.ask(object{"cmd": "dance"})
	equal(t, []any{r["error"], obj(r["state"])["state"]}, []any{"unknown command 'dance'", "idle"})
	// Hold the real preparation tool so the immediate socket reply's preparing
	// state is deterministic even with a fast native stand-in.
	f.setPlan(object{"hold": []string{"ffprobe"}})
	film := f.video("a.mp4", nil, nil)
	r = f.ask(object{"cmd": "play", "args": []string{film}, "opts": object{"host": f.tv.Host(), "tv": "living"}})
	equal(t, []any{r["ok"], obj(r["state"])["state"], obj(r["state"])["title"]}, []any{true, "preparing", "a.mp4"})
	f.File("tools/go-ffprobe", "", 0o600)
	f.until(object{"state": "playing"})
	hello = f.ask(object{"cmd": "hello"})
	equal(t, []any{hello["state"], hello["host"], hello["tv"]}, []any{"playing", f.tv.Host(), "living"})
}

func TestServiceSilentClientHoldsNobodyUp(t *testing.T) {
	f := newFixture(t)
	f.fails("nothing is playing", "pause")
	one, half := f.connect(), f.connect()
	defer one.Close()
	defer half.Close()
	_, err := half.Write([]byte(`{"cmd": "sta`))
	must(t, err)
	f.cast("status").Want(0, "nothing queued\n", "")
}

func watcherStates(t *testing.T, p *contract.Process) []object {
	t.Helper()
	out := p.Out()
	var rows []object
	for _, line := range strings.Split(out, "\n")[:strings.Count(out, "\n")] {
		var row object
		must(t, json.Unmarshal([]byte(line), &row))
		rows = append(rows, row)
	}
	return rows
}

func TestServiceWatch(t *testing.T) {
	f := newFixture(t)
	p := f.Program("cast", "watch")
	f.Until("first watched state", func() bool { return len(watcherStates(t, p)) > 0 })
	equal(t, idleFields(watcherStates(t, p)[0]), idle)
	f.play(f.video("a.mp4", nil, nil))
	f.ok("pause")
	f.Until("watched pause", func() bool { rows := watcherStates(t, p); return rows[len(rows)-1]["state"] == "paused" })
	f.ok("stop")
	f.Until("watched stop", func() bool { rows := watcherStates(t, p); return rows[len(rows)-1]["state"] == "stopped" })
	rows := watcherStates(t, p)
	var seen []string
	for i, row := range rows {
		state := text(row["state"])
		if i == 0 || state != text(rows[i-1]["state"]) {
			seen = append(seen, state)
		}
		if i > 0 && jsonEqual(row, rows[i-1]) {
			t.Errorf("watch printed an identical line: %v", row)
		}
	}
	equal(t, seen, []string{"idle", "preparing", "starting", "playing", "paused", "stopped"})
	equal(t, rows[len(rows)-1], f.status())
	f.ok("quit")
	p.Wait().Want(0, p.Out(), "")
}

func TestServiceDropsUnreadWatcher(t *testing.T) {
	f := newFixture(t)
	for i := range 100 {
		f.video(fmt.Sprintf("show/episode %03d %s.mp4", i, strings.Repeat("x", 100)), nil, nil)
	}
	f.play(f.Path("Videos/show"))
	s := f.connect()
	defer s.Close()
	r := bufio.NewReader(s)
	_, err := io.WriteString(s, "{\"cmd\":\"watch\"}\n")
	must(t, err)
	line, err := r.ReadBytes('\n')
	must(t, err)
	if len(line) <= 30000 {
		t.Fatalf("watch line too short: %d", len(line))
	}
	for range 40 {
		equal(t, f.ask(object{"cmd": "move", "args": []string{"100", "2"}})["ok"], true)
	}
	s.SetReadDeadline(time.Now().Add(30 * time.Second))
	left, err := io.ReadAll(r)
	must(t, err)
	if len(left) >= 40*len(line) {
		t.Errorf("watcher was not dropped: %d bytes", len(left))
	}
	equal(t, f.status()["state"], "playing")
}

func TestServiceUpgradeIdle(t *testing.T) {
	f := newFixture(t)
	f.fails("nothing is playing", "pause")
	pid := f.pid()
	f.upgraded()
	f.cast("status").Want(0, "nothing queued\n", "")
	if got := f.pid(); got == 0 || got == pid {
		t.Errorf("idle service not replaced: %d", got)
	}
	f.Within(45*time.Second, "old service to end", func() bool { return !alive(pid) })
}

func TestServiceUpgradeIdleEndsByItself(t *testing.T) {
	f := newFixture(t)
	f.fails("nothing is playing", "pause")
	pid := f.pid()
	f.upgraded()
	f.Within(45*time.Second, "old service to end", func() bool { return !alive(pid) })
	if !strings.Contains(f.daemonLog(), "this install of cast is gone or was upgraded; exiting") {
		t.Errorf("daemon log: %s", f.daemonLog())
	}
}

func TestServiceUpgradeWhilePlaying(t *testing.T) {
	f := newFixture(t)
	a, b := f.video("a.mp4", nil, nil), f.video("b.mp4", nil, nil)
	f.play(a)
	pid := f.pid()
	f.upgraded()
	note := fmt.Sprintf(outOfDate, "it's from another install of cast")
	for _, args := range [][]string{{"pause"}, {"resume"}, {"seek", "200"}} {
		f.cast(args...).Want(0, "", note)
	}
	equal(t, f.pid(), pid)
	f.cast("add", b).Want(0, "", "cast: restarting the background service (it's from another install of cast)\n")
	if f.pid() == pid {
		t.Error("add did not replace service")
	}
	f.until(object{"state": "playing", "title": "a.mp4", "resumed_from": func(v any) bool { return num(v) >= 200 }})
	equal(t, f.titles(), []string{"a.mp4", "b.mp4"})
}

func TestServiceItsProgram(t *testing.T) {
	f := newFixture(t)
	f.fails("nothing is playing", "pause")
	path, err := filepath.EvalSymlinks(f.Path("install/bin/beam"))
	must(t, err)
	equal(t, f.ask(object{"cmd": "hello"})["script"], path)
}

// oldCaster is the previous-install socket stand-in, in a separate tracked process.
// It preserves the old hello/quit/status wire behavior, including a silent peer.
func oldCaster(args []string) int {
	if len(args) != 2 {
		return 2
	}
	hello, state := args[0], args[1]
	sock := filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), "cast", "control.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer l.Close()
	fmt.Println("ready")
	var held []net.Conn
	defer func() {
		for _, c := range held {
			c.Close()
		}
	}()
	for {
		c, err := l.Accept()
		if err != nil {
			return 1
		}
		if hello == "silent" {
			held = append(held, c)
			continue
		}
		line, err := bufio.NewReader(c).ReadBytes('\n')
		if err != nil {
			c.Close()
			continue
		}
		var req object
		if json.Unmarshal(line, &req) != nil {
			c.Close()
			continue
		}
		log, err := os.OpenFile(filepath.Join(os.Getenv("HOME"), "other-service"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			c.Close()
			return 1
		}
		_, err = log.Write(line)
		log.Close()
		if err != nil {
			c.Close()
			return 1
		}
		st := object{"state": state, "message": "", "index": 0, "title": "old one", "position": 5, "duration": 60, "queue": []any{object{"title": "old one"}}}
		out := object{"ok": true, "state": st}
		if req["cmd"] == "hello" {
			if hello == "old" {
				out = object{"error": "unknown command 'hello'", "state": st}
			} else {
				if json.Unmarshal([]byte(hello), &out) != nil {
					c.Close()
					return 2
				}
				out["ok"], out["state"], out["pid"] = true, state, os.Getpid()
			}
		}
		json.NewEncoder(c).Encode(out)
		c.Close()
		if req["cmd"] == "quit" {
			return 0
		}
	}
}

func (f *fixture) other(hello, state string) *contract.Process {
	f.t.Helper()
	must(f.t, os.MkdirAll(f.Path("run/cast"), 0o700))
	f.Install("old-caster")
	p := f.Program("old-caster", hello, state)
	f.Within(30*time.Second, "old service ready", func() bool { return strings.Contains(p.Out(), "ready\n") || p.Ended() })
	if p.Ended() {
		f.t.Fatalf("old service exited: %s", p.Err())
	}
	return p
}

func (f *fixture) asked() []string {
	var words []string
	for line := range strings.Lines(f.read("other-service")) {
		var req object
		must(f.t, json.Unmarshal([]byte(line), &req))
		words = append(words, text(req["cmd"]))
	}
	return words
}

func TestServiceBeforeHello(t *testing.T) {
	f := newFixture(t)
	p := f.other("old", "idle")
	f.fails("nothing is playing", "next")
	p.Wait().Want(0, "ready\n", "")
	equal(t, f.asked(), []string{"hello", "quit"})
	if f.pid() == 0 {
		t.Error("no new daemon")
	}
}

func TestServiceNeverAnswers(t *testing.T) {
	f := newFixture(t)
	p := f.other("silent", "idle")
	f.fails("nothing is playing", "next")
	p.Wait().Want(-int(syscall.SIGTERM), "ready\n", "")
	if f.pid() == 0 {
		t.Error("no new daemon")
	}
}

func TestServiceGoneInstall(t *testing.T) {
	f := newFixture(t)
	hello, err := json.Marshal(object{"script": "/nonexistent/cast", "build": "0123456789abcdef", "host": f.tv.Host(), "tv": "living"})
	must(t, err)
	p := f.other(string(hello), "playing")
	note := fmt.Sprintf(outOfDate, "its install is gone")
	f.cast("pause").Want(0, "", note)
	f.cast("status").Want(0, "playing  0:05 / 1:00\n▶  1. old one\n", note)
	equal(t, f.asked(), []string{"hello", "pause", "hello", "status"})
	f.cast("play", f.video("a.mp4", nil, nil)).Want(0, "", "cast: restarting the background service (its install is gone)\n")
	p.Wait().Want(0, "ready\n", "")
	f.until(object{"state": "playing", "title": "a.mp4"})
}

func TestServiceQuitWhicheverPeer(t *testing.T) {
	f := newFixture(t)
	p := f.other("old", "playing")
	f.ok("quit")
	p.Wait().Want(0, "ready\n", "")
	equal(t, f.asked(), []string{"quit"})
}

func TestPrivateNamesAndLinks(t *testing.T) {
	f := newFixture(t)
	link := "https://example.invalid/watch/wedding?token=s3cret"
	f.setPlan(object{"link": object{"fails": "ERROR: [generic] can't open " + link + ": gone"}})
	f.play(f.video("wedding.mp4", nil, nil))
	f.Input(link+"\n").Run("cast", "play", "--stdin").Want(0, "", "")
	st := f.until(object{"state": "error"})
	if strings.Contains(text(st["message"]), "s3cret") {
		t.Error("status leaked token")
	}
	equal(t, st["title"], "example.invalid/watch/wedding")
	f.ok("stop")
	var args []any
	for _, run := range f.toolRuns("yt-dlp") {
		args = append(args, run["args"])
	}
	b, err := json.Marshal(args)
	must(t, err)
	for _, log := range []string{f.beamText(), f.daemonLog(), string(b)} {
		if strings.Contains(log, "wedding") || strings.Contains(log, "s3cret") {
			t.Error("log or media argv leaked fixture name/token")
		}
	}
	if !strings.Contains(f.beamText(), "cast INFO") {
		t.Error("no caster log")
	}
	info, err := os.Stat(f.Path("state/cast/queue.json"))
	must(t, err)
	equal(t, info.Mode().Perm(), os.FileMode(0o600))
}
