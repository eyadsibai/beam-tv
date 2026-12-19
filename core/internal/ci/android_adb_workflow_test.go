package ci

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Exercise the daemon/emulator startup fragment from the actual CI payload.
// All networking commands are stand-ins; the ADB mock models its documented
// local-host classification and refuses to autostart at a numeric socket.
func TestAndroidWorkflowStartsLocalADBFirst(t *testing.T) {
	workflow, err := os.ReadFile("../../../.github/workflows/android-tv-emulator.yml")
	if err != nil {
		t.Fatal(err)
	}
	job := nativeJob(t, string(workflow), "emulator")
	step := proofStep(t, job, "Android emulator parity in sealed loopback")
	_, payload, ok := strings.Cut(step, "<<'SEALED'\n")
	if !ok {
		t.Fatal("missing sealed payload")
	}
	var script strings.Builder
	for _, line := range strings.Split(payload, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "export ADB_SERVER_SOCKET=") || strings.HasPrefix(line, "a() {") {
			script.WriteString(line + "\n")
		}
	}
	_, startup, ok := strings.Cut(payload, "          attempted=1\n")
	if !ok {
		t.Fatal("missing owned startup")
	}
	startup, _, ok = strings.Cut(startup, "          started=1\n")
	if !ok {
		t.Fatal("missing successful startup marker")
	}
	script.WriteString(startup)
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	awk, err := exec.LookPath("awk")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, failure string
		wantTrace     []string
		wantCode      int
	}{
		{"local_start", "", []string{"getent", "timeout 20s", "adb start-server", "ss", "emulator start"}, 0},
		{"invalid_localhost_resolution", "resolve", []string{"getent"}, 1},
		{"daemon_start_failed", "adb", []string{"getent", "timeout 20s", "adb start-server"}, 23},
		{"daemon_listens_beyond_loopback", "listener", []string{"getent", "timeout 20s", "adb start-server", "ss"}, 1},
		{"daemon_has_no_ipv4_listener", "missing-ipv4", []string{"getent", "timeout 20s", "adb start-server", "ss"}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for _, dir := range []string{"bin", "scripts"} {
				if err := os.Mkdir(filepath.Join(root, dir), 0700); err != nil {
					t.Fatal(err)
				}
			}
			mock := `#!/bin/bash
set -eu
case "${0##*/}" in
  getent)
    [[ "$*" == 'ahosts localhost' ]]
    echo getent >> "$ROOT/trace"
    echo '127.0.0.1 STREAM localhost'
    if [[ "$FAIL" == resolve ]]; then echo '192.0.2.1 STREAM localhost'; fi ;;
  timeout)
    [[ "$1" == --kill-after=5s && "$2" == 20s ]]
    echo 'timeout 20s' >> "$ROOT/trace"
    shift 2; exec "$@" ;;
  android-tv-emulator)
    case "$*" in
      'adb start-server')
        echo 'adb start-server' >> "$ROOT/trace"
        if [[ "$ADB_SERVER_SOCKET" != tcp:localhost:5037 ]]; then echo '* cannot start server on remote host' >&2; exit 22; fi
        [[ "$FAIL" != adb ]] || exit 23
        : > "$ROOT/started" ;;
      'start --headless')
        echo 'emulator start' >> "$ROOT/trace"
        [[ -f "$ROOT/started" ]] || { echo '* cannot start server on remote host' >&2; exit 22; } ;;
      *) exit 89 ;;
    esac ;;
  ss)
    [[ "$*" == '-Htln sport = :5037' ]]
    echo ss >> "$ROOT/trace"
    if [[ "$FAIL" != missing-ipv4 ]]; then echo 'LISTEN 0 128 127.0.0.1:5037 0.0.0.0:*'; fi
    if [[ "$FAIL" == listener ]]; then echo 'LISTEN 0 128 0.0.0.0:5037 0.0.0.0:*'; fi ;;
  *) exit 88 ;;
esac
`
			for _, name := range []string{"bin/getent", "bin/timeout", "bin/ss", "scripts/android-tv-emulator"} {
				if err := os.WriteFile(filepath.Join(root, name), []byte(mock), 0700); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Symlink(awk, filepath.Join(root, "bin/awk")); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bash, "--noprofile", "--norc", "-e", "-o", "pipefail", "-c", script.String())
			cmd.Dir = root
			cmd.Env = []string{"PATH=" + filepath.Join(root, "bin"), "ROOT=" + root, "FAIL=" + tc.failure}
			out, err := cmd.CombinedOutput()
			if ctx.Err() != nil {
				t.Fatal(ctx.Err())
			}
			code := 0
			if err != nil {
				exit, ok := err.(*exec.ExitError)
				if !ok {
					t.Fatal(err)
				}
				code = exit.ExitCode()
			}
			if code != tc.wantCode {
				t.Errorf("startup = %d, want %d: %s", code, tc.wantCode, out)
			}
			trace, err := os.ReadFile(filepath.Join(root, "trace"))
			if err != nil {
				t.Fatal(err)
			}
			if want := strings.Join(tc.wantTrace, "\n") + "\n"; string(trace) != want {
				t.Errorf("trace = %q, want %q", trace, want)
			}
		})
	}
}

// The outer shell must reject a silent successful child that consumed or
// otherwise skipped the rest of its payload. Read the exact workflow check.
func TestAndroidProofRequiresFourClientCompletions(t *testing.T) {
	workflow, err := os.ReadFile("../../../.github/workflows/android-tv-emulator.yml")
	if err != nil {
		t.Fatal(err)
	}
	job := nativeJob(t, string(workflow), "emulator")
	step := proofStep(t, job, "Android emulator parity in sealed loopback")
	_, check, ok := strings.Cut(step, "          # A successful child exit cannot substitute for four completed tests.\n")
	if !ok {
		t.Fatal("the outer shell does not verify client completions")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	const complete = "python-pair\npython-saved-home\ngo-pair\ngo-reuse\ncomplete\n"
	for _, tc := range []struct {
		name, proof string
		success     bool
	}{
		{"all_four", complete, true},
		{"empty", "", false},
		{"missing_python", strings.Replace(complete, "python-pair\n", "", 1), false},
		{"missing_go_reuse", strings.Replace(complete, "go-reuse\n", "", 1), false},
		{"missing_complete", strings.Replace(complete, "complete\n", "", 1), false},
		{"duplicate", strings.Replace(complete, "go-pair\n", "go-pair\ngo-pair\n", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "proof")
			if err := os.WriteFile(path, []byte(tc.proof), 0600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bash, "--noprofile", "--norc", "-e", "-c", check)
			cmd.Env = []string{"proof=" + path, "PATH="}
			out, err := cmd.CombinedOutput()
			if ctx.Err() != nil || (err == nil) != tc.success {
				t.Errorf("outer check = %v, want success %v: %s", err, tc.success, out)
			}
		})
	}
}
