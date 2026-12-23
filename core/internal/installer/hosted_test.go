package installer

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The real checkout installer is forbidden on development machines. Only a
// specifically opted-in hosted job with an exact prebuilt artifact runs these
// round trips. Ordinary Go tests, including sealed local runs, always skip.
func hostedInstallerAllowed() bool {
	return os.Getenv("GITHUB_ACTIONS") == "true" && os.Getenv("RIMOKON_INSTALLER_HOSTED") == "1"
}

func hostedInstallerArtifact(t *testing.T) string {
	t.Helper()
	if !hostedInstallerAllowed() {
		t.Skip("real installer acceptance runs only in the explicitly opted-in hosted job")
	}
	path := os.Getenv("RIMOKON_INSTALLER_TEST_BEAM")
	if !filepath.IsAbs(path) || !executable(path) {
		t.Fatal("hosted installer acceptance needs an absolute executable RIMOKON_INSTALLER_TEST_BEAM")
	}
	return path
}

func TestHostedInstallerGate(t *testing.T) {
	for _, tc := range []struct {
		github, opt string
		want        bool
	}{
		{"", "", false}, {"true", "", false}, {"", "1", false}, {"true", "1", true}, {"false", "1", false},
	} {
		t.Setenv("GITHUB_ACTIONS", tc.github)
		t.Setenv("RIMOKON_INSTALLER_HOSTED", tc.opt)
		if got := hostedInstallerAllowed(); got != tc.want {
			t.Errorf("hosted gate %q/%q = %v, want %v", tc.github, tc.opt, got, tc.want)
		}
	}
}

type hostedInstallerFixture struct {
	t            *testing.T
	source, home string
	stubs, tools string
	bash, sh     string
	env          []string
}

type hostedInstallResult struct {
	code     int
	out, err string
}

func hostedInstallerFixtureFor(t *testing.T, artifact string) *hostedInstallerFixture {
	t.Helper()
	if !hostedInstallerAllowed() {
		t.Fatal("refusing to prepare a real installer run outside the hosted opt-in")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	checkout, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	f := &hostedInstallerFixture{t: t, source: filepath.Join(root, "checkout"), home: filepath.Join(root, "home"), tools: filepath.Join(root, "tools")}
	f.stubs = filepath.Join(f.home, "stubs")
	for _, dir := range []string{filepath.Join(f.source, "core"), f.stubs, f.tools, filepath.Join(root, "tmp")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{".local", ".config"} {
		if err := copyHostedInstallerTree(checkout, f.source, name); err != nil {
			t.Fatal(err)
		}
	}
	if err := copyFile(filepath.Join(checkout, "install.sh"), f.srcPath("install.sh")); err != nil {
		t.Fatal(err)
	}
	// Only these local file tools can be discovered by the real bootstrap;
	// no host Go compiler, desktop tool, package manager or downloader is on PATH.
	for _, name := range []string{"bash", "sh", "env", "git", "find", "sort", "grep", "sed", "mkdir", "cp", "chmod", "mktemp", "mv", "rm", "dirname", "readlink", "tr", "rmdir", "ln", "touch", "ps", "sleep", "mkfifo"} {
		path, err := exec.LookPath(name)
		if err != nil {
			t.Fatalf("hosted fixture needs %s: %v", name, err)
		}
		path, err = filepath.Abs(path)
		if err != nil {
			t.Fatal(err)
		}
		symlink(t, path, filepath.Join(f.tools, name))
		if name == "bash" {
			f.bash = path
		} else if name == "sh" {
			f.sh = path
		}
	}
	for _, name := range []string{"omarchy", "omarchy-shell", "sudo", "notify-send"} {
		f.stub(name, "exit 1\n")
	}
	f.stub("omarchy-restart-shell", "exit 0\n")
	f.compiler()
	f.env = []string{
		"HOME=" + f.home, "PATH=" + f.stubs + string(os.PathListSeparator) + f.tools,
		"XDG_CONFIG_HOME=" + filepath.Join(f.home, ".config"), "XDG_STATE_HOME=" + filepath.Join(f.home, ".local/state"),
		"XDG_CACHE_HOME=" + filepath.Join(f.home, ".cache"), "XDG_DATA_HOME=" + filepath.Join(f.home, ".local/share"),
		"XDG_RUNTIME_DIR=" + filepath.Join(f.home, "run"), "TMPDIR=" + filepath.Join(root, "tmp"), "BEAM_NO_DISCOVERY=1",
		helperMode + "=hosted-copy", "RIMOKON_INSTALLER_HOSTED_ARTIFACT=" + artifact,
	}
	return f
}

func copyHostedInstallerTree(checkout, source, name string) error {
	return filepath.WalkDir(filepath.Join(checkout, name), func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(checkout, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if generatedInstallerOutput(rel) || rel == beamRel || entry.Name() == "__pycache__" || strings.HasSuffix(entry.Name(), ".pyc") {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		destination := filepath.Join(source, filepath.FromSlash(rel))
		if entry.IsDir() {
			return os.MkdirAll(destination, 0o755)
		}
		if entry.Type()&os.ModeSymlink != 0 {
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(target, destination)
		}
		return copyFile(path, destination)
	})
}

func (f *hostedInstallerFixture) srcPath(rel string) string {
	return filepath.Join(f.source, filepath.FromSlash(rel))
}
func (f *hostedInstallerFixture) homePath(rel string) string {
	return filepath.Join(f.home, filepath.FromSlash(rel))
}
func (f *hostedInstallerFixture) stub(name, body string) {
	f.t.Helper()
	writeFile(f.t, filepath.Join(f.stubs, name), "#!"+f.sh+"\n"+body, 0o755)
}
func (f *hostedInstallerFixture) compiler() {
	f.t.Helper()
	symlink(f.t, testExecutable(f.t), filepath.Join(f.stubs, "go"))
}
func (f *hostedInstallerFixture) removeStub(name string) {
	f.t.Helper()
	if err := os.Remove(filepath.Join(f.stubs, name)); err != nil {
		f.t.Fatal(err)
	}
}

func (f *hostedInstallerFixture) run(args ...string) hostedInstallResult {
	f.t.Helper()
	if !hostedInstallerAllowed() {
		f.t.Fatal("refusing to invoke install.sh outside the explicit hosted job")
	}
	p, err := NewOSCommands(f.source, f.env, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(f.t.Context(), 120*time.Second)
	defer cancel()
	var out, diagnostic bytes.Buffer
	err = p.Run(ctx, Command{Path: f.bash, Args: append([]string{f.srcPath("install.sh")}, args...), Stdout: &out, Stderr: &diagnostic})
	return hostedInstallResult{code: commandStatus(err), out: out.String(), err: diagnostic.String()}
}

func (f *hostedInstallerFixture) ok(args ...string) hostedInstallResult {
	f.t.Helper()
	result := f.run(args...)
	if result.code != 0 {
		f.t.Fatalf("hosted install %v: exit %d, stdout %q stderr %q", args, result.code, result.out, result.err)
	}
	return result
}

func shellWord(word string) string {
	return "'" + strings.ReplaceAll(word, "'", "'\"'\"'") + "'"
}

// These six cases preserve the former Python InstallerTests methods one for
// one, against the same actual scratch checkout and release-style binary.
func TestHostedCheckoutInstaller(t *testing.T) {
	artifact := hostedInstallerArtifact(t)
	t.Run("install_and_uninstall_prune_our_folders", func(t *testing.T) {
		f := hostedInstallerFixtureFor(t, artifact)
		share := f.homePath(".local/share/beam")
		writeFile(t, f.homePath(".config/beam/config.toml"), "[tv.den]\nkind = 'lg'\nhost = '192.0.2.1'\n", 0600)
		writeFile(t, f.homePath(".config/beam/keys/sentinel"), "paired\n", 0600)
		symlink(t, f.srcPath(".local/share/beam/tvcommon.py"), filepath.Join(share, "tvcommon.py"))
		f.ok()
		wantCheckoutCapability(t, f.source)
		wantAbsent(t, f.homePath(capabilityDir))
		wantAbsent(t, share)
		wantAbsent(t, f.homePath(".local/bin/beam-core"))
		for _, name := range []string{"beam", "cast", "dlna", "tv-screen"} {
			path := f.homePath(".local/bin/" + name)
			wantLink(t, path, f.srcPath(".local/bin/"+name))
			if resolved, err := filepath.EvalSymlinks(path); err != nil || resolved != f.srcPath(beamRel) {
				t.Errorf("alias %s resolves to %q (%v)", name, resolved, err)
			}
		}
		wantLink(t, f.homePath(rimokonRel), f.srcPath(beamRel))
		for _, path := range []string{
			".local/share/bash-completion/completions/rimokon",
			".local/share/zsh/site-functions/_rimokon",
			".config/fish/completions/rimokon.fish",
		} {
			wantLink(t, f.homePath(path), f.srcPath(path))
			if _, err := os.Stat(f.homePath(path)); err != nil {
				t.Errorf("installed completion %s: %v", path, err)
			}
		}
		wantAbsent(t, f.homePath(".config/rimokon"))
		wantFile(t, f.homePath(".config/beam/keys/sentinel"), "paired\n")
		f.removeStub("go")
		f.ok("--uninstall")
		wantAbsent(t, f.homePath(rimokonRel))
		wantAbsent(t, f.homePath(".config/rimokon"))
		wantFile(t, f.homePath(".config/beam/keys/sentinel"), "paired\n")
		wantCheckoutCapability(t, f.source)
		wantAbsent(t, f.homePath(plugin))
		wantAbsent(t, f.homePath(beamRel))
		f.compiler()
		f.ok()
		writeFile(t, filepath.Join(share, "mine.txt"), "keep", 0o600)
		symlink(t, f.srcPath(".local/share/beam/tvcommon.py"), filepath.Join(share, "tvcommon.py"))
		f.ok("--uninstall")
		entries, err := os.ReadDir(share)
		if err != nil || len(entries) != 1 || entries[0].Name() != "mine.txt" {
			t.Errorf("preserved shared folder: %v (%v)", entries, err)
		}
	})
	t.Run("install_removes_the_links_of_a_tool_that_is_gone", func(t *testing.T) {
		f := hostedInstallerFixtureFor(t, artifact)
		stale := []string{
			".local/bin/lgtv", ".local/share/bash-completion/completions/lgtv", ".local/bin/androidtv", ".local/bin/androidtv.lock",
			".local/share/beam/atvadb.py", ".local/share/beam/tvcommon.py", ".local/share/beam/tvapps.py",
			".local/share/bash-completion/completions/androidtv", ".config/fish/completions/androidtv.fish",
		}
		for _, rel := range stale {
			wantAbsent(t, f.srcPath(rel))
			symlink(t, f.srcPath(rel), f.homePath(rel))
		}
		foreign := f.homePath(".local/bin/mine")
		symlink(t, f.homePath("nowhere"), foreign)
		result := f.ok()
		for _, rel := range stale {
			wantAbsent(t, f.homePath(rel))
			if !strings.Contains(result.out, "removed "+rel+"\n") {
				t.Errorf("missing stale-link diagnostic for %s", rel)
			}
		}
		wantLink(t, foreign, f.homePath("nowhere"))
	})
	t.Run("build_only_touches_nothing_in_home", func(t *testing.T) {
		f := hostedInstallerFixtureFor(t, artifact)
		f.stub("omarchy-restart-shell", "exit 1\n")
		result := f.ok("--build-only")
		if result.out != "built rimokon\n" || result.err != "" {
			t.Errorf("build-only: %q, %q", result.out, result.err)
		}
		entries, err := os.ReadDir(f.home)
		if err != nil || len(entries) != 1 || entries[0].Name() != "stubs" {
			t.Errorf("build-only wrote to HOME: %v (%v)", entries, err)
		}
		if !executable(f.srcPath(beamRel)) {
			t.Error("build-only did not publish the executable")
		}
		if out := f.ok("--help").out; !strings.Contains(out, "--build-only") {
			t.Errorf("help omitted --build-only: %q", out)
		}
	})
	t.Run("install_without_omarchy_adds_no_menu_and_restarts_nothing", func(t *testing.T) {
		f := hostedInstallerFixtureFor(t, artifact)
		for _, name := range []string{"omarchy", "omarchy-shell", "omarchy-restart-shell"} {
			f.removeStub(name)
		}
		menu := f.homePath(".config/omarchy/extensions/omarchy-menu.jsonc")
		for range 2 {
			result := f.ok()
			if !strings.Contains(result.out, "Installed Rimokon") || strings.Contains(result.out+result.err, "Omarchy menu") || strings.Contains(result.out, "omarchy plugin enable") {
				t.Errorf("unexpected Omarchy interaction: %q, %q", result.out, result.err)
			}
			wantAbsent(t, menu)
		}
		wantLink(t, f.homePath(beamRel), f.srcPath(beamRel))
		result := f.ok("--uninstall")
		if strings.Contains(result.out+result.err, "Omarchy menu") {
			t.Errorf("uninstall invoked an absent menu: %q, %q", result.out, result.err)
		}
	})
	t.Run("install_on_omarchy_adds_the_menu_and_restarts_the_bar", func(t *testing.T) {
		f := hostedInstallerFixtureFor(t, artifact)
		f.removeStub("omarchy")
		if err := os.MkdirAll(f.homePath(".config/omarchy/themes"), 0o700); err != nil {
			t.Fatal(err)
		}
		restarted := f.homePath("restarted")
		f.stub("omarchy-restart-shell", ": > "+shellWord(restarted)+"\n")
		menu := f.homePath(".config/omarchy/extensions/omarchy-menu.jsonc")
		writeFile(t, f.homePath(".config/beam/config.toml"), "[tv.den]\nkind = 'lg'\nhost = '192.0.2.1'\n", 0600)
		f.ok()
		wantAbsent(t, f.homePath(".config/rimokon"))
		if data, err := os.ReadFile(menu); err != nil || !strings.Contains(string(data), "beam-tv") {
			t.Errorf("menu was not installed: %q (%v)", data, err)
		}
		if _, err := os.Stat(restarted); err != nil {
			t.Errorf("dummy restart was not called: %v", err)
		}
		f.ok("--uninstall")
		if data, err := os.ReadFile(menu); err != nil || strings.Contains(string(data), "beam-tv") {
			t.Errorf("menu was not removed: %q (%v)", data, err)
		}
	})
	t.Run("widget_hint_only_when_known_disabled", func(t *testing.T) {
		f := hostedInstallerFixtureFor(t, artifact)
		for _, tc := range []struct {
			answer string
			code   int
			hint   bool
		}{
			{`[{"id":"eyad.beam","enabled":true}]`, 0, false}, {`[{"id":"eyad.beam","state":"enabled"}]`, 0, false},
			{`[{"id":"eyad.beam","enabled":false}]`, 0, true}, {`[]`, 0, true}, {"not JSON", 0, false}, {`[]`, 1, false},
		} {
			t.Run(fmt.Sprintf("%s/status-%d", tc.answer, tc.code), func(t *testing.T) {
				f.stub("omarchy", `[ "$*" = "plugin list --json" ] || exit 64`+"\n"+"printf '%s\\n' "+shellWord(tc.answer)+fmt.Sprintf("\nexit %d\n", tc.code))
				result := f.ok()
				want := 0
				if tc.hint {
					want = 1
				}
				if got := strings.Count(result.out, "Put the remote on the bar: omarchy plugin enable eyad.rimokon"); got != want {
					t.Errorf("hint count %d, want %d: %q", got, want, result.out)
				}
			})
		}
	})
}
