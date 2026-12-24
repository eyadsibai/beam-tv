package cec

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/runtime"
)

// TestMain gives every test here a scratch home and runtime folder, none of the user's TV
// settings, and a PATH whose only program is a fake cec-client: this test binary, run
// again with RIMOKON_CEC_FAKE=1. No test can open an adapter (/dev/cec*, a USB one).
func TestMain(m *testing.M) {
	if os.Getenv("RIMOKON_CEC_FAKE") == "1" {
		os.Exit(fakeClient(os.Args[1:]))
	}
	home, err := scratchHome()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	bin := filepath.Join(home, "bin")
	run := filepath.Join(home, "run")
	os.MkdirAll(bin, 0o700)
	os.MkdirAll(run, 0o700)
	self, err := os.Executable()
	if err == nil {
		err = os.Symlink(self, filepath.Join(bin, "cec-client"))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	for k, v := range map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "config"),
		"XDG_STATE_HOME": filepath.Join(home, "state"), "XDG_DATA_HOME": filepath.Join(home, "share"),
		"XDG_CACHE_HOME": filepath.Join(home, "cache"), "XDG_RUNTIME_DIR": run, "PATH": bin,
		"BEAM_TV": "", "CECTV_ADAPTER": "", "BEAM_NO_DISCOVERY": "1", "BEAM_TEST_KEY_WAIT": "3600", "BEAM_TEST_CEC_WAIT": "1",
		"RIMOKON_CEC_FAKE": "1"} { // set for the fake cec-client this binary runs as: TestMain began without it
		os.Setenv(k, v)
	}
	if p, err := exec.LookPath("cec-client"); err != nil || !strings.HasPrefix(p, home) {
		fmt.Fprintf(os.Stderr, "cec-client is %q (%v), not the fake: refusing to run\n", p, err)
		os.Exit(1)
	}
	// The verified fake makes the Linux adapter behavior safe to exercise on
	// any host. TestOffLinux separately checks the actual platform refusal.
	goos = "linux"
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

// scratchHome is this run's folder, <tmp>/beam-cec-tests-<uid>/run-<pid>-<random>. The
// parent is made as runtime_dir makes its folder: one another user made first (or can
// write to) is refused, so no one else's cec-client can be planted in it. The runs before
// this one that were killed (and so never removed theirs) are removed first: those whose
// process is gone.
func scratchHome() (string, error) {
	parent, err := runtime.PrivateDir(filepath.Join(os.TempDir(), fmt.Sprintf("beam-cec-tests-%d", os.Getuid())))
	if err != nil {
		return "", err
	}
	entries, _ := os.ReadDir(parent)
	for _, e := range entries {
		f := strings.Split(e.Name(), "-")
		if len(f) != 3 || f[0] != "run" {
			continue
		}
		if pid, err := strconv.Atoi(f[1]); err == nil && syscall.Kill(pid, 0) == syscall.ESRCH {
			os.RemoveAll(filepath.Join(parent, e.Name()))
		}
	}
	return os.MkdirTemp(parent, fmt.Sprintf("run-%d-", os.Getpid()))
}

// The fake cec-client prints what libcec's does, as internal/sim/cecclient, in brief,
// and notes its arguments, each line it's sent and a SIGINT in $FAKE_LOG, as JSON lines.
// The TV: FAKE_POWER (on), FAKE_AUDIO (hex; 7f: no audio system), FAKE_STEP (2),
// FAKE_OPEN=fail (=stderr: the same failure on stderr), FAKE_HANG=open or a command, FAKE_DEAF=1
// (a SIGINT does nothing), FAKE_STOP_LINES (lines printed during SIGINT before exit). With -l,
// it prints FAKE_LIST (FAKE_HANG=list: nothing, for good).
func fakeClient(argv []string) int {
	logf := func(v map[string]any) {
		if p := os.Getenv("FAKE_LOG"); p != "" {
			f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
			if err == nil {
				b, _ := json.Marshal(v)
				f.Write(append(b, '\n'))
				f.Close()
			}
		}
	}
	if os.Getenv("FAKE_DEAF") != "" {
		signal.Ignore(syscall.SIGINT)
	}
	logf(map[string]any{"argv": argv})
	if len(argv) == 1 && argv[0] == "-l" { // the adapters: FAKE_LIST, as is
		if os.Getenv("FAKE_HANG") == "list" {
			for {
				time.Sleep(time.Second)
			}
		}
		fmt.Print(os.Getenv("FAKE_LIST"))
		return 0
	}
	single := len(argv) > 0 && argv[0] == "-s"
	say := func(s string) { fmt.Println(s) }
	hang := func() {
		for {
			time.Sleep(time.Second)
		}
	}
	if !single {
		say("log level set to 1")
	}
	say("opening a connection to the CEC adapter...")
	if os.Getenv("FAKE_OPEN") == "fail" {
		say("unable to open the device on port /dev/ttyACM0")
		return 1
	}
	if os.Getenv("FAKE_OPEN") == "stderr" {
		fmt.Fprintln(os.Stderr, "unable to open the device on port /dev/ttyACM0")
		return 1
	}
	if os.Getenv("FAKE_HANG") == "open" {
		hang()
	}
	sig := make(chan os.Signal, 1)
	if os.Getenv("FAKE_DEAF") == "" {
		signal.Notify(sig, syscall.SIGINT)
	}
	go func() {
		<-sig
		logf(map[string]any{"signal": 2})
		if lines, _ := strconv.Atoi(os.Getenv("FAKE_STOP_LINES")); lines > 0 {
			for range lines {
				say(strings.Repeat("x", 1024))
			}
			logf(map[string]any{"stop_output_complete": true})
		}
		os.Exit(0)
	}()
	if !single {
		say("waiting for input")
	}
	power := or(os.Getenv("FAKE_POWER"), "on")
	a, _ := strconv.ParseUint(or(os.Getenv("FAKE_AUDIO"), "7f"), 16, 8)
	step, _ := strconv.Atoi(or(os.Getenv("FAKE_STEP"), "2"))
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		line := sc.Text()
		logf(map[string]any{"in": line})
		cmd, _, _ := strings.Cut(line, " ")
		if cmd == os.Getenv("FAKE_HANG") {
			hang()
		}
		switch cmd {
		case "pow":
			say("power status: " + power)
		case "name":
			say("OSD name of device 0 is 'Bravia'")
		case "gas":
			say(fmt.Sprintf("Audio Status: %02x", a))
		case "volup", "voldown":
			if a != 0x7f {
				v := int(a & 0x7f)
				if cmd == "volup" {
					v = min(100, v+step)
				} else {
					v = max(0, v-step)
				}
				a = a&0x80 | uint64(v)
			}
			say(fmt.Sprintf("volume %s: %2X", strings.TrimPrefix(cmd, "vol"), a))
		case "mute":
			if a != 0x7f {
				a ^= 0x80
			}
			say(fmt.Sprintf("mute: %2X", a))
		case "self":
			say("Addresses controlled by libCEC: 4")
		}
		if single {
			return 0
		}
	}
	hang()
	return 0
}

// fakeLog is what the fake was run with and sent since the test began.
type fakeLog struct{ path string }

func newFakeLog(t *testing.T, env ...string) fakeLog {
	t.Helper()
	l := fakeLog{filepath.Join(t.TempDir(), "fake.log")}
	t.Setenv("FAKE_LOG", l.path)
	for _, k := range []string{"FAKE_POWER", "FAKE_AUDIO", "FAKE_STEP", "FAKE_OPEN", "FAKE_HANG", "FAKE_LIST", "FAKE_DEAF", "FAKE_STOP_LINES"} {
		t.Setenv(k, "")
	}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		t.Setenv(k, v)
	}
	return l
}

func (l fakeLog) entries(t *testing.T) []map[string]any {
	t.Helper()
	b, err := os.ReadFile(l.path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	// Whole lines only: the fake makes the file, then writes to it, and may be at it now
	end := bytes.LastIndexByte(b, '\n')
	if end < 0 {
		return nil
	}
	var out []map[string]any
	for _, line := range strings.Split(string(b[:end]), "\n") {
		var e map[string]any
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		out = append(out, e)
	}
	return out
}

// The log read while the fake is at it: only its whole lines count.
func TestAFakeLogHalfWritten(t *testing.T) {
	l := newFakeLog(t)
	for text, want := range map[string]int{"": 0, `{"in"`: 0, "{\"in\": \"x\"}\n": 1, "{\"in\": \"x\"}\n{\"i": 1} {
		if err := os.WriteFile(l.path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if n := len(l.entries(t)); n != want {
			t.Errorf("%q: %d entries, want %d", text, n, want)
		}
	}
}

// sent is the lines the fake was sent, `self` included.
func (l fakeLog) sent(t *testing.T) []string {
	var s []string
	for _, e := range l.entries(t) {
		if in, ok := e["in"].(string); ok {
			s = append(s, in)
		}
	}
	return s
}

func (l fakeLog) count(t *testing.T, key string) int {
	n := 0
	for _, e := range l.entries(t) {
		if _, ok := e[key]; ok {
			n++
		}
	}
	return n
}
