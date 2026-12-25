package schedule

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/runtime"
)

// standInLaunchctl loads one agent and remembers it, as launchd does, and writes its calls down.
const standInLaunchctl = `#!/bin/sh
printf '%s\n' "$*" >> "$HOME/calls"
loaded=
[ -s "$HOME/loaded" ] && read -r loaded < "$HOME/loaded"
case $1 in
print)
  [ -e "$HOME/no-login" ] && { echo 'Domain does not support specified action' >&2; exit 125; }
  [ -n "$loaded" ] || { echo 'Could not find service in domain for user gui' >&2; exit 113; }
  printf '%s = {\n\tactive count = 0\n\tpath = %s\n\ttype = LaunchAgent\n}\n' "$2" "$loaded" ;;
bootstrap)
  [ -n "$loaded" ] && { echo 'Bootstrap failed: 5: Input/output error' >&2; exit 5; }
  [ -e "$HOME/refuses" ] && exit 5
  printf '%s\n' "$3" > "$HOME/loaded"
  while IFS= read -r line; do printf '%s\n' "$line"; done < "$3" > "$HOME/runs" ;;
bootout)
  [ -n "$loaded" ] || exit 3
  : > "$HOME/loaded" ;;
esac
exit 0
`

type mac struct {
	t    *testing.T
	home string
	l    Launchd
}

func newMac(t *testing.T) *mac {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	t.Setenv("BEAM_SECRET", "never-persist-me")
	bin := filepath.Join(home, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	launcher := filepath.Join(bin, `rimokon <& "co">`)
	for path, text := range map[string]string{filepath.Join(bin, "launchctl"): standInLaunchctl, launcher: ""} {
		if err := os.WriteFile(path, []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return &mac{t, home, Launchd{Dir: filepath.Join(home, "state", "rimokon", "schedule"), Launcher: launcher}}
}

func (m *mac) add() error {
	rule, _ := ParseRule("daily", "23:00", "UTC")
	_, err := (Store{Dir: m.l.Dir}).Add(m.t.Context(), rule, examplePlan(), time.Now(), func() error { return m.l.Install(m.t.Context()) })
	return err
}

func (m *mac) plist() string {
	return filepath.Join(m.home, "Library/LaunchAgents", LaunchdLabel+".plist")
}

func (m *mac) read(name string) string {
	b, _ := os.ReadFile(filepath.Join(m.home, name))
	return string(b)
}

func (m *mac) loaded() string { return strings.TrimSpace(m.read("loaded")) }

func (m *mac) onlyID() string {
	m.t.Helper()
	rows, err := (Store{Dir: m.l.Dir}).List(m.t.Context())
	if err != nil || len(rows) != 1 {
		m.t.Fatalf("%v, %v", rows, err)
	}
	return rows[0].ID
}

func TestLaunchdRunsTheWorkerEveryMinute(t *testing.T) {
	m := newMac(t)
	if err := m.add(); err != nil {
		t.Fatal(err)
	}
	text := m.read("runs")
	for _, want := range []string{
		"<string>" + LaunchdLabel + "</string>", "rimokon &lt;&amp; &#34;co&#34;&gt;</string>\n\t\t<string>--sleep-timer</string>\n\t\t<string>schedule-worker</string>",
		"<key>StartCalendarInterval</key>\n\t<dict/>", "<key>XDG_STATE_HOME</key>\n\t\t<string>" + m.home + "/state</string>",
		"<key>BEAM_NO_DISCOVERY</key>\n\t\t<string>1</string>",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
	if strings.Contains(text, "never-persist-me") || strings.Contains(text, "RunAtLoad") || strings.Contains(text, "KeepAlive") {
		t.Errorf("the agent is\n%s", text)
	}
	if m.loaded() != m.plist() {
		t.Errorf("loaded %q", m.loaded())
	}
	if st, err := os.Stat(m.plist()); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("%v, %v", st, err)
	}
	if xmllint, err := exec.LookPath("/usr/bin/plutil"); err == nil { // a Mac has the real parser
		if out, err := exec.Command(xmllint, "-lint", m.plist()).CombinedOutput(); err != nil {
			t.Errorf("%s", out)
		}
	}
	before := m.read("calls")
	if err := m.add(); err != nil {
		t.Fatal(err)
	}
	if again := strings.TrimPrefix(m.read("calls"), before); strings.Contains(again, "boot") {
		t.Errorf("a second schedule loaded it again:\n%s", again)
	}
}

func TestLaunchdLoadsAMovedLauncherAgain(t *testing.T) {
	m := newMac(t)
	if err := m.add(); err != nil {
		t.Fatal(err)
	}
	m.l.Launcher = filepath.Join(m.home, "bin", "moved")
	if err := os.WriteFile(m.l.Launcher, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := m.add(); err != nil {
		t.Fatal(err)
	}
	if m.loaded() != m.plist() || !strings.Contains(m.read("runs"), "/bin/moved</string>") {
		t.Errorf("loaded %q with\n%s", m.loaded(), m.read("runs"))
	}
}

func TestLaunchdGoesWithTheLastSchedule(t *testing.T) {
	for _, remove := range []bool{false, true} {
		m := newMac(t)
		if err := m.add(); err != nil {
			t.Fatal(err)
		}
		stop := func(bool) error { return m.l.Stop(t.Context()) }
		if err := (Store{Dir: m.l.Dir}).Change(t.Context(), m.onlyID(), remove, stop); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(m.plist()); !errors.Is(err, os.ErrNotExist) || m.loaded() != "" {
			t.Errorf("remove %t: %v, loaded %q", remove, err, m.loaded())
		}
		if err := m.add(); err != nil || m.loaded() != m.plist() {
			t.Errorf("a new schedule: %v, loaded %q", err, m.loaded())
		}
	}
}

// The worker can't unload the agent that it runs as, without being stopped itself. It takes the file away,
// so the next login doesn't load it, and a new schedule loads it afresh.
func TestLaunchdWorkerThatsIdle(t *testing.T) {
	m := newMac(t)
	if err := m.add(); err != nil {
		t.Fatal(err)
	}
	worker := m.l
	worker.Worker = true
	if err := (Store{Dir: m.l.Dir}).Change(t.Context(), m.onlyID(), false, func(bool) error { return worker.Stop(t.Context()) }); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(m.plist()); !errors.Is(err, os.ErrNotExist) || m.loaded() == "" || strings.Contains(m.read("calls"), "bootout") {
		t.Errorf("%v, loaded %q, calls\n%s", err, m.loaded(), m.read("calls"))
	}
	if err := m.add(); err != nil || m.loaded() != m.plist() || !strings.Contains(m.read("calls"), "bootout") {
		t.Errorf("a new schedule: %v, loaded %q, calls\n%s", err, m.loaded(), m.read("calls"))
	}
}

// A command that a schedule is sending isn't cut off.
func TestLaunchdDoesntStopAWorkingWorker(t *testing.T) {
	m := newMac(t)
	if err := m.add(); err != nil {
		t.Fatal(err)
	}
	done, err := runtime.LockExistingDir(m.l.Dir)
	if err != nil {
		t.Fatal(err)
	}
	stop := func(bool) error { return m.l.Stop(t.Context()) }
	if err := (Store{Dir: m.l.Dir}).Change(t.Context(), m.onlyID(), true, stop); err != nil {
		t.Error(err)
	}
	if _, err := os.Lstat(m.plist()); !errors.Is(err, os.ErrNotExist) || strings.Contains(m.read("calls"), "bootout") {
		t.Errorf("%v, calls\n%s", err, m.read("calls"))
	}
	if err := m.add(); err == nil || !strings.Contains(err.Error(), "try again in two minutes") || strings.Contains(m.read("calls"), "bootout") {
		t.Errorf("%v, calls\n%s", err, m.read("calls"))
	}
	done()
	if err := m.add(); err != nil {
		t.Error(err)
	}
}

func TestLaunchdLeavesWhatIsntItsOwn(t *testing.T) {
	m := newMac(t)
	if err := m.add(); err != nil {
		t.Fatal(err)
	}
	mine := m.read("Library/LaunchAgents/" + LaunchdLabel + ".plist")
	for name, text := range map[string]string{
		"not Rimokon's":     "<plist/>",
		"an added key":      strings.Replace(mine, "\t<key>StartCalendarInterval</key>", "\t<key>RunAtLoad</key>\n\t<true/>\n\t<key>StartCalendarInterval</key>", 1),
		"another worker":    strings.Replace(mine, "schedule-worker", "other", 1),
		"a second launcher": strings.Replace(mine, "\t\t<string>--sleep-timer</string>\n", "\t\t<string>x</string>\n\t\t<string>--sleep-timer</string>\n", 1),
		"another variable":  strings.Replace(mine, "BEAM_NO_DISCOVERY", "OTHER", 1),
	} {
		if text == mine {
			t.Fatalf("%s: nothing changed", name)
		}
		if err := os.WriteFile(m.plist(), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		before := m.read("calls")
		if err := m.add(); err == nil {
			t.Errorf("%s: replaced", name)
		}
		if err := m.l.Stop(t.Context()); err == nil {
			t.Errorf("%s: stopped", name)
		}
		if got, _ := os.ReadFile(m.plist()); string(got) != text || m.loaded() == "" || strings.Contains(strings.TrimPrefix(m.read("calls"), before), "boot") {
			t.Errorf("%s: changed", name)
		}
	}
	link := filepath.Join(m.home, "elsewhere")
	if err := errors.Join(os.Rename(m.plist(), link), os.WriteFile(link, []byte(mine), 0o600), os.Symlink(link, m.plist())); err != nil {
		t.Fatal(err)
	}
	if err := m.l.Stop(t.Context()); err == nil {
		t.Error("followed a link")
	}
}

// One Mac user has one agent: it isn't taken from another settings or state folder that has schedules.
func TestLaunchdIsBoundToItsFolders(t *testing.T) {
	m := newMac(t)
	if err := m.add(); err != nil {
		t.Fatal(err)
	}
	before := m.read("runs")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(m.home, "other-config"))
	if err := m.add(); err == nil {
		t.Error("the same schedules got other settings")
	}
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(m.home, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(m.home, "other"))
	first := m.l
	m.l.Dir = filepath.Join(m.home, "other", "rimokon", "schedule")
	if err := m.add(); !errors.Is(err, ErrForeignTimer) {
		t.Errorf("another store took the agent: %v", err)
	}
	if err := m.l.Stop(t.Context()); !errors.Is(err, ErrForeignTimer) {
		t.Errorf("another store stopped the agent: %v", err)
	}
	if m.read("runs") != before || m.loaded() == "" {
		t.Error("the agent changed")
	}
	// With none of its schedules on, it's free
	if err := (Store{Dir: first.Dir}).DisableAll(t.Context(), func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := m.add(); err != nil || !strings.Contains(m.read("runs"), m.home+"/other</string>") {
		t.Errorf("%v\n%s", err, m.read("runs"))
	}
}

func TestLaunchdThatFails(t *testing.T) {
	m := newMac(t)
	none := func(name string) {
		t.Helper()
		if rows, err := (Store{Dir: m.l.Dir}).List(t.Context()); err != nil || len(rows) != 0 {
			t.Errorf("%s: %v, %v", name, rows, err)
		}
		if _, err := os.Lstat(m.plist()); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: the next login would load it: %v", name, err)
		}
		os.Remove(filepath.Join(m.home, name))
	}
	for name, want := range map[string]string{"no-login": "logged in", "refuses": "couldn't"} {
		if err := os.WriteFile(filepath.Join(m.home, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := m.add(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", name, err)
		}
		none(name)
	}
	if calls := strings.Fields(m.read("calls")); slices.Contains(calls, "bootout") {
		t.Errorf("calls %v", calls)
	}
}
