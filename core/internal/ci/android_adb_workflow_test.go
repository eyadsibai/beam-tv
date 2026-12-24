package ci

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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
	step := proofStep(t, job, "Android emulator in sealed loopback")
	_, payload, ok := strings.Cut(step, "<<'SEALED'\n")
	if !ok {
		t.Fatal("missing sealed payload")
	}
	var script strings.Builder
	script.WriteString("token_private() { [[ -s \"$ROOT/token\" ]]; }\ntoken_or_missing() { :; }\n")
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
			mock := "#!" + bash + "\n" + `set -eu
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
        [[ "$HOME" == "$ROOT" ]] || exit 24
        if [[ "$ADB_SERVER_SOCKET" != tcp:localhost:5037 ]]; then echo '* cannot start server on remote host' >&2; exit 22; fi
        [[ "$FAIL" != adb ]] || exit 23
        : > "$ROOT/started" ;;
      'start --headless')
        echo 'emulator start' >> "$ROOT/trace"
        [[ -f "$ROOT/started" ]] || { echo '* cannot start server on remote host' >&2; exit 22; }
        [[ "$HOME" == "$ROOT" ]] || exit 24
        echo fixture > "$ROOT/token" ;;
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
			cmd.Env = []string{"PATH=" + filepath.Join(root, "bin"), "ROOT=" + root, "emulator_home=" + root, "FAIL=" + tc.failure}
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
func TestAndroidProofRequiresPairAndReuseCompletions(t *testing.T) {
	workflow, err := os.ReadFile("../../../.github/workflows/android-tv-emulator.yml")
	if err != nil {
		t.Fatal(err)
	}
	job := nativeJob(t, string(workflow), "emulator")
	step := proofStep(t, job, "Android emulator in sealed loopback")
	_, check, ok := strings.Cut(step, "          # A successful child exit cannot substitute for both completed tests.\n")
	if !ok {
		t.Fatal("the outer shell does not verify client completions")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	const complete = "go-pair\ngo-reuse\ncomplete\n"
	for _, tc := range []struct {
		name, proof string
		success     bool
	}{
		{"both_runs", complete, true},
		{"empty", "", false},
		{"missing_pair", strings.Replace(complete, "go-pair\n", "", 1), false},
		{"legacy_extra_marker", "python-pair\n" + complete, false},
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

// Exercise the actual metadata guard, without opening a console or reading
// any credentials. The SDK's private HOME is the only allowed token source.
func TestAndroidWorkflowValidatesPrivateConsoleHome(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the actual Linux workflow uses GNU realpath and stat")
	}
	workflow, err := os.ReadFile("../../../.github/workflows/android-tv-emulator.yml")
	if err != nil {
		t.Fatal(err)
	}
	job := nativeJob(t, string(workflow), "emulator")
	step := proofStep(t, job, "Android emulator in sealed loopback")
	_, body, ok := strings.Cut(step, "          emulator_home=\"$RIMOKON_ATV_CACHE/android-home\"\n")
	if !ok {
		t.Fatal("missing private SDK home metadata guard")
	}
	preflight, _, ok := strings.Cut(body, "          attempted=0\n")
	if !ok {
		t.Fatal("missing end of metadata preflight")
	}
	_, after, ok := strings.Cut(body, "          HOME=\"$emulator_home\" scripts/android-tv-emulator start --headless\n")
	if !ok {
		t.Fatal("missing owned emulator start")
	}
	postflight, _, ok := strings.Cut(after, "          started=1\n")
	if !ok {
		t.Fatal("missing postboot token guard")
	}
	script := `emulator_home="$RIMOKON_ATV_CACHE/android-home"` + "\n" + preflight + postflight
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"owned", "missing_home", "symlink_home", "symlink_ancestor", "replaced_home", "missing_token", "empty_token", "open_token", "symlink_token", "token_directory"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			cache := filepath.Join(root, "cache")
			if err := os.Mkdir(cache, 0700); err != nil {
				t.Fatal(err)
			}
			if name == "symlink_ancestor" {
				alias := filepath.Join(root, "alias")
				if err := os.Symlink(cache, alias); err != nil {
					t.Fatal(err)
				}
				cache = alias
			}
			home := filepath.Join(cache, "android-home")
			if name != "missing_home" {
				if name == "symlink_home" {
					target := filepath.Join(root, "other-home")
					if err := os.Mkdir(target, 0755); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(target, home); err != nil {
						t.Fatal(err)
					}
				} else if err := os.Mkdir(home, 0755); err != nil {
					t.Fatal(err)
				}
				path := filepath.Join(home, ".emulator_console_auth_token")
				switch name {
				case "missing_token":
				case "token_directory":
					if err := os.Mkdir(path, 0700); err != nil {
						t.Fatal(err)
					}
				case "symlink_token":
					target := filepath.Join(root, "other-token")
					if err := os.WriteFile(target, []byte("fixture"), 0600); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(target, path); err != nil {
						t.Fatal(err)
					}
				default:
					data := []byte("fixture")
					mode := os.FileMode(0600)
					if name == "empty_token" {
						data = nil
					}
					if name == "open_token" {
						mode = 0644
					}
					if err := os.WriteFile(path, data, mode); err != nil {
						t.Fatal(err)
					}
				}
			}
			caseScript := script
			if name == "replaced_home" {
				foreign := filepath.Join(root, "foreign-home")
				if err := os.Mkdir(foreign, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(foreign, ".emulator_console_auth_token"), []byte("fixture"), 0600); err != nil {
					t.Fatal(err)
				}
				caseScript = `emulator_home="$RIMOKON_ATV_CACHE/android-home"` + "\n" + preflight + `mv "$emulator_home" "$emulator_home-old"` + "\n" + `ln -s "$FOREIGN_HOME" "$emulator_home"` + "\n" + postflight
			}
			bin := filepath.Join(root, "bin")
			if err := os.Mkdir(bin, 0700); err != nil {
				t.Fatal(err)
			}
			for _, exe := range []string{"realpath", "stat", "chmod", "mv", "ln"} {
				path, err := exec.LookPath(exe)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(path, filepath.Join(bin, exe)); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bash, "--noprofile", "--norc", "-e", "-o", "pipefail", "-c", caseScript)
			cmd.Env = []string{"PATH=" + bin, "RIMOKON_ATV_CACHE=" + cache, "FOREIGN_HOME=" + filepath.Join(root, "foreign-home")}
			out, err := cmd.CombinedOutput()
			if ctx.Err() != nil || (err == nil) != (name == "owned") {
				t.Errorf("metadata guard = %v, want success %v: %s", err, name == "owned", out)
			}
			if name == "owned" || name == "symlink_home" {
				info, err := os.Stat(home)
				if err != nil {
					t.Fatal(err)
				}
				mode := os.FileMode(0700)
				if name == "symlink_home" {
					mode = 0755
				}
				if info.Mode().Perm() != mode {
					t.Errorf("home permission = %o, want %o", info.Mode().Perm(), mode)
				}
			}
		})
	}
}

// The failure-only step must not publish arbitrary data if the cache,
// emulator home or log is replaced. All log contents in this test are dummy
// scratch strings; no actual SDK or user token is involved.
func TestAndroidWorkflowFailureLogsRequireOwnedPaths(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the actual Linux workflow uses GNU realpath and stat")
	}
	workflow, err := os.ReadFile("../../../.github/workflows/android-tv-emulator.yml")
	if err != nil {
		t.Fatal(err)
	}
	step := proofStep(t, nativeJob(t, string(workflow), "emulator"), "Emulator log on failure")
	_, script, ok := strings.Cut(step, "        run: |\n")
	if !ok {
		t.Fatal("missing failure-log step")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"regular", "symlink_log", "hardlink_log", "symlink_cache", "symlink_home", "missing_env", "valid_diagnostics", "child_link", "inner_dir_symlink", "extra_file", "repo_destination_symlink"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			home := filepath.Join(root, "home")
			cache := filepath.Join(home, ".cache/beam-atv-emulator")
			if err := os.MkdirAll(filepath.Join(home, ".cache"), 0700); err != nil {
				t.Fatal(err)
			}
			actual := cache
			if name == "symlink_cache" {
				actual = filepath.Join(root, "foreign-cache")
			}
			if err := os.Mkdir(actual, 0700); err != nil {
				t.Fatal(err)
			}
			if actual != cache {
				if err := os.Symlink(actual, cache); err != nil {
					t.Fatal(err)
				}
			}
			consoleHome := filepath.Join(actual, "android-home")
			if name == "symlink_home" {
				foreign := filepath.Join(root, "foreign-home")
				if err := os.Mkdir(foreign, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(foreign, consoleHome); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Mkdir(consoleHome, 0700); err != nil {
				t.Fatal(err)
			}
			log := filepath.Join(actual, "emulator.log")
			const contents = "synthetic fixture log\n"
			if name == "symlink_log" || name == "hardlink_log" {
				foreign := filepath.Join(root, "foreign-log")
				if err := os.WriteFile(foreign, []byte(contents), 0600); err != nil {
					t.Fatal(err)
				}
				if name == "symlink_log" {
					err = os.Symlink(foreign, log)
				} else {
					err = os.Link(foreign, log)
				}
				if err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(log, []byte(contents), 0600); err != nil {
				t.Fatal(err)
			}
			runnerTemp := filepath.Join(root, "runner-temp")
			if err := os.Mkdir(runnerTemp, 0700); err != nil {
				t.Fatal(err)
			}
			output := filepath.Join(root, "github-output")
			if err := os.WriteFile(output, nil, 0600); err != nil {
				t.Fatal(err)
			}
			var diagnostics string
			if name == "valid_diagnostics" || name == "child_link" || name == "inner_dir_symlink" || name == "extra_file" {
				diagnostics = filepath.Join(runnerTemp, "beam-atv-logs.fixture")
				actualDir := diagnostics
				if name == "inner_dir_symlink" {
					actualDir = filepath.Join(root, "foreign-diagnostics")
				}
				if err := os.Mkdir(actualDir, 0700); err != nil {
					t.Fatal(err)
				}
				if actualDir != diagnostics {
					if err := os.Symlink(actualDir, diagnostics); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.WriteFile(filepath.Join(actualDir, "ui.xml"), []byte("valid diagnostic"), 0600); err != nil {
					t.Fatal(err)
				}
				if name == "child_link" {
					foreign := filepath.Join(root, "foreign-screen")
					if err := os.WriteFile(foreign, []byte("foreign data"), 0600); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(foreign, filepath.Join(actualDir, "screen.png")); err != nil {
						t.Fatal(err)
					}
				}
				if name == "extra_file" {
					if err := os.WriteFile(filepath.Join(actualDir, "unknown.txt"), []byte("foreign data"), 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			if name == "repo_destination_symlink" {
				foreign := filepath.Join(root, "foreign-output")
				if err := os.Mkdir(foreign, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(foreign, filepath.Join(root, "emulator-logs")); err != nil {
					t.Fatal(err)
				}
			}
			bin := filepath.Join(root, "bin")
			if err := os.Mkdir(bin, 0700); err != nil {
				t.Fatal(err)
			}
			for _, tool := range []string{"mkdir", "tail", "cp", "realpath", "stat", "mktemp"} {
				path, err := exec.LookPath(tool)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(path, filepath.Join(bin, tool)); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bash, "--noprofile", "--norc", "-e", "-c", script)
			cmd.Dir = root
			cmd.Env = []string{"PATH=" + bin, "HOME=" + home, "RUNNER_TEMP=" + runnerTemp, "GITHUB_OUTPUT=" + output, "RIMOKON_ATV_LOG_DIR=" + diagnostics}
			if name != "missing_env" {
				cmd.Env = append(cmd.Env, "RIMOKON_ATV_CACHE="+cache)
			}
			out, err := cmd.CombinedOutput()
			if err != nil || ctx.Err() != nil {
				t.Fatalf("failure-log step failed: %v %s", err, out)
			}
			published, err := os.ReadFile(output)
			if err != nil {
				t.Fatal(err)
			}
			unsafeSource := name == "symlink_log" || name == "hardlink_log" || name == "symlink_cache" || name == "symlink_home" || name == "missing_env"
			if unsafeSource {
				if len(published) != 0 || strings.Contains(string(out), contents) {
					t.Errorf("unsafe log appeared in artifact or stdout: %q, %s", published, out)
				}
				return
			}
			path, ok := strings.CutPrefix(strings.TrimSpace(string(published)), "path=")
			if !ok || !strings.HasPrefix(path, filepath.Join(runnerTemp, "beam-atv-upload.")) {
				t.Fatalf("missing fresh upload output: %q", published)
			}
			got, err := os.ReadFile(filepath.Join(path, "emulator.log"))
			if err != nil || string(got) != contents || !strings.Contains(string(out), contents) {
				t.Errorf("valid diagnostics missing: %q %v %s", got, err, out)
			}
			files, err := os.ReadDir(path)
			if err != nil {
				t.Fatal(err)
			}
			want := 1
			if name == "valid_diagnostics" || name == "child_link" || name == "extra_file" {
				want = 2
				ui, err := os.ReadFile(filepath.Join(path, "ui.xml"))
				if err != nil || string(ui) != "valid diagnostic" {
					t.Errorf("valid child diagnostic missing: %q %v", ui, err)
				}
			}
			if len(files) != want {
				t.Errorf("unexpected upload contents: %v", files)
			}
			if name == "repo_destination_symlink" {
				entries, err := os.ReadDir(filepath.Join(root, "foreign-output"))
				if err != nil || len(entries) != 0 {
					t.Errorf("checkout symlink destination was modified: %v %v", entries, err)
				}
			}
		})
	}
}
