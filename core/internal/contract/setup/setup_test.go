//go:build linux || darwin

// Package setup is beam's contract on `beam setup`, `beam firewall` and `beam wait-tv`. Part
// A1 of Go core phase 8 (#103), for part A4.
//
// setup runs on a lab's network (contract.Lab, Linux only), as beam discover does in
// ../discover, with the simulated TVs there that have to be paired: the LG, Samsung and
// Android TV simulators, run in the lab as its devices (sim, below). What it asks is
// answered on a terminal (Network.OnATerminal); without one it takes the answer that asks
// least of people, and never waits. The menu and the bar run it in a terminal, and people run
// it from scripts with an address.
//
// Under BEAM_IMPL=go beam-core does all of it, and the bash beam must not run (its runs are
// noted, as its first line after its hand-over to beam-core writes them down); under
// BEAM_IMPL=python the bash beam does, with beam-core searching and pairing for it. No
// command here runs a device's tool (adb, for the one test that sets it up, is a stand-in).
//
// OnThisComputer and WaitTV need no lab: the LG simulator is on a loopback address, which
// setup asks even with BEAM_NO_DISCOVERY=1, so they run on macOS too.
//
// Pairing a Samsung or an Android TV is beam-core's (../samsung and ../androidtv, and the
// emulator tests), and HDMI-CEC's offer is in ../cec.
//
// It was tests/contract/test_beam_setup.py.
package setup

import (
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/sim/atvremote"
	"github.com/eyadsibai/beam-tv/core/internal/sim/lg"
	"github.com/eyadsibai/beam-tv/core/internal/sim/samsung"
)

func TestMain(m *testing.M) {
	contract.Main(m, contract.Programs{"sim": sim, "adb": adb})
}

const (
	config      = "config/beam/config"
	learned     = "state/beam/learned"
	logFile     = "state/beam/beam.log"
	keys        = "config/beam/keys"
	sudoRuns    = "sudo-runs"
	search      = "searching the network for TVs and speakers...\n"
	renderer    = "urn:schemas-upnp-org:device:MediaRenderer:1"
	samsungST   = "urn:samsung.com:device:RemoteControlReceiver:1"
	heosST      = "urn:schemas-denon-com:device:ACT-Denon:1"
	uid         = "0123456789abcdef0123456789abcdef"
	castID      = "ffffffff-ffff-ffff-ffff-ffffffffffff"
	lgIP        = "192.0.2.10"
	lgName      = "LG webOS TV OLED55C1PVA"
	braviaRow   = "  1) Bravia — 192.0.2.9  (casting only)"
	firewallAsk = "your firewall (ufw) would block casting; allow the TV to reach this machine? (asks for sudo) [Y/n] "
	// handOverEnd is the bash beam's first line after its hand-over to beam-core: what runs
	// from there is bash's
	handOverEnd = "# ---------- the log: ~/.local/state/beam/beam.log (beam logs) ----------\n"
)

// deviceTools are what a TV or a speaker is reached with: setup runs none (the harness's own
// tripwires have the old TV tools). There's no cec-client at all: no HDMI-CEC here.
var deviceTools = []string{"cast", "dlna", "tv-screen", "sonos", "uv", "adb", "avahi-resolve"}

// sim is a simulated TV, as a lab's device: sim lg|samsung|androidtv <address> [deny]. It
// says "ready" once it listens, and stays until it's stopped.
func sim(args []string) int {
	pairing := "accept"
	if len(args) > 2 {
		pairing = args[2]
	}
	var err error
	switch args[0] {
	case "lg":
		// Join: it hears SSDP on its network, as a TV does (and a simulator may be on the lab's)
		_, err = lg.Start(lg.Options{Host: args[1], Join: args[1], Pairing: pairing})
	case "samsung":
		_, err = samsung.Start(samsung.Options{Host: args[1], Join: args[1], Pairing: pairing})
	case "androidtv":
		_, err = atvremote.Start(atvremote.Options{Host: args[1], APIPort: 6466, PairPort: 6467, CtlPort: 6470})
	default:
		err = fmt.Errorf("no such TV: %s", args[0])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "sim:", err)
		return 1
	}
	fmt.Println("ready")
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, os.Interrupt)
	<-stop
	return 0
}

// tv is a simulated TV of this kind on the lab's network, at ip.
func tv(kind, ip string, pairing ...string) contract.Device {
	return contract.Device{IP: ip, Run: append([]string{"sim", kind, ip}, pairing...), Ready: "ready"}
}

// home is a scratch home with beam installed, a lab of its own, and stand-ins for sudo, ufw,
// systemctl and omarchy as a test makes them (never this computer's).
type home struct {
	*contract.Home
	t     *testing.T
	lab   *contract.Network
	heard map[string]contract.Heard // what the devices heard in the last setup
	// etc stands for /etc/ufw: out of the home, as the real one is. Its rules say 0.0.0.0/0,
	// which the seal refuses in the home, but beam only reads them, through sudo's stand-in.
	etc string
}

// newHome is a home with nothing set up, in a lab of its own.
func newHome(t *testing.T) *home {
	t.Helper()
	t.Parallel()
	h := newHomeOnly(t)
	h.lab = contract.Lab(t)
	return h
}

// newHomeOnly is a home with no lab.
func newHomeOnly(t *testing.T) *home {
	t.Helper()
	h := &home{Home: contract.New(t).With("TZ=UTC", "LC_ALL=C.UTF-8"), t: t, etc: t.TempDir()}
	beam := h.read("install/bin/beam")
	if strings.Count(beam, handOverEnd) != 1 {
		t.Fatalf("beam has changed: no single %q line after the hand-over to beam-core", handOverEnd)
	}
	mark := `printf "%s\n" "$*" >> '` + h.Path("bash-runs") + "'\n"
	h.File("install/bin/beam", strings.Replace(beam, handOverEnd, mark+handOverEnd, 1), 0o755)
	for _, tool := range deviceTools {
		h.Stub(tool, `echo "`+tool+` $*" >>'`+h.Path("device-runs")+`'; exit 99`)
	}
	t.Cleanup(func() {
		if ran := h.lines("device-runs"); len(ran) > 0 {
			t.Errorf("setup ran a device's tool: %q", ran)
		}
		if ran := h.lines("bash-runs"); contract.InGo() && len(ran) > 0 {
			t.Errorf("the bash beam did %q (handed back, or never sent to beam-core)", ran)
		}
	})
	return h
}

// with is the home with these variables set too.
func (h *home) with(env ...string) *home {
	with := *h
	with.Home = h.With(env...)
	return &with
}

// setup is beam setup <args> in the lab, the search on. With answers (none: an empty list),
// it's on a terminal, and what's shown there is in Out.
func (h *home) setup(devices []contract.Device, answers []contract.Answer, args ...string) *contract.LabResult {
	h.t.Helper()
	on := h.With("BEAM_NO_DISCOVERY=")
	var r *contract.LabResult
	if answers == nil {
		r = h.lab.Beam(on, devices, append([]string{"setup"}, args...)...)
	} else {
		r = h.lab.OnATerminal(on, devices, answers, append([]string{"setup"}, args...)...)
	}
	h.heard = r.Heard
	return r
}

// asked is an answer: text, typed once after has shown.
func asked(after, text string) contract.Answer { return contract.Answer{After: after, Type: text} }

// none is a terminal that asks nothing.
var none = []contract.Answer{}

// ufw is ufw running with these rules, and a sudo that notes what it's asked to run.
func (h *home) ufw(rules string, ipv6 bool) {
	must(h.t, os.WriteFile(h.rules(), []byte(rules), 0o600))
	h.Stub("ufw", "exit 1") // only root runs it
	h.Stub("systemctl", `[ "$*" = "is-active -q ufw" ]`)
	six := ""
	if ipv6 {
		six = "6"
	}
	h.Stub("sudo", `echo "$*" >> '`+h.Path(sudoRuns)+"'\n"+
		`[ "$*" = "cat /etc/ufw/user`+six+`.rules" ] && cat '`+h.rules()+"'\nexit 0")
}

// rules is the file of ufw's rules that sudo's stand-in shows.
func (h *home) rules() string { return filepath.Join(h.etc, "user.rules") }

func (h *home) write(text string) {
	h.t.Helper()
	h.File(config, text, 0o600)
}

// conf is the config's text.
func (h *home) conf() string {
	h.t.Helper()
	return h.read(config)
}

// hasConfig is whether there's a config.
func (h *home) hasConfig() bool {
	_, err := os.Lstat(h.Path(config))
	return err == nil
}

func (h *home) read(name string) string {
	h.t.Helper()
	b, err := os.ReadFile(h.Path(name))
	if err != nil {
		h.t.Fatal(err)
	}
	return string(b)
}

// lines are a file's lines, none if it isn't there.
func (h *home) lines(name string) []string {
	b, _ := os.ReadFile(h.Path(name))
	if text := strings.TrimSuffix(string(b), "\n"); text != "" {
		return strings.Split(text, "\n")
	}
	return nil
}

// sudo is what sudo was asked to run, but for reading the rules.
func (h *home) sudo() []string {
	var ran []string
	for _, l := range h.lines(sudoRuns) {
		if !strings.HasPrefix(l, "cat ") {
			ran = append(ran, l)
		}
	}
	return ran
}

// keyFiles are the names in the keys folder.
func (h *home) keyFiles() []string {
	entries, _ := os.ReadDir(h.Path(keys))
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// readOnly is the config as a dotfiles manager leaves it: a link to a file nobody may write,
// in a folder nobody may write. It's that file's path.
func (h *home) readOnly(text string) string {
	h.t.Helper()
	if os.Geteuid() == 0 {
		h.t.Skip("root can write a read-only file")
	}
	store := h.Path("store")
	real := store + "/config"
	must(h.t, os.Mkdir(store, 0o755))
	must(h.t, os.WriteFile(real, []byte(text), 0o444))
	must(h.t, os.Chmod(store, 0o555))
	h.t.Cleanup(func() { os.Chmod(store, 0o755) })
	os.Remove(h.Path(config))
	must(h.t, os.Symlink(real, h.Path(config)))
	return real
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// want fails the test unless r ended so: out and err are the text, or a pattern for all of it.
func want(t *testing.T, r *contract.LabResult, code int, out, err any) {
	t.Helper()
	if r.Code != code || !matches(r.Out, out) || !matches(r.Err, err) {
		t.Errorf("exit %d, want %d\nstdout %q\nwant   %v\nstderr %q\nwant   %v", r.Code, code, r.Out, out, r.Err, err)
	}
}

func matches(got string, want any) bool {
	if re, ok := want.(*regexp.Regexp); ok {
		return re.MatchString(got)
	}
	return got == want.(string)
}

// whole is a pattern for all of a text.
func whole(pattern string) *regexp.Regexp { return regexp.MustCompile(`\A(?:` + pattern + `)\z`) }

// ended fails the test unless r ended with one of these codes (0 when none is given).
func ended(t *testing.T, r *contract.LabResult, codes ...int) {
	t.Helper()
	if len(codes) == 0 {
		codes = []int{0}
	}
	if !slices.Contains(codes, r.Code) {
		t.Fatalf("exit %d, want %v; stdout %q, stderr %q", r.Code, codes, r.Out, r.Err)
	}
}

// adb is a stand-in for Android's adb: it notes its arguments in $ADB_STUB/log, a JSON list a
// line, and answers connect (with $ADB_STUB/connect, or "connected to <serial>", which it
// lists from then on) and devices; anything else, nothing.
func adb(args []string) int {
	dir := os.Getenv("ADB_STUB")
	line, _ := json.Marshal(args)
	f, err := os.OpenFile(filepath.Join(dir, "log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		fmt.Fprintln(os.Stderr, "adb:", err)
		return 1
	}
	fmt.Fprintf(f, "%s\n", line)
	f.Close()
	read := func(name, otherwise string) string {
		if b, err := os.ReadFile(filepath.Join(dir, name)); err == nil {
			return strings.TrimSpace(string(b))
		}
		return otherwise
	}
	switch {
	case len(args) == 1 && args[0] == "devices":
		fmt.Println("List of devices attached")
		if state := read("devstate", ""); state != "" {
			fmt.Printf("%s\t%s\n", read("serial", "192.0.2.31:5555"), state)
		}
	case len(args) == 2 && args[0] == "connect":
		said := read("connect", "connected to "+args[1])
		fmt.Println(said)
		if strings.HasPrefix(said, "connected") {
			os.WriteFile(filepath.Join(dir, "devstate"), []byte("device"), 0o600)
			os.WriteFile(filepath.Join(dir, "serial"), []byte(args[1]), 0o600)
		}
	case len(args) >= 2 && args[0] == "mdns" && args[1] == "services":
		fmt.Println("List of discovered mdns services")
	}
	return 0
}

// fileMode is a file's permissions.
func fileMode(t *testing.T, path string) os.FileMode {
	t.Helper()
	f, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return f.Mode().Perm()
}

// removeFile removes a file that may not be there.
func removeFile(path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
