//go:build linux || darwin

package screen

import (
	"encoding/json"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/contract/desktop"
)

// ---------- what's left after it fails, or is stopped, in the middle ----------

func TestPartway_SunshineWontStart(t *testing.T) {
	h := newHome(t)
	for _, c := range []struct {
		args []string
		lost []string
	}{{[]string{"on"}, []string{create, rule, remove}}, {[]string{"mirror"}, nil}} {
		h.Reset(desktop.OtherTV...)
		h.Set(func(st *desktop.State) {
			st.RunFails = true
			usersOn(st)
		})
		var what []string
		if c.lost != nil {
			what = append(what, monitors)
		}
		h.Screen(c.args...).Want(1, "", noSunshine+undoing(append(what, sound, ours)...))
		var want []string
		for _, a := range c.lost {
			if a != remove {
				want = append(want, a)
			}
		}
		want = append(want, "systemctl --user stop "+users)
		if len(c.lost) > 2 {
			want = append(want, c.lost[2:]...)
		}
		acts(t, h, append(want, "systemctl --user start "+users)...)
		h.Untouched(usersOn)
		status(t, h, "screen:  off", offStatus)
		noFiles(t, h)
	}
}

func TestPartway_TheLastSunshineTakesAWhileToGo(t *testing.T) {
	// Longer than it waits the first time: it's stopped once more
	h := newHome(t)
	h.Set(func(st *desktop.State) { st.Lingers = 45 })
	h.Screen("on").Want(0, extended, "")
	stops := 0
	for _, run := range h.Lines("runs") {
		if run == stop {
			stops++
		}
	}
	if stops != 2 {
		t.Errorf("Sunshine was stopped %d times, want two attempts", stops)
	}
}

func TestPartway_TheLastSunshineWontGo(t *testing.T) {
	h := newHome(t)
	h.Set(func(st *desktop.State) { st.Lingers = -1 })
	err := "tv-screen: tv-sunshine.service didn't stop (see: systemctl --user status tv-sunshine)\n"
	h.Screen("on").Want(1, "", err+undoing(monitors))
	h.Untouched(nil)
	h.Set(func(st *desktop.State) { st.Lingers = 3 }) // it does in a moment
	h.Screen("on").Want(0, extended, "")
	h.Set(func(st *desktop.State) { st.Lingers = -1 }) // off does the rest all the same
	h.Screen("off").Want(0, off, err)
	h.Untouched(nil)
	noFiles(t, h)
}

func TestPartway_AMonitorThatWasThereStays(t *testing.T) {
	h := newHome(t)
	h.Screen("headless").Want(0, headless, "")
	h.Set(func(st *desktop.State) { st.RunFails = true })
	h.Screen("on").Want(1, "", noSunshine+undoing(monitors, sound))
	monitorsAre(t, h, map[string]string{"eDP-1": "2560x1600", "TV": "3840x2160"})
	status(t, h, "screen:  virtual monitor TV only (not streaming)", headOnly)
}

func TestPartway_NothingToMirror(t *testing.T) {
	h := newHome(t)
	h.Set(func(st *desktop.State) { st.Monitors = []*desktop.Monitor{} })
	h.Screen("mirror").Want(1, "", "tv-screen: no monitor to mirror\n"+undoing())
	acts(t, h)
}

func TestPartway_AFailedOnsNoAudioGoesWithIt(t *testing.T) {
	h := newHome(t)
	h.Set(func(st *desktop.State) { st.RunFails = true })
	h.Screen("on", "--no-audio").Want(1, "", noSunshine+undoing(monitors, sound))
	h.Set(func(st *desktop.State) { st.RunFails = false })
	h.Screen("on").Want(0, extended, "")
}

func TestPartway_NothingToSwitchTo(t *testing.T) {
	// Streaming its extra monitor, with nothing else to mirror: the stream goes on
	h := newHome(t)
	none := func(st *desktop.State) { st.Monitors = []*desktop.Monitor{} }
	h.Set(none)
	h.Screen("on").Want(0, extended, "")
	h.Connect(true)
	h.Acts()
	h.Screen("mirror").Want(1, "", "tv-screen: no monitor to mirror\n"+undoing())
	acts(t, h)
	monitorsAre(t, h, map[string]string{"TV": "3840x2160"})
	on := streamOn
	on.Streaming = true
	status(t, h, "screen:  extra screen TV, streaming, audio: tv", on)
	h.Screen("off").Want(0, off, "")
	h.Untouched(none)
}

// asJSON is v as JSON, to compare.
func asJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestPartway_ASwitchThatFailsLeavesTheStreamFromBefore(t *testing.T) {
	// on with other settings, or the other layout, and the new Sunshine won't start: the one
	// from before is started again, as it was
	h := newHome(t)
	for _, args := range [][]string{{"on", "--mode", "1920x1080@120", "--scale", "1", "--pos", "0x0", "--no-audio"}, {"mirror"}} {
		t.Run(args[0], func(t *testing.T) {
			h.Reset(desktop.OtherTV...)
			h.Set(usersOn)
			h.Screen("on").Want(0, extended, "")
			h.Connect(true)
			before, notes := h.State(), h.Files()
			conf, _ := os.ReadFile(h.Sun + "/tv-screen.conf")
			h.Set(func(st *desktop.State) { st.RunFails = 1.0 })
			what := []string{earlier}
			if args[0] == "on" {
				what = append(what, monitors)
			}
			h.Screen(args...).Want(1, "", noSunshine+undoing(append(what, sound)...))
			after := h.State()
			if asJSON(after.Units) != asJSON(before.Units) {
				t.Errorf("units %v, were %v", after.Units, before.Units)
			}
			if after.DefaultSink != speakers || asJSON(after.Streams) != `{"41":"`+speakers+`"}` { // nobody's connected to hear it
				t.Errorf("the sound: %s, %v", after.DefaultSink, after.Streams)
			}
			for _, st := range []*desktop.State{before, after} {
				for _, m := range st.Monitors {
					m.Rule = nil
				}
			}
			if asJSON(after.Monitors) != asJSON(before.Monitors) {
				t.Errorf("the monitors: %s, were %s", asJSON(after.Monitors), asJSON(before.Monitors))
			}
			if after.Run.Text != string(conf) || asJSON(h.Files()) != asJSON(notes) {
				t.Errorf("Sunshine runs with %q and the notes are %q; were %q, %q", after.Run.Text, h.Files(), conf, notes)
			}
			if now, _ := os.ReadFile(h.Sun + "/tv-screen.conf"); string(now) != string(conf) {
				t.Errorf("tv-screen.conf is %q, was %q", now, conf)
			}
			h.Screen("off").Want(0, off, "")
			h.Untouched(usersOn)
		})
	}
}

func TestPartway_NeitherTheNewOneNorTheOneFromBefore(t *testing.T) {
	// Then nothing of it stays: no monitor without a stream, and the user's own Sunshine is back
	h := newHome(t)
	h.Set(usersOn)
	h.Screen("on").Want(0, extended, "")
	h.Connect(true)
	h.Set(func(st *desktop.State) { st.RunFails = true })
	h.Screen("on", "--no-audio").Want(1, "", noSunshine+undoing(earlier, monitors, sound)+gone)
	h.Untouched(usersOn)
	noFiles(t, h)
	status(t, h, "screen:  off", offStatus)
}

func TestPartway_SoundToTheTVWhenSunshineWontStartAgain(t *testing.T) {
	h := newHome(t)
	said := undoingAs("couldn't send the sound to the TV", earlier, sound)
	h.Screen("on", "--no-audio").Want(0, local(extended), "")
	notes := h.Files()
	h.Set(func(st *desktop.State) { st.RunFails = 1.0 })
	h.Screen("audio", "tv").Want(1, "", noSunshine+said)
	files(t, h, notes)
	if got := h.Conf()["stream_audio"]; got != "disabled" { // the one from before runs again
		t.Errorf("stream_audio = %s", got)
	}
	on := streamOn
	on.Audio = "local"
	status(t, h, "screen:  extra screen TV, waiting for Moonlight, audio: local", on)
	h.Set(func(st *desktop.State) { st.RunFails = true })
	h.Screen("audio", "tv").Want(1, "", noSunshine+said+gone)
	h.Untouched(nil)
	noFiles(t, h)
}

// hanging waits until the desktop's run that Hold held is there, or p has ended.
func hanging(t *testing.T, h *desktop.Home, p *contract.Process, what string) {
	t.Helper()
	h.Within(60*time.Second, what, func() bool {
		_, err := os.Stat(h.Desk + "/hanging")
		return err == nil || p.Ended()
	})
	if p.Ended() {
		r := p.Wait()
		t.Fatalf("it ended before %s: exit %d, %q, %q", what, r.Code, r.Out, r.Err)
	}
}

// second runs first (on), held for a second at that call, and args meanwhile: the two
// results, the second's without its line on waiting its turn.
func second(t *testing.T, h *desktop.Home, at string, args []string, first ...string) (a, b *contract.Result) {
	t.Helper()
	if first == nil {
		first = []string{"on"}
	}
	h.Hold(at, "after", 1)
	p := h.Program("tv-screen", first...)
	hanging(t, h, p, at)
	b = h.Screen(args...)
	b.Err = desktop.InItsTurn(b.Err)
	return p.Wait(), b
}

func TestPartway_OffWhileAnOnIsUnderWay(t *testing.T) {
	// It waits until that's done, then undoes it
	h := newHome(t)
	for _, at := range []string{"hyprctl output create", "systemctl --user stop " + users, "systemd-run"} {
		t.Run(at, func(t *testing.T) {
			h.Reset(desktop.OtherTV...)
			h.Set(usersOn)
			a, b := second(t, h, at, []string{"off"})
			a.Want(0, extended, "")
			b.Want(0, off, "")
			h.Untouched(usersOn)
			noFiles(t, h)
		})
	}
}

func TestPartway_AnOnWhileAnotherIsUnderWay(t *testing.T) {
	h := newHome(t)
	for _, at := range []string{"hyprctl output create", "systemctl --user stop " + users, "systemd-run"} {
		t.Run(at, func(t *testing.T) {
			h.Reset(desktop.OtherTV...)
			h.Set(usersOn)
			a, b := second(t, h, at, []string{"on"})
			a.Want(0, extended, "")
			b.Want(0, extended, "")
			n := 0
			for _, act := range h.Acts() {
				if act == create {
					n++
				}
			}
			if n != 1 {
				t.Errorf("the monitor was made %d times", n)
			}
			monitorsAre(t, h, map[string]string{"eDP-1": "2560x1600", "TV": "3840x2160"})
			h.Screen("off").Want(0, off, "")
			h.Untouched(usersOn)
		})
	}
}

func TestPartway_AToggleWhileAnOnIsUnderWay(t *testing.T) {
	h := newHome(t)
	a, b := second(t, h, "hyprctl output create", []string{"toggle"})
	a.Want(0, extended, "")
	b.Want(0, off, "")
	h.Untouched(nil)
}

func TestPartway_WhatItWaitsForIsSaid(t *testing.T) {
	h := newHome(t)
	h.Screen("on").Want(0, extended, "")
	dir, err := os.Open(h.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	p := h.Program("tv-screen", "off")
	h.Within(15*time.Second, "the waiting notice", func() bool {
		return strings.Contains(p.Err(), desktop.Waits) || p.Ended()
	})
	if p.Ended() || !strings.Contains(p.Err(), desktop.Waits) {
		t.Fatalf("off did not say it was waiting: %q", p.Err())
	}
	if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	p.Wait().Want(0, off, desktop.Waits)
}

func TestPartway_StoppedWhileItWaitsItsTurn(t *testing.T) {
	h := newHome(t)
	h.Hold("hyprctl output create", "after", 3)
	p := h.Program("tv-screen", "on")
	hanging(t, h, p, "the monitor")
	q := h.Program("tv-screen", "off")
	time.Sleep(500 * time.Millisecond)
	if q.Ended() {
		t.Fatalf("off didn't wait: %+v", q.Wait())
	}
	q.Signal(syscall.SIGTERM)
	r := q.Wait()
	r.Err = desktop.InItsTurn(r.Err)
	r.Want(-int(syscall.SIGTERM), "", "")
	p.Wait().Want(0, extended, "") // the other isn't touched
}

// stopped is on (or args), stopped by the signal at that call: what it said and that all is
// back.
func stopped(t *testing.T, h *desktop.Home, sig syscall.Signal, code int, call, when string, args ...string) {
	t.Helper()
	var what []string
	if len(args) == 0 {
		what = append(what, monitors)
		args = []string{"on"}
	}
	if call == "systemd-run" {
		what = append(what, sound)
	}
	if strings.HasPrefix(call, "system") {
		what = append(what, ours)
	}
	h.Reset(desktop.OtherTV...)
	h.Set(usersOn)
	h.Hold(call, when, 20)
	h.Interrupt(sig, "tv-screen", args...).Want(code, "", undoing(what...))
	h.Untouched(usersOn)
	status(t, h, "screen:  off", offStatus)
}

func TestPartway_StoppedBeforeSunshineRuns(t *testing.T) {
	h := newHome(t)
	for _, s := range desktop.Signals {
		t.Run(s.Signal.String(), func(t *testing.T) {
			stopped(t, h, s.Signal, s.Code, "hyprctl output create", "after")        // the monitor is there
			stopped(t, h, s.Signal, s.Code, "hyprctl keyword monitor", "after")      // and set up
			stopped(t, h, s.Signal, s.Code, "systemctl --user stop "+users, "after") // the user's Sunshine is stopped
			stopped(t, h, s.Signal, s.Code, "systemctl --user stop "+users, "after", "mirror")
			stopped(t, h, s.Signal, s.Code, "systemd-run", "before") // ours is about to start
		})
	}
}

func TestPartway_StoppedAsSunshineStarts(t *testing.T) {
	// It may run by then: it's stopped too
	h := newHome(t)
	for _, s := range desktop.Signals {
		t.Run(s.Signal.String(), func(t *testing.T) {
			stopped(t, h, s.Signal, s.Code, "systemd-run", "after")
			noFiles(t, h)
		})
	}
}

func TestPartway_ASwitchThatsStoppedLeavesTheStreamFromBefore(t *testing.T) {
	h := newHome(t)
	for _, at := range []string{stop, "systemd-run"} {
		for _, when := range []string{"before", "after"} {
			t.Run(at+" "+when, func(t *testing.T) {
				h.Reset(desktop.OtherTV...)
				h.Screen("on").Want(0, extended, "")
				conf := h.State().Run.Text
				h.Hold(at, when, 20)
				what := []string{earlier}
				if at != stop {
					what = append(what, sound)
				}
				h.Interrupt(syscall.SIGTERM, "tv-screen", "mirror").Want(143, "", undoing(what...))
				if got := h.State().Run.Text; got != conf {
					t.Errorf("Sunshine runs with %q, not %q", got, conf)
				}
				status(t, h, "screen:  extra screen TV, waiting for Moonlight, audio: tv", streamOn)
				h.Screen("off").Want(0, off, "")
				h.Untouched(nil)
			})
		}
	}
}

func TestPartway_MoreSignalsDontStopTheUndo(t *testing.T) {
	h := newHome(t)
	h.Set(usersOn)
	h.Hold("hyprctl output create", "after", 20)
	p := h.Program("tv-screen", "on")
	hanging(t, h, p, "the monitor")
	h.Hold(remove, "before", 2)
	p.Signal(syscall.SIGINT)
	hanging(t, h, p, "the undo")
	p.CtrlC() // Ctrl-C again, in the terminal
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT} {
		p.Signal(sig)
	}
	r := p.Wait()
	still := "tv-screen: still putting things back, waiting for the monitors (10s at most)\n"
	if r.Code != -int(syscall.SIGINT) || r.Out != "" {
		t.Errorf("exit %d, stdout %q", r.Code, r.Out)
	}
	if r.Err != undoing(monitors)+strings.Repeat(still, strings.Count(r.Err, still)) || !strings.Contains(r.Err, still) {
		t.Errorf("stderr %q", r.Err)
	}
	h.Untouched(usersOn)
}

func TestPartway_WhatNeverAnswersDoesntHoldUpTheUndo(t *testing.T) {
	// It's given up after a while, and said; the next off does it
	h := newHome(t)
	h.Set(usersOn)
	h.Hold("hyprctl output create", "after", 20)
	p := h.Program("tv-screen", "on")
	hanging(t, h, p, "the monitor")
	h.Hold(remove, "before", 300)
	p.Signal(syscall.SIGINT)
	tries := "tv-screen: couldn't put back the monitors: no answer in time (rimokon screen off tries again)\n"
	p.Wait().Want(-int(syscall.SIGINT), "", undoing(monitors)+tries)
	files(t, h, map[string]string{"output": "TV\n"})
	h.Screen("off").Want(0, off, "")
	h.Untouched(usersOn)
}

func TestPartway_StoppedWithNobodyReadingWhatItSays(t *testing.T) {
	// beam screen on | head: what it says of the undo reaches nobody, which mustn't end it
	h := newHome(t)
	h.Set(usersOn)
	h.Hold("hyprctl output create", "after", 20)
	p := h.UnreadProgram("tv-screen", "on")
	hanging(t, h, p, "the monitor")
	p.Signal(syscall.SIGTERM)
	if r := p.Wait(); r.Code != -int(syscall.SIGTERM) {
		t.Errorf("exit %d", r.Code)
	}
	h.Untouched(usersOn)
}

func TestPartway_HeadlessStopped(t *testing.T) {
	h := newHome(t)
	h.Hold("hyprctl keyword monitor", "after", 20)
	if r := h.Interrupt(syscall.SIGTERM, "tv-screen", "headless"); r.Code != 143 {
		t.Errorf("exit %d, %q", r.Code, r.Err)
	}
	h.Untouched(nil)
	noFiles(t, h)
}

func TestPartway_ASignalToItAlone(t *testing.T) {
	// As kill and systemd send it, not to what it runs
	h := newHome(t)
	h.Hold("hyprctl output create", "after", 1)
	p := h.Program("tv-screen", "on")
	hanging(t, h, p, "the monitor")
	p.Signal(syscall.SIGTERM)
	p.Wait().Want(-int(syscall.SIGTERM), "", undoing(monitors))
	h.Untouched(nil)
}

func TestPartway_KilledOutright(t *testing.T) {
	// Nothing can be put back then; the next off does it all, and another on works
	h := newHome(t)
	for _, c := range []struct{ call, when string }{{"hyprctl output create", "after"}, {"hyprctl keyword monitor", "after"},
		{"systemctl --user stop " + users, "after"}, {"systemd-run", "before"}, {"systemd-run", "after"}} {
		thens := []string{"off"}
		if c.call == "systemd-run" {
			thens = append(thens, "on")
		}
		for _, then := range thens {
			t.Run(c.call+" "+c.when+" "+then, func(t *testing.T) {
				h.Reset(desktop.OtherTV...)
				h.Set(usersOn)
				h.Hold(c.call, c.when, 20)
				if r := h.Interrupt(syscall.SIGKILL, "tv-screen", "on"); r.Code != 137 {
					t.Errorf("exit %d", r.Code)
				}
				if _, ok := h.Monitors()["TV"]; !ok {
					t.Error("no monitor TV")
				}
				if then == "on" {
					h.Screen("on").Want(0, extended, "")
				}
				h.Screen("off").Want(0, off, "")
				h.Untouched(usersOn)
				noFiles(t, h)
			})
		}
	}
}

func TestPartway_KilledOutrightInTheUndo(t *testing.T) {
	// The user's own Sunshine isn't running again yet: that's still noted
	h := newHome(t)
	for _, when := range []string{"before", "after"} {
		t.Run(when, func(t *testing.T) {
			h.Reset(desktop.OtherTV...)
			h.Set(func(st *desktop.State) {
				usersOn(st)
				st.RunFails = true
			})
			h.Hold("systemctl --user start "+users, when, 20)
			if r := h.Interrupt(syscall.SIGKILL, "tv-screen", "on"); r.Code != 137 {
				t.Errorf("exit %d", r.Code)
			}
			files(t, h, map[string]string{"user-sunshine": users + "\n"})
			h.Screen("off").Want(0, off, "")
			h.Untouched(usersOn)
			noFiles(t, h)
		})
	}
}

func TestPartway_TheUsersOwnWontStartAgain(t *testing.T) {
	h := newHome(t)
	h.Set(func(st *desktop.State) {
		usersOn(st)
		st.RunFails, st.StartFails = true, []string{users}
	})
	wont := "tv-screen: couldn't start " + users + " again\n"
	h.Screen("on").Want(1, "", noSunshine+undoing(monitors, sound, ours)+wont)
	h.Untouched(withUnits(map[string]bool{users: false}))
	files(t, h, map[string]string{"user-sunshine": users + "\n"})
	h.Screen("off").Want(0, off, wont)
	h.Set(func(st *desktop.State) { st.StartFails = []string{} })
	h.Screen("off").Want(0, off, "") // the first that can does it
	h.Untouched(usersOn)
	noFiles(t, h)
}

func TestPartway_SunshineEndsAsItStarts(t *testing.T) {
	h := newHome(t)
	for _, dies := range []string{"gone", "restarting"} {
		t.Run(dies, func(t *testing.T) {
			h.Reset(desktop.OtherTV...)
			h.Set(func(st *desktop.State) {
				usersOn(st)
				st.Dies = []string{dies}
			})
			h.Screen("on").Want(1, "", died+undoing(monitors, sound, ours))
			h.Untouched(usersOn)
			noFiles(t, h)
			// Over a stream: that one is back, or, when it ends too, all is off
			h.Screen("on").Want(0, extended, "")
			conf, notes := h.State().Run.Text, h.Files()
			h.Set(func(st *desktop.State) { st.Dies = []string{dies} })
			h.Screen("mirror").Want(1, "", died+undoing(earlier, sound))
			if got := h.State().Run.Text; got != conf {
				t.Errorf("Sunshine runs with %q, not %q", got, conf)
			}
			files(t, h, notes)
			if !h.SunshineRuns() {
				t.Error("Sunshine doesn't run")
			}
			h.Set(func(st *desktop.State) { st.Dies = []string{dies, dies} })
			h.Screen("mirror").Want(1, "", died+undoing(earlier, sound)+gone)
			h.Untouched(usersOn)
			noFiles(t, h)
		})
	}
}

func TestPartway_SunshineTakesLongToStop(t *testing.T) {
	h := newHome(t)
	h.Screen("on").Want(0, extended, "")
	h.Hold(stop, "before", 7)
	h.Screen("off").Want(0, off, "")
	h.Untouched(nil)
}

func TestPartway_WhatItWritesIsTheUsersAlone(t *testing.T) {
	// The user's own settings of Sunshine are in its conf, from which an earlier Beam's had
	// looser modes
	h := newHome(t)
	conf := h.Sun + "/tv-screen.conf"
	h.File("config/sunshine/tv-screen.conf", "", 0o644)
	h.Set(usersOn)
	h.Screen("on").Want(0, extended, "")
	notes, err := os.ReadDir(h.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	paths := []string{conf}
	for _, n := range notes {
		names = append(names, n.Name())
		paths = append(paths, h.Runtime+"/"+n.Name())
	}
	if strings.Join(names, " ") != "audio layout output prev-sink stream-output sunshine.conf.running user-sunshine" {
		t.Errorf("the notes: %q", names)
	}
	for _, p := range paths {
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", p, fi, err)
		}
	}
}

func TestPartway_TheUsersOwnLogIsLeftAlone(t *testing.T) {
	h := newHome(t)
	h.File("config/sunshine/sunshine.log", "Info: CLIENT CONNECTED\n", 0o600)
	h.Set(usersOn)
	h.Screen("off").Want(0, off, "") // nothing of beam's is on
	h.Screen("on").Want(0, extended, "")
	status(t, h, "screen:  extra screen TV, waiting for Moonlight, audio: tv", streamOn)
	h.Connect(true)
	h.Screen("off").Want(0, off, "")
	h.Screen("on").Want(0, extended, "") // and the last stream's says nothing of this one
	status(t, h, "screen:  extra screen TV, waiting for Moonlight, audio: tv", streamOn)
	h.Screen("off").Want(0, off, "")
	if b, _ := os.ReadFile(h.Sun + "/sunshine.log"); string(b) != "Info: CLIENT CONNECTED\n" {
		t.Errorf("the user's log: %q", b)
	}
}

func TestPartway_AMonitorCalledTVThatsTheUsers(t *testing.T) {
	// Made by hand (hyprctl output create headless TV), or by a beam whose note was lost
	h := newHome(t)
	mons := func() []*desktop.Monitor {
		m := desktop.NewState().Monitors
		tv := *m[0]
		tv.Name, tv.Focused = "TV", false
		return append(m, &tv)
	}
	h.Set(func(st *desktop.State) { st.Monitors = mons() })
	there := "tv-screen: there's a monitor called TV already that rimokon screen has no note of making; if you don't need it, " +
		"remove it and try again: hyprctl output remove TV\n"
	status(t, h, "screen:  off", offStatus)
	h.Screen("on").Want(1, "", there+undoing())
	h.Screen("toggle").Want(1, "", there+undoing())
	h.Screen("headless").Want(1, "", there+undoingAs("couldn't add the virtual screen"))
	h.Screen("mirror").Want(0, mirrored, "") // this needs none
	h.Screen("off").Want(0, off, "")
	h.Untouched(func(st *desktop.State) { st.Monitors = mons() })
	h.Set(func(st *desktop.State) { st.Monitors = mons()[:1] }) // as it says
	h.Screen("on").Want(0, extended, "")
}

func TestPartway_ToggleKeepsTheChoiceOfSound(t *testing.T) {
	h := newHome(t)
	h.Screen("audio", "local").Want(0, "audio routed to local speakers\n", "")
	h.Screen("toggle").Want(0, local(extended), "")
	if got := h.Conf()["stream_audio"]; got != "disabled" {
		t.Errorf("stream_audio = %s", got)
	}
}

func TestPartway_StoppedBeforeTheMonitorsNameIsKnown(t *testing.T) {
	// Hyprland named it itself: it's the one that wasn't there before
	h := newHome(t)
	h.Set(func(st *desktop.State) { st.Create = "HEADLESS-2" })
	h.Hold("hyprctl output create", "after", 20)
	h.Interrupt(syscall.SIGTERM, "tv-screen", "on")
	h.Untouched(nil)
}

func TestPartway_OffFinishesWhateverTheSignal(t *testing.T) {
	// And says what there's still to put back then
	h := newHome(t)
	rest := []string{sound, monitors, ours}
	for _, c := range []struct {
		call string
		left []string
	}{{stop, rest}, {"pactl set-default-sink " + speakers, rest}, {"pactl unload-module", rest}, {remove, rest[1:]},
		{"systemctl --user start " + users, rest[2:]}} {
		said := undoingAs("turning the wireless screen off first", c.left...)
		for _, when := range []string{"before", "after"} {
			t.Run(c.call+" "+when, func(t *testing.T) {
				h.Reset(desktop.OtherTV...)
				h.Set(usersOn)
				h.Screen("on").Want(0, extended, "")
				h.Connect(true)
				h.Hold(c.call, when, 20)
				h.Interrupt(syscall.SIGTERM, "tv-screen", "off").Want(143, off, said)
				h.Untouched(usersOn)
				noFiles(t, h)
			})
		}
	}
}

func TestPartway_OffKilledAndRunAgain(t *testing.T) {
	h := newHome(t)
	for _, call := range []string{stop, "pactl set-default-sink " + speakers, "pactl unload-module", remove, "systemctl --user start " + users} {
		for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
			t.Run(call+" "+sig.String(), func(t *testing.T) {
				h.Reset(desktop.OtherTV...)
				h.Set(usersOn)
				h.Screen("on").Want(0, extended, "")
				h.Connect(true)
				h.Hold(call, "after", 20)
				if r := h.Interrupt(sig, "tv-screen", "off"); r.Code != 128+int(sig) {
					t.Errorf("exit %d", r.Code)
				}
				h.Screen("off").Want(0, off, "")
				h.Untouched(usersOn)
				noFiles(t, h)
			})
		}
	}
}

func TestPartway_SunshineDiedByItself(t *testing.T) {
	h := newHome(t)
	h.Screen("on").Want(0, extended, "")
	h.Connect(true)
	h.Set(func(st *desktop.State) { st.Units = map[string]bool{} })
	status(t, h, "screen:  virtual monitor TV only (not streaming)", headOnly)
	h.Screen("off").Want(0, off, "")
	h.Untouched(nil)
}
