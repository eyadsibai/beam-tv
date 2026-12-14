//go:build linux || darwin

// Package cec is beam's contract on a TV over HDMI-CEC: what every command prints, its exit
// code, and what cec-client was run with and sent.
//
// The only cec-client on a test's PATH is the stand-in (internal/sim/cecclient), so no test
// can open an adapter.
//
// This file is what the tests share. The commands that do one thing are in commands_test.go;
// the ones that keep going (the remote, the pipe, a Ctrl-C) in live_test.go; what beam does
// around them (speakers, scenes, beam adapters, beam setup) in around_test.go.
package cec

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/sim/cecclient"
)

func TestMain(m *testing.M) {
	contract.Main(m, contract.Programs{"cec-client": cecclient.Main})
}

const (
	// How long the driver waits (BEAM_TEST_CEC_WAIT, in seconds). Beam's own waits, all under 30
	// s, as a slow computer may need them; only a cec-client that's stopped gets longer than
	// Beam's 5 s to end. For the tests that see a wait out, 2 s
	patient   = "BEAM_TEST_CEC_WAIT=30"
	impatient = "BEAM_TEST_CEC_WAIT=2"

	on       = "tv:      TV (HDMI-CEC, auto)\npower:   on\n"
	noAnswer = "cectv: the TV didn't answer over HDMI-CEC. Is it plugged into this computer, with CEC " +
		"(Anynet+, SimpLink, Bravia Sync, ...) on in its settings?\n"
	noLevel = "cectv: this TV doesn't report its volume over HDMI-CEC (only an audio system does); " +
		"use vol up and vol down\n"
	cantOpen = ". Is it plugged in, and can you use it? (your user needs to be in the group that owns /dev/cec* or " +
		"the USB adapter, often video, uucp or dialout); is another program (Kodi, say) using it? See: beam adapters\n"
	noAdapter = "cectv: no HDMI-CEC adapter found" + cantOpen
	busy      = "cectv: the adapter is busy (another Beam command is using it); try again\n"
	turnedOn  = "asked the TV to turn on\n"
	turnedOff = "asked the TV to go to standby\n"
	usb       = "/dev/ttyACM0     Pulse-Eight USB-CEC Adapter\n"
	usbJSON   = `[{"com_port": "/dev/ttyACM0", "vendor_id": "2548", "product_id": "1002", ` +
		`"firmware_version": "12", "type": "Pulse-Eight USB-CEC Adapter"}]` + "\n"
	noneFound = "no HDMI-CEC adapter found (beam adapters lists /dev/cec* and USB-CEC adapters)\n"

	// What the stand-in is told to be (see internal/sim/cecclient)
	audio20      = "CEC_STUB_AUDIO=14"      // an audio system at 20
	audio20Muted = "CEC_STUB_AUDIO=94"      // ...muted
	oldLibcec    = "CEC_STUB_VERSION=6.0.2" // before 7.1.1: no `gas`, so no level even with an audio system
	noAdapters   = "CEC_STUB_ADAPTERS="
)

var (
	held   = []string{"-d", "1", "-t", "p", "-o", "Beam"}       // a held cec-client: a playback device called Beam
	single = []string{"-s", "-d", "1", "-t", "p", "-o", "Beam"} // one command, then it exits
)

// home is a home whose TV is the stand-in's.
type home struct {
	*contract.Home
	t    *testing.T
	bash bool // a test of the bash beam, whatever BEAM_IMPL says
}

// newTV is a home whose only TV is HDMI-CEC, on this adapter ("auto", and any options).
func newTV(t *testing.T, adapter string) *home {
	t.Helper()
	t.Parallel()
	h := &home{Home: contract.New(t), t: t}
	h.Install("cec-client")
	h.Config("BEAM_TV=desk", `BEAM_TV_desk="cec `+adapter+`"`)
	h.Home = h.With("CEC_STUB_LOG="+h.Path("cec.log"), patient)
	t.Cleanup(func() {
		// beam waits for the cec-client it stops, so none is there once beam has ended: not one
		// that's about to go either, which the harness's own check would give a moment
		for _, e := range h.log() {
			if e.PID != 0 && isStandIn(e.PID) {
				t.Errorf("a cec-client (pid %d) was left running", e.PID)
			}
		}
		if slices.Contains(h.sent(), "q") {
			t.Error("sent cec-client `q`, which may put the bus in standby")
		}
	})
	return h
}

// isStandIn is whether pid is a cec-client of the stand-in's that still runs: its number may
// be another's by now, and a zombie's command line is empty. (Linux: macOS has no HDMI-CEC.)
func isStandIn(pid int) bool {
	line, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	name, _, _ := strings.Cut(string(line), "\x00")
	return filepath.Base(name) == "cec-client"
}

func (h *home) log() []cecclient.Entry {
	h.t.Helper()
	entries, err := cecclient.ReadLog(h.Path("cec.log"))
	if err != nil {
		h.t.Fatal(err)
	}
	return entries
}

// sent is every line cec-client was sent.
func (h *home) sent() (lines []string) {
	h.t.Helper()
	for _, e := range h.log() {
		if e.In != nil {
			lines = append(lines, *e.In)
		}
	}
	return lines
}

// runs is the arguments of each cec-client run.
func (h *home) runs() (argvs [][]string) {
	h.t.Helper()
	for _, e := range h.log() {
		if e.PID != 0 {
			argvs = append(argvs, e.Argv)
		}
	}
	return argvs
}

// stopped is how many times a cec-client was stopped as Ctrl-C stops it.
func (h *home) stopped() (n int) {
	h.t.Helper()
	for _, e := range h.log() {
		if e.Signal != 0 {
			n++
		}
	}
	return n
}

// wantSent checks every line cec-client was sent.
func (h *home) wantSent(lines ...string) {
	h.t.Helper()
	if got := h.sent(); !slices.Equal(got, lines) {
		h.t.Errorf("cec-client was sent %q, want %q", got, lines)
	}
}

func (h *home) wantRuns(argvs ...[]string) {
	h.t.Helper()
	if got := h.runs(); !reflect.DeepEqual(got, argvs) {
		h.t.Errorf("cec-client ran with %q, want %q", got, argvs)
	}
}

// wantSession checks that cec-client ran once, held open (not -s), was sent each of these
// commands with `self` after it, and was stopped as Ctrl-C stops it.
func (h *home) wantSession(commands ...string) {
	h.t.Helper()
	h.wantRuns(held)
	h.wantSent(withSelf(commands...)...)
	h.wantStopped(1)
}

func (h *home) wantStopped(n int) {
	h.t.Helper()
	if got := h.stopped(); got != n {
		h.t.Errorf("cec-client was stopped with SIGINT %d times, want %d", got, n)
	}
}

// wantSingle checks that cec-client ran once with -s, and was sent this one line.
func (h *home) wantSingle(line string) {
	h.t.Helper()
	h.wantRuns(single)
	h.wantSent(line)
}

func (h *home) wantUntouched() {
	h.t.Helper()
	if e := h.log(); e != nil {
		h.t.Errorf("cec-client ran: %+v", e)
	}
}

// wantCoreRuns checks what beam-core was run with. In Go it's the Go beam, then whatever the
// bash beam has it do of what's handed back; otherwise only the latter.
func (h *home) wantCoreRuns(runs ...string) {
	h.t.Helper()
	if got := h.CoreRuns(); !slices.Equal(got, runs) {
		h.t.Errorf("beam-core ran as %q, want %q", got, runs)
	}
}

// forget empties cec-client's log: what comes is checked on its own.
func (h *home) forget() {
	h.t.Helper()
	must(h.t, os.RemoveAll(h.Path("cec.log")))
}

// holdAdapter takes the adapter's lock, as another Beam command does while it uses the
// adapter, until the test ends or release is called.
func (h *home) holdAdapter() (release func()) {
	h.t.Helper()
	must(h.t, os.MkdirAll(h.Path("run/cectv"), 0o700))
	f, err := os.OpenFile(h.Path("run/cectv/adapter.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	must(h.t, err)
	must(h.t, syscall.Flock(int(f.Fd()), syscall.LOCK_EX))
	h.t.Cleanup(func() { f.Close() })
	return func() { f.Close() }
}

// withoutCore takes beam-core away from beside beam, and back.
func (h *home) withoutCore() (back func()) {
	h.t.Helper()
	core, away := h.Path("install/bin/beam-core"), h.Path("install/bin/away")
	must(h.t, os.Rename(core, away))
	return func() { must(h.t, os.Rename(away, core)) }
}

func must(t *testing.T, err error) {
	if err != nil {
		t.Helper()
		t.Fatal(err)
	}
}

// name is a subtest's name for these arguments.
func name(args []string) string { return strings.Join(args, " ") }

// onAdapter is this argv with an adapter named.
func onAdapter(argv []string, adapter string) []string {
	return append(slices.Clone(argv), adapter)
}

// withSelf is each command followed by `self`, which tells the driver it's been done.
func withSelf(commands ...string) (lines []string) {
	for _, c := range commands {
		lines = append(lines, c, "self")
	}
	return lines
}

// press is what keys send: each pressed, then released.
func press(codes ...string) (lines []string) {
	for _, c := range codes {
		lines = append(lines, withSelf("tx 40:44:"+c, "tx 40:45")...)
	}
	return lines
}

// keyed is all that's sent for keys: our own address asked first, then each key.
func keyed(codes ...string) []string { return append([]string{"self"}, press(codes...)...) }
