package installer

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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
	settings := f.homePath(".config/beam/config")
	writeFile(t, settings, "return 99\n", 0o600)
	env := []string{helperMode + "=build", "PATH=" + tools, "HOME=" + f.home, "BEAM_INSTALLER_RECEIPT=" + receipt, "BEAM_NO_DISCOVERY=0"}
	args := []string{InstallFlag, f.src, caller, "--build-only"}
	var out, diagnostic bytes.Buffer
	if handled, code := Dispatch(t.Context(), args, env, "", nil, &out, &diagnostic); !handled || code != 0 || out.String() != "built beam\n" || diagnostic.Len() != 0 {
		t.Fatalf("dummy build: %v, %d, %q, %q", handled, code, out.String(), diagnostic.String())
	}
	wantFile(t, receipt, f.srcPath("core")+"\n"+f.srcPath("core")+"\n"+f.home+"\n")
	wantFile(t, f.srcPath(beamRel), "dummy beam\n")
	wantFile(t, settings, "return 99\n")
	wantAbsent(t, f.homePath(".local"))
	wantAbsent(t, f.srcPath(beamRel+".new"))
	out.Reset()
	diagnostic.Reset()
	if handled, code := Dispatch(t.Context(), args, append(env, "BEAM_INSTALLER_BAD_BUILD=1"), "", nil, &out, &diagnostic); !handled || code != 1 || !strings.Contains(diagnostic.String(), "dummy build failed\ninstall.sh: couldn't build Beam") || out.Len() != 0 {
		t.Fatalf("failed dummy build: %v, %d, %q, %q", handled, code, out.String(), diagnostic.String())
	}
	wantFile(t, f.srcPath(beamRel), "dummy beam\n")
	wantAbsent(t, f.srcPath(beamRel+".new"))
}

func TestInstallerPrivateUninstallNeedsNoGo(t *testing.T) {
	f := newFixture(t)
	writeFile(t, f.srcPath(beamRel), "beam\n", 0o755)
	symlink(t, f.srcPath(beamRel), f.homePath(beamRel))
	settings := f.homePath(".config/beam/config")
	writeFile(t, settings, "mine\n", 0o600)
	var out, diagnostic bytes.Buffer
	args := []string{InstallFlag, f.src, filepath.Dir(f.src), "--uninstall"}
	if handled, code := Dispatch(t.Context(), args, []string{"HOME=" + f.home, "PATH="}, "", nil, &out, &diagnostic); !handled || code != 0 || diagnostic.Len() != 0 || !strings.Contains(out.String(), "Uninstalled Beam") {
		t.Fatalf("uninstall without compiler: %v, %d, %q, %q", handled, code, out.String(), diagnostic.String())
	}
	wantAbsent(t, f.homePath(beamRel))
	wantFile(t, settings, "mine\n")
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
	env := []string{helperMode + "=build", "PATH=" + tools, "HOME=" + f.home, "BEAM_INSTALLER_RECEIPT=" + receipt, "BEAM_INSTALLER_DUMMY_NATIVE=1"}
	var out, diagnostic bytes.Buffer
	args := []string{InstallFlag, f.src, filepath.Dir(f.src), "--build-only"}
	if handled, code := Dispatch(t.Context(), args, env, "", nil, &out, &diagnostic); !handled || code != 0 {
		t.Fatalf("native dummy build: %v, %d, %q, %q", handled, code, out.String(), diagnostic.String())
	}
	wantCapability(t, f)
	symlink(t, f.srcPath(beamRel), f.homePath(beamRel))
	writeFile(t, f.homePath(".config/beam/config"), "mine\n", 0o600)
	cmd := exec.Command(f.srcPath(expectedCapability), InstallFlag, f.src, filepath.Dir(f.src), "--uninstall")
	cmd.Env = []string{helperMode + "=native-entry", "HOME=" + f.home, "PATH="}
	if result, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(result), "Uninstalled Beam") {
		t.Fatalf("capability uninstall without Go: %q (%v)", result, err)
	}
	wantAbsent(t, f.homePath(beamRel))
	wantFile(t, f.homePath(".config/beam/config"), "mine\n")
	wantCapability(t, f)
}

func TestInstallerCapabilityFailurePreservesOldBinary(t *testing.T) {
	f := newFixture(t)
	beam := f.srcPath(beamRel)
	writeFile(t, beam, "old beam\n", 0o755)
	outside := filepath.Join(filepath.Dir(f.src), "foreign")
	writeFile(t, filepath.Join(outside, "beam"), "foreign\n", 0o600)
	symlink(t, outside, filepath.Dir(f.srcPath(expectedCapability)))
	f.wantCode(1, "--build-only")
	wantFile(t, beam, "old beam\n")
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
	writeFile(t, f.srcPath(expectedCapability), "marker\n", 0o755)
	writeFile(t, f.srcPath(beamRel+".new"), "partial\n", 0o600)
	for _, tracked := range []bool{false, true} {
		f.commands.tools["git"] = tracked
		f.commands.gitRoot = f.src
		f.commands.tracked = []string{expectedCapability, beamRel + ".new", ".local/bin/dlna"}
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
	if handled, code := Dispatch(t.Context(), args, []string{"PATH="}, self, nil, &out, &diagnostic); !handled || code != 0 || out.String() != "built beam\n" || diagnostic.Len() != 0 {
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
