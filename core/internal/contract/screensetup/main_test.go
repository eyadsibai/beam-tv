//go:build linux || darwin

// Package screensetup is beam screen setup's and beam screen pair's contract (#103, D3): each
// check in order and what it says to do, the steps it does after a yes, and pairing with
// Sunshine: the PIN and the login go to Sunshine on this computer alone, once its certificate
// has been checked, and nowhere else. It was tests/contract/test_screen_setup.py.
//
// The TV is the LG simulator with Moonlight on it (internal/sim/lg), the desktop is
// contract/desktop's pretend one, and Sunshine's web API is desktop.Sunshine, with a
// certificate made for this run. The questions are answered in a terminal beam leads
// (contract.Home.LeadTerminal), or a line each on stdin.
package screensetup

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/contract/desktop"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

func TestMain(m *testing.M) {
	programs := desktop.Programs()
	programs["systemctl"] = timerToo(programs["systemctl"])
	contract.Main(m, programs)
}

const (
	timer     = "lgtv-devmode-renew.timer"
	token     = "devModeToken123"
	extended  = "TV is an extra screen: TV (3840x2160, scale 2) beside your display, audio: tv\n"
	off       = "wireless screen off\n"
	head      = "rimokon screen setup: the TV as a wireless screen\n"
	allSet    = "all set: rimokon screen on (or the bar's screen row) streams to the TV\n"
	renewed   = "  ✓ renewal timer: " + timer + " renews Developer Mode weekly\n"
	try       = "try it: turn the screen on, then off? [Y/n] "
	press     = "press Enter to turn it off "
	pairNow   = "pair now? (Rimokon opens Moonlight on the TV and asks for the PIN it shows) [Y/n] "
	goneAfter = "so Developer Mode, and Moonlight with it, goes away after 1000 hours"
	toFix     = "1 to fix; then run rimokon screen setup again\n"
	// uuid is Sunshine's ID, in its state file
	uuid = "8D2F5E6A-1B2C-4D3E-9F00-112233445566"

	opening = "opening Moonlight on the TV (rimokon screen on)...\n"
	signIn  = "Sunshine's login (the one for https://localhost:47990; Rimokon doesn't keep it):\n"
	paired  = "paired: Sunshine knows the TV as living. On the TV, pick Desktop to start;\n" +
		"from now on, rimokon screen on opens Moonlight straight into the stream.\n"
	wrong = "Sunshine didn't take it: the PIN was wrong, or Moonlight stopped waiting. In Moonlight on the TV, pick this " +
		"computer again for a new PIN.\n"
	user, password, pin = desktop.User, desktop.Password, desktop.PIN
)

var (
	pick = "On the TV, in Moonlight, pick this computer (" + desktop.Host + "); Moonlight shows a PIN.\n"
	auth = "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+password))
)

// to is changes to a simulator.
type to = map[string]any

// gate is the suite's: no test runs a screen command once a TestSealed_ failed.
var gate desktop.Gate

// Nothing here reaches this computer's own desktop: before any other test of the suite.
func TestSealed_TheSessionAroundItIsNeverReached(t *testing.T) {
	gate.Prove(t)
	desktop.NeverReached(t)
}

// home is a home on the pretend desktop whose TV, living, is an LG TV of its own with
// Moonlight on it, paired with beam, showing Netflix, in Developer Mode with its token saved and
// the renewal timer on; and Sunshine, with a login, which knows the TV.
type home struct {
	*desktop.Home
	t      *testing.T
	sim    *contract.Sim
	sun    *desktop.Sunshine
	config []string
	token  string // the Developer Mode token's file
}

func newHome(t *testing.T) *home {
	t.Helper()
	return homeWithMoonlight(t, true)
}

func homeWithMoonlight(t *testing.T, installed bool) *home {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the wireless screen is Linux only")
	}
	t.Parallel() // after the TestSealed_, which run alone
	gate.Pass(t)
	d := desktop.NewHome(t)
	sim := contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...), Moonlight: installed})
	})
	h := &home{t: t, sim: sim, config: []string{"default = 'living'", "tv.living.kind = 'lg'", "tv.living.host = '" + sim.Host() + "'",
		"tv.box.kind = 'samsung'", "tv.box.host = '127.250.250.250'", "tv.droid.kind = 'androidtv'", "tv.droid.host = '127.250.250.250'"}}
	h.Home = d.With("LGTV_DEVMODE_URL=http://"+sim.Host()+":1817", "USER=somebody")
	h.Reset(h.config...)
	if r := h.Beam("pair"); r.Code != 0 {
		t.Fatalf("pairing: exit %d, %q, %q", r.Code, r.Out, r.Err)
	}
	sim.Set(to{"clear": true, "devmode_token": token, "app": "netflix"})
	h.timer("is-enabled", "enabled\n", "", 0)
	h.timer("is-active", "", "", 0)
	h.timer("start", "", "", 0)
	h.timer("enable", "", "", 0)
	h.token = h.Path("config", "beam", "keys", "living.lg-devmode-token")
	h.File("config/beam/keys/living.lg-devmode-token", token+"\n", 0o600)
	h.sun = desktop.NewSunshine(t, d, sim.Host())
	h.sun.Change(func(c *desktop.SunshineConf) { c.Paired = func(name string) { h.state(true, name) } })
	h.sunshine("", desktop.Certs()[0])
	h.state(true, "living")
	return h
}

// ---------- the renewal timer ----------

// timerAnswer is what the timer's part of systemctl answers to a verb.
type timerAnswer struct {
	Out, Err string
	Code     int
}

// timer is what systemctl answers to `--user <verb> ... lgtv-devmode-renew.timer`.
func (h *home) timer(verb, out, err string, code int) {
	h.t.Helper()
	b, _ := json.Marshal(timerAnswer{out, err, code})
	h.File("timer-"+verb, string(b), 0o600)
}

// timerActs are what systemctl was asked to do with the timer.
func (h *home) timerActs() []string {
	b, _ := os.ReadFile(h.Path("timer-acts"))
	if len(b) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

// timerToo is systemctl with the renewal timer's part: what the home's timer-<verb> says, and a
// note of what it was asked to do. Everything else is the pretend desktop's.
func timerToo(systemctl func(args []string) int) func(args []string) int {
	return func(args []string) int {
		line := strings.Join(args, " ")
		switch line {
		case "--user is-enabled " + timer, "--user is-active -q " + timer, "--user start " + timer,
			"--user enable --now " + timer:
		default:
			return systemctl(args)
		}
		home := os.Getenv("HOME")
		if verb := args[1]; verb == "start" || verb == "enable" {
			f, err := os.OpenFile(filepath.Join(home, "timer-acts"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
			if err == nil {
				f.WriteString(line + "\n")
				f.Close()
			}
		}
		var a timerAnswer
		b, err := os.ReadFile(filepath.Join(home, "timer-"+args[1]))
		if err == nil {
			err = json.Unmarshal(b, &a)
		}
		if err != nil {
			os.Stderr.WriteString("systemctl (the test's): " + err.Error() + "\n")
			return 99
		}
		os.Stdout.WriteString(a.Out)
		os.Stderr.WriteString(a.Err)
		return a.Code
	}
}

// ---------- Sunshine's folder ----------

// sunshine is Sunshine's folder: its conf (the stand-in's port, and these lines), its
// certificate, and a state with a login that knows the TV.
func (h *home) sunshine(conf string, cert desktop.Cert) {
	h.t.Helper()
	h.File("config/sunshine/sunshine.conf", "# port = 1\nport = "+strconv.Itoa(h.sun.Port-1)+"\n"+conf, 0o600)
	if err := os.MkdirAll(filepath.Join(h.Sun, "credentials"), 0o700); err != nil {
		h.t.Fatal(err)
	}
	h.File("config/sunshine/credentials/cacert.pem", string(cert.PEM), 0o600)
	h.state(true, "living")
}

// state is Sunshine's state file: its ID, these clients, and a login or none.
func (h *home) state(login bool, clients ...string) {
	devices := []map[string]string{}
	for _, c := range clients {
		devices = append(devices, map[string]string{"name": c, "cert": "x", "uuid": "u"})
	}
	root := map[string]any{"uniqueid": uuid, "named_devices": devices}
	if len(devices) == 0 {
		root["named_devices"] = "" // as Sunshine writes an empty list
	}
	data := map[string]any{"root": root}
	if login {
		data["username"], data["salt"], data["password"] = user, "s", "HASH"
	}
	b, _ := json.Marshal(data)
	if err := os.WriteFile(filepath.Join(h.Sun, "sunshine_state.json"), b, 0o600); err != nil {
		h.t.Error(err)
	}
}

// ---------- setup's lines ----------

// line is one of setup's checks.
type line int

const (
	linux line = iota
	hyprland
	sunshine
	login
	tv
	devmode
	moonlight
	renewal
	pairedLine
	lines
)

// everything are setup's lines with everything in place.
var everything = [lines]string{
	"  ✓ linux\n", "  ✓ hyprland\n", "  ✓ sunshine: installed\n",
	"  ✓ sunshine login: set (Rimokon asks for it when it pairs, and doesn't keep it)\n",
	"  ✓ tv: living (LG webOS)\n",
	"  ✓ developer mode on living: Developer Mode session: 512:00:00 remaining\n",
	"  ✓ moonlight on the TV: com.limelight.webos\n", renewed,
	"  ✓ paired: Sunshine knows the TV as living\n",
}

// says are setup's lines with everything in place, but for those given ("" for none).
func says(instead map[line]string) string {
	all := everything
	for l, s := range instead {
		all[l] = s
	}
	return head + strings.Join(all[:], "")
}

// ---------- running ----------

// setupSays runs beam screen setup without a terminal, and fails the test unless it exits so
// and prints exactly out: nothing asked, and nothing done.
func (h *home) setupSays(code int, out string) {
	h.t.Helper()
	h.Beam("screen", "setup").Want(code, out, "")
	h.nothingDone()
}

// nothingDone fails the test unless nothing was done to the desktop, the timer or Sunshine.
func (h *home) nothingDone() {
	h.t.Helper()
	if acts, timer, reqs := h.Acts(), h.timerActs(), h.sun.Requests(); len(acts)+len(timer)+len(reqs) > 0 {
		h.t.Errorf("done: on the desktop %q, to the timer %q, to Sunshine %v", acts, timer, reqs)
	}
}

// answer is what's typed once text has shown (since the last answer): a line, a key alone
// (Ctrl-C), or a signal to beam and what it runs.
type answer struct {
	after string
	line  string
	key   string
	sig   syscall.Signal
}

func a(after, line string) answer               { return answer{after: after, line: line} }
func key(after, k string) answer                { return answer{after: after, key: k} }
func sig(after string, s syscall.Signal) answer { return answer{after: after, sig: s} }

// typed runs beam screen <args> in a terminal it leads, with each question's answer: its exit
// code (128 and the signal for one that ended it) and what the terminal showed. It fails the
// test unless beam left the terminal as it found it (showing what's typed again, after a
// password).
func (h *home) typed(answers []answer, args ...string) (int, string) {
	h.t.Helper()
	tm := h.LeadTerminal(append([]string{"screen"}, args...)...)
	seen := 0
	for _, ans := range answers {
		asked := false
		h.Within(60*time.Second, "the question "+ans.after, func() bool {
			if i := strings.Index(tm.Screen()[seen:], ans.after); i >= 0 {
				seen, asked = seen+i+len(ans.after), true
			}
			return asked || tm.Ended()
		})
		if !asked {
			h.t.Fatalf("rimokon screen %s ended before it asked %q; the terminal shows %q", strings.Join(args, " "),
				ans.after, tm.Screen())
		}
		switch {
		case ans.sig != 0:
			tm.SignalGroup(ans.sig)
		case ans.key != "":
			tm.Type(ans.key)
		default:
			tm.Type(ans.line + "\n")
		}
	}
	r := tm.End()
	code := r.Code
	if code < 0 {
		code = 128 - code
	}
	tm.WantEnd(r.Code)
	return code, strings.ReplaceAll(tm.Screen(), "\r\n", "\n")
}

// fed runs beam screen <args> with its answers on stdin, a line each.
func (h *home) fed(lines []string, args ...string) *contract.Result {
	h.t.Helper()
	text := ""
	for _, l := range lines {
		text += l + "\n"
	}
	return h.Input(text).Beam(append([]string{"screen"}, args...)...)
}

// logLine is the start of each of beam.log's lines: its time, component, level and process id.
var logLine = regexp.MustCompile(`(?m)^\S+ \S+ [A-Z]+ \[\d+\] `)

// said is what each line of beam.log says: a secret is looked for in that, as a short one (a
// PIN) may be in a process id.
func said(log string) string { return logLine.ReplaceAllString(log, "") }
