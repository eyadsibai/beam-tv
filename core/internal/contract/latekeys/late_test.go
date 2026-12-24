//go:build linux

package latekeys

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
)

// notSent is what a remote says of a key it dropped.
const notSent = "not sent, the TV is taking too long"

// pressUntil presses key, again each second, until one has come: one that a slow computer takes a
// second over is dropped, as it should be.
func (d *tv) pressUntil(key string, press func()) {
	d.t.Helper()
	next := time.Time{}
	d.Until(key+" to come", func() bool {
		if time.Now().After(next) {
			press()
			next = time.Now().Add(1500 * time.Millisecond)
		}
		return slices.Contains(d.got().keys, key)
	})
}

// others are the keys that came, but for the one that shows the TV has them all.
func (d *tv) others(last string) []string {
	return slices.DeleteFunc(d.got().keys, func(k string) bool { return k == last })
}

// ready waits for the pipe to say it is.
func (d *tv) ready(p *contract.Process) {
	d.Until("the pipe to be ready", func() bool { return strings.Contains(p.Out(), `"ready"`) })
}

// Keys pressed in the bar's and the apps' remote while the TV doesn't answer never come later: they're
// dropped, and said once. What's typed, and its Enter, comes whenever the TV answers again, in order.
func TestPipeDropsLateKeys(t *testing.T) {
	for _, c := range []struct {
		name, kind    string
		limits        bool
		hold          simkit.Hold
		connected     bool
		first         string // pressed first, and on its way when the TV stops answering
		typed, enters int
	}{
		{name: "lg connecting", kind: "lg", hold: simkit.Both, typed: 1, enters: 1},
		{name: "androidtv connecting", kind: "androidtv", hold: simkit.Both, typed: 1, enters: 1},
		{name: "cec opening the adapter", kind: "cec", hold: simkit.Both, enters: 1},
		{name: "lg asked its volume", kind: "lg", limits: true, hold: simkit.Answers, connected: true, first: "key VOLUMEUP", typed: 1, enters: 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			d := newTV(t, c.kind, c.limits, c.typed > 0)
			if !c.connected {
				d.hold(c.hold)
			}
			p := d.Start("tv", "pipe")
			if c.connected {
				d.ready(p)
				d.hold(c.hold)
				p.Write(c.first + "\n")
			}
			p.Write("key UP\nkey UP\nkey VOLUMEUP\n")
			if c.typed > 0 {
				p.Write("text ab\ntext cd\n")
			}
			p.Write("enter\nkey DOWN\n")
			if c.kind != "cec" {
				p.Write("click\nscroll 2\n")
			}
			d.Until("the pipe to say it", func() bool { return strings.Contains(p.Err(), notSent) })
			time.Sleep(1500 * time.Millisecond) // and those behind the first are late too
			d.release()
			d.ready(p)
			d.pressUntil("HOME", func() { p.Write("key HOME\n") })
			if got := d.others("HOME"); len(got) != c.enters || c.enters > 0 && got[0] != "ENTER" {
				t.Errorf("the TV got %q", got)
			}
			if want := strings.Repeat("abcd", c.typed); d.got().text != want {
				t.Errorf("typed %q, want %q", d.got().text, want)
			}
			if n := strings.Count(p.Err(), notSent); n != 1 {
				t.Errorf("said %d times: %q", n, p.Err())
			}
			p.CloseInput()
			if r := p.Wait(); r.Code != 0 {
				t.Errorf("exit %d: %q", r.Code, r.Err)
			}
		})
	}
}

// The terminal's remote drops them too, and says so.
func TestTerminalDropsLateKeys(t *testing.T) {
	for _, c := range []struct {
		name, kind string
		limits     bool
		hold       simkit.Hold
		connected  bool
		key        string
	}{
		{name: "androidtv connecting", kind: "androidtv", hold: simkit.Both, key: "\x1b[A"},
		{name: "samsung connecting at the first key", kind: "samsung", hold: simkit.Both, connected: true, key: "\x1b[A"},
		{name: "cec opening the adapter", kind: "cec", hold: simkit.Both, connected: true, key: "\x1b[A"},
		{name: "lg connecting", kind: "lg", hold: simkit.Both, key: "\x1b[A"},
		{name: "lg asked its volume", kind: "lg", limits: true, hold: simkit.Answers, connected: true, key: "+"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			d := newTV(t, c.kind, c.limits, false)
			if !c.connected {
				d.hold(c.hold)
			}
			tm := d.Terminal("remote")
			if c.connected {
				tm.WaitRaw()
				d.hold(c.hold)
			} else {
				time.Sleep(time.Second)
			}
			for range 4 {
				tm.Type(c.key)
				time.Sleep(100 * time.Millisecond)
			}
			if c.connected { // it's told while the TV is still silent
				d.Until("the remote to say it", func() bool { return strings.Contains(tm.Screen(), notSent) })
			}
			time.Sleep(3 * time.Second) // more than a connection may take
			d.release()
			tm.WaitRaw()
			d.pressUntil("HOME", func() { tm.Type("h") })
			if got := d.others("HOME"); len(got) > 0 {
				t.Errorf("the TV got %q", got)
			}
			if n := strings.Count(tm.Screen(), notSent); n != 1 {
				t.Errorf("said %d times: %q", n, tm.Screen())
			}
			tm.Type("q")
			tm.WantEnd(0)
		})
	}
}

// A first connection that takes a second or two costs no key: an LG TV now and then ignores one, and
// Rimokon tries another after 1.5 s. The key pressed at once comes, once.
func TestSlowConnectionCostsNoKey(t *testing.T) {
	for _, c := range []struct {
		name, kind string
		slow       func(d *tv)
	}{
		{"lg ignores the first connection", "lg", func(d *tv) { d.stall() }},
		{"androidtv", "androidtv", func(d *tv) { d.hold(simkit.Both); time.AfterFunc(1700*time.Millisecond, d.release) }},
	} {
		for _, how := range []string{"pipe", "terminal"} {
			t.Run(c.name+"/"+how, func(t *testing.T) {
				t.Parallel()
				d := newTV(t, c.kind, false, false)
				for try := 1; ; try++ {
					c.slow(d)
					var said func() string
					var end func()
					if how == "pipe" {
						p := d.Start("tv", "pipe")
						p.Write("key UP\nkey HOME\n")
						d.ready(p)
						said, end = p.Err, func() { p.CloseInput(); p.Wait() }
					} else {
						tm := d.Terminal("remote")
						tm.Type("\x1b[Ah")
						tm.WaitRaw()
						said, end = tm.Screen, func() { tm.Type("q"); tm.WantEnd(0) }
					}
					d.Until("the keys, or that they're dropped", func() bool {
						return slices.Contains(d.got().keys, "HOME") || strings.Contains(said(), notSent)
					})
					end()
					late := strings.Contains(said(), notSent)
					if late && try < 3 && len(d.got().keys) == 0 { // a slow computer
						continue
					}
					if got := d.got().keys; late || !slices.Equal(got, []string{"UP", "HOME"}) {
						t.Errorf("try %d: the TV got %q, and it said %q", try, got, said())
					}
					return
				}
			})
		}
	}
}

// Keys that come in one read, as they do when they're typed fast or over a slow line, are a key each.
func TestTerminalTakesEachKeyOfARead(t *testing.T) {
	for _, kind := range []string{"lg", "samsung", "androidtv", "cec"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			d := newTV(t, kind, false, false)
			tm := d.Terminal("remote")
			tm.WaitRaw()
			d.pressUntil("BACK", func() { tm.Type("\x7f") })
			before := len(d.got().keys)
			tm.Type("\x1b[A\x1b[A\x1b[B\r")
			want := []string{"UP", "UP", "DOWN", "ENTER"}
			d.Until("the keys", func() bool { return len(d.got().keys) >= before+len(want) })
			if got := d.got().keys[before:]; !slices.Equal(got, want) {
				t.Errorf("the TV got %q, want %q", got, want)
			}
			tm.Type("q")
			tm.WantEnd(0)
		})
	}
}

// A key held down whose TV goes away can't be let go: the command says so, and doesn't end as if it had.
func TestHeldKeyLostSaysSo(t *testing.T) {
	t.Parallel()
	d := newTV(t, "samsung", false, false)
	p := d.Start("tv", "key", "--hold", "3s", "right")
	p.CloseInput()
	d.Until("the press", func() bool { n, _ := d.edges(); return n == 1 })
	d.hold(simkit.Both)
	d.drop()
	r := p.Wait()
	if n, last := d.edges(); r.Code != 1 || !strings.Contains(r.Err, "let go of the key") {
		t.Errorf("exit %d, %q; the TV got %d, the last %q", r.Code, r.Err, n, last)
	}
}

// Every way a key has to the TV asks whether it's too late: when all of them are, none of them does
// anything, with volume limits and without; what's typed still comes.
func TestEveryKeyCanBeLate(t *testing.T) {
	for _, kind := range []string{"lg", "samsung", "androidtv", "cec"} {
		for _, limits := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/limits=%v", kind, limits), func(t *testing.T) {
				t.Parallel()
				d := newTV(t, kind, limits, false)
				d.Home = d.With("BEAM_TEST_KEY_WAIT=0")
				tm := d.Terminal("remote")
				tm.WaitRaw()
				keys := "\x1b[A\r\x7fhis+-m p"
				if kind == "lg" {
					keys += "c\x1b[A \x1b[5~\x7fh\x1bc\x1b\t\x1b[B\t" // the pointer's mode, and typing's arrows
				}
				tm.Type(keys)
				time.Sleep(300 * time.Millisecond) // an Escape alone, before the q
				tm.Type("q")
				tm.WantEnd(0)
				if did := d.did(); len(did) > 0 {
					t.Errorf("the terminal's keys did %q", did)
				}
				if kind == "samsung" { // has no pipe
					return
				}
				p := d.Start("tv", "pipe")
				d.ready(p)
				for _, k := range []string{"UP", "INFO", "HOME", "POWER", "VOLUMEUP", "VOLUMEDOWN", "MUTE", "0x41"} {
					p.Write("key " + k + "\n")
				}
				p.Write("move 900 0\nclick\nscroll 3\nenter\n")
				d.Until("the Enter", func() bool { return slices.Contains(d.got().keys, "ENTER") })
				p.CloseInput()
				p.Wait()
				if did := d.did(); !slices.Equal(did, []string{"ENTER"}) {
					t.Errorf("the pipe's keys did %q", did)
				}
			})
		}
	}
}

// A TV lost while a key waits for its volume level ends the remote, also when the key was dropped by
// then: neither the volume limits nor a slow TV is what's wrong (#831).
func TestLostWithALateKeyEndsTheRemote(t *testing.T) {
	for _, kind := range []string{"lg", "androidtv"} {
		for _, how := range []string{"pipe", "terminal"} {
			t.Run(kind+"/"+how, func(t *testing.T) {
				t.Parallel()
				d := newTV(t, kind, true, false)
				var out func() string
				var ends func() (code int)
				if how == "pipe" {
					p := d.Start("tv", "pipe")
					d.ready(p)
					d.hold(simkit.Answers)
					p.Write("key MUTE\n")
					out, ends = p.Err, func() int { return p.Wait().Code }
				} else {
					tm := d.Terminal("remote")
					tm.WaitRaw()
					d.hold(simkit.Answers)
					tm.Type("m")
					out, ends = tm.Screen, func() int { tm.WantEnd(1); return 1 }
				}
				d.Until("the key to be dropped", func() bool { return strings.Contains(out(), notSent) })
				d.drop()
				code := ends()
				// (an Android TV is asked over a connection of its own, which can't be made any more)
				gone := strings.Contains(out(), "connection to the TV") || strings.Contains(out(), "not reachable")
				if code != 1 || !gone || strings.Contains(out(), "volume limit") {
					t.Errorf("exit %d, said %q", code, out())
				}
			})
		}
	}
}
