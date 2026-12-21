//go:build linux || darwin

package status

// beam tv off --in and --cancel: the sleep timer. systemd-run and systemctl are stand-ins:
// what the timer runs is run by the test, as systemd's user manager would.

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// sleepHome is living, with the others set up, and systemd's stand-ins: systemd-run keeps
// what it was given in units/<unit>, a line each, and systemctl notes its runs.
type sleepHome struct{ *home }

func newSleep(t *testing.T) sleepHome {
	h := sleepHome{newTV(t)}
	h.config(others, "")
	h.Stub("tv-screen", "echo '{}'")
	h.mkdir("units")
	h.Stub("systemd-run", `for a; do case "$a" in --unit=*) u="${a#--unit=}" ;; esac; done
printf "%s\n" "$@" > '`+h.Path("units")+`/'"$u"`)
	h.Stub("systemctl", `echo "$*" >> '`+h.Path("systemctl-runs")+`'`)
	return h
}

// unit is the one timer systemd has: its name and what it was given.
func (h sleepHome) unit() (string, []string) {
	h.t.Helper()
	units, err := os.ReadDir(h.Path("units"))
	must(h.t, err)
	if len(units) != 1 {
		h.t.Fatalf("systemd has %d timers, want 1", len(units))
	}
	return units[0].Name(), h.lines(filepath.Join("units", units[0].Name()))
}

// fire does what systemd does when the time comes.
func (h sleepHome) fire() *contract.Result {
	return h.startFire().Wait()
}

func (h sleepHome) startFire() *contract.Process {
	h.t.Helper()
	name, args := h.unit()
	h.remove(filepath.Join("units", name))
	return h.startAsSystemd(args)
}

// startAsSystemd runs what a unit was given after its --, as systemd's user manager starts
// it: from /, with its --setenv variables, and not the home's locale and time zone. (The
// rest of the home's environment stays: what keeps a test's beam from the network and the
// desktop.) It must pass each of the home's
// folders, as the home has it: systemd's manager has none of them, and the seal won't have a
// script set them, so one the unit left out is a failure here, not left to the home's.
func (h sleepHome) startAsSystemd(args []string) *contract.Process {
	h.t.Helper()
	at := slices.Index(args, "--")
	if at < 0 {
		h.t.Fatalf("systemd-run was given no command: %q", args)
	}
	folders := map[string]string{"HOME": h.Dir, "PATH": h.Path("bin"), "XDG_CONFIG_HOME": h.Path("config"),
		"XDG_STATE_HOME": h.Path("state"), "XDG_DATA_HOME": h.Path("share"), "XDG_CACHE_HOME": h.Path("cache"),
		"XDG_RUNTIME_DIR": h.Path("run")}
	script := "cd / && unset LANG LC_ALL TZ"
	var env []string
	for _, a := range args[:at] {
		if kv, ok := strings.CutPrefix(a, "--setenv="); ok {
			env = append(env, kv)
		}
	}
	sort.Strings(env)
	passed := map[string]bool{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		if home, ok := folders[k]; ok {
			if v != home {
				h.t.Errorf("the timer has %s=%s, want the home's %s", k, v, home)
			}
			passed[k] = true
			continue
		}
		script += " && export " + k + "=" + quote(v)
	}
	for _, k := range slices.Sorted(maps.Keys(folders)) {
		if !passed[k] {
			h.t.Errorf("the timer isn't given %s: systemd's manager hasn't the home's", k)
		}
	}
	script += " && exec"
	for _, a := range args[at+1:] {
		script += " " + quote(a)
	}
	p := h.Script(script)
	p.CloseInput()
	return p
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// nothingSent is the timer going off and sending nothing to the TV, which is on; the log
// says why, with none of private (names, addresses).
func (h sleepHome) nothingSent(private ...string) {
	h.t.Helper()
	h.remove(log)
	if r := h.fire(); r.Code != 2 {
		h.t.Errorf("the timer exited %d, want 2: %q", r.Code, r.Err)
	}
	if h.off() {
		h.t.Error("the TV is off")
	}
	var said []string
	for _, l := range h.lines(log) {
		if strings.Contains(l, " sleep WARN ") {
			said = append(said, l)
		}
	}
	if len(said) != 1 {
		h.t.Fatalf("the log has %q, want one sleep WARN line", said)
	}
	if !strings.Contains(said[0], "the sleep timer turned nothing off: ") {
		h.t.Errorf("the log says %q", said[0])
	}
	for _, word := range append([]string{h.host}, private...) {
		if strings.Contains(said[0], word) {
			h.t.Errorf("the log has %q: %q", word, said[0])
		}
	}
}

// waiter is the beam that waits, without systemd, to turn the TV off: 0 once it has fired
// (on a slow machine).
func (h sleepHome) waiter() int {
	h.t.Helper()
	b, err := os.ReadFile(h.Path(sleeps, "living.json"))
	if os.IsNotExist(err) {
		return 0
	}
	must(h.t, err)
	var rec struct{ Pid int }
	must(h.t, json.Unmarshal(b, &rec))
	return rec.Pid
}

// ended is whether the process has: gone, its pid another user's now, or ended and not yet
// reaped (Linux; macOS has no /proc, and launchd reaps it at once).
func ended(pid int) bool {
	if pid == 0 {
		return true
	}
	if err := syscall.Kill(pid, 0); err == syscall.ESRCH || err == syscall.EPERM {
		return true
	}
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		_, linux := os.Stat("/proc/self")
		return linux == nil // Linux: reaped meanwhile; macOS: it runs
	}
	_, after, _ := strings.Cut(string(stat), ") ")
	return strings.HasPrefix(after, "Z")
}

// untilEnded waits for the timer's beam: it still writes in the home (the log, its lock) for
// a moment after the TV is off.
func (h sleepHome) untilEnded(pid int) {
	h.t.Helper()
	h.Within(30*time.Second, "the sleep timer's beam to end", func() bool { return ended(pid) })
}

// timer is a TV's sleep timer as beam status --json has it; nil, nil without one.
type timer struct {
	At *string  `json:"sleep_at"`
	In *float64 `json:"sleep_in"`
}

func (s timer) none() bool { return s.At == nil && s.In == nil }

func (s timer) left() float64 {
	if s.In == nil {
		return -1
	}
	return *s.In
}

func (h sleepHome) sleeping(tv string) timer {
	h.t.Helper()
	r := h.Beam("-t", "living", "status", "--json")
	var got struct {
		TVs []struct {
			ID string `json:"id"`
			timer
		} `json:"tvs"`
	}
	if err := json.Unmarshal([]byte(r.Out), &got); err != nil {
		h.t.Fatalf("beam status --json: %v: %q %q", err, r.Out, r.Err)
	}
	for _, row := range got.TVs {
		if row.ID == tv {
			return row.timer
		}
	}
	h.t.Fatalf("beam status --json has no %s", tv)
	return timer{}
}

func (h sleepHome) wantNone(tv string) {
	h.t.Helper()
	if s := h.sleeping(tv); !s.none() {
		h.t.Errorf("%s's timer is %v, %v; want none", tv, s.At, s.In)
	}
}

func (h sleepHome) wantLeft(tv string, more float64) {
	h.t.Helper()
	if left := h.sleeping(tv).left(); left <= more {
		h.t.Errorf("%s's timer has %v s left, want more than %v", tv, left, more)
	}
}

func (h sleepHome) wantStopped(unit string) {
	h.t.Helper()
	if got, want := h.read("systemctl-runs"), "--user stop "+unit+".timer\n"; got != want {
		h.t.Errorf("systemctl ran as %q, want %q", got, want)
	}
}

func (h sleepHome) wantFired(code int) {
	h.t.Helper()
	if r := h.fire(); r.Code != code {
		h.t.Errorf("the timer exited %d, want %d: %q", r.Code, code, r.Err)
	}
}

const in45 = `living turns off in 45 min, at \d\d:\d\d \(cancel: beam -t living tv off --cancel\)\n`

func TestSleep_SetShownAndCancelled(t *testing.T) {
	h := newSleep(t)
	before := time.Now()
	r := h.Beam("tv", "off", "--in", "45m")
	r.WantMatch(0, in45, "")
	s := h.sleeping("living")
	if s.At == nil || s.In == nil {
		t.Fatalf("living's timer isn't shown: %v %v", s.At, s.In)
	}
	if !regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\+00:00$`).MatchString(*s.At) {
		t.Errorf("sleep_at is %q", *s.At)
	}
	when, err := time.Parse(time.RFC3339, *s.At)
	must(t, err)
	if d := when.Sub(before) - 45*time.Minute; d < -30*time.Second || d > 30*time.Second {
		t.Errorf("sleep_at is %v, %v from 45 min on", when, d)
	}
	if *s.In <= 45*60-60 || *s.In > 45*60 {
		t.Errorf("sleep_in is %v", *s.In)
	}
	if !strings.Contains(r.Out, "at "+when.Format("15:04")+" ") {
		t.Errorf("it said %q, not at %s", r.Out, when.Format("15:04"))
	}
	h.wantNone("box")
	h.Beam("status").WantMatch(0, `(?s).*\nsleep:   off in 4[45] min.*`, "")
	if h.off() {
		t.Error("the TV is off")
	}
	// systemd wakes it by the clock (the computer may sleep meanwhile), once
	name, args := h.unit()
	if !slices.Contains(args, "--user") {
		t.Errorf("systemd-run wasn't given --user: %q", args)
	}
	if want := "--on-calendar=" + when.Format("2006-01-02 15:04:05") + " UTC"; !slices.Contains(args, want) {
		t.Errorf("systemd-run wasn't given %s: %q", want, args)
	}
	at := slices.Index(args, "--")
	if at < 0 || len(args[at+1:]) != 5 || args[at+1] != h.Path("install/bin/beam") || !slices.Equal(args[at+2:at+5], []string{"--sleep-timer", "fire", "living"}) {
		t.Errorf("systemd-run didn't target the installed Go beam for the timer: %q", args)
	}
	h.Beam("tv", "off", "--cancel").Want(0, "cancelled living's sleep timer\n", "")
	h.wantStopped(name)
	h.wantNone("living")
	h.Beam("tv", "off", "--cancel").Want(0, "living has no sleep timer\n", "")
}

func TestSleep_HowATimeIsWritten(t *testing.T) {
	h := newSleep(t)
	for _, c := range []struct{ said, means string }{{"90s", "1 min 30 s"}, {"45", "45 min"}, {"1h30m", "1 h 30 min"},
		{"40s", "40 s"}, {"2H", "2 h"}, {"24h", "24 h"}, {"11m30s", "12 min"}} {
		units, _ := os.ReadDir(h.Path("units"))
		for _, u := range units {
			h.remove(filepath.Join("units", u.Name()))
		}
		h.Beam("tv", "off", "--in="+c.said).WantMatch(0, "living turns off in "+c.means+", at (?s:.*)", "")
	}
}

func TestSleep_WhatsRefused(t *testing.T) {
	h := newSleep(t)
	const times = "isn't a time: use 90s, 45m, 1h30m or a number of minutes"
	for _, c := range []struct{ said, why string }{{"soon", "'soon' " + times}, {"", "'' " + times},
		{"1.5h", "'1.5h' " + times}, {"0", "the time must be more than zero"}, {"25h", "the longest sleep timer is 24h"}} {
		h.Beam("tv", "off", "--in", c.said).Want(2, "", "beam: "+c.why+"\n")
	}
	usage := "usage: beam tv off --in <time>   (90s, 45m, 1h30m, or a number of minutes)"
	for _, c := range []struct {
		args []string
		why  string
	}{{[]string{"--in"}, usage}, {[]string{"--in", "1h", "30m"}, usage},
		{[]string{"--in=1h", "30m"}, "usage: beam tv off --in <time>"}, {[]string{"--cancel", "now"}, "usage: beam tv off --cancel"}} {
		h.Beam(append([]string{"tv", "off"}, c.args...)...).Want(1, "", "beam: "+c.why+"\n")
	}
	h.Beam("-t", "box", "tv", "off", "--in", "1h").Want(1, "", "beam: box is set up for casting only, so beam can't turn it off\n")
	h.Beam("-t", "kitchen", "tv", "off", "--in", "1h").Want(1, "", "beam: kitchen is a Google Cast device, which beam can't turn off\n")
	if units, _ := os.ReadDir(h.Path("units")); len(units) > 0 {
		t.Errorf("systemd has timers: %v", units)
	}
	h.write("")
	h.Beam("tv", "off", "--in", "1h").Want(1, "", "beam: no TV set up yet; run: beam setup\n")
}

func TestSleep_ItTurnsOffTheTVItWasSetFor(t *testing.T) {
	h := newSleep(t)
	h.Beam("tv", "off", "--in", "1h").WantMatch(0, "living turns off(?s:.*)", "")
	h.Beam("use", "box")
	h.wantFired(0)
	h.untilOff()
	h.wantNone("living")
}

func TestSleep_ATimerReplacedOrCancelledDoesNothingWhenItFires(t *testing.T) {
	h := newSleep(t)
	h.Beam("tv", "off", "--in", "1h").WantMatch(0, "living(?s:.*)", "")
	name, old := h.unit()
	h.remove(filepath.Join("units", name))
	h.Beam("tv", "off", "--in", "2h").WantMatch(0, "living turns off in 2 h,(?s:.*)", "")
	h.wantStopped(name)
	if r := h.startAsSystemd(old).Wait(); r.Code != 0 {
		t.Errorf("the old timer exited %d: %q", r.Code, r.Err)
	}
	h.wantLeft("living", 6000) // the new one is still there
	h.Beam("tv", "off", "--cancel").Want(0, "cancelled living's sleep timer\n", "")
	h.wantFired(0)
	if h.off() {
		t.Error("the TV is off")
	}
}

func TestSleep_TurningTheTVOffYourselfCancelsIt(t *testing.T) {
	h := newSleep(t)
	h.Beam("tv", "off", "--in", "1h").WantMatch(0, "living(?s:.*)", "")
	if r := h.Beam("tv", "off"); r.Code != 0 {
		t.Errorf("beam tv off: exit %d, %q", r.Code, r.Err)
	}
	h.wantNone("living")
}

func TestSleep_OneTheTVDidntHearKeepsIt(t *testing.T) {
	h := newSleep(t)
	h.config(others+"tv.gone.kind = 'lg'\ntv.gone.host = '127.0.0.9'\n", "")
	h.Beam("-t", "gone", "tv", "off", "--in", "1h").WantMatch(0, "gone(?s:.*)", "")
	if r := h.Beam("-t", "gone", "tv", "off"); r.Code == 0 {
		t.Error("beam -t gone tv off exited 0")
	}
	h.wantLeft("gone", 3500)
}

func TestSleep_AnotherTVsOffLeavesIt(t *testing.T) {
	h := newSleep(t)
	h.config(others+"tv.gone.kind = 'lg'\ntv.gone.host = '127.0.0.9'\n", "")
	h.Beam("-t", "gone", "tv", "off", "--in", "1h").WantMatch(0, "gone(?s:.*)", "")
	if r := h.Beam("tv", "off"); r.Code != 0 {
		t.Errorf("beam tv off: exit %d, %q", r.Code, r.Err)
	}
	h.wantLeft("gone", 3500)
}

func TestSleep_ForgettingTheTVStopsIt(t *testing.T) {
	h := newSleep(t)
	h.config("tv.liv.kind = 'lg'\ntv.liv.host = '127.0.0.77'\n"+others, "")
	h.Beam("-t", "liv", "tv", "off", "--in", "30m").WantMatch(0, "liv turns off(?s:.*)", "")
	name, _ := h.unit()
	h.Beam("forget", "liv").Want(0, "forgot liv\n", "")
	h.wantStopped(name)
	if left, _ := filepath.Glob(h.Path(sleeps, "*.json")); len(left) > 0 {
		t.Errorf("its record is still there: %q", left)
	}
	// and one that systemd runs all the same does nothing: living starts the same
	h.wantFired(0)
	if h.off() {
		t.Error("the TV is off")
	}
}

func TestSleep_ATVWhoseNameStartsTheSameIsntIt(t *testing.T) {
	h := newSleep(t)
	h.config("tv.liv.kind = 'lg'\ntv.liv.host = '127.0.0.77'\n"+others, "")
	h.Beam("-t", "liv", "tv", "off", "--in", "30m").WantMatch(0, "liv turns off(?s:.*)", "")
	h.config(others, "") // taken out by hand
	h.nothingSent("living", "127.0.0.77")
}

func TestSleep_NorIsTheOnlyOneOfItsKind(t *testing.T) {
	h := newSleep(t)
	h.config("tv.lg.kind = 'lg'\ntv.lg.host = '127.0.0.77'\n"+others, "")
	h.Beam("-t", "lg", "tv", "off", "--in", "30m").WantMatch(0, "lg turns off(?s:.*)", "")
	h.config(others, "")
	h.nothingSent("127.0.0.77")
}

func TestSleep_NorIsAnotherTVWithItsName(t *testing.T) {
	h := newSleep(t)
	for _, c := range []struct{ was, fields, now string }{
		{"127.0.0.77", "", ""},
		{"127.0.0.77", "tv.living.mac = 'aa:bb:cc:dd:ee:ff'\n", "tv.living.mac = 'aa:bb:cc:dd:ee:00'\n"},
		{h.host, "tv.living.mac = 'aa:bb:cc:dd:ee:ff'\n", "tv.living.mac = 'aa:bb:cc:dd:ee:00'\n"}} {
		h.write("tv.living.kind = 'lg'\ntv.living.host = '" + c.was + "'\n" + c.fields + others)
		h.Beam("-t", "living", "tv", "off", "--in", "30m").WantMatch(0, "living turns off(?s:.*)", "")
		h.config(others, c.now)
		h.wantNone("living") // nor is it shown as this one's
		h.nothingSent("living", "127.0.0.77", "aa:bb", "aabb")
	}
}

func TestSleep_ANewAddressDoesntMakeItAnotherTV(t *testing.T) {
	h := newSleep(t)
	const mac = "tv.living.mac = 'aa:bb:cc:dd:ee:ff'\n"
	h.write("tv.living.kind = 'lg'\ntv.living.host = '127.0.0.77'\n" + mac + others)
	h.Beam("-t", "living", "tv", "off", "--in", "30m").WantMatch(0, "living turns off(?s:.*)", "")
	h.config(others, mac)
	h.wantFired(0)
	h.untilOff()
}

func TestSleep_TheCurrentTVStaysAsItWas(t *testing.T) {
	// What the TV's driver learns as it turns it off is this TV's, not the default one's
	h := newSleep(t)
	bed := "default = 'bed'\ntv.bed.kind = 'lg'\ntv.bed.host = '127.0.0.77'\ntv.bed.mac = 'aa:bb:cc:dd:ee:01'\n"
	h.write(bed + "tv.living.kind = 'lg'\ntv.living.host = '" + h.host + "'\n")
	h.Beam("-t", "living", "tv", "off", "--in", "30m").WantMatch(0, "living turns off(?s:.*)", "")
	h.wantFired(0)
	h.untilOff()
	if !strings.Contains(h.read(config), bed) {
		t.Errorf("the config is %q", h.read(config))
	}
	if h.exists(learned) && strings.Contains(h.read(learned), "BEAM_TV_bed") {
		t.Errorf("the learned file has bed: %q", h.read(learned))
	}
}

func TestSleep_SettingsThatArentPlain(t *testing.T) {
	// Nothing is scheduled while settings are invalid. A previously accepted timer can
	// retry once the settings are repaired.
	h := newSleep(t)
	path, err := filepath.EvalSymlinks(h.Path(config))
	must(t, err)
	plain := "tv.living.kind = 'lg'\ntv.living.host = '" + h.host + "'\n" + others
	shell := "WHERE=$(echo " + h.host + ")\n" + plain
	why := "beam: " + path + ":1: invalid TOML settings\n"
	h.write(shell)
	h.Beam("-t", "living", "tv", "off", "--in", "30m").Want(2, "", why)
	if units, _ := os.ReadDir(h.Path("units")); len(units) > 0 {
		t.Errorf("systemd has timers: %v", units)
	}
	h.write(plain)
	h.Beam("-t", "living", "tv", "off", "--in", "30m").WantMatch(0, "living turns off(?s:.*)", "")
	h.write(shell)
	p := h.startFire()
	h.Until("the first attempt to refuse the settings", func() bool {
		return strings.Contains(p.Err(), why) || p.Ended()
	})
	if p.Err() != why {
		t.Fatalf("want the config refusal %q; got %q", why, p.Err())
	}
	if h.off() {
		t.Fatal("the TV is off before the settings were repaired")
	}
	h.write(plain)
	if r := p.Wait(); r.Code != 0 || !strings.HasPrefix(r.Err, why) || strings.Count(r.Err, why) != 1 {
		t.Fatalf("the timer did not recover on retry: exit %d, stderr %q", r.Code, r.Err)
	}
	h.untilOff()
	if h.exists(filepath.Join(sleeps, "living.json")) {
		t.Error("the completed timer is still recorded")
	}
}

// old is living's timer as the Python sleep.py of Beam 0.8.0 left it.
func (h sleepHome) old(via string, more map[string]any) {
	h.t.Helper()
	h.mkdir(sleeps)
	rec := map[string]any{"tv": "living", "token": "abc123abc123", "at": float64(time.Now().UnixNano())/1e9 + 1800,
		"seconds": 1800, "via": via}
	for k, v := range more {
		rec[k] = v
	}
	b, err := json.Marshal(rec)
	must(h.t, err)
	h.File(filepath.Join(sleeps, "living.json"), string(b), 0o600)
}

func TestSleep_OneSetBeforeTheUpdate(t *testing.T) {
	h := newSleep(t)
	const unit = "beam-sleep-living-abc123abc123"
	h.old("systemd", map[string]any{"unit": unit})
	h.Beam("tv", "off", "--cancel").Want(0, "cancelled living's sleep timer\n", "")
	h.wantStopped(unit)
	// beam status shows it, and sets it again for this Beam: sleep.py is gone
	h.old("systemd", map[string]any{"unit": unit})
	h.wantLeft("living", 1700)
	h.wantLeft("living", 1700)
	h.wantFired(0)
	h.untilOff()
}

func TestSleep_OneSetBeforeTheUpdateThatStillWaits(t *testing.T) {
	// Without systemd the old sleep.py waits on, and runs this beam: for exactly that name
	h := newSleep(t)
	h.config("tv.bed_2.kind = 'lg'\ntv.bed_2.host = '127.0.0.77'\n"+others, "")
	firing := h.with("BEAM_SLEEP_FIRING=1")
	for _, gone := range []string{"liv", "bed", "lg"} {
		if r := firing.Beam("-t", gone, "tv", "off"); r.Code != 2 {
			t.Errorf("beam -t %s tv off, firing: exit %d, want 2: %q", gone, r.Code, r.Err)
		}
	}
	if h.off() {
		t.Error("the TV is off")
	}
	r := firing.Beam("-t", "living", "tv", "off")
	if r.Code != 0 {
		t.Errorf("beam -t living tv off, firing: exit %d: %q", r.Code, r.Err)
	}
	h.untilOff()
	// An existing installation's compatibility name can be used for the same
	// old timer invocation, even though the launcher itself is gone.
	h.sim.Set(to{"power": "on"})
	firing.Run("beam-core", "beam", "-t", "living", "tv", "off").Want(0, r.Out, r.Err)
	h.untilOff()
}

func TestSleep_WithoutSystemdItWaitsByItself(t *testing.T) {
	h := newSleep(t)
	h.Stub("systemd-run", "exit 1")
	h.Beam("tv", "off", "--in", "1h").WantMatch(0, "living turns off in 1 h,(?s:.*)", "")
	h.wantLeft("living", 3500)
	h.Beam("tv", "off", "--cancel").Want(0, "cancelled living's sleep timer\n", "")
	h.Beam("tv", "off", "--in", "2s").WantMatch(0, "living turns off in 2 s,(?s:.*)", "")
	waiter := h.waiter()
	h.Within(30*time.Second, "the TV to turn off", h.off)
	h.untilEnded(waiter)
	h.wantNone("living")
}

func TestSleep_LegacyConfigSettingDoesNotDisableTimer(t *testing.T) {
	h := newSleep(t)
	h.Stub("systemd-run", "exit 1")
	// The retired launcher switch is reserved in TOML. Reject it before
	// scheduling a timer, and preserve the old process-environment behavior.
	h.config(others+"environment.BEAM_NO_CORE = '1'\n", "")
	h.Beam("tv", "off", "--in", "2s").WantMatch(2, "", `beam: .*: invalid or unknown TOML setting 'environment.BEAM_NO_CORE'
`)
	if h.exists(filepath.Join(sleeps, "living.json")) {
		t.Fatal("the invalid config scheduled a timer")
	}
	if h.off() {
		t.Fatal("the invalid config turned the TV off")
	}

	h.config(others, "")
	h.with("BEAM_NO_CORE=1").Beam("tv", "off", "--in", "2s").WantMatch(0, "living turns off in 2 s,(?s:.*)", "")
	waiter := h.waiter()
	h.Within(30*time.Second, "the TV to turn off", h.off)
	h.untilEnded(waiter)
	h.wantNone("living")
}

func TestSleepInAScene_ASceneSetsAndStopsIt(t *testing.T) {
	// The sleep timer in a scene, whose lines beam runs
	h := newTV(t)
	h.Stub("systemd-run", "exit 0")
	h.Stub("systemctl", "exit 0")
	h.scene("later", "tv off --in 1h\n")
	h.scene("bedtime", "off\n")
	h.scene("awake", "tv off --cancel\n")
	rec := filepath.Join(sleeps, "living.json")
	for _, scene := range []string{"awake", "bedtime"} {
		h.Beam("later").WantMatch(0, "(?s).*living turns off in 1 h, at .*", "")
		if !h.exists(rec) {
			t.Fatal("no timer")
		}
		if r := h.Beam(scene); r.Code != 0 {
			t.Errorf("beam %s: exit %d, %q", scene, r.Code, r.Err)
		}
		if h.exists(rec) {
			t.Errorf("beam %s left the timer", scene)
		}
	}
	if !h.off() {
		t.Error("the TV is on")
	}
}
