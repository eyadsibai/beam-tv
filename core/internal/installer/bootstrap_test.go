package installer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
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
	writeFile(t, filepath.Join(tools, "go"), "#!"+sh+"\n"+`[ "$1" = build ] && [ "$2" = -trimpath ] && [ "$3" = -o ] && [ "$4" = "$bootstrap/beam" ] && [ "$5" = ./cmd/beam ] && [ "$PWD" = "$src/core" ] || exit 64
printf 'dummy bootstrap\n' > "$4"
if [ "$FAIL_BUILD" = 1 ]; then printf 'dummy compiler failure\n' >&2; exit 7; fi
`, 0o755)
	source := bootstrapSource(t)
	script := bootstrapFunction(t, source, "build_failed") + bootstrapFunction(t, source, "run_child") + bootstrapFunction(t, source, "build_installer") + "\nbuild_installer"
	beam := f.srcPath(beamRel)
	writeFile(t, beam, "old beam\n", 0o755)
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
			want := "dummy compiler failure\ninstall.sh: couldn't build Beam (go's errors are above), so this update wasn't applied: the binary and the install from before stay; Beam needs Go 1.24 or newer\n"
			if code != 1 || out != "" || diagnostic != want {
				t.Errorf("failed bootstrap: %d, %q, %q", code, out, diagnostic)
			}
		}
		wantFile(t, beam, "old beam\n")
	}
	if err := os.Remove(beam); err != nil {
		t.Fatal(err)
	}
	code, _, diagnostic := bootstrapCall(t, script, []string{"PATH=" + tools, "src=" + f.src, "BEAM=" + beam, "bootstrap=" + bootstrap, "mode=build", "FAIL_BUILD=1"}, nil)
	if want := "dummy compiler failure\ninstall.sh: couldn't build Beam (go's errors are above), so nothing was installed; Beam needs Go 1.24 or newer\n"; code != 1 || diagnostic != want {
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
		} else if diagnostic != "install.sh: Beam needs Go 1.24 or newer to build Beam.\nInstall Go (https://go.dev/dl/, or your distribution's golang package), then run ./install.sh again. Nothing was installed.\n" {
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

func TestBootstrapParentSignalWaitsForChild(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	script := bootstrapFunction(t, bootstrapSource(t), "run_child") + "\nrun_child \"$directory\" \"$child_tool\""
	for _, tc := range []struct {
		name, mode, returnZero string
		sig                    syscall.Signal
	}{
		{"term", "bootstrap-child", "", syscall.SIGTERM},
		{"hup", "bootstrap-child", "", syscall.SIGHUP},
		{"int", "bootstrap-child", "", syscall.SIGINT},
		{"child-exits-zero", "bootstrap-child", "1", syscall.SIGTERM},
		{"non-notifying-compiler-and-worker", "group-parent", "", syscall.SIGINT},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			ready, cleaned, release := filepath.Join(root, "ready"), filepath.Join(root, "cleaned"), filepath.Join(root, "release")
			t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o600) })
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bash, "--noprofile", "--norc", "-euo", "pipefail", "-c", script, "fixture")
			cmd.Env = []string{"PATH=", "directory=" + root, "child_tool=" + testExecutable(t), helperMode + "=" + tc.mode,
				"BEAM_INSTALLER_EXIT_ZERO=" + tc.returnZero, "BEAM_INSTALLER_RECEIPT=" + ready, "BEAM_INSTALLER_CLEANED=" + cleaned, "BEAM_INSTALLER_RELEASE=" + release}
			cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			deadline := time.Now().Add(5 * time.Second)
			workerPID := 0
			for {
				if tc.mode == "group-parent" {
					if raw, err := os.ReadFile(ready); err == nil {
						workerPID, _ = strconv.Atoi(string(raw))
						if workerPID > 0 {
							break
						}
					}
				} else if _, err := os.Stat(ready); err == nil {
					break
				}
				select {
				case err := <-done:
					t.Fatalf("dummy bootstrap child did not start: %v", err)
				default:
				}
				if time.Now().After(deadline) {
					t.Fatal("dummy bootstrap child did not become ready")
				}
				time.Sleep(10 * time.Millisecond)
			}
			// Deliberately send the signal only to the Bash parent, never to
			// the process group. The child must receive the forwarding and
			// finish its cleanup before the parent returns.
			if err := cmd.Process.Signal(tc.sig); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				var exited *exec.ExitError
				if !errors.As(err, &exited) || exited.ExitCode() != 128+int(tc.sig) {
					t.Errorf("parent status after %v: %v", tc.sig, err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("bootstrap parent did not finish after signal")
			}
			if tc.mode == "bootstrap-child" {
				if _, err := os.Stat(cleaned); err != nil {
					t.Errorf("parent exited before the dummy child handled %v: %v", tc.sig, err)
				}
			} else {
				deadline := time.Now().Add(2 * time.Second)
				for time.Now().Before(deadline) {
					if errors.Is(syscall.Kill(workerPID, 0), syscall.ESRCH) || processIsZombie(workerPID) {
						return
					}
					time.Sleep(10 * time.Millisecond)
				}
				t.Fatal("bootstrap left the dummy compiler worker running")
			}
		})
	}
}
