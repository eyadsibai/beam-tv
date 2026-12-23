package installer

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Execute only the source's build/handoff stanza with a synthetic compiler
// that emits a receipt-writing executable. Never run the actual installer.
func TestBootstrapStagesExecutableInCheckout(t *testing.T) {
	for _, tc := range []struct {
		name, tempDir string
		fail          string
		wantCode      int
	}{
		{name: "relative TMPDIR", tempDir: "relative"},
		{name: "external TMPDIR", tempDir: "external"},
		{name: "noexec TMPDIR", tempDir: "noexec"},
		{name: "failed compiler", tempDir: "external", fail: "build", wantCode: 1},
		{name: "failed launcher", tempDir: "relative", fail: "launch", wantCode: 9},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			caller := filepath.Join(filepath.Dir(f.src), "other invocation")
			for _, dir := range []string{filepath.Join(caller, "tmp"), f.srcPath("core/tmp")} {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			tmp, wantTmp := "tmp", filepath.Join(caller, "tmp")
			if tc.tempDir == "external" {
				tmp = filepath.Join(filepath.Dir(f.src), "outside temporary")
				if err := os.Mkdir(tmp, 0o700); err != nil {
					t.Fatal(err)
				}
				wantTmp = tmp
			} else if tc.tempDir == "noexec" {
				// The source's absolute staging invariant is tested on every
				// platform above. A sealed Linux run may also supply a private
				// noexec mount to verify the actual exec permission boundary.
				base := os.Getenv("RIMOKON_INSTALLER_TEST_NOEXEC_DIR")
				if base == "" {
					t.Skip("needs a private noexec temporary mount")
				}
				var err error
				tmp, err = os.MkdirTemp(base, "bootstrap-")
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.RemoveAll(tmp) })
				probe := filepath.Join(tmp, "probe")
				writeFile(t, probe, "#!/bin/sh\nexit 0\n", 0o700)
				if err := exec.CommandContext(t.Context(), probe).Run(); !errors.Is(err, os.ErrPermission) {
					t.Fatalf("test mount is not noexec: %v", err)
				}
				wantTmp = tmp
			}
			stage, build, launch, code, diagnostic := fixtureBootstrapHandoff(t, f, caller, tmp, tc.fail)
			if code != tc.wantCode {
				t.Fatalf("handoff exit %d, want %d: %s\ncompiler receipt: %s", code, tc.wantCode, diagnostic, build)
			}
			if !filepath.IsAbs(stage) || filepath.Dir(filepath.Dir(stage)) != f.srcPath(capabilityDir) || !strings.HasPrefix(filepath.Base(filepath.Dir(stage)), "bootstrap.") {
				t.Errorf("compiler output must be in the private checkout bootstrap directory: %q", stage)
			}
			if want := stage + "\n" + f.srcPath("core") + "\n" + wantTmp + "\n"; build != want {
				t.Errorf("compiler receipt: %q, want %q", build, want)
			}
			if tc.fail == "build" {
				if launch != "" {
					t.Errorf("failed compiler launched: %q", launch)
				}
			} else if want := stage + "\n" + caller + "\n" + InstallBuiltFlag + "\n" + f.src + "\n" + caller + "\n--build-only\n"; launch != want {
				t.Errorf("launch receipt: %q, want %q", launch, want)
			}
			if filepath.IsAbs(stage) {
				wantAbsent(t, filepath.Dir(stage))
			}
			info, err := os.Stat(f.srcPath(capabilityDir))
			if err != nil || info.Mode().Perm() != 0o700 {
				t.Errorf("bootstrap capability directory must be private: %v (%v)", info, err)
			}
			wantFile(t, f.srcPath(beamRel), "old rimokon\n")
			wantAbsent(t, f.homePath(".local"))
		})
	}
}

func TestBootstrapRefusesForeignStagingDirectory(t *testing.T) {
	for _, kind := range []string{"symlink", "file", "group-writable", "other-writable"} {
		t.Run(kind, func(t *testing.T) {
			f := newFixture(t)
			caller := filepath.Dir(f.src)
			tmp := filepath.Join(caller, "tmp")
			if err := os.Mkdir(tmp, 0o700); err != nil {
				t.Fatal(err)
			}
			outside := filepath.Join(caller, "foreign")
			writeFile(t, filepath.Join(outside, "keep"), "foreign\n", 0o600)
			dir := f.srcPath(capabilityDir)
			switch kind {
			case "symlink":
				symlink(t, outside, dir)
			case "file":
				writeFile(t, dir, "foreign directory entry\n", 0o600)
			default:
				writeFile(t, filepath.Join(dir, "keep"), "foreign directory entry\n", 0o600)
				mode := os.FileMode(0o770)
				if kind == "other-writable" {
					mode = 0o707
				}
				if err := os.Chmod(dir, mode); err != nil {
					t.Fatal(err)
				}
			}
			_, build, launch, code, diagnostic := fixtureBootstrapHandoff(t, f, caller, tmp, "")
			if code != 1 || build != "" || launch != "" || !strings.Contains(diagnostic, "couldn't build Rimokon") {
				t.Errorf("unsafe staging wasn't refused before compile: %d, build %q, launch %q, diagnostic %q", code, build, launch, diagnostic)
			}
			switch kind {
			case "symlink":
				wantLink(t, dir, outside)
			case "file":
				wantFile(t, dir, "foreign directory entry\n")
			default:
				wantFile(t, filepath.Join(dir, "keep"), "foreign directory entry\n")
			}
			entries, err := os.ReadDir(outside)
			if err != nil || len(entries) != 1 || entries[0].Name() != "keep" {
				t.Fatalf("foreign directory changed: %v (%v)", entries, err)
			}
			wantFile(t, filepath.Join(outside, "keep"), "foreign\n")
			wantFile(t, f.srcPath(beamRel), "old rimokon\n")
		})
	}
}

func TestBootstrapSelectsMatchingPendingCapability(t *testing.T) {
	f := newFixture(t)
	beam, marker := f.srcPath(beamRel), f.srcPath(CapabilityRel)
	writeFile(t, beam, "new rimokon\n", 0o755)
	writeFile(t, marker, "old rimokon\n", 0o755)
	next := marker + ".next"
	if err := os.Link(beam, next); err != nil {
		t.Fatal(err)
	}
	tools := t.TempDir()
	find, err := exec.LookPath("find")
	if err != nil {
		t.Fatal(err)
	}
	symlink(t, find, filepath.Join(tools, "find"))
	source := bootstrapSource(t)
	script := bootstrapFunction(t, source, "secure_installer_dir") + bootstrapFunction(t, source, "native_installer") + bootstrapFunction(t, source, "installer_route") + "\ninstaller_route"
	check := func(mode, want string) {
		t.Helper()
		code, out, diagnostic := bootstrapCall(t, script, []string{"PATH=" + tools, "BEAM=" + beam, "INSTALLER=" + marker,
			"installer_dir=" + filepath.Dir(marker), "mode=" + mode}, nil)
		if code != 0 || out != want+"\n" || diagnostic != "" {
			t.Errorf("route %s: %d, %q, %q, want %q", mode, code, out, diagnostic, want)
		}
	}
	check("uninstall", "native-next")
	for _, mode := range []os.FileMode{0o770, 0o707} {
		if err := os.Chmod(filepath.Dir(marker), mode); err != nil {
			t.Fatal(err)
		}
		check("uninstall", "missing-go")
	}
	if err := os.Chmod(filepath.Dir(marker), 0o755); err != nil {
		t.Fatal(err)
	}
	check("uninstall", "native-next")
	check("build", "missing-go")
	check("install", "missing-go")
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(beam, marker); err != nil {
		t.Fatal(err)
	}
	check("uninstall", "native")
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	check("uninstall", "native-next")
	if err := os.Remove(next); err != nil {
		t.Fatal(err)
	}
	symlink(t, beam, next)
	check("uninstall", "missing-go")
	if err := os.Remove(next); err != nil {
		t.Fatal(err)
	}
	writeFile(t, next, "foreign\n", 0o755)
	check("uninstall", "missing-go")
	if !strings.Contains(source, `native-next) exec "$INSTALLER.next" `+InstallFlag+` "$src" "$invocation_dir" "$@"`) {
		t.Error("pending route must exec the exact matching alternate capability")
	}
}

func fixtureBootstrapHandoff(t *testing.T, f *fixture, caller, tmp, fail string) (stage, build, launch string, code int, diagnostic string) {
	t.Helper()
	tools := filepath.Join(filepath.Dir(f.src), "tools")
	for _, name := range []string{"mkdir", "mktemp", "rm", "chmod", "cat", "find", "mkfifo", "sleep"} {
		path, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		symlink(t, path, filepath.Join(tools, name))
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	buildReceipt, launchReceipt := filepath.Join(caller, "compiled"), filepath.Join(caller, "launched")
	writeFile(t, filepath.Join(tools, "go"), "#!"+sh+"\n"+`[ "$1" = build ] && [ "$2" = -trimpath ] && [ "$3" = -o ] && [ "$5" = ./cmd/rimokon ] || exit 64
mkdir -p "${4%/*}"
printf '%s\n' "$4" "$PWD" "$TMPDIR" > "$BUILD_RECEIPT"
printf '#!%s\n' "$FIXTURE_SH" > "$4"
cat >> "$4" <<'DUMMY'
printf '%s\n' "$0" "$PWD" "$@" > "$LAUNCH_RECEIPT"
if [ "$FAIL_STAGE" = launch ]; then exit 9; fi
DUMMY
chmod 700 "$4"
if [ "$FAIL_STAGE" = build ]; then exit 7; fi
`, 0o755)
	writeFile(t, f.srcPath(beamRel), "old rimokon\n", 0o755)
	source := bootstrapSource(t)
	start := strings.Index(source, "\n# Compile the current source once.")
	if start < 0 {
		t.Fatal("missing bootstrap build/handoff stanza")
	}
	script := bootstrapFunction(t, source, "secure_installer_dir") + bootstrapFunction(t, source, "build_failed") + bootstrapFunction(t, source, "run_child") + bootstrapFunction(t, source, "build_installer") + source[start:]
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bash, "--noprofile", "--norc", "-euo", "pipefail", "-c", "umask 000\n"+script, "fixture", "--build-only")
	cmd.Dir = caller
	cmd.Env = []string{"PATH=" + tools, "HOME=" + f.home, "TMPDIR=" + tmp, "BEAM_NO_DISCOVERY=1",
		"src=" + f.src, "BEAM=" + f.srcPath(beamRel), "installer_dir=" + f.srcPath(capabilityDir), "mode=build", "invocation_dir=" + caller,
		"BUILD_RECEIPT=" + buildReceipt, "LAUNCH_RECEIPT=" + launchReceipt, "FIXTURE_SH=" + sh, "FAIL_STAGE=" + fail}
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	err = cmd.Run()
	if cmd.ProcessState == nil || ctx.Err() != nil {
		t.Fatalf("fixture bootstrap: %v (%v)", err, ctx.Err())
	}
	if out.Len() != 0 {
		t.Errorf("unexpected fixture output: %q", out.String())
	}
	read := func(path string) string {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return string(b)
	}
	build, launch = read(buildReceipt), read(launchReceipt)
	stage, _, _ = strings.Cut(build, "\n")
	return stage, build, launch, cmd.ProcessState.ExitCode(), stderr.String()
}
