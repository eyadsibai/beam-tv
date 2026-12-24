//go:build linux

package emulatorscript

import (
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
)

// tvFixture runs the actual launcher with only local file/process tools on
// PATH. Device, namespace and installation commands can only be stand-ins.
type tvFixture struct {
	*shellFixture
	state string
}

func tv(t *testing.T) *tvFixture {
	t.Helper()
	f := fixture(t, "tv-emulator")
	state := pathIn(f.dir, "state")
	f.env["RIMOKON_EMULATOR_DIR"] = state
	f.env["PATH"] = f.bin
	for _, tool := range []string{"bash", "dirname", "readlink", "id", "mkdir", "chmod", "flock", "cat", "tr", "sed",
		"rm", "seq", "grep", "sleep", "mktemp", "mv", "touch", "tail", "pgrep", "uname"} {
		// Missing optional Linux utilities had their own capability checks in
		// the original suite. Never fall back to an unrestricted PATH.
		if path, err := exec.LookPath(tool); err == nil {
			if err := os.Symlink(path, pathIn(f.bin, tool)); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, tool := range []string{"nsenter", "unshare", "ip"} {
		f.fake(pathIn(f.bin, tool), `echo "unexpected ${0##*/}" > "$HOME/unexpected-device-command"; exit 97`)
	}
	t.Cleanup(func() { f.absent(pathIn(f.dir, "unexpected-device-command")) })
	return &tvFixture{f, state}
}

func tvGuard(t *testing.T) *tvFixture {
	t.Helper()
	f := tv(t)
	if err := os.Mkdir(f.state, 0o700); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *tvFixture) needFlock() {
	f.t.Helper()
	if _, err := os.Stat(pathIn(f.bin, "flock")); os.IsNotExist(err) {
		f.t.Skip("no flock here")
	} else if err != nil {
		f.t.Fatal(err)
	}
}

func procStart(pid int) (string, error) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return "", err
	}
	end := strings.LastIndex(string(data), ") ")
	if end < 0 {
		return "", errors.New("no process name in stat")
	}
	fields := strings.Fields(string(data)[end+2:])
	if len(fields) <= 19 {
		return "", errors.New("no start time in stat")
	}
	return fields[19], nil
}

func tvIdentity(t *testing.T, pid int) (string, string) {
	t.Helper()
	start, err := procStart(pid)
	if err != nil {
		t.Fatal(err)
	}
	net, err := os.Readlink(fmt.Sprintf("/proc/%d/ns/net", pid))
	if err != nil {
		t.Fatal(err)
	}
	return start, net
}

type tvChild struct {
	pid  int
	done <-chan struct{}
}

// Direct child processes are only sleep, including the optional sleep in an
// empty user/network namespace. The launcher never starts that namespace.
func (f *tvFixture) child(program string, args ...string) tvChild {
	f.t.Helper()
	cmd := exec.Command(program, args...)
	cmd.Args[0] = filepath.Base(program)
	cmd.Dir = f.dir
	for key, value := range f.env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	if err := cmd.Start(); err != nil {
		f.t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	f.t.Cleanup(func() {
		if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			f.t.Errorf("stop sleep fixture: %v", err)
		}
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			f.t.Error("sleep fixture did not exit")
		}
	})
	return tvChild{cmd.Process.Pid, done}
}

func (p tvChild) alive(t *testing.T) {
	t.Helper()
	select {
	case <-p.done:
		t.Fatal("stop killed an unrelated process")
	default:
	}
}

func (p tvChild) stopped(t *testing.T) {
	t.Helper()
	select {
	case <-p.done:
	case <-time.After(10 * time.Second):
		t.Fatal("recorded device did not stop")
	}
}

const tvSleepCmdline = "sleep\x00infinity\x00"

func waitForTVCmdline(read func() ([]byte, error), done <-chan struct{}, limit time.Duration) error {
	deadline := time.NewTimer(limit)
	defer deadline.Stop()
	poll := time.NewTicker(10 * time.Millisecond)
	defer poll.Stop()
	for {
		select {
		case <-done:
			return errors.New("sleep fixture exited before its cmdline was ready")
		default:
		}
		cmdline, err := read()
		if err == nil && string(cmdline) == tvSleepCmdline {
			return nil
		}
		select {
		case <-done:
			return errors.New("sleep fixture exited before its cmdline was ready")
		case <-deadline.C:
			return fmt.Errorf("timed out waiting for sleep cmdline: last %q (%v), want %q", cmdline, err, tvSleepCmdline)
		case <-poll.C:
		}
	}
}

func (p tvChild) requireSleepCmdline(t *testing.T) {
	t.Helper()
	err := waitForTVCmdline(func() ([]byte, error) {
		return os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", p.pid))
	}, p.done, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
}

func TestTVEmulatorSleeperCmdlineReadiness(t *testing.T) {
	t.Run("delayed exec", func(t *testing.T) {
		f := tv(t)
		standIn := pathIn(f.bin, "delayed-sleep")
		f.fake(standIn, "sleep 0.2\nexec sleep infinity")
		p := f.child(standIn)
		p.requireSleepCmdline(t)
		p.alive(t)
	})
	t.Run("transient empty cmdline", func(t *testing.T) {
		reads := 0
		err := waitForTVCmdline(func() ([]byte, error) {
			reads++
			if reads == 1 {
				return nil, nil
			}
			return []byte(tvSleepCmdline), nil
		}, make(chan struct{}), time.Second)
		if err != nil || reads != 2 {
			t.Fatalf("readiness after %d samples: %v", reads, err)
		}
	})
	t.Run("child exits", func(t *testing.T) {
		done := make(chan struct{})
		close(done)
		err := waitForTVCmdline(func() ([]byte, error) { return nil, nil }, done, time.Second)
		if err == nil || !strings.Contains(err.Error(), "exited") {
			t.Fatalf("want child exit error, got %v", err)
		}
	})
	t.Run("deadline", func(t *testing.T) {
		err := waitForTVCmdline(func() ([]byte, error) { return []byte("wrong"), nil }, make(chan struct{}), 50*time.Millisecond)
		if err == nil || !strings.Contains(err.Error(), "timed out") || !strings.Contains(err.Error(), "wrong") {
			t.Fatalf("want bounded readiness error, got %v", err)
		}
	})
}

func (f *tvFixture) sleeper() tvChild {
	f.t.Helper()
	return f.child(pathIn(f.bin, "sleep"), "infinity")
}

func (f *tvFixture) otherNamespaceSleeper() tvChild {
	f.t.Helper()
	unshare, err := exec.LookPath("unshare")
	if err != nil {
		f.t.Skip("no unshare here")
	}
	p := f.child(unshare, "--user", "--map-current-user", "--net", "sleep", "infinity")
	here, err := os.Readlink("/proc/self/ns/net")
	if err != nil {
		f.t.Fatal(err)
	}
	for range 50 {
		if thereNow, err := os.Readlink(fmt.Sprintf("/proc/%d/ns/net", p.pid)); err == nil && thereNow != here {
			return p
		}
		select {
		case <-p.done:
			f.t.Skip("unprivileged user namespaces aren't allowed here")
		case <-time.After(50 * time.Millisecond):
		}
	}
	f.t.Skip("unprivileged user namespaces aren't allowed here")
	return tvChild{}
}

func (f *tvFixture) record(name, body string) {
	f.t.Helper()
	f.write(pathIn(f.state, name+".pid"), body, 0o600)
}

func tvRecords(t *testing.T, pid int) []string {
	t.Helper()
	start, net := tvIdentity(t, pid)
	return []string{fmt.Sprintf("%d %s %s\n", pid, start, net), fmt.Sprintf("%d\n", pid)}
}

func TestTVEmulatorRunRefusesOwnNetwork(t *testing.T) {
	f := tvGuard(t)
	p := f.sleeper()
	p.requireSleepCmdline(t)
	for _, record := range tvRecords(t, p.pid) {
		f.record("ns", record)
		r := f.run("run", "true")
		r.failure(t)
		contains(t, r.err, "not running")
	}
}

func TestTVEmulatorStopLeavesUnrelatedProcess(t *testing.T) {
	f := tvGuard(t)
	f.needFlock()
	p := f.sleeper()
	for _, record := range tvRecords(t, p.pid) {
		f.record("lg", record)
		r := f.run("lg", "stop")
		contains(t, r.out, "lg: not running")
		p.alive(t)
		contains(t, f.run("lg", "status").out, "lg: stopped")
	}
}

func TestTVEmulatorStopChecksIdentity(t *testing.T) {
	f := tvGuard(t)
	f.needFlock()
	p := f.otherNamespaceSleeper()
	start, net := tvIdentity(t, p.pid)
	ticks, err := strconv.ParseUint(start, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	f.record("lg", fmt.Sprintf("%d %d %s\n", p.pid, ticks+1, net))
	contains(t, f.run("lg", "stop").out, "lg: not running")
	p.alive(t)
	f.record("lg", fmt.Sprintf("%d %s net:[1]\n", p.pid, start))
	contains(t, f.run("lg", "stop").out, "lg: not running")
	p.alive(t)
	f.record("lg", fmt.Sprintf("%d %s %s\n", p.pid, start, net))
	contains(t, f.run("lg", "status").out, "lg: running")
	contains(t, f.run("lg", "stop").out, "lg: stopped")
	p.stopped(t)
}

func TestTVEmulatorStartStopWaitForLock(t *testing.T) {
	f := tvGuard(t)
	f.needFlock()
	lock, err := os.OpenFile(pathIn(f.state, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	f.env["TV_EMULATOR_LOCK_WAIT"] = "1"
	r := f.run("lg", "stop")
	r.failure(t)
	contains(t, r.err, "another tv-emulator start or stop is running")
	contains(t, f.run("lg", "status").out, "lg: stopped")
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	contains(t, f.run("lg", "stop").out, "lg: not running")
}

func TestTVEmulatorStateFolderCannotBeLink(t *testing.T) {
	f := tvGuard(t)
	link := pathIn(f.dir, "link")
	if err := os.Symlink(f.state, link); err != nil {
		t.Fatal(err)
	}
	f.env["RIMOKON_EMULATOR_DIR"] = link
	r := f.run("dlna", "start")
	r.failure(t)
	contains(t, r.err, "symbolic link")
	f.absent(pathIn(f.state, "ns.pid"))
}

func TestTVEmulatorStopRefusesUnknownDevice(t *testing.T) {
	f := tvGuard(t)
	f.needFlock()
	outside := pathIn(f.dir, "outside.pid")
	f.write(outside, "1 1 net:[1]\n", 0o600)
	r := f.run("stop", "../outside")
	r.failure(t)
	contains(t, r.err, "no device called ../outside")
	exact(t, f.read(outside), "1 1 net:[1]\n")
	f.run("stop", "dlna lg").failure(t)
}

func TestTVEmulatorAllStartStopsAtFailedStep(t *testing.T) {
	f := tvGuard(t)
	f.needFlock()
	// The restricted PATH has no gmediarender or Nix. A failure must
	// terminate all start before it tries any later device or namespace.
	r := f.run("all", "start")
	r.failure(t)
	contains(t, r.err, "dlna needs gmediarender")
	f.absent(pathIn(f.state, "ns.pid"))
	number(t, strings.Count(r.err, "tv-emulator:"), 1)
}

func TestTVEmulatorUsageAndUnknownCommands(t *testing.T) {
	f := tvGuard(t)
	contains(t, f.run("--help").out, "scripts/tv-emulator <dlna|lg|samsung|roku|all>")
	f.run("tivo", "start").failure(t)
	f.run("lg", "restart").failure(t)
}

// The fake nsenter/unshare records its own PID and start time before exec.
// Cleanup is registered before invocation and checks its isolated home and
// identity again, including when a deliberate plant prevents normal cleanup.
const tvRecordSelf = `stat=$(cat "/proc/$$/stat")
read -ra fields <<<"${stat##*) }"
printf '%s %s\n' "$$" "${fields[19]}" > "$HOME/stand-in.pid"
`

func (f *tvFixture) cleanStandIn() {
	f.t.Helper()
	f.t.Cleanup(func() {
		record, err := os.ReadFile(pathIn(f.dir, "stand-in.pid"))
		if os.IsNotExist(err) {
			return
		}
		if err != nil {
			f.t.Error(err)
			return
		}
		fields := strings.Fields(string(record))
		if len(fields) != 2 {
			f.t.Errorf("malformed stand-in record: %q", record)
			return
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil || pid <= 1 {
			f.t.Errorf("invalid stand-in PID: %q", fields[0])
			return
		}
		process, err := os.FindProcess(pid)
		if err != nil {
			return
		}
		defer process.Release()
		start, err := procStart(pid)
		if err != nil || start != fields[1] {
			return
		}
		env, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", pid))
		if err == nil && slices.Contains(strings.Split(string(env), "\x00"), "HOME="+f.dir) {
			if err := process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
				f.t.Errorf("cannot stop stand-in: %v", err)
			}
		}
	})
}
