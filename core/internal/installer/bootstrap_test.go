package installer

import (
	"bytes"
	"context"
	"errors"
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
)

// These tests never invoke install.sh. Read and exercise only its small
// bootstrap helpers with controlled fixture roots, dummy compiler and tools.
// The hosted checkout round-trip is responsible for the full shell entrypoint.
func bootstrapSource(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("../../../install.sh")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func bootstrapFunction(t *testing.T, source, name string) string {
	t.Helper()
	_, rest, ok := strings.Cut(source, "\n"+name+"() {\n")
	if !ok {
		t.Fatalf("missing bootstrap helper %s", name)
	}
	body, _, ok := strings.Cut(rest, "\n}\n")
	if !ok {
		t.Fatalf("missing end of bootstrap helper %s", name)
	}
	return name + "() {\n" + body + "\n}\n"
}

func bootstrapCall(t *testing.T, script string, env, args []string) (int, string, string) {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), bash, append([]string{"--noprofile", "--norc", "-euo", "pipefail", "-c", script, "fixture"}, args...)...)
	cmd.Env = env
	var out, diagnostic bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &diagnostic
	err = cmd.Run()
	if cmd.ProcessState == nil {
		t.Fatalf("bootstrap helper did not start: %v", err)
	}
	return cmd.ProcessState.ExitCode(), out.String(), diagnostic.String()
}

func TestBootstrapOptionsWithoutCompiler(t *testing.T) {
	root := t.TempDir()
	source := bootstrapSource(t)
	writeFile(t, filepath.Join(root, "install.sh"), source, 0o600)
	sed, err := exec.LookPath("sed")
	if err != nil {
		t.Fatal(err)
	}
	tools := filepath.Join(root, "tools")
	symlink(t, sed, filepath.Join(tools, "sed"))
	script := bootstrapFunction(t, source, "parse_options") + "\nparse_options \"$@\"\nprintf '%s\\n' \"$mode\""
	env := []string{"src=" + root, "PATH=" + tools}
	for _, tc := range []struct {
		args            []string
		code            int
		out, diagnostic string
	}{
		{nil, 0, "install\n", ""},
		{[]string{"--force", "--dev", "--uninstall", "--build-only"}, 0, "build\n", ""},
		{[]string{"--build-only", "--uninstall"}, 0, "uninstall\n", ""},
		{[]string{"--help", "--bad"}, 0, help, ""},
		{[]string{"--bad", "--help"}, 2, "", "install.sh: unknown option '--bad' (see --help)\n"},
	} {
		code, out, diagnostic := bootstrapCall(t, script, env, tc.args)
		if code != tc.code || out != tc.out || diagnostic != tc.diagnostic {
			t.Errorf("options %v: %d, %q, %q", tc.args, code, out, diagnostic)
		}
	}
}

func TestBootstrapChoosesOnlyTheGeneratedNativeCapability(t *testing.T) {
	f := newFixture(t)
	beam, marker := f.srcPath(beamRel), f.srcPath(expectedCapability)
	writeFile(t, beam, "dummy binary\n", 0o755)
	if err := os.MkdirAll(filepath.Dir(marker), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(beam, marker); err != nil {
		t.Fatal(err)
	}
	tools := filepath.Join(filepath.Dir(f.src), "tools")
	if err := os.Mkdir(tools, 0o700); err != nil {
		t.Fatal(err)
	}
	find, err := exec.LookPath("find")
	if err != nil {
		t.Fatal(err)
	}
	symlink(t, find, filepath.Join(tools, "find"))
	source := bootstrapSource(t)
	script := bootstrapFunction(t, source, "secure_installer_dir") + bootstrapFunction(t, source, "native_installer") + bootstrapFunction(t, source, "installer_route") + "\ninstaller_route"
	check := func(mode, want string) {
		t.Helper()
		env := []string{"PATH=" + tools, "BEAM=" + beam, "INSTALLER=" + marker, "installer_dir=" + filepath.Dir(marker), "mode=" + mode}
		code, out, diagnostic := bootstrapCall(t, script, env, nil)
		if code != 0 || out != want+"\n" || diagnostic != "" {
			t.Errorf("route %s: %d, %q, %q, want %q", mode, code, out, diagnostic, want)
		}
	}
	check("uninstall", "native")
	for _, perm := range []os.FileMode{0o770, 0o707} {
		if err := os.Chmod(filepath.Dir(marker), perm); err != nil {
			t.Fatal(err)
		}
		check("uninstall", "missing-go")
	}
	if err := os.Chmod(filepath.Dir(marker), 0o755); err != nil {
		t.Fatal(err)
	}
	check("uninstall", "native")
	check("build", "missing-go")
	check("install", "missing-go")
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	writeFile(t, marker, "foreign executable\n", 0o755)
	check("uninstall", "missing-go")
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	symlink(t, beam, marker)
	check("uninstall", "missing-go")
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Dir(marker)); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(filepath.Dir(f.src), "foreign")
	if err := os.Mkdir(foreign, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(beam, filepath.Join(foreign, "beam")); err != nil {
		t.Fatal(err)
	}
	symlink(t, foreign, filepath.Dir(marker))
	check("uninstall", "missing-go")
	writeFile(t, filepath.Join(tools, "go"), "not run by route\n", 0o755)
	check("uninstall", "build")
	check("install", "build")
}

func TestBootstrapCompilerFailureAndAtomicOldBinary(t *testing.T) {
	f := newFixture(t)
	tools, bootstrap := filepath.Join(filepath.Dir(f.src), "tools"), filepath.Join(filepath.Dir(f.src), "bootstrap")
	if err := os.Mkdir(bootstrap, 0o700); err != nil {
		t.Fatal(err)
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(tools, "go"), "#!"+sh+"\n"+`[ "$1" = build ] && [ "$2" = -trimpath ] && [ "$3" = -o ] && [ "$4" = "$bootstrap/beam" ] && [ "$5" = ./cmd/rimokon ] && [ "$PWD" = "$src/core" ] || exit 64
printf 'dummy bootstrap\n' > "$4"
if [ "$FAIL_BUILD" = 1 ]; then printf 'dummy compiler failure\n' >&2; exit 7; fi
`, 0o755)
	bootstrapFixtureTools(t, filepath.Dir(f.src), "mktemp", "mkfifo", "sleep")
	source := bootstrapSource(t)
	script := bootstrapFunction(t, source, "build_failed") + bootstrapFunction(t, source, "run_child") + bootstrapFunction(t, source, "build_installer") + "\nbuild_installer"
	beam := f.srcPath(beamRel)
	writeFile(t, beam, "old rimokon\n", 0o755)
	for _, fail := range []bool{false, true} {
		flag := "0"
		if fail {
			flag = "1"
		}
		env := []string{"PATH=" + tools, "src=" + f.src, "BEAM=" + beam, "bootstrap=" + bootstrap, "mode=install", "FAIL_BUILD=" + flag}
		code, out, diagnostic := bootstrapCall(t, script, env, nil)
		if !fail {
			if code != 0 || out+diagnostic != "" {
				t.Errorf("bootstrap build: %d, %q, %q", code, out, diagnostic)
			}
			wantFile(t, filepath.Join(bootstrap, "beam"), "dummy bootstrap\n")
		} else {
			want := "dummy compiler failure\ninstall.sh: couldn't build Rimokon (go's errors are above), so this update wasn't applied: the binary and the install from before stay; Rimokon needs Go 1.24 or newer\n"
			if code != 1 || out != "" || diagnostic != want {
				t.Errorf("failed bootstrap: %d, %q, %q", code, out, diagnostic)
			}
		}
		wantFile(t, beam, "old rimokon\n")
	}
	if err := os.Remove(beam); err != nil {
		t.Fatal(err)
	}
	code, _, diagnostic := bootstrapCall(t, script, []string{"PATH=" + tools, "src=" + f.src, "BEAM=" + beam, "bootstrap=" + bootstrap, "mode=build", "FAIL_BUILD=1"}, nil)
	if want := "dummy compiler failure\ninstall.sh: couldn't build Rimokon (go's errors are above), so nothing was installed; Rimokon needs Go 1.24 or newer\n"; code != 1 || diagnostic != want {
		t.Errorf("failed first bootstrap: %d, %q", code, diagnostic)
	}
	wantAbsent(t, beam)
}

func TestBootstrapMissingCompilerDiagnosticsAndDispatch(t *testing.T) {
	source := bootstrapSource(t)
	script := bootstrapFunction(t, source, "missing_compiler") + "\nmissing_compiler"
	for _, mode := range []string{"install", "build", "uninstall"} {
		code, out, diagnostic := bootstrapCall(t, script, []string{"mode=" + mode, "PATH="}, nil)
		if code != 1 || out != "" {
			t.Errorf("missing compiler %s: %d, %q", mode, code, out)
		}
		if mode == "uninstall" {
			if !strings.Contains(diagnostic, "no verified native installer") || !strings.Contains(diagnostic, "Go 1.24") {
				t.Errorf("legacy uninstall transition: %q", diagnostic)
			}
		} else if diagnostic != "install.sh: Rimokon needs Go 1.24 or newer to build Rimokon.\nInstall Go (https://go.dev/dl/, or your distribution's golang package), then run ./install.sh again. Nothing was installed.\n" {
			t.Errorf("missing compiler %s: %q", mode, diagnostic)
		}
	}
	for _, want := range []string{
		`parse_options "$@"`, `case "$(installer_route)" in`,
		fmt.Sprintf(`exec "$INSTALLER" %s "$src" "$invocation_dir" "$@"`, InstallFlag),
		fmt.Sprintf(`"$bootstrap/beam" %s "$src" "$invocation_dir" "$@"`, InstallBuiltFlag),
		`trap 'rm -rf -- "$bootstrap"' EXIT`,
	} {
		if !strings.Contains(source, want) {
			t.Errorf("bootstrap dispatch lacks %q", want)
		}
	}
}

// TestBootstrapSignalFixture is a separate process only when explicitly
// selected by the parent test. The receipt is written after signal.Notify, and
// the cleanup receipt only after the test-controlled release.
const bootstrapSignalFixture = "RIMOKON_BOOTSTRAP_SIGNAL_FIXTURE"

func TestBootstrapSignalFixture(t *testing.T) {
	mode := os.Getenv(bootstrapSignalFixture)
	if mode == "" {
		t.Skip("subprocess fixture")
	}
	root := os.Getenv("RIMOKON_BOOTSTRAP_SIGNAL_ROOT")
	if mode == "leader" || strings.HasPrefix(mode, "leader-detached") {
		if err := os.WriteFile(filepath.Join(root, "leader"), []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		child := exec.Command(testExecutable(t), "-test.run=^TestBootstrapSignalFixture$")
		child.Env = append(os.Environ(), bootstrapSignalFixture+"=worker")
		if mode != "leader" {
			child.Env = append(child.Env, bootstrapSignalFixture+"=detached")
			child.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		}
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		if mode == "leader-detached-normal" {
			return
		}
		if err := child.Wait(); err != nil {
			t.Fatal(err)
		}
		return
	}
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(interrupts)
	if err := os.WriteFile(filepath.Join(root, "ready"), []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if mode == "detached" {
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			select {
			case <-interrupts:
				writeFile(t, filepath.Join(root, "ack"), "unexpected signal\n", 0o600)
				t.Fatal("detached fixture was signalled")
			default:
			}
			if _, err := os.Stat(filepath.Join(root, "release")); err == nil {
				writeFile(t, filepath.Join(root, "cleaned"), "released\n", 0o600)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("detached fixture was never released")
	}
	var sig os.Signal
	select {
	case sig = <-interrupts:
	case <-time.After(8 * time.Second):
		t.Fatal("fixture did not receive forwarded signal")
	}
	if err := os.WriteFile(filepath.Join(root, "ack"), []byte(strconv.Itoa(int(sig.(syscall.Signal)))+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(filepath.Join(root, "release")); err == nil {
			if err := os.WriteFile(filepath.Join(root, "cleaned"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			fmt.Fprintln(os.Stderr, "fixture cleanup diagnostic")
			if os.Getenv("RIMOKON_INSTALLER_EXIT_ZERO") != "1" {
				os.Exit(128 + int(sig.(syscall.Signal)))
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("fixture cleanup was never released")
}

func bootstrapFixtureTools(t *testing.T, root string, names ...string) string {
	t.Helper()
	tools := filepath.Join(root, "tools")
	for _, name := range names {
		path, err := exec.LookPath(name)
		// The real snapshot utility is optional at runtime. Hermetic package
		// checks without ps exercise the bounded no-snapshot fallback.
		if name == "ps" && errors.Is(err, exec.ErrNotFound) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		symlink(t, path, filepath.Join(tools, name))
	}
	return tools
}

func bootstrapStopped(pid int) bool {
	return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) || processIsZombie(pid)
}

func waitBootstrapStopped(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !bootstrapStopped(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("fixture process %d is still running", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestBootstrapParentSignalWaitsForChild(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	script := bootstrapFunction(t, bootstrapSource(t), "run_child") + "\nrun_child \"$directory\" \"$child_tool\" '-test.run=^TestBootstrapSignalFixture$'"
	for _, tc := range []struct {
		name, mode, returnZero string
		sig, second            syscall.Signal
		ignore, defaultWorker  bool
		psMode                 string
	}{
		{name: "term", mode: "direct", sig: syscall.SIGTERM},
		{name: "hup", mode: "direct", sig: syscall.SIGHUP},
		{name: "int", mode: "direct", sig: syscall.SIGINT},
		{name: "child-exits-zero", mode: "direct", returnZero: "1", sig: syscall.SIGTERM},
		{name: "first-signal-preserved", mode: "direct", sig: syscall.SIGTERM, second: syscall.SIGINT},
		{name: "worker-outlives-compiler", mode: "leader", sig: syscall.SIGTERM},
		{name: "ignoring-worker-bounded", mode: "leader", sig: syscall.SIGTERM, ignore: true},
		{name: "ignoring-compiler-bounded", mode: "direct", sig: syscall.SIGTERM, ignore: true},
		{name: "ps-failure-bounded", mode: "leader", sig: syscall.SIGTERM, ignore: true, psMode: "fail"},
		{name: "ps-hang-bounded", mode: "leader", sig: syscall.SIGTERM, ignore: true, psMode: "hang"},
		{name: "ps-malformed-keeps-grace", mode: "leader", sig: syscall.SIGTERM, psMode: "malformed"},
		{name: "ps-absent-keeps-grace", mode: "leader", sig: syscall.SIGTERM, psMode: "absent"},
		{name: "ps-absent-bounded", mode: "leader", sig: syscall.SIGTERM, ignore: true, psMode: "absent"},
		{name: "non-notifying-compiler-and-worker", sig: syscall.SIGINT, defaultWorker: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			ready, cleaned, release := filepath.Join(root, "ready"), filepath.Join(root, "cleaned"), filepath.Join(root, "release")
			tools := bootstrapFixtureTools(t, root, "mktemp", "mkfifo", "ps", "sleep")
			if tc.psMode != "" {
				if err := os.Remove(filepath.Join(tools, "ps")); err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
			}
			if tc.psMode != "" && tc.psMode != "absent" {
				sh, err := exec.LookPath("sh")
				if err != nil {
					t.Fatal(err)
				}
				writeFile(t, filepath.Join(tools, "ps"), "#!"+sh+"\n"+`[ "$*" = '-ax -o pid= -o pgid= -o stat=' ] || exit 64
[ "$PS_MODE" != fail ] || exit 7
if [ "$PS_MODE" = malformed ]; then printf '1 0 S\n'; exit 0; fi
printf '%s\n' "$$" > "$PS_RECEIPT"
n=0
while [ "$n" -lt 120 ]; do sleep 0.1; n=$((n + 1)); done
exit 7
`, 0o755)
			}
			workerPID := 0
			t.Cleanup(func() {
				_ = os.WriteFile(release, nil, 0o600)
				if workerPID > 0 {
					waitBootstrapStopped(t, workerPID)
				}
			})
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bash, "--noprofile", "--norc", "-euo", "pipefail", "-c", script, "fixture")
			cmd.Env = []string{"PATH=" + tools, "HOME=" + root, "bootstrap=" + root, "directory=" + root, "child_tool=" + testExecutable(t),
				bootstrapSignalFixture + "=" + tc.mode, "RIMOKON_BOOTSTRAP_SIGNAL_ROOT=" + root,
				"RIMOKON_INSTALLER_EXIT_ZERO=" + tc.returnZero, "RIMOKON_INSTALLER_RECEIPT=" + ready, "RIMOKON_INSTALLER_CLEANED=" + cleaned, "RIMOKON_INSTALLER_RELEASE=" + release,
				"PS_MODE=" + tc.psMode, "PS_RECEIPT=" + filepath.Join(root, "ps.receipt")}
			if tc.defaultWorker {
				cmd.Env = append(cmd.Env, helperMode+"=group-parent")
			}
			// Direct file descriptors make Wait observe the wrapper's real exit;
			// copied output pipes would keep Wait blocked on surviving workers.
			null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer null.Close()
			diagnostic, err := os.Create(filepath.Join(root, "stderr"))
			if err != nil {
				t.Fatal(err)
			}
			defer diagnostic.Close()
			cmd.Stdout, cmd.Stderr = null, diagnostic
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			readReceipt := func(path string) int {
				t.Helper()
				deadline := time.Now().Add(5 * time.Second)
				for {
					if raw, err := os.ReadFile(path); err == nil {
						n, err := strconv.Atoi(strings.TrimSpace(string(raw)))
						if err == nil && n > 0 {
							return n
						}
					}
					select {
					case err := <-done:
						t.Fatalf("wrapper returned before receipt %s: %v", filepath.Base(path), err)
					default:
					}
					if time.Now().After(deadline) {
						t.Fatalf("fixture did not write %s", filepath.Base(path))
					}
					time.Sleep(10 * time.Millisecond)
				}
			}
			workerPID = readReceipt(ready)
			leaderPID := 0
			if tc.mode == "leader" {
				leaderPID = readReceipt(filepath.Join(root, "leader"))
			}
			// Signal only the wrapper, never its process group.
			if err := cmd.Process.Signal(tc.sig); err != nil {
				t.Fatal(err)
			}
			if !tc.defaultWorker {
				if got := readReceipt(filepath.Join(root, "ack")); got != int(tc.sig) {
					t.Fatalf("worker received %d, want %d", got, tc.sig)
				}
				if leaderPID != 0 {
					waitBootstrapStopped(t, leaderPID)
				}
				// The fixture has acknowledged the signal but cannot finish
				// cleanup. For a compiler worker its direct leader is gone.
				// Returning now is precisely the original race.
				select {
				case err := <-done:
					t.Fatalf("wrapper returned while signal cleanup was blocked: %v", err)
				case <-time.After(200 * time.Millisecond):
				}
				if tc.second != 0 {
					if err := cmd.Process.Signal(tc.second); err != nil {
						t.Fatal(err)
					}
				}
				if !tc.ignore {
					writeFile(t, release, "release\n", 0o600)
				}
			}
			select {
			case err := <-done:
				var exited *exec.ExitError
				if !errors.As(err, &exited) || exited.ExitCode() != 128+int(tc.sig) {
					t.Errorf("parent status after %v: %v", tc.sig, err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("bootstrap parent did not finish after signal")
			}
			if !tc.ignore && !tc.defaultWorker {
				if _, err := os.Stat(cleaned); err != nil {
					t.Errorf("wrapper returned before cleanup completed: %v", err)
				}
			}
			if tc.ignore {
				wantAbsent(t, cleaned)
			}
			if tc.mode == "direct" && !tc.ignore {
				data, err := os.ReadFile(diagnostic.Name())
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(string(data), "fixture cleanup diagnostic\n") {
					t.Errorf("missing child diagnostic: %q", data)
				}
				if strings.Contains(string(data), "Killed") && strings.Contains(string(data), "set +m") {
					t.Errorf("wrapper dumped its supervisor job: %q", data)
				}
			}
			if tc.psMode == "absent" {
				data, err := os.ReadFile(diagnostic.Name())
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(data), "ps: command not found") {
					t.Errorf("missing snapshot tool was invoked: %q", data)
				}
			}
			if tc.psMode == "hang" {
				data, err := os.ReadFile(filepath.Join(root, "ps.receipt"))
				if err != nil {
					t.Fatal(err)
				}
				pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
				if err != nil || pid <= 0 {
					t.Fatalf("bad ps receipt: %q (%v)", data, err)
				}
				waitBootstrapStopped(t, pid)
			}
			waitBootstrapStopped(t, workerPID)
		})
	}
}

func TestBootstrapCancellationBeforeGroupLaunch(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	tools := bootstrapFixtureTools(t, root, "mktemp", "mkfifo", "ps", "sleep")
	ready, release, ran := filepath.Join(root, "ready"), filepath.Join(root, "release"), filepath.Join(root, "ran")
	seen := filepath.Join(root, "signal-seen")
	compiler := filepath.Join(root, "compiler")
	writeFile(t, compiler, "#!"+sh+"\n: > \"$ran\"\n", 0o755)
	// Pause exactly after the wrapper installed its signal handlers, before
	// it enables job control and spawns the private group. No production hook.
	script := `set() {
  if [[ $1 == -m ]]; then
    : > "$ready"
    while [[ ! -e $release ]]; do
      if (( interrupted )); then : > "$seen"; fi
      sleep 0.02
    done
  fi
  builtin set "$@"
}

` + bootstrapFunction(t, bootstrapSource(t), "run_child") + "\nrun_child \"$directory\" \"$compiler\""
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bash, "--noprofile", "--norc", "-euo", "pipefail", "-c", script, "fixture")
	cmd.Env = []string{"PATH=" + tools, "HOME=" + root, "bootstrap=" + root, "directory=" + root, "compiler=" + compiler,
		"ready=" + ready, "release=" + release, "ran=" + ran, "seen=" + seen}
	var diagnostic bytes.Buffer
	cmd.Stderr = &diagnostic
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o600) })
	waitFor := func(check func() bool) {
		t.Helper()
		deadline := time.Now().Add(4 * time.Second)
		for !check() {
			select {
			case err := <-done:
				t.Fatalf("wrapper exited before startup barrier: %v, %s", err, diagnostic.String())
			default:
			}
			if time.Now().After(deadline) {
				t.Fatal("wrapper did not reach startup barrier")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	waitFor(func() bool { _, err := os.Stat(ready); return err == nil })
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	waitFor(func() bool { _, err := os.Stat(seen); return err == nil })
	writeFile(t, release, "release\n", 0o600)
	select {
	case err := <-done:
		var exited *exec.ExitError
		if !errors.As(err, &exited) || exited.ExitCode() != 143 {
			t.Errorf("startup cancellation status: %v, %s", err, diagnostic.String())
		}
	case <-time.After(4 * time.Second):
		t.Fatal("canceled startup did not finish")
	}
	wantAbsent(t, ran)
}

func TestBootstrapLeavesDetachedGroupsAlone(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	script := bootstrapFunction(t, bootstrapSource(t), "run_child") + "\nrun_child \"$directory\" \"$child_tool\" '-test.run=^TestBootstrapSignalFixture$'"
	for _, tc := range []struct {
		name, mode string
		noPS       bool
	}{
		{name: "leader-detached", mode: "leader-detached"},
		{name: "leader-detached-normal", mode: "leader-detached-normal"},
		{name: "leader-detached-no-ps", mode: "leader-detached", noPS: true},
		{name: "leader-detached-normal-no-ps", mode: "leader-detached-normal", noPS: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mode := tc.mode
			root := t.TempDir()
			tools := bootstrapFixtureTools(t, root, "mktemp", "mkfifo", "ps", "sleep")
			if tc.noPS {
				if err := os.Remove(filepath.Join(tools, "ps")); err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
			}
			pid := 0
			defer func() {
				writeFile(t, filepath.Join(root, "release"), "release\n", 0o600)
				if pid > 0 {
					waitBootstrapStopped(t, pid)
				}
			}()
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bash, "--noprofile", "--norc", "-euo", "pipefail", "-c", script, "fixture")
			cmd.Env = []string{"PATH=" + tools, "HOME=" + root, "bootstrap=" + root, "directory=" + root, "child_tool=" + testExecutable(t),
				bootstrapSignalFixture + "=" + mode, "RIMOKON_BOOTSTRAP_SIGNAL_ROOT=" + root}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			deadline := time.Now().Add(4 * time.Second)
			for pid == 0 {
				if data, err := os.ReadFile(filepath.Join(root, "ready")); err == nil {
					pid, _ = strconv.Atoi(strings.TrimSpace(string(data)))
				}
				if time.Now().After(deadline) {
					t.Fatal("detached worker did not become ready")
				}
				time.Sleep(10 * time.Millisecond)
			}
			if mode == "leader-detached" {
				if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case err := <-done:
				if mode == "leader-detached" {
					var exited *exec.ExitError
					if !errors.As(err, &exited) || exited.ExitCode() != 143 {
						t.Errorf("detached case exit: %v", err)
					}
				} else if err != nil {
					t.Errorf("ordinary command exit: %v", err)
				}
			case <-time.After(4 * time.Second):
				t.Fatal("wrapper waited for an unrelated process group")
			}
			if bootstrapStopped(pid) {
				t.Error("wrapper stopped a detached process group")
			}
			wantAbsent(t, filepath.Join(root, "ack"))
		})
	}
}

func TestBootstrapRefusesUnverifiedProcessGroup(t *testing.T) {
	for _, mock := range []string{
		`jobs() { printf '0\n'; }`,
		`kill() { if [[ $1 == -0 && $2 == -- ]]; then return 1; fi; builtin kill "$@"; }`,
	} {
		root := t.TempDir()
		tools := bootstrapFixtureTools(t, root, "mktemp", "mkfifo", "sleep", "ps")
		sh, err := exec.LookPath("sh")
		if err != nil {
			t.Fatal(err)
		}
		child := filepath.Join(root, "child")
		writeFile(t, child, "#!"+sh+"\n: > \"$ran\"\n", 0o755)
		ran := filepath.Join(root, "ran")
		script := mock + "\n" + bootstrapFunction(t, bootstrapSource(t), "run_child") + "\nrun_child \"$directory\" \"$child_tool\""
		code, out, diagnostic := bootstrapCall(t, script, []string{"PATH=" + tools, "HOME=" + root, "bootstrap=" + root,
			"directory=" + root, "child_tool=" + child, "ran=" + ran}, nil)
		if code != 1 || out != "" || !strings.Contains(diagnostic, "couldn't supervise the compiler process group") {
			t.Errorf("unverified group: %d, %q, %q", code, out, diagnostic)
		}
		wantAbsent(t, ran)
	}
}
