//go:build linux || darwin

package contract

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// The watchdog: what a run starts must not outlive it, even when it's killed outright
// (SIGKILL, go test's timeout). It's a process in a session of its own, holding the other
// end of a pipe. When the pipe closes, which is when the run ends however it ends, it kills
// what the run left and removes the run's folder.
//
// What the run left is told by its HOME, which is in the run's folder; so it finds what
// went off to a session of its own too, and never anything else of yours. macOS doesn't
// show another process's environment, so there the run tells it each group it starts ("+",
// with when its leader started, so that a later process with that number isn't taken for
// it), and each whose leader has ended ("-"). So macOS has a limit: what outlives its
// group's leader, or went off to a session of its own, isn't found, here or at a test's end.
const watchdogName = "beam-contract-watchdog"

type watchdog struct {
	mu   sync.Mutex
	pipe io.WriteCloser
	cmd  *exec.Cmd
}

func startWatchdog(root string) (*watchdog, error) {
	cmd := exec.Command(run.self)
	cmd.Args = []string{watchdogName, root}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	pipe, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	return &watchdog{pipe: pipe, cmd: cmd}, cmd.Start()
}

func (w *watchdog) tell(format string, args ...any) {
	if runtime.GOOS == "linux" {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	fmt.Fprintf(w.pipe, format+"\n", args...)
}

func (w *watchdog) started(pid int) {
	if runtime.GOOS != "linux" {
		if since := startTime(pid); since != "" {
			w.tell("+ %d %s", pid, since)
		}
	}
}

func (w *watchdog) stopped(pid int) { w.tell("- %d", pid) }

// end has it clean up now, and waits for it.
func (w *watchdog) end() {
	w.pipe.Close()
	w.cmd.Wait()
}

// watch is the watchdog's process.
func watch(root string, pipe io.Reader) {
	groups := map[int]string{}
	for lines := bufio.NewScanner(pipe); lines.Scan(); {
		var sign string
		var pid int
		// A line that isn't one (cut short, as the run was killed) is passed over
		if n, _ := fmt.Sscan(lines.Text(), &sign, &pid); n != 2 {
			continue
		}
		if sign == "-" {
			delete(groups, pid)
		} else if f := strings.SplitN(lines.Text(), " ", 3); len(f) == 3 {
			groups[pid] = f[2]
		}
	}
	for pid, since := range groups {
		if startTime(pid) == since {
			syscall.Kill(-pid, syscall.SIGKILL)
		}
	}
	stopAll(root, 0)
	removeAll(root)
}

// startTime identifies when pid started, or "" if it isn't running. Linux can exercise
// the group watchdog's protocol without /bin/ps, which the Nix sandbox doesn't provide.
func startTime(pid int) string {
	if runtime.GOOS == "linux" {
		if ticks, ok := startTicks(pid); ok {
			return strconv.FormatUint(ticks, 10)
		}
		return ""
	}
	out, _ := exec.Command("/bin/ps", "-o", "lstart=", "-p", strconv.Itoa(pid)).Output()
	return strings.TrimSpace(string(out))
}

// kill is SIGKILL, unless a test has it otherwise.
var kill = func(p *os.Process) error { return p.Kill() }

// stopAll kills the processes whose HOME is dir, or a folder in it, that don't end by
// themselves within grace, and waits for them to go. It returns their command lines, each
// once. One still starting, whose HOME can't be seen yet, is waited for within grace too.
// (Linux: see above.)
func stopAll(dir string, grace time.Duration) (killed []string) {
	wait(grace, func() bool { left, starting := look(dir); return len(left) == 0 && starting == 0 })
	told := map[int]bool{}
	// Until none is left: one may take a while to end after SIGKILL on a loaded machine, or
	// have started another as it was killed (#324). Up to stopLimit, and what's still there
	// then is said
	for end := time.Now().Add(stopLimit); ; time.Sleep(20 * time.Millisecond) {
		left := homed(dir)
		if len(left) == 0 {
			return killed
		}
		if time.Now().After(end) {
			for _, pid := range left {
				killed = append(killed, fmt.Sprintf("%s (pid %d), still running %v after SIGKILL", cmdline(pid), pid, stopLimit))
			}
			return killed
		}
		for _, pid := range left {
			// Found first, then looked at again: the signal is for this very process (a pidfd),
			// whoever has its number later
			p, err := os.FindProcess(pid)
			if in, _ := homeIn(pid, dir); err != nil || !in {
				continue
			}
			line := cmdline(pid)
			if kill(p) == nil && !told[pid] {
				told[pid] = true
				killed = append(killed, fmt.Sprintf("%s (pid %d)", line, pid))
			}
		}
	}
}

// stopLimit is how long stopAll goes on killing what a home left.
const stopLimit = 10 * time.Second

// cmdline is pid's command line, its words joined by spaces.
func cmdline(pid int) string {
	line, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	return string(bytes.ReplaceAll(bytes.Trim(line, "\x00"), []byte{0}, []byte(" ")))
}

// removeAll is os.RemoveAll, with each folder made writable first where that's what stops
// it: a test's read-only config, say.
func removeAll(dir string) error {
	if os.RemoveAll(dir) == nil {
		return nil
	}
	filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			os.Chmod(path, 0o700) // what can't be is said below
		}
		return nil
	})
	return os.RemoveAll(dir)
}

// homed are the processes whose HOME is dir or in it.
func homed(dir string) []int {
	pids, _ := look(dir)
	return pids
}

// look is homed, and how many processes may be in dir but can't be told yet.
func look(dir string) (pids []int, starting int) {
	procs, _ := filepath.Glob("/proc/[0-9]*")
	for _, p := range procs {
		pid, err := strconv.Atoi(filepath.Base(p))
		if err != nil || pid == os.Getpid() {
			continue
		}
		if in, sure := homeIn(pid, dir); in {
			pids = append(pids, pid)
		} else if !sure {
			starting++
		}
	}
	return pids, starting
}

// homeIn is whether pid's HOME is dir or in it; sure is false while that can't be told. In
// its exec, /proc shows a process's environment empty or cut short for a moment (#394), so
// only one shown whole, or a HOME in it shown whole, says no; or that it started too long
// ago to be in an exec, which takes milliseconds.
func homeIn(pid int, dir string) (in, sure bool) {
	env, err := environ(pid)
	if err != nil {
		return false, true // gone, or another user's
	}
	vars := bytes.Split(env, []byte{0})
	for _, kv := range vars[:len(vars)-1] { // the last is "" when whole, or else cut short
		if home, ok := bytes.CutPrefix(kv, []byte("HOME=")); ok {
			return string(home) == dir || bytes.HasPrefix(home, []byte(dir+"/")), true
		}
	}
	whole := len(env) > 0 && env[len(env)-1] == 0
	return false, whole || !aRunningProgram(pid) || age(pid) > execTime
}

// execTime is longer than any exec takes, even on a loaded machine.
const execTime = 2 * time.Second

// aRunningProgram is whether pid is a program running, one that can be in an exec: not a
// zombie (whose environment is empty), not the kernel's own, and not ending.
func aRunningProgram(pid int) bool {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	i := bytes.LastIndexByte(stat, ')') // after the name, which may have spaces in it
	if err != nil || i < 0 {
		return false
	}
	f := strings.Fields(string(stat[i+1:])) // state, ppid, pgrp, session, tty, tpgid, flags
	if len(f) < 7 || f[0] == "Z" || f[0] == "X" {
		return false
	}
	flags, err := strconv.ParseUint(f[6], 10, 64)
	const kernels, exiting = 0x200000, 0x4 // PF_KTHREAD, PF_EXITING
	return err == nil && flags&(kernels|exiting) == 0
}

// environ is pid's environment, as /proc shows it; a test's to change.
var environ = readEnviron

func readEnviron(pid int) ([]byte, error) {
	return os.ReadFile(fmt.Sprintf("/proc/%d/environ", pid))
}

// age is how long ago pid started; a test's to change.
var age = sinceStart

// sinceStart is how long ago pid started: its start in /proc/pid/stat (clock ticks since boot,
// USER_HZ: 100 on Linux) against /proc/uptime; 0 if either can't be read.
func sinceStart(pid int) time.Duration {
	ticks, ok := startTicks(pid)
	up, upErr := os.ReadFile("/proc/uptime")
	if !ok || upErr != nil {
		return 0
	}
	return ageFromUptime(ticks, up)
}

func ageFromUptime(ticks uint64, up []byte) time.Duration {
	u := strings.Fields(string(up))
	// /proc/uptime reports decimal seconds, not a duration with units.
	if len(u) == 0 || strings.Trim(u[0], "0123456789.") != "" {
		return 0
	}
	uptime, err := time.ParseDuration(u[0] + "s")
	const tick = time.Second / 100 // Linux USER_HZ
	if err != nil || ticks > uint64((1<<63-1)/tick) {
		return 0
	}
	// Both clocks have centisecond resolution. Parse the uptime directly as a
	// duration and multiply by the tick duration to avoid rounding and overflow.
	return uptime - time.Duration(ticks)*tick
}

// startTicks is field 22 of /proc/pid/stat. The command name may contain spaces and
// parentheses, so only fields after its closing parenthesis can be split safely.
func startTicks(pid int) (uint64, bool) {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	i := bytes.LastIndexByte(stat, ')')
	if err != nil || i < 0 {
		return 0, false
	}
	f := strings.Fields(string(stat[i+1:]))
	if len(f) < 20 {
		return 0, false
	}
	ticks, err := strconv.ParseUint(f[19], 10, 64)
	return ticks, err == nil
}
