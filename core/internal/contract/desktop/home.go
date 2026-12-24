package desktop

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	beamconfig "github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

// The wireless screen's contract tests (contract/screen, screentv, screensetup) share this: a
// scratch home with beam and tv-screen installed in it, on a pretend desktop. It was
// tests/contract/screen_harness.py.
//
// beam-core does it (core/internal/screen). The tests run it as its users do, `beam screen ...`
// and `tv-screen ...`, and check what it prints, its exit code, the files it leaves and what
// became of the desktop. It was a bash script until 0.7, which
// tests/fixtures/screen/tv-screen-0.7.bash keeps: a screen either one started, the other must be
// able to stop.
//
// SAFETY. The computer this runs on may be someone's desktop, and beam screen changes one: it
// adds monitors, moves the sound and stops services. A home here has nothing of the real one.
// contract.New's seal holds as for every suite: one folder on the PATH, every folder in the
// home, no variable that leads to a session, checked before each run. On top of that, the
// programs that act on a desktop are this package's stand-ins (Names), installed by the
// suite's Main; the seal lets through only a Hyprland instance named sim-<n> and a
// SCREEN_DESKTOP in the home.
//
// The waits between looks are a tenth of their length (BEAM_TEST_SCREEN_PACE; for the old bash
// script, the home's `sleep`).

// OtherTV is a config with a TV beam can't wake or open Moonlight on, so tv-screen leaves it
// alone: for the desktop's half. 127.250.250.250 is this computer, and nothing answers there.
var OtherTV = []string{"default = 'desk'", "tv.desk.kind = 'samsung'", "tv.desk.host = '127.250.250.250'"}

// Host is this computer's name, as Sunshine is told it.
var Host = func() string {
	name, _ := os.Hostname()
	name, _, _ = strings.Cut(name, ".")
	return name
}()

// Home is a scratch home on a pretend desktop with one monitor, and no TV Beam can wake.
type Home struct {
	*contract.Home
	t       testing.TB
	Desk    string // $SCREEN_DESKTOP: the pretend desktop's state
	Runtime string // $XDG_RUNTIME_DIR/tv-screen: what beam screen notes while it's on
	Sun     string // ~/.config/sunshine
}

// NewHome is a home for this test. The suite's Main must have been given Programs.
func NewHome(t testing.TB) *Home {
	t.Helper()
	c := contract.New(t)
	h := &Home{Home: c, t: t, Desk: c.Path("desktop"), Runtime: c.Path("run", "tv-screen"), Sun: c.Path("config", "sunshine")}
	for _, name := range Names {
		c.Install(name)
	}
	c.Stub("hostname", `echo "`+Host+`"`)
	// A tenth of each wait (the old script's own are 0.1 to 2 seconds)
	sleep, err := exec.LookPath("sleep")
	h.must(err)
	c.Stub("sleep", `case $1 in 2) s=.2 ;; 1) s=.1 ;; 0.6) s=.06 ;; 0.5) s=.05 ;; 0.35) s=.035 ;; `+
		`0.25) s=.025 ;; 0.1) s=.01 ;; *) s=$1 ;; esac`+"\nexec '"+sleep+"' $s")
	h.Home = c.With("BEAM_TEST_SCREEN_PACE=0.1", "HYPRLAND_INSTANCE_SIGNATURE=sim-1", "SCREEN_DESKTOP="+h.Desk)
	h.Reset(OtherTV...)
	return h
}

// InstallLegacyScreen is only for the old/new desktop-state compatibility tests. The
// frozen 0.7 script keeps its original settings invocation and desktop behavior. Its
// removed Python dependency is represented by a Go stand-in for that exact fixture.
func (h *Home) InstallLegacyScreen() {
	h.t.Helper()
	old, err := os.ReadFile(contract.Repo("tests", "fixtures", "screen", "tv-screen-0.7.bash"))
	h.must(err)
	bash, err := exec.LookPath("bash")
	h.must(err)
	// The old script belongs to its own fixture directory, separate from the
	// standalone installation. Use bash's own path: Nix has no /usr/bin/env.
	h.must(os.MkdirAll(h.Path("legacy/bin"), 0o700))
	h.File("legacy/bin/tv-screen-old", strings.Replace(string(old), "#!/usr/bin/env bash", "#!"+bash, 1), 0o755)
	h.must(os.Symlink(h.Path("legacy/bin/tv-screen-old"), h.Path("bin/tv-screen-old")))
	h.Install("python3")
}

// legacyScreenSettings stands in for the old tvcommon.py's single env call. Both
// compatibility tests use OtherTV (a configured Samsung, no speaker), so the exact
// old output is fixed. This stand-in refuses to resolve any other profile or command.
func legacyScreenSettings(args []string) int {
	root := os.Getenv("HOME")
	fail := func(why string) int {
		message := "legacy tv-screen settings: " + why
		fmt.Fprintln(os.Stderr, message)
		if f, err := os.OpenFile(filepath.Join(root, "gone-runs"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600); err == nil {
			fmt.Fprintln(f, message)
			f.Close()
		}
		return 2
	}
	path := filepath.Join(root, "legacy/share/beam/tvcommon.py")
	if len(args) != 5 || args[0] != "-B" || filepath.Clean(args[1]) != path || args[2] != "env" || args[3] != "--tv" ||
		(args[4] != "" && args[4] != "desk") {
		return fail("unexpected invocation of the removed Python tool")
	}
	conf, err := beamconfig.ReadSettings(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "beam/config.toml"))
	if err != nil || conf.Len() != 2 || conf.Value("BEAM_TV") != "desk" || conf.Value("BEAM_TV_desk") != "samsung 127.250.250.250" {
		return fail("expected the OtherTV fixture config")
	}
	learned, err := os.ReadFile(filepath.Join(os.Getenv("XDG_STATE_HOME"), "beam/learned"))
	if (err != nil && !os.IsNotExist(err)) || len(bytes.TrimSpace(learned)) != 0 {
		return fail("unexpected learned settings in the OtherTV fixture")
	}
	fmt.Print("BEAM_TV=desk\nBEAM_TV_KIND=samsung\nBEAM_TV_HOST=127.250.250.250\n" +
		"BEAM_SONOS_NAME=''\nBEAM_SONOS_HOST=''\nBEAM_SPEAKER_KIND=''\nBEAM_SPEAKER_OPTS=''\nBEAM_CONFIGURED=1\n")
	return 0
}

// With is the home with these variables set too, for the runs made through it.
func (h *Home) With(env ...string) *Home {
	with := *h
	with.Home = h.Home.With(env...)
	return &with
}

// Without is the home with these variables unset, for the runs made through it.
func (h *Home) Without(names ...string) *Home {
	without := *h
	without.Home = h.Home.Without(names...)
	return &without
}

// Input is the home with this as what its runs read on stdin.
func (h *Home) Input(text string) *Home {
	with := *h
	with.Home = h.Home.Input(text)
	return &with
}

func (h *Home) must(err error) {
	if err != nil {
		h.t.Helper()
		h.t.Fatal(err)
	}
}

// Reset is the desktop as it was before any screen command, and no file of beam's; the config
// is these lines.
func (h *Home) Reset(config ...string) {
	h.t.Helper()
	for _, d := range []string{h.Desk, h.Runtime, h.Sun, h.Path("state"), h.Path("config", "hyprmoncfg")} {
		h.must(os.RemoveAll(d))
	}
	h.must(os.Mkdir(h.Desk, 0o700))
	h.must(os.Mkdir(h.Sun, 0o700))
	h.must(os.MkdirAll(h.Path("state/beam"), 0o700)) // (by its old name, as contract.New has it)
	h.ConfigTOML(strings.Join(config, "\n") + "\n")
	h.must(NewState().Save(h.Desk))
}

// ---------- the desktop ----------

// State is the pretend desktop's, now.
func (h *Home) State() *State {
	h.t.Helper()
	st, err := Load(h.Desk)
	h.must(err)
	return st
}

// Set changes the desktop's state, with no stand-in running meanwhile.
func (h *Home) Set(change func(st *State)) {
	h.t.Helper()
	h.must(Locked(h.Desk, func() error {
		st, err := Load(h.Desk)
		if err != nil {
			return err
		}
		change(st)
		return st.Save(h.Desk)
	}))
}

// Lines is a log of the desktop's: each run's command line, or each that changed something.
func (h *Home) Lines(log string) []string {
	h.t.Helper()
	b, err := os.ReadFile(filepath.Join(h.Desk, log))
	if os.IsNotExist(err) {
		return nil
	}
	h.must(err)
	var lines []string
	for _, line := range Whole(b) {
		var argv []string
		h.must(json.Unmarshal([]byte(line), &argv))
		lines = append(lines, strings.Join(argv, " "))
	}
	return lines
}

// Whole are the lines of a log a stand-in may be writing as it's read: none in a file it has
// made but not yet written to, and not a last line it hasn't finished.
func Whole(log []byte) []string {
	if i := bytes.LastIndexByte(log, '\n'); i >= 0 {
		return strings.Split(string(log[:i]), "\n")
	}
	return nil
}

// Acts is what was changed on the desktop since the last look, in order (the runs that changed
// nothing left out).
func (h *Home) Acts() []string {
	h.t.Helper()
	acts := h.Lines("acts")
	if err := os.Remove(filepath.Join(h.Desk, "acts")); err != nil && !os.IsNotExist(err) {
		h.t.Fatal(err)
	}
	return acts
}

// Monitors are Hyprland's, name: WxH.
func (h *Home) Monitors() map[string]string {
	h.t.Helper()
	m := map[string]string{}
	for _, mon := range h.State().Monitors {
		m[mon.Name] = strconv.Itoa(mon.Width) + "x" + strconv.Itoa(mon.Height)
	}
	return m
}

// SunshineRuns is whether beam screen's Sunshine is running.
func (h *Home) SunshineRuns() bool {
	h.t.Helper()
	return h.State().Units[Unit]
}

// SunshineSink is the sink Sunshine makes, and makes the default, while Moonlight streams the
// sound.
const SunshineSink = "sink-sunshine-stereo"

// Connect is Moonlight connecting to Sunshine (or leaving it): Sunshine's log says so, and with
// the sound streamed, Sunshine makes a sink of its own the default.
func (h *Home) Connect(connected bool) {
	h.t.Helper()
	h.must(Locked(h.Desk, func() error {
		st, err := Load(h.Desk)
		if err != nil || !st.Units[Unit] {
			return err
		}
		if connected && strings.Contains(st.Run.Text, "stream_audio = enabled") {
			if !slices.Contains(st.Sinks, SunshineSink) {
				st.Sinks = append(st.Sinks, SunshineSink)
				st.Modules.Set("536870914", SunshineSink)
			}
			st.DefaultSink = SunshineSink
			if err := st.Save(h.Desk); err != nil {
				return err
			}
		}
		f, err := os.OpenFile(sunshineLog(st), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		said := "DISCONNECTED"
		if connected {
			said = "CONNECTED"
		}
		_, err = f.WriteString("[2026-12-13 10:00:00.000]: Info: CLIENT " + said + "\n")
		return errors.Join(err, f.Close())
	}))
}

// sunshineLog is the log of the Sunshine that was last started: its conf says where.
func sunshineLog(st *State) string {
	if st.Run == nil {
		return "/nowhere"
	}
	if m := logPath.FindStringSubmatch(st.Run.Text); m != nil {
		return m[1]
	}
	return "/nowhere"
}

// Connected is whether Sunshine's log says Moonlight is connected.
func (h *Home) Connected() bool {
	h.t.Helper()
	b, err := os.ReadFile(sunshineLog(h.State()))
	if err != nil {
		return false
	}
	last := ""
	for _, line := range strings.Split(string(b), "\n") {
		if strings.Contains(line, "CLIENT") {
			last = line
		}
	}
	return strings.HasSuffix(last, " CONNECTED")
}

// Files are the runtime folder's: name: what's in it.
func (h *Home) Files() map[string]string {
	h.t.Helper()
	files := map[string]string{}
	entries, err := os.ReadDir(h.Runtime)
	if os.IsNotExist(err) {
		return files
	}
	h.must(err)
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(h.Runtime, e.Name()))
		h.must(err)
		files[e.Name()] = string(b)
	}
	return files
}

// Conf is the settings Sunshine was last started with, comments left out.
func (h *Home) Conf() map[string]string {
	h.t.Helper()
	conf := map[string]string{}
	st := h.State()
	if st.Run == nil {
		h.t.Fatal("Sunshine was never started")
	}
	for _, line := range strings.Split(strings.TrimSuffix(st.Run.Text, "\n"), "\n") {
		if k, v, ok := strings.Cut(line, " = "); ok && !strings.HasPrefix(line, "#") {
			conf[k] = v
		}
	}
	return conf
}

// Untouched fails the test unless the desktop is as Reset left it, but for what but changes.
func (h *Home) Untouched(but func(st *State)) {
	h.t.Helper()
	got, want := h.State(), NewState()
	if but != nil {
		but(want)
	}
	for _, part := range []struct {
		name      string
		got, want any
	}{{"monitors", got.Monitors, want.Monitors}, {"units", got.Units, want.Units}, {"sinks", got.Sinks, want.Sinks},
		{"default_sink", got.DefaultSink, want.DefaultSink}, {"streams", got.Streams, want.Streams},
		{"modules", got.Modules, want.Modules}} {
		g, _ := json.Marshal(part.got)
		w, _ := json.Marshal(part.want)
		if string(g) != string(w) {
			h.t.Errorf("the desktop's %s:\n got %s\nwant %s", part.name, g, w)
		}
	}
}

// ---------- running ----------

// Screen runs tv-screen with these arguments to its end.
func (h *Home) Screen(args ...string) *contract.Result {
	h.t.Helper()
	return h.Run("tv-screen", args...)
}

// Hold makes the next run of the desktop's that starts with call stay there, before its part
// or after it, for so long.
func (h *Home) Hold(call, when string, seconds float64) {
	h.t.Helper()
	h.hold(call, when, seconds)
}

// HoldUntilReleased holds the matching stand-in until the returned function
// is called, so another command can observe a specific intermediate state.
// Call release after the stand-in has reached the hold.
func (h *Home) HoldUntilReleased(call, when string) func() {
	h.t.Helper()
	h.hold(call, when, "release")
	return func() {
		if err := os.Remove(filepath.Join(h.Desk, "hanging")); err != nil && !os.IsNotExist(err) {
			h.must(err)
		}
	}
}

func (h *Home) hold(call, when string, until any) {
	h.t.Helper()
	os.Remove(filepath.Join(h.Desk, "hanging"))
	h.Set(func(st *State) { st.Hang = []any{call, when, until} })
}

// Interrupt starts name with these arguments (tv-screen, or beam), waits until it's where Hold
// said, and sends the signal to its process group, as a terminal's Ctrl-C does (SIGKILL: what it
// runs ends with it). What it printed, and its exit code as a shell says it: 143 after a
// SIGTERM, whether it exits so or the signal ends it.
func (h *Home) Interrupt(sig syscall.Signal, name string, args ...string) *contract.Result {
	h.t.Helper()
	p := h.Program(name, args...)
	h.Within(60*time.Second, "the desktop's part", func() bool {
		_, err := os.Stat(filepath.Join(h.Desk, "hanging"))
		return err == nil || p.Ended()
	})
	if p.Ended() {
		r := p.Wait()
		h.t.Fatalf("it ended before it got there: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
	}
	p.SignalGroup(sig)
	r := p.Wait()
	if r.Code < 0 {
		r.Code = 128 - r.Code
	}
	return r
}

// Signals are the ways a command is stopped, and the exit code a shell gives each.
var Signals = []struct {
	Signal syscall.Signal
	Code   int
}{{syscall.SIGINT, 130}, {syscall.SIGTERM, 143}, {syscall.SIGHUP, 129}}

// Waits is what a command says that waited over two seconds for another to finish.
const Waits = "tv-screen: waiting for another rimokon screen command to finish\n"

// InItsTurn is err without the line of a command that waited for another: on a busy computer a
// shorter wait becomes one, and that's right to say (once: a second one stays).
func InItsTurn(err string) string { return strings.Replace(err, Waits, "", 1) }

// Failures is what do says when it's given h with its test's failures noted, not failures
// (contract.Failures).
func (h *Home) Failures(do func(h *Home)) string {
	return contract.Failures(h.t, h.Home, func(c *contract.Home, t testing.TB) {
		noted := *h
		noted.Home, noted.t = c, t
		do(&noted)
	})
}
