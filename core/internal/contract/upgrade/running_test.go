//go:build linux

package upgrade

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/shared/dbus"
	"github.com/eyadsibai/rimokon/core/internal/shared/dbus/dbustest"
)

// ---------- a cast ----------

func (r *room) startFilm() (link string) {
	r.t.Helper()
	r.t.Cleanup(r.endCast)
	r.ok("beam", "cast", "play", r.Path(film), r.Path(second))
	r.playing("the film to play")
	return r.state().DLNA.URI
}

// at is how far the film is, in seconds.
func (r *room) at() float64 {
	r.t.Helper()
	s, _ := r.json("beam", "cast", "status", "--json")["position"].(float64)
	return s
}

// serves is whether the TV can still fetch the film.
func serves(t *testing.T, link string) {
	t.Helper()
	req, err := http.NewRequest("GET", link, nil)
	must(t, err)
	req.Header.Set("Range", "bytes=1000-1003")
	host, _, err := net.SplitHostPort(req.URL.Host)
	must(t, err)
	c := http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DialContext: (&net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(host)}}).DialContext}}
	res, err := c.Do(req)
	must(t, err)
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode != 206 || string(b) != "film" {
		t.Errorf("the film's link: %d %q", res.StatusCode, b)
	}
}

func TestACastGoesOn(t *testing.T) {
	r := living(t)
	link := r.startFilm()
	loads := func() int {
		return len(slices.DeleteFunc(slices.Clone(r.state().DLNA.Actions), func(a string) bool { return a != "SetAVTransportURI" }))
	}
	was := loads()
	r.upgrade()
	pause(3 * time.Second) // the service looks at its install
	for _, name := range []string{"rimokon", "beam"} {
		st := r.json(name, "cast", "status", "--json")
		if st["state"] != "playing" || st["title"] == "" {
			t.Errorf("%s cast status: %v", name, st)
		}
		r.ok(name, "cast", "pause")
		r.Until("the pause", func() bool { return r.state().DLNA.State == "PAUSED_PLAYBACK" })
		r.ok(name, "cast", "resume")
		r.playing("it to go on")
	}
	r.ok("rimokon", "cast", "seek", "20:00")
	r.Until("the jump", func() bool { return r.at() >= 1200 })
	if s := r.state().DLNA; s.URI != link || loads() != was {
		t.Errorf("the film was sent again: %d loads, %d before", loads(), was)
	}
	serves(t, link)

	// It isn't moved from under the film
	m := r.Run("rimokon", "settings", "move")
	if m.Code != 1 {
		t.Errorf("settings move: %+v", m)
	}
	contains(t, m.Err, "cast quit")
	r.playing("the film, still")

	// The next video in the queue, by the old service; then a new one, by the new
	r.ok("rimokon", "cast", "next")
	r.Until("the second", func() bool { d := r.state().DLNA; return d.URI != link && d.State == "PLAYING" })
	r.ok("rimokon", "cast", "quit")
	r.ok("rimokon", "settings", "move")
	r.ok("beam", "cast", "play", r.Path(film))
	r.playing("the film, again")
	r.Until("the film to go on from where it was", func() bool { return r.at() >= 1195 })
	r.notAskedAgain()
}

// `add` with the old service playing: what's playing goes on in the new one, from where it was.
func TestAddingToACastOfTheOldProgram(t *testing.T) {
	r := living(t)
	r.startFilm()
	r.ok("beam", "cast", "seek", "20:00")
	r.Until("the jump", func() bool { return r.at() >= 1200 })
	pause(6 * time.Second) // it saves its place
	r.upgrade()
	r.ok("rimokon", "cast", "add", r.Path(second))
	r.Until("the film to be playing where it was", func() bool {
		d := r.state().DLNA
		return d.State == "PLAYING" && r.at() >= 1195
	})
	st := r.json("rimokon", "cast", "status", "--json")
	if q, _ := st["queue"].([]any); len(q) != 3 {
		t.Errorf("the queue: %v", st)
	}
}

// ---------- the phone ----------

type phone struct {
	r       *room
	address string
	token   string
	server  *contract.Process
}

func (r *room) web(name string) *phone {
	r.t.Helper()
	ph := &phone{r: r}
	p, address := r.WebOnFreePort("127.0.0.1", func(port string) *contract.Process { return ph.start(name, port) })
	ph.address = address
	ph.serves(name, p)
	return ph
}

// serve starts it again where the phone's link has it.
func (ph *phone) serve(name string) {
	ph.r.t.Helper()
	_, port, _ := net.SplitHostPort(ph.address)
	ph.serves(name, ph.start(name, port))
}

func (ph *phone) start(name, port string) *contract.Process {
	ph.r.t.Helper()
	return ph.r.Program(name, "web", "--host", "127.0.0.1", "--port", port)
}

func (ph *phone) serves(name string, p *contract.Process) {
	ph.r.t.Helper()
	ph.server = p
	ph.r.t.Cleanup(ph.stop)
	ph.r.Until("beam web to answer", func() bool {
		if p.Ended() {
			ph.r.t.Fatalf("%s web ended: %+v", name, p.Wait())
		}
		c, err := net.Dial("tcp", ph.address)
		if err == nil {
			c.Close()
		}
		return err == nil
	})
	if ph.token == "" {
		ph.token = strings.TrimSpace(ph.r.read("state/beam/web-token"))
	}
}

func (ph *phone) stop() {
	if !ph.server.Ended() {
		ph.server.Signal(syscall.SIGTERM)
		ph.r.Until("beam web to end", ph.server.Ended)
	}
}

func (ph *phone) ask(method, path, body string, head ...string) (int, string) {
	ph.r.t.Helper()
	req, err := http.NewRequest(method, "http://"+ph.address+path, strings.NewReader(body))
	must(ph.r.t, err)
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i < len(head); i += 2 {
		req.Header.Set(head[i], head[i+1])
	}
	c := http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Do(req)
	must(ph.r.t, err)
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

// works is that the phone's saved link and its cookie both open the remote, that a button on it
// reaches the TV, and that the extension's key is taken.
func (ph *phone) works(when string) {
	t := ph.r.t
	t.Helper()
	if code, _ := ph.ask("GET", "/?t="+ph.token, ""); code != 303 {
		t.Errorf("%s: the saved link: %d", when, code)
	}
	cookie := "beam_web=" + ph.token
	if code, body := ph.ask("GET", "/", "", "Cookie", cookie); code != 200 || !strings.Contains(body, "<title>") {
		t.Errorf("%s: the page: %d", when, code)
	}
	code, body := ph.ask("POST", "/api/status", "{}", "Cookie", cookie)
	if code != 200 || !strings.Contains(body, `"living"`) {
		t.Errorf("%s: the page's status: %d %s", when, code, body)
	}
	was := ph.r.state().Volume
	code, body = ph.ask("POST", "/api/volume", `{"step":"up"}`, "Cookie", cookie)
	if got := ph.r.state().Volume; code != 200 || got <= was {
		t.Errorf("%s: volume up (%d %s): %d, was %d", when, code, body, got, was)
	}
	if code, body := ph.ask("GET", "/tvs", "", "X-Beam-Token", ph.token, "Origin", "chrome-extension://abcdefghijklmnopabcdefghijklmnop"); code != 200 {
		t.Errorf("%s: the extension: %d %s", when, code, body)
	}
}

func TestThePhonesLink(t *testing.T) {
	r := living(t)
	ph := r.web("beam")
	ph.works("before")
	r.upgrade()
	ph.works("the old server, upgraded under it")
	if out := r.ok("rimokon", "settings", "move"); !strings.Contains(out, "state/rimokon") {
		t.Errorf("settings move: %s", out)
	}
	ph.works("the old server, its folders moved")
	ph.stop()
	for _, name := range []string{"rimokon", "beam"} {
		ph.serve(name)
		ph.works("the new server, as " + name)
		ph.stop()
	}
	r.goBack()
	ph.serve("beam")
	ph.works("the old program, put back")
	r.notAskedAgain()
}

// ---------- the media keys ----------

const bridge = "io.github.beamtv.MprisBridge"

type keys struct {
	r    *room
	conn *dbus.Conn
}

func (r *room) desk() *keys {
	r.t.Helper()
	contract.Need(r.t, dbustest.Daemon() != "", "no dbus-daemon")
	bus := dbustest.Start(r.t, r.Path("run/bus"), true)
	c, err := dbus.Dial(bus.Address)
	must(r.t, err)
	r.t.Cleanup(func() { c.Close() })
	return &keys{r, c}
}

func (k *keys) names() (out []string) {
	k.r.t.Helper()
	got, err := k.conn.Call(k.r.t.Context(), "org.freedesktop.DBus", "/org/freedesktop/DBus", "org.freedesktop.DBus", "ListNames", "")
	must(k.r.t, err)
	names, _ := got[0].([]any)
	for _, one := range names {
		n, _ := one.(string)
		if strings.HasPrefix(n, "org.mpris.") || n == bridge {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

func (k *keys) run(name string) *contract.Process {
	k.r.t.Helper()
	p := k.r.Program(name, "mpris")
	k.r.t.Cleanup(func() { k.end(p) })
	return p
}

func (k *keys) end(p *contract.Process) {
	if !p.Ended() {
		p.Signal(syscall.SIGTERM)
		k.r.Until("mpris to end", p.Ended)
	}
}

func (k *keys) press(player, key string) {
	k.r.t.Helper()
	_, err := k.conn.Call(k.r.t.Context(), player, "/org/mpris/MediaPlayer2", "org.mpris.MediaPlayer2.Player", key, "")
	if err != nil {
		k.r.t.Errorf("%s of %s: %v", key, player, err)
	}
}

func (k *keys) toggles(player, when string) {
	k.r.t.Helper()
	k.r.Until("the player to be of the film, "+when, func() bool {
		got, err := k.conn.Call(k.r.t.Context(), player, "/org/mpris/MediaPlayer2", "org.freedesktop.DBus.Properties", "Get", "ss",
			"org.mpris.MediaPlayer2.Player", "Metadata")
		return err == nil && (strings.Contains(fmt.Sprint(got), "film") || strings.Contains(fmt.Sprint(got), "second"))
	})
	k.press(player, "Pause")
	k.r.Until("the pause, "+when, func() bool { return k.r.state().DLNA.State == "PAUSED_PLAYBACK" })
	k.press(player, "Play")
	k.r.playing("it to go on, " + when)
}

func TestTheMediaKeys(t *testing.T) {
	r := living(t)
	k := r.desk()
	r.startFilm()
	const was, now = "org.mpris.MediaPlayer2.beam_tv", "org.mpris.MediaPlayer2.rimokon"
	old := k.run("beam")
	shows := func(player string) func() bool { return func() bool { return slices.Contains(k.names(), player) } }
	r.Until("the player", shows(was))
	k.toggles(was, "before")
	r.upgrade()
	k.toggles(was, "the old bridge, upgraded under it")

	// Another one, as a login or the bar starts: only one has the keys
	for _, name := range []string{"rimokon", "beam"} {
		p := k.run(name)
		r.Within(20*time.Second, name+" mpris to leave the keys to the one there is", p.Ended)
		p.Wait().Want(0, "", "")
	}
	if got := k.names(); !slices.Equal(got, []string{bridge, was}) {
		t.Errorf("on the bus: %q", got)
	}
	k.end(old)
	for _, name := range []string{"beam", "rimokon"} {
		p := k.run(name)
		r.Until("the player, by "+name, shows(now))
		k.toggles(now, "the new bridge")
		k.end(p)
	}
}

// ---------- the sleep timer ----------

func (r *room) awake() {
	r.t.Helper()
	r.tv.Set(object{"power": "on"})
	if off(r.state()) {
		r.t.Fatal("the TV isn't on")
	}
}

// once is that the TV goes off by itself, and then stays on when it's turned on again. It gives when
// the TV was first seen off.
func (r *room) once(within time.Duration) (went time.Time) {
	r.t.Helper()
	r.Within(within, "the timer to turn the TV off", func() bool { return off(r.state()) })
	went = time.Now()
	r.awake()
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); pause(100 * time.Millisecond) {
		if off(r.state()) {
			r.t.Fatal("the TV was turned off a second time")
		}
	}
	return went
}

func TestASleepTimer(t *testing.T) {
	for _, c := range []struct {
		name string
		then func(r *room)
	}{
		{"fires after the upgrade", func(r *room) {}},
		{"is seen by both names", func(r *room) {
			for _, name := range []string{"beam", "rimokon"} {
				if s := r.ok(name, "status"); !strings.Contains(s, "sleep:") {
					r.t.Errorf("%s status: %s", name, s)
				}
			}
		}},
		{"fires after the folders are moved", func(r *room) { r.ok("rimokon", "settings", "move") }},
		{"is replaced by the new one", func(r *room) { r.ok("rimokon", "tv", "off", "--in", "4s") }},
		{"fires after going back", func(r *room) { r.goBack() }},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := living(t)
			r.ok("beam", "tv", "off", "--in", "6s")
			r.upgrade()
			c.then(r)
			r.once(30 * time.Second)
		})
	}
	t.Run("is cancelled by the new one", func(t *testing.T) {
		r := living(t)
		r.ok("beam", "tv", "off", "--in", "4s")
		r.upgrade()
		if out := r.ok("rimokon", "tv", "off", "--cancel"); !strings.Contains(out, "cancelled") {
			t.Errorf("--cancel: %s", out)
		}
		pause(8 * time.Second)
		if off(r.state()) {
			t.Error("it turned the TV off all the same")
		}
	})
	// Set by the new program, which then goes: the TV has to go off all the same. (One set as
	// rimokon can't, as there's no such program then: docs/configuration.md says so.)
	t.Run("set as beam, then going back", func(t *testing.T) {
		r := living(t)
		r.upgrade()
		r.ok("beam", "tv", "off", "--in", "6s")
		r.goBack()
		r.once(30 * time.Second)
	})
}

// By systemd: what it was told to run when the timer was set is there after the upgrade, and
// does its work once. (systemd-run is a stand-in that writes down what it's to run.)
func TestASleepTimerOfSystemd(t *testing.T) {
	for _, move := range []bool{false, true} {
		t.Run(fmt.Sprintf("moved %t", move), func(t *testing.T) {
			r := living(t)
			r.Stub("systemd-run", `for a; do printf '%s\n' "$a"; done > "$HOME/unit"`)
			r.Stub("systemctl", "exit 0")
			r.ok("beam", "tv", "off", "--in", "2s")
			r.upgrade()
			if move {
				r.ok("rimokon", "settings", "move")
			}
			pause(2 * time.Second)
			lines := strings.Split(strings.TrimSpace(r.read("unit")), "\n")
			at := slices.Index(lines, "--")
			env := []string{}
			for _, l := range lines[:at] {
				if kv, ok := strings.CutPrefix(l, "--setenv="); ok {
					env = append(env, kv)
				}
			}
			quoted, _ := json.Marshal(lines[at+1:])
			t.Logf("systemd runs %s", quoted)
			script := "exec"
			for _, a := range lines[at+1:] {
				script += " '" + a + "'"
			}
			sys := r.Without("BEAM_NO_DISCOVERY").With("BEAM_NO_DISCOVERY=1").With(env...)
			if res := sys.Script(script).Wait(); res.Code != 0 {
				t.Errorf("the unit: %+v", res)
			}
			if !off(r.state()) {
				t.Fatal("the TV is still on")
			}
			r.awake()
			sys.Script(script).Wait()
			if off(r.state()) {
				t.Error("the same unit, run again, turned it off again")
			}
		})
	}
}

// ---------- all of it at once ----------

// An evening: a film on, the phone's page open, the media keys there and a timer set. The
// program is upgraded, the folders moved once the film is over, and the TV goes off once.
func TestAnEvening(t *testing.T) {
	r := living(t)
	k := r.desk()
	r.startFilm()
	ph := r.web("beam")
	k.run("beam")
	const was = "org.mpris.MediaPlayer2.beam_tv"
	r.Until("the player", func() bool { return slices.Contains(k.names(), was) })
	set := time.Now()
	r.ok("beam", "tv", "off", "--in", "25s")
	r.upgrade()
	ph.works("upgraded")
	k.toggles(was, "upgraded")
	r.ok("rimokon", "cast", "quit")
	r.ok("rimokon", "settings", "move")
	ph.works("moved")
	r.ok("beam", "cast", "play", r.Path(second))
	r.playing("the second film, by the new service")
	k.toggles(was, "moved")
	for _, name := range []string{"beam", "rimokon"} {
		contains(t, r.ok(name, "status"), "sleep:")
	}
	if off(r.state()) {
		t.Error("the TV is off already")
	}
	if took := r.once(60 * time.Second).Sub(set); took < 25*time.Second {
		t.Errorf("the TV went off after %v", took)
	}
	r.notAskedAgain()
}
