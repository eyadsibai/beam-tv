//go:build linux || darwin

package plugin

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestLog_EveryProcessLogsHowItFailed(t *testing.T) {
	exited := regexp.MustCompile(`(?m)^\s*onExited: (.*)`)
	logged := regexp.MustCompile(`logFailure\((command|\["beam"[^]]*\]), code`)
	checked := 0
	for _, folder := range folders() {
		for _, path := range folder.matchingFiles(t, "*.qml") {
			text := read(t, path)
			for _, at := range exited.FindAllStringSubmatchIndex(text, -1) {
				line := text[at[2]:at[3]]
				if strings.Contains(line, "primed = false") || strings.Contains(line, "never logged itself") || strings.Contains(line, "not a failure") {
					continue
				}
				checked++
				handler := []rune(text[at[0]:])
				if !logged.MatchString(string(handler[:min(len(handler), 400)])) {
					t.Errorf("%s/%s at %d: process exit does not log failure", folder.name, filepath.Base(path), at[0])
				}
			}
		}
	}
	// With no handler left to look at, this would pass with nothing checked
	if checked == 0 {
		t.Fatal("no onExited handler found to check")
	}
}

func TestLog_AFailingWatcherBacksOffAndRepeatsAreCounted(t *testing.T) {
	for _, c := range []struct{ file, timer string }{{"Service", "castWatchRestart"}, {"CastWindow", "restartWatch"}} {
		t.Run(c.file, func(t *testing.T) { contains(t, appQML(t, c.file), "Math.min("+c.timer+".interval * 2, 60000)") })
	}
	for _, folder := range folders() {
		t.Run(folder.name, func(t *testing.T) {
			log := section(t, folder.qml(t, "Service"), "function log(level, message)", "function sendLog")
			contains(t, log, "key === lastLogged && now - lastLoggedAt < 60000", "repeated")
		})
	}
}

func TestLog_ALineGoesThroughBeamLogOnStdin(t *testing.T) {
	for _, folder := range folders() {
		t.Run(folder.name, func(t *testing.T) {
			service := folder.qml(t, "Service")
			contains(t, service, `command: ["beam", "log", "plugin", level, "--stdin"]`)
			contains(t, qmlFunction(t, service, "commandWords"), "break")
		})
	}
}

func logCalls(t *testing.T, path string) (lines []string, pids []int) {
	t.Helper()
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		t.Fatal(err)
	}
	if len(b) == 0 {
		return nil, nil
	}
	lines = strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	for _, line := range lines {
		if value, ok := strings.CutPrefix(line, "start "); ok {
			pid, err := strconv.Atoi(value)
			if err != nil || pid <= 1 {
				t.Fatalf("invalid stub process id %q", value)
			}
			pids = append(pids, pid)
		}
	}
	return lines, pids
}

// The pid file names the shell that ran our stub. Confirm it still belongs to
// the test before sending a cleanup signal, in case a pid has been reused.
func ownedLogProcess(pid, group int, home string) bool {
	if runtime.GOOS == "linux" {
		b, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", pid))
		return err == nil && slices.Contains(strings.Split(string(b), "\x00"), "HOME="+home)
	}
	pgid, err := syscall.Getpgid(pid)
	return err == nil && pgid == group
}

func TestLog_ABlockedLogNeverPilesUpProcesses(t *testing.T) {
	qs, err := exec.LookPath("qs")
	needQML(t, err == nil, "needs Quickshell")
	for _, folder := range folders() {
		t.Run(folder.name, func(t *testing.T) {
			checkBlockedLog(t, qs, folder.qml(t, "Service"))
		})
	}
}

func checkBlockedLog(t *testing.T, qs, service string) {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	// Use a registered, short scratch home. The contract watchdog also finds any
	// log process that leaves Quickshell's process group on Linux.
	h := contract.New(t)
	home := h.Dir
	bin := h.Path("fake-bin")
	mkdir(t, bin)
	calls := filepath.Join(home, "calls")
	write(t, filepath.Join(bin, "beam"), "#!"+sh+"\necho \"start $$\" >>\"$HOME/calls\"\ncat >>\"$HOME/calls\"\nexec sleep 60\n", 0o755)
	block := suffix(t, service, "  property string lastLogged")
	component := indentedBlock(t, block, "  Component {\n    id: logJob")
	// Both copies end the isolated logging block at the end of logJob.
	block = prefix(t, block, component) + component + "\n  }\n"
	const shellStart = "import QtQuick\nimport Quickshell\nimport Quickshell.Io\nShellRoot {\n  id: root\n"
	const exercise = `
  property int peak: 0
  Timer { interval: 50; repeat: true; running: true; onTriggered: root.peak = Math.max(root.peak, root.logJobs) }
  Component.onCompleted: { for (let i = 0; i < 10; i++) root.log("WARN", "failure " + i) }
  Timer { interval: 6500; running: true; onTriggered: { console.log("PEAK " + root.peak); root.log("WARN", "after") } }
  Timer { interval: 7500; running: true; onTriggered: Qt.quit() }
}
`
	source := filepath.Join(home, "shell.qml")
	write(t, source, shellStart+block+exercise, 0o600)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, qs, "-p", source)
	cmd.Env = append(privateEnv(home, bin+":/usr/bin:/bin"), "QT_QPA_PLATFORM=offscreen")
	cmd.Dir = home
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = 5 * time.Second
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	group := cmd.Process.Pid
	// On any test failure, clean up only the test's own stub processes.
	t.Cleanup(func() {
		_, pids := logCalls(t, calls)
		for _, pid := range pids {
			process, err := os.FindProcess(pid)
			if err == nil {
				if ownedLogProcess(pid, group, home) {
					if err := process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
						t.Errorf("stopping the remaining log process: %v", err)
					}
					for deadline := time.Now().Add(2 * time.Second); ownedLogProcess(pid, group, home) && time.Now().Before(deadline); {
						time.Sleep(20 * time.Millisecond)
					}
					if ownedLogProcess(pid, group, home) {
						t.Errorf("owned log process %d did not stop", pid)
					}
				}
				_ = process.Release()
			}
		}
	})
	err = cmd.Wait()
	var exit *exec.ExitError
	if ctx.Err() != nil || err != nil && !errors.As(err, &exit) {
		t.Fatalf("Quickshell: %v: %s", err, output.String())
	}
	lines, pids := logCalls(t, calls)
	contains(t, output.String(), "PEAK 2")
	equal(t, "the number of log processes", len(pids), 3)
	if !slices.Contains(lines, "(8 earlier lines weren't logged: the log was busy) after") {
		t.Errorf("the dropped-line count was not reported: %v", lines)
	}
	// The third process had started only 1 s before quitting; the first two must already have stopped.
	for i, pid := range pids {
		if i >= 2 {
			break
		}
		if err := syscall.Kill(pid, 0); err == nil {
			t.Errorf("log process %d was still alive after its deadline", i)
		} else if !errors.Is(err, syscall.ESRCH) {
			t.Errorf("checking log process %d: %v", i, err)
		}
	}
}

func TestLog_TheBarsCommandWordsAreBeams(t *testing.T) {

	commandWords := section(t, read(t, contract.Repo("core", "internal", "cli", "cli.go")), "var commandWords = []string{", "}")
	pattern := regexp.MustCompile(`"([^"]*)"`)
	for _, folder := range folders() {
		t.Run(folder.name, func(t *testing.T) {
			listed := section(t, folder.qml(t, "Service"), "property var knownWords: [", "]")
			known := map[string]bool{}
			for _, m := range pattern.FindAllStringSubmatch(listed, -1) {
				known[m[1]] = true
			}
			for _, m := range pattern.FindAllStringSubmatch(commandWords, -1) {
				if m[1] != "" && !known[m[1]] {
					t.Errorf("%s would redact the Rimokon command word %q", folder.name, m[1])
				}
			}
		})
	}
}
