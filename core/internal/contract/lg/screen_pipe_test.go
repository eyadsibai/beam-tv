//go:build linux || darwin

package lg

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/sim/lg"
)

const (
	screenLost       = "lgtv: lost the connection to the TV\n"
	screenPointerURL = "ssap://com.webos.service.networkinput/getPointerInputSocket"
)

type screenPipe struct {
	*contract.Process
	h    *home
	seen string
}

func (h *home) pipe(prefix ...string) *screenPipe {
	h.t.Helper()
	return &screenPipe{Process: h.Start(screenCommand(prefix, "pipe")...), h: h}
}

func (p *screenPipe) expect(limit time.Duration, want string) {
	p.h.t.Helper()
	var line string
	p.h.Within(limit, "pipe to say "+want, func() bool {
		var complete bool
		line, _, complete = strings.Cut(strings.TrimPrefix(p.Out(), p.seen), "\n")
		return complete || p.Ended()
	})
	if line != want {
		p.h.t.Fatalf("pipe line = %q, want %q; stderr %q", line, want, p.Err())
	}
	p.seen += want + "\n"
}

func (p *screenPipe) say(want string) {
	p.h.t.Helper()
	p.expect(15*time.Second, want)
}

func (p *screenPipe) opened() *screenPipe {
	p.h.t.Helper()
	p.say("{\"ready\": true, \"keyboard\": false}")
	p.say("{\"app\": \"" + liveTV + "\", \"grid\": \"\"}")
	p.say("{\"power\": \"Active\"}")
	return p
}

func (p *screenPipe) send(lines ...string) {
	p.h.t.Helper()
	p.Write(strings.Join(lines, "\n") + "\n")
}

func (p *screenPipe) want(code int, stderr string) {
	p.h.t.Helper()
	p.Wait().Want(code, p.seen, stderr)
}

func (p *screenPipe) close() {
	p.h.t.Helper()
	p.CloseInput()
	p.want(0, "")
}

func TestScreenPipeInput(t *testing.T) {
	screenAliases(t, func(h *home, prefix []string) {
		p := h.pipe(prefix...).opened()
		h.sim.Set(to{"button_delay": 0.3}) // the pointer socket's buttons come late
		// .26e1 is 2.6 without looking like the short IP address 2.0.0.6 to the seal.
		// Send all commands together. The simulator holds pointer buttons back,
		// so SSAP must not overtake them even though it has its own connection.
		p.send("key up", "key Back", "move 3 -4", "move .26e1 1", "click", "scroll -5", "text héllo", "del 2", "enter", "key RIGHT", "key")
		h.Until("all pipe input", func() bool {
			s := h.state()
			return len(s.Keys) == 4 && len(s.Pointer) == 4 && s.Text == "hél"
		})
		s := h.state()
		wantPointer := []lg.Pointer{
			{Type: "move", DX: "3", DY: "-4", Down: "0"}, {Type: "move", DX: "2", DY: "1", Down: "0"},
			{Type: "click"}, {Type: "scroll", DX: "0", DY: "-5"},
		}
		if !slices.Equal(s.Keys, []string{"UP", "BACK", "ENTER", "RIGHT"}) || !slices.Equal(s.Pointer, wantPointer) || s.Text != "hél" {
			h.t.Errorf("pipe input: keys %q, pointer %+v, text %q", s.Keys, s.Pointer, s.Text)
		}
		p.close()
	})
}

func TestScreenPipeIgnoresBadLines(t *testing.T) {
	screenAliases(t, func(h *home, prefix []string) {
		p := h.pipe(prefix...).opened()
		p.send("frob", "move x y", "del many", "scroll", "seek 10", "wake", "key down")
		h.Until("key after the bad lines", func() bool { return slices.Equal(h.state().Keys, []string{"DOWN"}) })
		p.close()
	})
}

func TestScreenPipeChanges(t *testing.T) {
	screenAliases(t, func(h *home, prefix []string) {
		p := h.pipe(prefix...).opened()
		for _, event := range []struct {
			values to
			line   string
		}{
			{to{"keyboard": true}, "{\"keyboard\": true}"},
			{to{"keyboard": false}, "{\"keyboard\": false}"},
			{to{"app": "netflix"}, "{\"app\": \"netflix\", \"grid\": \"\"}"},
			{to{"app": "cdp-30"}, "{\"app\": \"cdp-30\", \"grid\": \"Plex\"}"},
			{to{"app": "amazon"}, "{\"app\": \"amazon\", \"grid\": \"Prime Video\"}"},
			{to{"power": "Screen Off"}, "{\"power\": \"Screen Off\"}"},
		} {
			h.sim.Set(event.values)
			p.say(event.line)
		}
		p.send("wake", "key UP")
		p.say("{\"power\": \"Active\"}")
		h.Until("key after screen wake", func() bool { return slices.Equal(h.state().Keys, []string{"UP"}) })
		p.close()
	})
}

// Volume and mute changed on the TV's own remote reach a running pipe at once, not at
// the bar's next status poll (5 s, or minutes while it backs off); the level it had when
// the pipe opened is no change (#617).
func TestScreenPipeVolumeChanges(t *testing.T) {
	screenAliases(t, func(h *home, prefix []string) {
		p := h.pipe(prefix...).opened()
		// The level it starts from is asked for last, and it says no line for that: a change
		// before then would be where it starts
		h.Until("the pipe to ask for the volume", func() bool {
			return h.sim.Simulator.(*lg.Sim).Subscribed("ssap://audio/getVolume")
		})
		for _, event := range []struct {
			values to
			line   string
		}{
			{to{"volume": 30}, "{\"volume\": 30, \"muted\": false}"},
			{to{"muted": true}, "{\"volume\": 30, \"muted\": true}"},
			{to{"volume": 31, "muted": false}, "{\"volume\": 31, \"muted\": false}"},
		} {
			h.sim.Set(event.values)
			p.expect(2*time.Second, event.line)
		}
		p.send("key VOLUMEDOWN") // the TV says its own keys' changes too
		p.expect(2*time.Second, "{\"volume\": 30, \"muted\": false}")
		p.close() // and nothing more: no line for the level the pipe opened with
	})
}

func TestScreenPipeGrid(t *testing.T) {
	screenAliases(t, func(h *home, prefix []string) {
		p := h.pipe(prefix...).opened()
		h.sim.Set(to{"app": "amazon"})
		p.say("{\"app\": \"amazon\", \"grid\": \"Prime Video\"}")
		p.send("text ab")
		p.say("{\"grid_left\": 0, \"grid_error\": \"open Prime Video's search first: its letter grid isn't on the screen (2 typed in the box didn't reach the TV)\"}")
		if got := h.state().Text; got != "" {
			h.t.Errorf("Prime Video without its grid typed %q", got)
		}
		h.sim.Set(to{"app": "cdp-30"})
		p.say("{\"app\": \"cdp-30\", \"grid\": \"Plex\"}")
		p.send("text abc")
		p.say("{\"grid_left\": 0, \"grid_error\": \"open Plex's search first: its letter grid isn't on the screen (3 typed in the box didn't reach the TV)\"}")
		if got := h.state().Text; got != "" {
			h.t.Errorf("Plex without its grid typed %q", got)
		}
		h.sim.Set(to{"keyboard": true})
		p.say("{\"keyboard\": true}")
		p.send("text abc", "enter")
		h.Until("enter on the TV keyboard", func() bool { return slices.Equal(h.state().Keys, []string{"ENTER"}) })
		if got := h.state().Text; got != "abc" {
			h.t.Errorf("Plex with the system keyboard typed %q", got)
		}
		p.close()
	})
}

func TestScreenPipePowerOff(t *testing.T) {
	screenAliases(t, func(h *home, prefix []string) {
		p := h.pipe(prefix...).opened()
		h.sim.Set(to{"power": "off"})
		p.say("{\"power\": \"Active Standby\"}")
		p.want(1, screenLost)
	})
}

// #632: a real LG tells the pipe appId "" right after it goes into Quick Start+'s Active
// Standby, and the app it had again on the wake, before it says it's Active. A pipe started
// in standby so learns the app on the wake, and one in standby has none.
func TestScreenPipeStartedInStandbyHearsTheAppOnWake(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"quick_start": true, "power": "off"})
	h.wantPower("Active Standby")
	p := h.pipe()
	p.say("{\"ready\": true, \"keyboard\": false}")
	p.say("{\"power\": \"Active Standby\"}")
	h.sim.Set(to{"power": "on"})
	p.say("{\"app\": \"" + liveTV + "\", \"grid\": \"\"}")
	p.say("{\"power\": \"Active\"}")
	h.sim.Set(to{"app": "amazon"})
	p.say("{\"app\": \"amazon\", \"grid\": \"Prime Video\"}")
	h.sim.Set(to{"power": "off"})
	p.say("{\"power\": \"Active Standby\"}")
	p.say("{\"app\": \"\", \"grid\": \"\"}")
	p.close()
}

// beam tv screen on and off out of standby name the app again too, before the power, as a
// wake does, so an open pipe has the app back (#632).
func TestScreenPipeHearsTheAppWhenAScreenRequestLeavesStandby(t *testing.T) {
	h := newTV(t)
	p := h.pipe().opened()
	h.sim.Set(to{"quick_start": true})
	for screen, power := range map[string]string{"on": "Active", "off": "Screen Off"} {
		h.sim.Set(to{"power": "Active Standby"})
		p.say("{\"power\": \"Active Standby\"}")
		p.say("{\"app\": \"\", \"grid\": \"\"}")
		h.Beam("tv", "screen", screen).Want(0, "", "")
		p.say("{\"app\": \"" + liveTV + "\", \"grid\": \"\"}")
		p.say("{\"power\": \"" + power + "\"}")
	}
	p.close()
}

// The bar retries when beam tv pipe exits. A pointer loss must end the old pipe even
// while the TV still answers SSAP, so a new pipe can deliver play/pause and other keys.
func TestScreenPipeReconnectsAfterPointerLoss(t *testing.T) {
	h := newTV(t)
	p := h.pipe().opened()
	p.send("key PLAY")
	h.Until("play from the first pipe", func() bool { return slices.Equal(h.state().Keys, []string{"PLAY"}) })
	sim := h.sim.Simulator.(*lg.Sim)
	if n := sim.ClosePointerSockets(); n != 1 {
		t.Fatalf("closed %d pointer sockets, want 1", n)
	}
	h.Within(5*time.Second, "the pipe to exit on pointer loss", p.Ended)
	p.want(1, screenLost)
	h.Home.Beam("tv", "vol").Want(0, "volume:  12 \n", "") // SSAP still works
	p = h.pipe().opened()
	p.send("key PAUSE", "key RIGHT")
	h.Until("pause and right from the new pipe", func() bool { return slices.Equal(h.state().Keys, []string{"PLAY", "PAUSE", "RIGHT"}) })
	p.close()
}

func TestScreenPipeAlreadyOff(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"power": "off"})
	p := h.pipe()
	p.expect(5*time.Second, "{\"power\": \"off\"}")
	p.Wait().WantMatch(1, regexp.QuoteMeta(p.seen), unreachable(h.host))
}

func TestScreenPipeDispatch(t *testing.T) {
	t.Run("named", func(t *testing.T) {
		h := newTV(t)
		h.tvs("bedroom", tvSettings("living", "lg", h.host), tvSettings("bedroom", "lg", nowhere))
		for _, prefix := range [][]string{{"living"}, {"liv"}, {"-t", "living"}} {
			p := h.pipe(prefix...).opened()
			p.send("key home")
			h.Until("key on the named TV", func() bool { return slices.Equal(h.state().Keys, []string{"HOME"}) })
			p.say("{\"app\": \"com.webos.app.home\", \"grid\": \"\"}")
			p.close()
			h.sim.Set(to{"clear": true, "app": liveTV})
		}
	})
	t.Run("speaker", func(t *testing.T) {
		h := newTV(t)
		h.speaker()
		h.pipe().opened().close()
	})
}

func TestScreenPipeInterrupt(t *testing.T) {
	t.Run("grid", func(t *testing.T) {
		h := newTV(t)
		p := h.pipe().opened()
		h.sim.Set(to{"app": "amazon"})
		p.say("{\"app\": \"amazon\", \"grid\": \"Prime Video\"}")
		p.send("text abc")
		h.Until("first capture while looking for the grid", func() bool { return h.state().Shots > 0 })
		start := time.Now()
		p.CtrlC()
		p.want(-int(syscall.SIGINT), "")
		checkScreenInterrupt(t, start)
	})
	t.Run("pointer", func(t *testing.T) {
		h := newTV(t)
		h.sim.Set(to{"unanswered": []string{screenPointerURL}})
		p := h.pipe()
		sim := h.sim.Simulator.(*lg.Sim)
		h.Until("the unanswered pointer request", func() bool {
			return sim.LastUnansweredRequest() == screenPointerURL
		})
		start := time.Now()
		p.CtrlC()
		p.want(-int(syscall.SIGINT), "")
		checkScreenInterrupt(t, start)
	})
	for _, command := range []string{"pipe", "tv pipe"} {
		t.Run("script "+command, func(t *testing.T) {
			h := newTV(t)
			term := h.ScriptInTerminal("for i in 1 2 3; do beam " + command + "; echo 'went on'; done")
			term.WaitFor("\"keyboard\"")
			term.Type("\x03")
			wantInterruptedScript(t, term)
			log := h.read("state/beam/beam.log")
			if !regexp.MustCompile(" ERROR \\[[0-9]+\\] " + command + ": exit 130 in \\S+ .*stopped by a signal\n\\z").MatchString(log) {
				t.Errorf("signal error missing from beam.log: %q", log)
			}
		})
	}
	t.Run("ignored", func(t *testing.T) {
		h := newTV(t)
		p := (&screenPipe{Process: h.Script("trap '' INT; exec beam pipe"), h: h}).opened()
		p.CtrlC()
		time.Sleep(700 * time.Millisecond)
		if p.Ended() {
			t.Error("pipe ended by an ignored SIGINT")
		}
		p.close()
	})
}

func checkScreenInterrupt(t *testing.T, from time.Time) {
	t.Helper()
	if took := time.Since(from); took >= 3*time.Second {
		t.Errorf("exit took %v after Ctrl-C", took)
	}
}

// The bar's pipe is a Beam from before the rename, and goes on running while the folders move
// and the new one is used. It works on, a restart of it finds the TV's key without pairing
// again, and the two still take turns at the TV: one lock, by both names.
func TestScreenPipeOfBeforeTheRename(t *testing.T) {
	h := newTV(t)
	before := *h
	before.Home = h.Before()
	p := before.pipe("tv").opened()
	if r := h.Run("rimokon", "settings", "move"); r.Code != 0 {
		t.Fatalf("settings move: %+v", r)
	}
	h.Beam("tv", "vol", "30").Want(0, "", "")
	p.say("{\"volume\": 30, \"muted\": false}")
	p.send("key VOLUMEDOWN")
	p.say("{\"volume\": 29, \"muted\": false}")
	h.Beam("tv", "vol").Want(0, "volume:  29 \n", "")
	p.close()
	again := before.pipe("tv").opened()

	// One of each, with the other name's lock held: neither goes before it's free
	for _, who := range []struct {
		by   *home
		lock string
		cmd  string
	}{{h, "beam", "mute"}, {&before, "rimokon", "unmute"}} {
		unlock := h.lockIn("state/" + who.lock)
		q := who.by.Start(who.cmd)
		q.CloseInput()
		time.Sleep(time.Second)
		if q.Ended() {
			t.Errorf("%s didn't wait for the lock in %s", who.cmd, who.lock)
		}
		h.wantMuted(who.cmd == "unmute")
		unlock()
		q.Wait().Want(0, "", "")
		h.wantMuted(who.cmd == "mute")
	}
	again.CloseInput()
	if r := again.Wait(); r.Code != 0 || r.Err != "" {
		t.Errorf("the second pipe: exit %d, %q", r.Code, r.Err)
	}
	for _, base := range []string{"config", "state", "cache"} {
		if to, err := os.Readlink(h.Path(base, "beam")); err != nil || to != "rimokon" {
			t.Errorf("%s/beam leads to %q (%v)", base, to, err)
		}
	}
}
