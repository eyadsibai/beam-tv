package installer

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestInstallerPrivateProtocolAndRefusals(t *testing.T) {
	var out, diagnostic bytes.Buffer
	if handled, code := Dispatch(t.Context(), []string{"help"}, nil, "", nil, &out, &diagnostic); handled || code != 0 || out.Len()+diagnostic.Len() != 0 {
		t.Fatalf("ordinary command was intercepted: %v, %d", handled, code)
	}
	if handled, code := Dispatch(t.Context(), []string{ProtocolFlag}, nil, "", nil, &out, &diagnostic); !handled || code != 0 || out.String() != Protocol+"\n" || diagnostic.Len() != 0 {
		t.Fatalf("probe: %v, %d, %q, %q", handled, code, out.String(), diagnostic.String())
	}
	out.Reset()
	for _, args := range [][]string{{ProtocolFlag, "extra"}, {InstallFlag}, {InstallFlag, "relative", "/caller"}, {InstallFlag, "/source", "relative"}} {
		diagnostic.Reset()
		if handled, code := Dispatch(t.Context(), args, nil, "", nil, &out, &diagnostic); !handled || code != 2 || diagnostic.Len() == 0 || out.Len() != 0 {
			t.Errorf("private refusal %v: %v, %d, %q, %q", args, handled, code, out.String(), diagnostic.String())
		}
	}
}

func TestInstallerPrivateBuildUsesActualDummyToolAndNoConfigDiscovery(t *testing.T) {
	f := newFixture(t)
	tools, caller := filepath.Join(filepath.Dir(f.src), "dummy-tools"), filepath.Join(filepath.Dir(f.src), "caller")
	if err := os.Mkdir(caller, 0o700); err != nil {
		t.Fatal(err)
	}
	symlink(t, testExecutable(t), filepath.Join(tools, "go"))
	receipt := filepath.Join(filepath.Dir(f.src), "receipt")
	settings := f.homePath(".config/beam/config.toml")
	writeFile(t, settings, "default = [\n", 0o600)
	env := []string{helperMode + "=build", "PATH=" + tools, "HOME=" + f.home, "RIMOKON_INSTALLER_RECEIPT=" + receipt, "BEAM_NO_DISCOVERY=0"}
	args := []string{InstallFlag, f.src, caller, "--build-only"}
	var out, diagnostic bytes.Buffer
	if handled, code := Dispatch(t.Context(), args, env, "", nil, &out, &diagnostic); !handled || code != 0 || out.String() != "built rimokon\n" || diagnostic.Len() != 0 {
		t.Fatalf("dummy build: %v, %d, %q, %q", handled, code, out.String(), diagnostic.String())
	}
	wantFile(t, receipt, f.srcPath("core")+"\n"+f.srcPath("core")+"\n"+f.home+"\n")
	wantFile(t, f.srcPath(beamRel), "dummy rimokon\n")
	wantFile(t, settings, "default = [\n")
	wantAbsent(t, f.homePath(".local"))
	wantAbsent(t, f.srcPath(beamRel+".new"))
	out.Reset()
	diagnostic.Reset()
	if handled, code := Dispatch(t.Context(), args, append(env, "RIMOKON_INSTALLER_BAD_BUILD=1"), "", nil, &out, &diagnostic); !handled || code != 1 || !strings.Contains(diagnostic.String(), "dummy build failed\ninstall.sh: couldn't build Rimokon") || out.Len() != 0 {
		t.Fatalf("failed dummy build: %v, %d, %q, %q", handled, code, out.String(), diagnostic.String())
	}
	wantFile(t, f.srcPath(beamRel), "dummy rimokon\n")
	wantAbsent(t, f.srcPath(beamRel+".new"))
}

func TestInstallerPrivateUninstallNeedsNoGo(t *testing.T) {
	f := newFixture(t)
	writeFile(t, f.srcPath(beamRel), "beam\n", 0o755)
	symlink(t, f.srcPath(beamRel), f.homePath(beamRel))
	settings := f.homePath(".config/beam/config.toml")
	writeFile(t, settings, "# mine\n", 0o600)
	var out, diagnostic bytes.Buffer
	args := []string{InstallFlag, f.src, filepath.Dir(f.src), "--uninstall"}
	if handled, code := Dispatch(t.Context(), args, []string{"HOME=" + f.home, "PATH=" + t.TempDir()}, "", nil, &out, &diagnostic); !handled || code != 0 || !strings.Contains(out.String(), "Uninstalled Rimokon") {
		t.Fatalf("uninstall without compiler: %v, %d, %q, %q", handled, code, out.String(), diagnostic.String())
	}
	// Linux checks for a schedule timer even without a store. With no
	// systemctl available, ordinary uninstall still works and warns.
	if runtime.GOOS == "linux" {
		if !strings.Contains(diagnostic.String(), "systemctl --user stop rimokon-schedule.timer && systemctl --user disable rimokon-schedule.timer") {
			t.Fatalf("missing manual timer instruction: %q", diagnostic.String())
		}
	} else if diagnostic.Len() != 0 {
		t.Fatalf("unexpected uninstall warning: %q", diagnostic.String())
	}
	wantAbsent(t, f.homePath(beamRel))
	wantFile(t, settings, "# mine\n")
	wantFile(t, f.srcPath(beamRel), "beam\n")
}

const expectedCapability = ".local/bin/.beam-installer-v1/beam"

func wantCapability(t *testing.T, f *fixture) {
	t.Helper()
	wantCheckoutCapability(t, f.src)
}

func wantCheckoutCapability(t *testing.T, source string) {
	t.Helper()
	beam, err := os.Stat(filepath.Join(source, beamRel))
	if err != nil {
		t.Fatal(err)
	}
	capable, err := os.Lstat(filepath.Join(source, expectedCapability))
	if err != nil || !capable.Mode().IsRegular() || !os.SameFile(beam, capable) {
		t.Fatalf("capability is not a regular hardlink to the built executable: %v (%v)", capable, err)
	}
}

func TestInstallerNativeCapabilityRunsWithoutGo(t *testing.T) {
	f := newFixture(t)
	tools := filepath.Join(filepath.Dir(f.src), "dummy-tools")
	symlink(t, testExecutable(t), filepath.Join(tools, "go"))
	receipt := filepath.Join(filepath.Dir(f.src), "receipt")
	env := []string{helperMode + "=build", "PATH=" + tools, "HOME=" + f.home, "RIMOKON_INSTALLER_RECEIPT=" + receipt, "RIMOKON_INSTALLER_DUMMY_NATIVE=1"}
	var out, diagnostic bytes.Buffer
	args := []string{InstallFlag, f.src, filepath.Dir(f.src), "--build-only"}
	if handled, code := Dispatch(t.Context(), args, env, "", nil, &out, &diagnostic); !handled || code != 0 {
		t.Fatalf("native dummy build: %v, %d, %q, %q", handled, code, out.String(), diagnostic.String())
	}
	wantCapability(t, f)
	symlink(t, f.srcPath(beamRel), f.homePath(beamRel))
	writeFile(t, f.homePath(".config/beam/config.toml"), "# mine\n", 0o600)
	cmd := exec.Command(f.srcPath(expectedCapability), InstallFlag, f.src, filepath.Dir(f.src), "--uninstall")
	cmd.Env = []string{helperMode + "=native-entry", "HOME=" + f.home, "PATH="}
	if result, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(result), "Uninstalled Rimokon") {
		t.Fatalf("capability uninstall without Go: %q (%v)", result, err)
	}
	wantAbsent(t, f.homePath(beamRel))
	wantFile(t, f.homePath(".config/beam/config.toml"), "# mine\n")
	wantCapability(t, f)
}

func TestInstallerCapabilityFailurePreservesOldBinary(t *testing.T) {
	f := newFixture(t)
	beam := f.srcPath(beamRel)
	writeFile(t, beam, "old rimokon\n", 0o755)
	outside := filepath.Join(filepath.Dir(f.src), "foreign")
	writeFile(t, filepath.Join(outside, "beam"), "foreign\n", 0o600)
	symlink(t, outside, filepath.Dir(f.srcPath(expectedCapability)))
	f.wantCode(1, "--build-only")
	wantFile(t, beam, "old rimokon\n")
	wantFile(t, filepath.Join(outside, "beam"), "foreign\n")
	wantAbsent(t, beam+".new")
	wantLink(t, filepath.Dir(f.srcPath(expectedCapability)), outside)
}

func TestInstallerCapabilityReplacesMarkerSymlinkWithoutFollowingIt(t *testing.T) {
	f := newFixture(t)
	outside := filepath.Join(filepath.Dir(f.src), "foreign")
	writeFile(t, outside, "foreign\n", 0o600)
	symlink(t, outside, f.srcPath(expectedCapability))
	f.wantCode(0, "--build-only")
	wantFile(t, outside, "foreign\n")
	wantCapability(t, f)
}

func TestInstallerCapabilityAndPartialOutputNeverEnterInventory(t *testing.T) {
	f := newFixture(t)
	for _, rel := range []string{expectedCapability, expectedCapability + ".next", capabilityDir + "/build.lock", capabilityDir + "/bootstrap.x/beam"} {
		writeFile(t, f.srcPath(rel), "generated\n", 0o755)
	}
	writeFile(t, f.srcPath(beamRel+".new"), "partial\n", 0o600)
	for _, tracked := range []bool{false, true} {
		f.commands.tools["git"] = tracked
		f.commands.gitRoot = f.src
		f.commands.tracked = []string{expectedCapability, expectedCapability + ".next", capabilityDir + "/build.lock", capabilityDir + "/bootstrap.x/beam", beamRel + ".new", ".local/bin/dlna"}
		files, err := (&session{Environment: f.env}).inventory(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range files.paths {
			if path == beamRel+".new" || strings.HasPrefix(path, filepath.Dir(expectedCapability)+"/") {
				t.Errorf("tracked=%v: generated helper was listed: %q", tracked, path)
			}
		}
	}
}

func TestInstallerCapabilityRollbackWhenBinaryRenameFails(t *testing.T) {
	f := newFixture(t)
	if err := os.Mkdir(f.srcPath(beamRel), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, f.srcPath(expectedCapability), "old capability\n", 0o755)
	f.wantCode(1, "--build-only")
	wantFile(t, f.srcPath(expectedCapability), "old capability\n")
	wantAbsent(t, f.srcPath(beamRel+".new"))
}

func TestInstallerBuiltArtifactDoesNotRunGo(t *testing.T) {
	f := newFixture(t)
	self := testExecutable(t)
	var out, diagnostic bytes.Buffer
	args := []string{InstallBuiltFlag, f.src, filepath.Dir(f.src), "--build-only"}
	if handled, code := Dispatch(t.Context(), args, []string{"PATH="}, self, nil, &out, &diagnostic); !handled || code != 0 || out.String() != "built rimokon\n" || diagnostic.Len() != 0 {
		t.Fatalf("reuse current artifact: %v, %d, %q, %q", handled, code, out.String(), diagnostic.String())
	}
	want, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(f.srcPath(beamRel))
	if err != nil || !bytes.Equal(got, want) {
		t.Errorf("published binary differs from the bootstrap artifact: %v", err)
	}
	wantCapability(t, f)
	wantAbsent(t, f.srcPath(beamRel+".new"))
	entries, err := os.ReadDir(f.home)
	if err != nil || len(entries) != 0 {
		t.Errorf("build-only changed home: %v (%v)", entries, err)
	}
}

func TestInstallerBuiltArtifactInsideArchiveIsNotLinked(t *testing.T) {
	f := newFixture(t)
	bootstrap := f.srcPath(".local/bin/beam-installer.temporary/beam")
	writeFile(t, bootstrap, "synthetic bootstrap\n", 0o755)
	var out, diagnostic bytes.Buffer
	args := []string{InstallBuiltFlag, f.src, filepath.Dir(f.src)}
	if handled, code := Dispatch(t.Context(), args, []string{"PATH=", "HOME=" + f.home}, bootstrap, nil, &out, &diagnostic); !handled || code != 0 {
		t.Fatalf("archive build: %v, %d, %q, %q", handled, code, out.String(), diagnostic.String())
	}
	wantLink(t, f.homePath(beamRel), f.srcPath(beamRel))
	wantAbsent(t, f.homePath(".local/bin/beam-installer.temporary"))
	wantCapability(t, f)
}

// The shell can trust either of the two fixed companion slots only when it is
// a regular hardlink to the current checkout executable. Check the exact
// interrupted publication boundaries without killing or launching Beam.
func wantUsableCompanion(t *testing.T, f *fixture) {
	t.Helper()
	beam, err := os.Lstat(f.srcPath(beamRel))
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{expectedCapability, expectedCapability + ".next"} {
		marker, err := os.Lstat(f.srcPath(rel))
		if err == nil && marker.Mode().IsRegular() && os.SameFile(beam, marker) {
			return
		}
	}
	t.Error("neither installer capability slot matches the published Rimokon")
}

func wantBothCompanions(t *testing.T, f *fixture) {
	t.Helper()
	beam, err := os.Lstat(f.srcPath(beamRel))
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{expectedCapability, expectedCapability + ".next"} {
		info, err := os.Lstat(f.srcPath(rel))
		if err != nil || !info.Mode().IsRegular() || !os.SameFile(beam, info) {
			t.Errorf("companion %s does not match current Beam: %v (%v)", rel, info, err)
		}
	}
}

func TestInstallerCapabilitySurvivesInterruptedPublication(t *testing.T) {
	f := newFixture(t)
	f.wantCode(0, "--build-only")
	stage, beam := f.srcPath(beamRel+".new"), f.srcPath(beamRel)
	state := &session{Environment: f.env}
	writeFile(t, stage, "next rimokon\n", 0o755)
	update, err := state.publishCapability(stage)
	if err != nil {
		t.Fatal(err)
	}
	// A crash before the binary rename must leave the old companion usable.
	wantFile(t, beam, "new rimokon\n")
	wantUsableCompanion(t, f)
	if err := os.Rename(stage, beam); err != nil {
		t.Fatal(err)
	}
	// A crash just after the binary rename must leave the new companion usable.
	wantFile(t, beam, "next rimokon\n")
	wantUsableCompanion(t, f)
	_ = update // Model abrupt process exit: no finish/rollback runs.
	// Start the next update from the interrupted publication. It must preserve
	// the current binary's verified companion while preparing a third one.
	writeFile(t, stage, "third rimokon\n", 0o755)
	third, err := state.publishCapability(stage)
	if err != nil {
		t.Fatal(err)
	}
	wantUsableCompanion(t, f)
	if err := third.finish(false); err != nil {
		t.Fatal(err)
	}
	wantUsableCompanion(t, f)
	wantBothCompanions(t, f)
	wantFile(t, beam, "next rimokon\n")
	f.commands.buildOutput = "recovered rimokon\n"
	f.wantCode(0, "--build-only")
	wantBothCompanions(t, f)
	wantFile(t, beam, "recovered rimokon\n")
}

func TestConcurrentInstallerBuildCannotReplaceActiveStage(t *testing.T) {
	f := newFixture(t)
	f.wantCode(0, "--build-only")
	ready, release, done := make(chan struct{}), make(chan struct{}), make(chan int, 1)
	releaseFirst := func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}
	defer releaseFirst()
	f.commands.buildOutput = "first updated rimokon\n"
	f.commands.afterBuild = func() { close(ready); <-release }
	f.out.Reset()
	f.err.Reset()
	go func() { done <- Run(t.Context(), f.env, []string{"--build-only"}) }()
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("first build did not reach the active stage")
	}
	// Independent producer and output buffers, but the same checkout.
	second := *f.commands
	second.commands = nil
	second.buildOutput = "second competing rimokon\n"
	enteredSecond := false
	second.afterBuild = func() { enteredSecond = true }
	var out, diagnostic bytes.Buffer
	environment := f.env
	environment.Commands = &second
	environment.Out = &out
	environment.Err = &diagnostic
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if got := Run(ctx, environment, []string{"--build-only"}); got != 1 || enteredSecond || !strings.Contains(diagnostic.String(), "context deadline exceeded") {
		t.Errorf("competing canceled build: exit %d, producer entered=%v, stderr %q", got, enteredSecond, diagnostic.String())
	}
	wantFile(t, f.srcPath(beamRel+".new"), "first updated rimokon\n")
	releaseFirst()
	select {
	case got := <-done:
		if got != 0 {
			t.Errorf("first build: exit %d, stderr %q", got, f.err.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("first build did not complete")
	}
	wantFile(t, f.srcPath(beamRel), "first updated rimokon\n")
	wantCapability(t, f)
	wantAbsent(t, f.srcPath(beamRel+".new"))
	// After the lock is released another build can publish normally.
	out.Reset()
	diagnostic.Reset()
	if got := Run(t.Context(), environment, []string{"--build-only"}); got != 0 || !enteredSecond {
		t.Errorf("second retry: %d producer entered=%v stderr %q", got, enteredSecond, diagnostic.String())
	}
	wantFile(t, f.srcPath(beamRel), "second competing rimokon\n")
	wantCapability(t, f)
}

func TestInstallerBuildLockRefusesForeignEntries(t *testing.T) {
	for _, kind := range []string{"symlink", "pipe"} {
		t.Run(kind, func(t *testing.T) {
			f := newFixture(t)
			f.wantCode(0, "--build-only")
			lock := f.srcPath(capabilityDir + "/build.lock")
			if err := os.Remove(lock); err != nil {
				t.Fatal(err)
			}
			outside := filepath.Join(filepath.Dir(f.src), "outside-lock")
			if kind == "symlink" {
				writeFile(t, outside, "foreign\n", 0o600)
				symlink(t, outside, lock)
			} else if err := syscall.Mkfifo(lock, 0o600); err != nil {
				t.Fatal(err)
			}
			f.commands.buildOutput = "unwanted\n"
			f.wantCode(1, "--build-only")
			wantFile(t, f.srcPath(beamRel), "new rimokon\n")
			wantBothCompanions(t, f)
			if len(f.commands.commands) != 0 {
				t.Error("unsafe lock reached compiler")
			}
			if kind == "symlink" {
				wantLink(t, lock, outside)
				wantFile(t, outside, "foreign\n")
			} else if info, err := os.Lstat(lock); err != nil || info.Mode()&os.ModeNamedPipe == 0 {
				t.Errorf("pipe changed: %v (%v)", info, err)
			}
		})
	}
}

func TestInstallerBuildRefusesWritableCapabilityDirectory(t *testing.T) {
	for _, mode := range []os.FileMode{0o770, 0o707} {
		t.Run(mode.String(), func(t *testing.T) {
			f := newFixture(t)
			f.wantCode(0, "--build-only")
			dir := f.srcPath(capabilityDir)
			if err := os.Chmod(dir, mode); err != nil {
				t.Fatal(err)
			}
			f.commands.buildOutput = "unwanted rimokon\n"
			f.wantCode(1, "--build-only")
			if len(f.commands.commands) != 0 {
				t.Error("unsafe capability directory reached compiler")
			}
			wantFile(t, f.srcPath(beamRel), "new rimokon\n")
			wantBothCompanions(t, f)
			if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != mode {
				t.Errorf("foreign directory changed: %v (%v)", info, err)
			}
			if err := os.Chmod(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			f.wantCode(0, "--build-only")
			wantFile(t, f.srcPath(beamRel), "unwanted rimokon\n")
		})
	}
}
