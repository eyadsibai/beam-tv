package sleeptimer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// Nothing here reaches the real systemd, nor a real beam: PATH has only stand-ins.

func TestMain(m *testing.M) {
	// Started as beam, this program is a timer that waits, or nothing: never the tests again
	if len(os.Args) > 1 && !strings.HasPrefix(os.Args[1], "-test.") {
		if len(os.Args) == 6 && os.Args[1] == "beam" && os.Args[2] == Hidden && os.Args[3] == "wait" {
			os.Exit(Wait(context.Background(), os.Args[4], os.Args[5], os.Stderr))
		}
		os.Exit(97)
	}
	os.Setenv("BEAM_NO_DISCOVERY", "1")
	os.Exit(m.Run())
}

// lgTV is the TV the timers here are for.
var lgTV = TV{Kind: "lg", Host: "192.0.2.20", MAC: "aabbccddeeff"}

func named(string) *TV { is := lgTV; return &is }

// home is a runtime folder and a PATH of the test's own.
type home struct {
	t    *testing.T
	root string
	beam string // a stand-in, which notes what it's run with
}

func setUp(t *testing.T, systemd bool) *home {
	t.Helper()
	root := t.TempDir()
	h := &home{t: t, root: root, beam: filepath.Join(root, "bin", "beam")}
	for _, d := range []string{"bin", "run", "state", "config"} {
		if err := os.Mkdir(filepath.Join(root, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", filepath.Join(root, "bin"))
	t.Setenv("HOME", root)
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(root, "run"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(root, "state"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/nonexistent")
	h.stub("beam", `echo "$*" >> "$HOME/beam-runs"`)
	h.stub("systemctl", `echo "$*" >> "$HOME/systemctl-runs"`)
	if systemd {
		h.stub("systemd-run", `for a; do echo "$a"; done >> "$HOME/systemd-runs"; echo >> "$HOME/systemd-runs"`)
	} else {
		h.stub("systemd-run", "exit 1")
	}
	exe, err := os.Executable() // TestMain is the process that waits
	if err != nil {
		t.Fatal(err)
	}
	Self = []string{exe, "beam"}
	old := between
	between = 10 * time.Millisecond
	t.Cleanup(func() {
		between = old
		defer func() { Self = nil }()
		for _, tv := range []string{"living", "bedroom"} { // no process left waiting
			Cancel(context.Background(), tv)
		}
	})
	return h
}

func (h *home) stub(name, script string) {
	h.t.Helper()
	if err := os.WriteFile(filepath.Join(h.root, "bin", name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		h.t.Fatal(err)
	}
}

func (h *home) runs(of string) []string {
	data, _ := os.ReadFile(filepath.Join(h.root, of+"-runs"))
	return strings.FieldsFunc(string(data), func(r rune) bool { return r == '\n' })
}

func (h *home) dir() string { return filepath.Join(h.root, "run", "beam-sleep") }

func (h *home) record(tv string) *record { return read(h.dir(), tv) }

func (h *home) set(tv string, secs int) *record {
	h.t.Helper()
	if _, err := Set(context.Background(), tv, lgTV, secs, h.beam); err != nil {
		h.t.Fatal(err)
	}
	return h.record(tv)
}

func (h *home) fire(tv, token string) int {
	return Fire(context.Background(), tv, token, &bytes.Buffer{})
}

// clockAt sets the clock this much later (the computer slept, or it was set).
func clockAt(t *testing.T, later time.Duration) {
	now = func() time.Time { return time.Now().Add(later) }
	t.Cleanup(func() { now = time.Now })
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("never: ", what)
		}
	}
}

func TestParse(t *testing.T) {
	for text, want := range map[string]int{"90s": 90, "45m": 2700, "1h30m": 5400, "1h": 3600, "45": 2700, "2h5m10s": 7510,
		"1M": 60, " 30m ": 1800, "24h": 86400, "٤٥": 2700, "١h": 3600, "0h5m": 300, "007": 420} {
		if got, err := Parse(text); got != want || err != nil {
			t.Error(text, got, err)
		}
	}
	for text, why := range map[string]string{"": "isn't a time", "m": "isn't a time", "-5": "isn't a time", "1.5h": "isn't a time",
		"30m1h": "isn't a time", "45 m": "isn't a time", "1d": "isn't a time", "45m;rm": "isn't a time", "45m\n45m": "isn't a time",
		"0": "more than zero", "0m": "more than zero", "0h0m0s": "more than zero", "25h": "is 24h", "1441": "is 24h", "24h1s": "is 24h",
		"99999999999999999999999": "is 24h", strings.Repeat("9", 400) + "h": "is 24h"} {
		if got, err := Parse(text); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%.40s: %d %v", text, got, err)
		}
	}
}

func TestHuman(t *testing.T) {
	for secs, want := range map[int]string{-3: "0 s", 40: "40 s", 60: "1 min", 90: "1 min 30 s", 599: "9 min 59 s", 600: "10 min",
		690: "12 min", 2700: "45 min", 3570: "1 h", 3600: "1 h", 5400: "1 h 30 min", 86400: "24 h"} {
		if got := Human(secs); got != want {
			t.Error(secs, got)
		}
	}
}

func TestWithSystemd(t *testing.T) {
	h := setUp(t, true)
	t.Setenv("BEAM_PYTHON", "/opt/python3")
	os.Unsetenv("UV_PYTHON")
	r := h.set("living", 2700)
	want := []string{"--user", "--quiet", "--collect", "--unit=" + r.Unit, "--description=rimokon: turn living off",
		"--on-calendar=" + time.UnixMicro(int64(r.At*1e6)).UTC().Format("2006-01-02 15:04:05") + " UTC",
		"--timer-property=AccuracySec=1s", "--timer-property=RemainAfterElapse=no"}
	got := h.runs("systemd")
	if len(got) < len(want) || fmt.Sprint(got[:len(want)]) != fmt.Sprint(want) {
		t.Errorf("%q", got)
	}
	all := strings.Join(got, "\n") + "\n"
	for _, kv := range []string{"PATH=" + os.Getenv("PATH"), "HOME=" + h.root, "XDG_RUNTIME_DIR=" + h.root + "/run", "BEAM_PYTHON=/opt/python3"} {
		if !strings.Contains(all, "\n--setenv="+kv+"\n") {
			t.Error("not passed on:", kv)
		}
	}
	if strings.Contains(all, "UV_PYTHON=") {
		t.Error("passed on, though it isn't set")
	}
	if end := fmt.Sprintf("\n--\n%s\n--sleep-timer\nfire\nliving\n%s\n", h.beam, r.Token); !strings.HasSuffix(all, end) {
		t.Errorf("%q", got)
	}
	if st, err := os.Stat(recordFile(h.dir(), "living")); err != nil || st.Mode().Perm() != 0o600 {
		t.Error(st, err)
	}
	// The TV it was set for, and once
	if code := h.fire("living", r.Token); code != 0 || fmt.Sprint(h.runs("beam")) != "[--sleep-timer off living "+r.Token+"]" || h.record("living") != nil {
		t.Error(code, h.runs("beam"), h.record("living"))
	}
	if h.fire("living", r.Token); len(h.runs("beam")) != 1 {
		t.Error("it went off twice")
	}
}

func TestOnlyTheCurrentTimersToken(t *testing.T) {
	h := setUp(t, true)
	first := h.set("living", 2700)
	second := h.set("living", 5400)
	other := h.set("bedroom", 60)
	if got := h.runs("systemctl"); fmt.Sprint(got) != fmt.Sprintf("[--user stop %s.timer]", first.Unit) {
		t.Error(got)
	}
	for _, token := range []string{first.Token, other.Token, "", "0", "../living", strings.ToUpper(second.Token) + "x"} {
		if code := h.fire("living", token); code != 0 {
			t.Error(token, code)
		}
	}
	for _, tv := range []string{"", "nosuch", "../beam-sleep/living", "Living"} {
		h.fire(tv, second.Token)
	}
	if got := h.runs("beam"); len(got) != 0 || h.record("living") == nil || !same(held{h.dir()}, second) {
		t.Error(got, h.record("living"))
	}
	if was, err := Cancel(context.Background(), "living"); !was || err != nil {
		t.Error(was, err)
	}
	if h.fire("living", second.Token); len(h.runs("beam")) != 0 || h.record("bedroom") == nil {
		t.Error("a cancelled timer went off", h.runs("beam"))
	}
	if was, err := Cancel(context.Background(), "living"); was || err != nil {
		t.Error(was, err)
	}
}

func TestTriesAgain(t *testing.T) {
	count := `echo x >> "$HOME/beam-runs"; n=0; while read -r _; do n=$((n+1)); done < "$HOME/beam-runs"; `
	for _, c := range []struct {
		script    string
		code, ran int
	}{{`[ $n -ge 2 ]`, 0, 2}, {"exit 1", 1, 3}, {"exit 5", 5, 3}, {"exit 2", 2, 1}, {"exit 78", config.LegacyConfigExit, 1}} { // permanent settings failures stop retries
		h := setUp(t, true)
		h.stub("beam", count+c.script)
		r := h.set("living", 60)
		if code := h.fire("living", r.Token); code != c.code || len(h.runs("beam")) != c.ran || h.record("living") != nil {
			t.Error(c.script, code, h.runs("beam"), h.record("living"))
		}
	}
}

// What happens between two tries decides: a new timer, or a cancel.
func TestWhileItTries(t *testing.T) {
	for _, c := range []struct {
		name   string
		code   int
		do     func(h *home)
		remain bool
	}{
		{"cancelled", 1, func(h *home) {
			if was, err := Cancel(context.Background(), "living"); !was || err != nil {
				t.Error(was, err)
			}
		}, false},
		{"another", 1, func(h *home) { h.set("living", 600) }, true},
		{"another, and this one worked", 0, func(h *home) { h.set("living", 600) }, true},
	} {
		h := setUp(t, true)
		h.stub("beam", fmt.Sprintf(`echo x >> "$HOME/beam-runs"; while [ ! -e "$HOME/go" ]; do read -r _ < /dev/null; done; exit %d`, c.code))
		r := h.set("living", 60)
		done := make(chan int)
		go func() { done <- h.fire("living", r.Token) }()
		until(t, "a first try", func() bool { return len(h.runs("beam")) == 1 })
		if got := List(context.Background(), h.beam, named); len(got) != 0 {
			t.Error(c.name, "shown as if it still waited:", got)
		}
		c.do(h)
		os.WriteFile(filepath.Join(h.root, "go"), nil, 0o600)
		if code := <-done; code != c.code || len(h.runs("beam")) != 1 || (h.record("living") != nil) != c.remain {
			t.Error(c.name, code, h.runs("beam"), h.record("living"))
		}
		if got := h.runs("systemctl"); len(got) != 0 {
			t.Error(c.name, "stopped one that had gone off:", got)
		}
	}
}

// A cancel at the very moment the timer goes off: it's gone after, and went off if the cancel
// found none.
func TestCancelAsItGoesOff(t *testing.T) {
	h := setUp(t, true)
	for i := range 30 {
		os.Remove(filepath.Join(h.root, "beam-runs"))
		r := h.set("living", 60)
		var there bool
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); h.fire("living", r.Token) }()
		go func() { defer wg.Done(); there, _ = Cancel(context.Background(), "living") }()
		wg.Wait()
		if ran := len(h.runs("beam")); ran > 1 || !there && ran == 0 || h.record("living") != nil {
			t.Fatal(i, "there was one to cancel:", there, "and it went off", ran, "times")
		}
	}
}

func TestTheLauncherIsGone(t *testing.T) {
	h := setUp(t, true)
	r := h.set("living", 60)
	os.Remove(h.beam)
	var says bytes.Buffer
	if code := Fire(context.Background(), "living", r.Token, &says); code != 1 || strings.Count(says.String(), h.beam) != 3 {
		t.Error(code, says.String())
	}
	log, _ := os.ReadFile(filepath.Join(h.root, "state", "rimokon", "beam.log"))
	if want := "] couldn't run rimokon to turn the TV off: no such file or directory\n"; !strings.Contains(string(log), " sleep ERROR [") ||
		!strings.Contains(string(log), want) {
		t.Errorf("%q", log)
	}
}

func TestList(t *testing.T) {
	h := setUp(t, true)
	if got := List(context.Background(), h.beam, named); got != nil {
		t.Error(got)
	}
	if _, err := os.Stat(h.dir()); !errors.Is(err, os.ErrNotExist) {
		t.Error("looking made a folder:", err)
	}
	h.set("living", 2700)
	h.set("bedroom", 3600)
	os.WriteFile(filepath.Join(h.dir(), "Not-A-TV.json"), []byte("{}"), 0o600)
	os.WriteFile(filepath.Join(h.dir(), "broken.json"), []byte("{"), 0o600)
	got := List(context.Background(), h.beam, named)
	if len(got) != 2 || got[0].TV != "bedroom" || got[1].TV != "living" || got[1].In < 2690 || got[1].In > 2700 {
		t.Error(got)
	}
	if when, err := time.Parse(time.RFC3339, got[1].At); err != nil || time.Until(when) > 2700*time.Second || time.Until(when) < 2680*time.Second {
		t.Error(got[1].At, err)
	}
	// Past its time it's left a while to go off, and then systemd is asked
	clockAt(t, 2700*time.Second+time.Minute)
	if got := List(context.Background(), h.beam, named); len(got) != 2 || got[1].In != 0 {
		t.Error(got)
	}
	clockAt(t, 2700*time.Second+3*time.Minute)
	if got := List(context.Background(), h.beam, named); len(got) != 2 {
		t.Error("systemd still has it:", got)
	}
	h.stub("systemctl", "exit 3")
	if got := List(context.Background(), h.beam, named); len(got) != 1 || h.record("living") != nil {
		t.Error(got, h.record("living"))
	}
}

// One whose program died while it turned the TV off doesn't stay for good.
func TestOneThatNeverFinished(t *testing.T) {
	h := setUp(t, true)
	r := h.set("living", 60)
	r.Fired = clock()
	if err := (held{h.dir()}).write(r); err != nil {
		t.Fatal(err)
	}
	if List(context.Background(), h.beam, named); h.record("living") == nil {
		t.Error("cleared while it may be turning the TV off")
	}
	clockAt(t, 20*time.Minute)
	if List(context.Background(), h.beam, named); h.record("living") != nil {
		t.Error("still there")
	}
}

// old writes a timer as the Python sleep.py left it.
func (h *home) old(tv string, secs float64, more map[string]any) *record {
	h.t.Helper()
	r := map[string]any{"tv": tv, "token": "abc123abc123", "at": clock() + secs, "seconds": int(secs)}
	for k, v := range more {
		r[k] = v
	}
	data, _ := json.Marshal(r)
	os.MkdirAll(h.dir(), 0o700)
	if err := os.WriteFile(recordFile(h.dir(), tv), data, 0o600); err != nil {
		h.t.Fatal(err)
	}
	return h.record(tv)
}

func TestOneSetBeforeTheUpgrade(t *testing.T) {
	h := setUp(t, true)
	unit := map[string]any{"via": "systemd", "unit": "beam-sleep-living-abc123abc123"}
	r := h.old("living", 1800, unit)
	// Two at once, or ten: one timer, for the same time
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got := List(context.Background(), h.beam, named); len(got) != 1 || got[0].In < 1780 {
				t.Error(got)
			}
		}()
	}
	wg.Wait()
	is := h.record("living")
	if is == nil || is.At != r.At || is.Seconds != 1800 || is.Beam != h.beam || is.Is == nil || *is.Is != lgTV || is.Token == r.Token || is.Via != "systemd" {
		t.Fatal(is)
	}
	if n := strings.Count(strings.Join(h.runs("systemd"), "\n"), "--on-calendar="); n != 1 {
		t.Error(n, "timers")
	}
	if got := h.runs("systemctl"); fmt.Sprint(got) != "[--user stop beam-sleep-living-abc123abc123.timer]" {
		t.Error(got)
	}
	if h.fire("living", r.Token); len(h.runs("beam")) != 0 {
		t.Error("the old one went off")
	}
	if h.fire("living", is.Token); len(h.runs("beam")) != 1 {
		t.Error("the new one didn't")
	}

	// Without a beam to run it's left as it is, and an old one can be cancelled
	r = h.old("living", 1800, unit)
	if got := List(context.Background(), "", named); len(got) != 1 || !same(held{h.dir()}, r) {
		t.Error(got, h.record("living"))
	}
	if was, _ := Cancel(context.Background(), "living"); !was {
		t.Error(was)
	}

	// No TV has exactly that name now: it isn't set again
	if List(context.Background(), h.beam, func(string) *TV { return nil }); h.record("living") != nil && !same(held{h.dir()}, r) {
		t.Error(h.record("living"))
	}

	// Its time came before anybody looked: nothing goes off late, and then it's gone
	h.stub("systemctl", "exit 3")
	r = h.old("living", -30, unit)
	if List(context.Background(), h.beam, named); !same(held{h.dir()}, r) {
		t.Error(h.record("living"))
	}
	h.old("living", -300, unit)
	if got := List(context.Background(), h.beam, named); len(got) != 0 || h.record("living") != nil {
		t.Error(got, h.record("living"))
	}

	// One that can't be set again stays as it was
	h.stub("systemd-run", "exit 1")
	Self = []string{filepath.Join(h.root, "gone")}
	r = h.old("living", 1800, unit)
	if got := List(context.Background(), h.beam, named); len(got) != 1 || !same(held{h.dir()}, r) {
		t.Error(got, h.record("living"))
	}
}

func running(pid int) bool {
	if syscall.Kill(pid, 0) != nil {
		return false
	}
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)) // a zombie has ended
	return err != nil || !strings.Contains(string(stat), ") Z ")
}

// reap waits for the processes this test started, as init does for beam's.
func reap() {
	for {
		if pid, err := syscall.Wait4(-1, nil, syscall.WNOHANG, nil); pid <= 0 || err != nil {
			return
		}
	}
}

func TestWithoutSystemd(t *testing.T) {
	h := setUp(t, false)
	r := h.set("living", 3600)
	if r.Via != "process" || r.Unit != "" || !running(r.PID) || !alive(h.dir(), r) {
		t.Fatal(r)
	}
	if sid, _ := syscall.Getpgid(r.PID); sid != r.PID {
		t.Error("it would end with the terminal:", sid)
	}
	if got := List(context.Background(), h.beam, named); len(got) != 1 || got[0].In < 3590 {
		t.Error(got)
	}
	second := h.set("living", 7200)
	until(t, "the first process to end", func() bool { reap(); return !running(r.PID) })
	if was, _ := Cancel(context.Background(), "living"); !was {
		t.Error(was)
	}
	until(t, "the second process to end", func() bool { reap(); return !running(second.PID) })
	if left, _ := os.ReadDir(h.dir()); len(left) != 1 || left[0].Name() != ".lock" {
		t.Error("left:", left)
	}

	// It goes off by itself
	r = h.set("living", 1)
	until(t, "the TV to be turned off", func() bool { return len(h.runs("beam")) == 1 })
	until(t, "the process to end", func() bool { reap(); return !running(r.PID) })
	if got := h.runs("beam"); got[0] != "--sleep-timer off living "+r.Token || h.record("living") != nil {
		t.Error(got, h.record("living"))
	}

	// One that died is gone, and another program with its pid isn't taken for it
	r = h.set("living", 3600)
	syscall.Kill(r.PID, syscall.SIGKILL)
	until(t, "the process to die", func() bool { reap(); return !running(r.PID) })
	r.PID = os.Getpid()
	(held{h.dir()}).write(r)
	(held{h.dir()}).stop(r)
	if got := List(context.Background(), h.beam, named); len(got) != 0 || h.record("living") != nil {
		t.Error(got)
	}
}

// Its time came while the computer slept, or the clock was set: it goes by the clock.
func TestTheClock(t *testing.T) {
	h := setUp(t, true)
	r := h.set("living", 3600)
	clockAt(t, 2*time.Hour)
	start := time.Now()
	if code := Wait(context.Background(), "living", r.Token, &bytes.Buffer{}); code != 0 || len(h.runs("beam")) != 1 || time.Since(start) > 20*time.Second {
		t.Error(code, h.runs("beam"), time.Since(start))
	}
	// Set forward while it waits: at its next look, 30 s later at most; here it's set at once
	now = time.Now
	r = h.set("living", 1)
	var mu sync.Mutex
	later := -time.Hour // and set back, it waits for the time it was given
	now = func() time.Time { mu.Lock(); defer mu.Unlock(); return time.Now().Add(later) }
	if got := List(context.Background(), h.beam, named); len(got) != 1 || got[0].In < 3590 {
		t.Error(got)
	}
}

func TestWaitOnlyForItsOwn(t *testing.T) {
	h := setUp(t, true)
	r := h.set("living", 600) // it doesn't wait for another's time either
	if code := Wait(context.Background(), "living", "abc", &bytes.Buffer{}); code != 0 || len(h.runs("beam")) != 0 || h.record("living") == nil {
		t.Error(code, h.runs("beam"), r)
	}
}

func TestWhatSetRefuses(t *testing.T) {
	h := setUp(t, true)
	for _, c := range [][2]string{{"../x", h.beam}, {"", h.beam}, {"living", "beam"}, {"living", ""}} {
		if _, err := Set(context.Background(), c[0], lgTV, 60, c[1]); err == nil {
			t.Error(c)
		}
	}
	if len(h.runs("systemd")) != 0 {
		t.Error("a timer was set")
	}
}

// With no room for its record a timer would do nothing: none is left waiting.
func TestNoRecordNoTimer(t *testing.T) {
	h := setUp(t, true)
	if err := os.MkdirAll(recordFile(h.dir(), "living"), 0o700); err != nil { // in the record's place
		t.Fatal(err)
	}
	if _, err := Set(context.Background(), "living", lgTV, 60, h.beam); err == nil {
		t.Error("no error")
	}
	if got := h.runs("systemctl"); len(got) != 1 || !strings.HasPrefix(got[0], "--user stop beam-sleep-living-") {
		t.Error(got)
	}
}

func tvOf(line string) TV { return TVOf(config.ParseTV(line)) }

func TestSameTV(t *testing.T) {
	const mac, other = " mac=AA:BB:CC:DD:EE:FF", " mac=aa:bb:cc:dd:ee:00"
	for _, c := range []struct {
		was, now string
		same     bool
	}{
		{"lg 192.0.2.20", "lg 192.0.2.20", true},
		{"lg 192.0.2.20", "webos 192.0.2.20 sonos=arc", true},
		{"lg 192.0.2.20", "lg 192.0.2.21", false},
		{"lg 192.0.2.20", "samsung 192.0.2.20", false},
		{"lg 192.0.2.20" + mac, "samsung 192.0.2.20" + mac, false},
		// Its MAC address says which it is, whatever its address
		{"lg 192.0.2.20" + mac, "lg 192.0.2.99 mac=aa-bb-cc-dd-ee-ff", true},
		{"lg 192.0.2.20" + mac, "lg 192.0.2.20" + other, false},
		// Known for one only (learned since, say): the address does
		{"lg 192.0.2.20", "lg 192.0.2.20" + mac, true},
		{"lg 192.0.2.20", "lg 192.0.2.99" + mac, false},
		{"lg 192.0.2.20" + mac, "lg 192.0.2.99", false},
		{"lg 192.0.2.20 mac=?", "lg 192.0.2.20 mac=??", true}, // not MAC addresses
		// Names, and addresses written another way
		{"lg Living.local.", "lg living.local", true},
		{"lg living.local", "lg bedroom.local", false},
		{"lg living.local", "lg 192.0.2.20", false},
		{"lg living.local" + mac, "lg 192.0.2.20" + mac, true},
		{"lg FE80::1", "lg fe80:0::1", true},
		{"lg", "lg", true},
		{"", "lg", true}, // as every command takes it
		// HDMI-CEC: the adapter, and which device on it
		{"cec auto", "cec", true},
		{"cec /dev/ttyACM0", "cec /dev/ttyACM1", false},
		{"cec /dev/ttyACM0", "cec /dev/ttyacm0", false},
		{"cec auto addr=0", "cec auto addr=4", false},
	} {
		if got := tvOf(c.was).Same(tvOf(c.now)); got != c.same {
			t.Errorf("%q then %q: %v", c.was, c.now, got)
		}
	}
}

// What off goes by: the TV the timer was set for, while the timer is the current one.
func TestCurrent(t *testing.T) {
	h := setUp(t, true)
	r := h.set("living", 60)
	if is, ok := Current("living", r.Token); !ok || is != lgTV {
		t.Error(is, ok)
	}
	for _, c := range [][2]string{{"living", "abc"}, {"living", ""}, {"liv", r.Token}, {"../living", r.Token}} {
		if is, ok := Current(c[0], c[1]); ok {
			t.Error(c, is)
		}
	}
	Cancel(context.Background(), "living")
	if _, ok := Current("living", r.Token); ok {
		t.Error("cancelled")
	}
	old := h.old("living", 60, map[string]any{"via": "systemd", "unit": "beam-sleep-living-abc123abc123"})
	if _, ok := Current("living", old.Token); ok {
		t.Error("one of sleep.py's, which knew no more than the name")
	}
}

// What the timer's beam gets of this one's environment isn't what the TVs were then.
func TestTheWaitingProcesssEnvironment(t *testing.T) {
	h := setUp(t, false)
	h.stub("beam", `echo "$BEAM_TV$BEAM_TV_HOST$BEAM_TV_living$BEAM_CORE_API_SEEN$BEAM_NO_CORE|$KEPT" >> "$HOME/beam-runs"`)
	for _, k := range []string{"BEAM_TV", "BEAM_TV_HOST", "BEAM_TV_living", "BEAM_CORE_API_SEEN", "BEAM_NO_CORE"} {
		t.Setenv(k, "old")
	}
	t.Setenv("KEPT", "kept")
	h.set("living", 1)
	until(t, "the timer to go off", func() bool { return len(h.runs("beam")) == 1 })
	if got := h.runs("beam")[0]; got != "|kept" {
		t.Error(got)
	}
	until(t, "the process to end", func() bool { reap(); return h.record("living") == nil })
}

// The process that waits has no file of its caller's open: a lock or a pipe would be held until
// the timer ends.
func TestTheWaitingProcessHoldsNoFileOfItsCaller(t *testing.T) {
	h := setUp(t, false)
	lock := filepath.Join(h.root, "lock")
	fd, err := syscall.Open(lock, syscall.O_RDWR|syscall.O_CREAT, 0o600) // (without O_CLOEXEC, as one from a shell)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(fd, syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	r := h.set("living", 3600)
	syscall.Close(fd)
	again, err := os.Open(lock)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if err := syscall.Flock(int(again.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Error("still held:", err)
	}
	if !alive(h.dir(), r) {
		t.Error("its own lock isn't")
	}
	Cancel(context.Background(), "living")
	until(t, "the process to end", func() bool { reap(); return !running(r.PID) })
}

// No test can start a timer by chance (Self is beam's main's to set), and nothing a timer
// runs can start another.
func TestWhoMayStartOne(t *testing.T) {
	for _, systemd := range []bool{true, false} {
		h := setUp(t, systemd)
		r := h.set("living", 3600)
		self := Self
		refused := func(why string) {
			t.Helper()
			before := len(h.runs("systemd"))
			if _, err := Set(context.Background(), "living", lgTV, 60, h.beam); err == nil {
				t.Error("set:", why)
			}
			if !same(held{h.dir()}, r) {
				t.Error("the one it had is gone:", why)
			}
			h.old("bedroom", 1800, map[string]any{"via": "systemd", "unit": "beam-sleep-bedroom-abc123abc123"})
			if List(context.Background(), h.beam, named); h.record("bedroom").Beam != "" {
				t.Error("sleep.py's was set again:", why)
			}
			if len(h.runs("systemd")) != before {
				t.Error("systemd was asked:", why)
			}
		}
		Self = nil
		refused("not rimokon")
		Self = self
		t.Setenv(inTimer, "1")
		refused("in a timer")
		os.Unsetenv(inTimer)
		Cancel(context.Background(), "living")
	}
	// and what each of them runs is told so
	h := setUp(t, false)
	h.stub("beam", `echo "in=$BEAM_IN_SLEEP_TIMER" >> "$HOME/beam-runs"`)
	h.fire("living", h.set("living", 3600).Token)
	h.set("living", 1)
	until(t, "the timer to go off", func() bool { return len(h.runs("beam")) == 2 })
	if got := fmt.Sprint(h.runs("beam")); got != "[in=1 in=1]" {
		t.Error(got)
	}
	until(t, "the process to end", func() bool { reap(); return h.record("living") == nil })
}

// Captured cancellation is an identity- and token-specific operation. A user
// can set a new timer while the scheduled device action is still in progress.
func TestCapturedCancellationKeepsReplacement(t *testing.T) {
	h := setUp(t, true)
	h.set("living", 300)
	c, err := CaptureCancellation("living", lgTV)
	if err != nil {
		t.Fatal(err)
	}
	replacement := h.set("living", 600)
	if err := c.Cancel(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, ok := Current("living", replacement.Token); !ok {
		t.Fatal("captured cancellation removed a replacement timer")
	}
}

func TestCapturedCancellationChecksIdentityAgain(t *testing.T) {
	h := setUp(t, true)
	r := h.set("living", 300)
	c, err := CaptureCancellation("living", lgTV)
	if err != nil {
		t.Fatal(err)
	}
	other := TV{Kind: "lg", Host: "192.0.2.21"}
	r.Is = &other
	if err := (held{dir: h.dir()}).write(r); err != nil {
		t.Fatal(err)
	}
	if err := c.Cancel(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, ok := Current("living", r.Token); !ok {
		t.Fatal("captured cancellation removed a changed identity")
	}
}

func TestCapturedCancellationCanRevokeLegacyIdentityWithoutProfile(t *testing.T) {
	h := setUp(t, true)
	r := h.set("living", 300)
	r.Profile = ""
	if err := (held{dir: h.dir()}).write(r); err != nil {
		t.Fatal(err)
	}
	c, err := CaptureCancellation("living", lgTV)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Cancel(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, ok := Current("living", r.Token); ok {
		t.Fatal("legacy timer with matching physical identity stayed armed")
	}
}

// A process that the manager cannot stop is harmless once its record is
// revoked. A failure to unlink that record, on the other hand, is an error.
func TestCapturedCancellationRevokesAuthorityEvenWhenStopFails(t *testing.T) {
	h := setUp(t, true)
	r := h.set("living", 300)
	c, err := CaptureCancellation("living", lgTV)
	if err != nil {
		t.Fatal(err)
	}
	h.stub("systemctl", "exit 1")
	if err := c.Cancel(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, ok := Current("living", r.Token); ok {
		t.Fatal("failed systemctl left the timer's authority intact")
	}
	if code := h.fire("living", r.Token); code != 0 || len(h.runs("beam")) != 0 {
		t.Fatal("revoked timer could still turn off the TV")
	}
}

func TestRevokeReportsUnlinkFailure(t *testing.T) {
	h := setUp(t, true)
	r := h.set("living", 300)
	path := recordFile(h.dir(), r.TV)
	if err := os.Rename(path, path+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "child"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	before := len(h.runs("systemctl"))
	if err := (held{dir: h.dir()}).revoke(r); err == nil {
		t.Fatal("unlink failure was reported as a successful revocation")
	}
	if len(h.runs("systemctl")) != before {
		t.Fatal("stop attempted before revoking the authoritative record")
	}
}

func TestCancelReportsUnreadableRecord(t *testing.T) {
	h := setUp(t, true)
	r := h.set("living", 300)
	path := recordFile(h.dir(), r.TV)
	if err := os.Rename(path, path+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := Cancel(t.Context(), r.TV); err == nil {
		t.Fatal("manual cancellation hid an unreadable timer record")
	}
}

func TestCapturedCancellationSurvivesSettingsMove(t *testing.T) {
	h := setUp(t, true)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(h.root, "cache"))
	for _, sub := range []string{"config", "state"} {
		if err := os.Mkdir(filepath.Join(h.root, sub, "beam"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	r := h.set("living", 300)
	if left, err := config.MoveFolders(&bytes.Buffer{}); err != nil || len(left) != 0 {
		t.Fatal(left, err)
	}
	alias := filepath.Join(h.root, "alias")
	if err := os.Symlink(filepath.Join(h.root, "config"), alias); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", alias)
	c, err := CaptureCancellation("living", lgTV)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Cancel(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, ok := Current("living", r.Token); ok {
		t.Fatal("same timer was left armed after settings move")
	}
}
