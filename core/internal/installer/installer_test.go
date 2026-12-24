package installer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/schedule"
)

type fakeExit int

func (e fakeExit) Error() string { return fmt.Sprintf("exit %d", e) }
func (e fakeExit) ExitCode() int { return int(e) }

type fakeCommands struct {
	t              *testing.T
	src, home      string
	tools          map[string]bool
	commands       []Command
	gitRoot        string
	tracked        []string
	buildErr       error
	menuErr        error
	restartErr     error
	widgetErr      error
	buildOutput    string
	afterBuild     func()
	afterInventory func()
	afterCommand   func(Command)

	scheduleFragment string
	scheduleShowErr  error
	omarchyRun       func(Command) error
}

func (f *fakeCommands) LookPath(name string) (string, error) {
	if f.tools[name] {
		return "/fixture-tools/" + name, nil
	}
	return "", errors.New("tool is absent")
}

func (f *fakeCommands) Run(ctx context.Context, c Command) error {
	f.t.Helper()
	f.commands = append(f.commands, c)
	if f.afterCommand != nil {
		f.afterCommand(c)
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	switch c.Path {
	case "/fixture-tools/go":
		want := []string{"build", "-trimpath", "-o", filepath.Join(f.src, ".local/bin/beam.new"), "./cmd/rimokon"}
		if c.Dir != filepath.Join(f.src, "core") || !reflect.DeepEqual(c.Args, want) {
			f.t.Fatalf("build command: %+v, want %v", c, want)
		}
		writeFile(f.t, c.Args[3], f.buildOutput, 0o755)
		if f.afterBuild != nil {
			f.afterBuild()
		}
		return f.buildErr
	case "/fixture-tools/git":
		if slices.Equal(c.Args, []string{"-C", f.src, "rev-parse", "--show-toplevel"}) {
			if f.gitRoot == "" {
				return fakeExit(128)
			}
			fmt.Fprintln(c.Stdout, f.gitRoot)
			return nil
		}
		if slices.Equal(c.Args, []string{"-C", f.src, "ls-files", "-z", "--", ".local", ".config"}) {
			for _, path := range f.tracked {
				fmt.Fprint(c.Stdout, path, "\x00")
			}
			if f.afterInventory != nil {
				f.afterInventory()
			}
			return nil
		}
		f.t.Fatalf("unexpected git command: %v", c.Args)
	case filepath.Join(f.src, ".local/bin/beam"):
		if slices.Equal(c.Args, []string{"--widget-status"}) {
			fmt.Fprint(c.Stdout, "widget output must be hidden")
			fmt.Fprint(c.Stderr, "widget detail must be hidden")
			return f.widgetErr
		}
		if len(c.Args) == 2 && c.Args[0] == "menu" {
			if f.menuErr != nil {
				return f.menuErr
			}
			path := filepath.Join(f.home, ".config/omarchy/extensions/omarchy-menu.jsonc")
			switch c.Args[1] {
			case "install":
				writeFile(f.t, path, "beam-tv\n", 0o600)
			case "remove":
				writeFile(f.t, path, "mine\n", 0o600)
			default:
				f.t.Fatalf("unexpected menu action: %v", c.Args)
			}
			return nil
		}
		f.t.Fatalf("unexpected Rimokon command: %v", c.Args)
	case "/fixture-tools/systemctl":
		if slices.Equal(c.Args, []string{"--user", "show", "--property=FragmentPath", "--value", "rimokon-schedule.timer"}) {
			fmt.Fprintln(c.Stdout, f.scheduleFragment)
			return f.scheduleShowErr
		}
		if slices.Equal(c.Args, []string{"--user", "stop", "rimokon-schedule.timer"}) || slices.Equal(c.Args, []string{"--user", "disable", "rimokon-schedule.timer"}) {
			return nil
		}
		f.t.Fatalf("unexpected systemctl command: %v", c.Args)
	case "/fixture-tools/omarchy", "/fixture-tools/omarchy-shell":
		if f.omarchyRun != nil {
			return f.omarchyRun(c)
		}
		if slices.Equal(c.Args, []string{"plugin", "list", "--json"}) {
			fmt.Fprint(c.Stdout, "[]")
			return nil
		}
		f.t.Fatalf("unexpected plugin command: %v", c.Args)
	case "/fixture-tools/omarchy-restart-shell":
		if len(c.Args) != 0 {
			f.t.Fatalf("unexpected restart arguments: %v", c.Args)
		}
		return f.restartErr
	default:
		f.t.Fatalf("unexpected process: %+v", c)
	}
	return nil
}

func writeFile(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func symlink(t *testing.T, target, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

func wantFile(t *testing.T, path, body string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != body {
		t.Errorf("%s: %q (%v), want %q", path, got, err, body)
	}
}

func wantAbsent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Errorf("%s remains: %v", path, err)
	}
}

func wantLink(t *testing.T, path, target string) {
	t.Helper()
	if got, err := os.Readlink(path); err != nil || got != target {
		t.Errorf("link %s: %q (%v), want %q", path, got, err, target)
	}
}

type fixture struct {
	t         *testing.T
	src, home string
	out, err  bytes.Buffer
	commands  *fakeCommands
	env       Environment
}

const plugin = ".config/omarchy/plugins/eyad.rimokon"

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, src: filepath.Join(root, "Beam checkout"), home: filepath.Join(root, "home")}
	for _, path := range []string{filepath.Join(f.src, "core"), filepath.Join(f.src, ".local/bin"), f.home} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"cast", "dlna", "tv-screen"} {
		symlink(t, "beam", f.srcPath(".local/bin/"+name))
	}
	writeFile(t, f.srcPath(".local/share/bash-completion/completions/beam"), "completion\n", 0o644)
	writeFile(t, f.srcPath(".config/fish/completions/beam.fish"), "fish\n", 0o644)
	writeFile(t, f.srcPath(".local/share/zsh/site-functions/_beam"), "zsh\n", 0o644)
	writeFile(t, f.srcPath(plugin+"/Service.qml"), "plugin\n", 0o644)
	writeFile(t, f.srcPath(plugin+"/tools/run"), "tool\n", 0o755)
	f.commands = &fakeCommands{t: t, src: f.src, home: f.home, tools: map[string]bool{"go": true}, buildOutput: "new rimokon\n"}
	f.env = Environment{Source: f.src, Home: f.home, Out: &f.out, Err: &f.err, Commands: f.commands}
	return f
}

func (f *fixture) srcPath(rel string) string  { return filepath.Join(f.src, filepath.FromSlash(rel)) }
func (f *fixture) homePath(rel string) string { return filepath.Join(f.home, filepath.FromSlash(rel)) }
func (f *fixture) run(args ...string) int {
	f.t.Helper()
	f.out.Reset()
	f.err.Reset()
	f.commands.commands = nil
	return Run(f.t.Context(), f.env, args)
}
func (f *fixture) wantCode(code int, args ...string) {
	f.t.Helper()
	if got := f.run(args...); got != code {
		f.t.Fatalf("install %v: exit %d, want %d; stdout %q, stderr %q", args, got, code, f.out.String(), f.err.String())
	}
}
func (f *fixture) commandNames() []string {
	var names []string
	for _, c := range f.commands.commands {
		names = append(names, filepath.Base(c.Path)+" "+strings.Join(c.Args, " "))
	}
	return names
}

func TestOptionsAndBuildOnly(t *testing.T) {
	var out, diagnostic bytes.Buffer
	env := Environment{Out: &out, Err: &diagnostic}
	if got := Run(t.Context(), env, []string{"--help", "--bad"}); got != 0 || !strings.Contains(out.String(), "--build-only") || diagnostic.Len() != 0 {
		t.Fatalf("help: %d, %q, %q", got, out.String(), diagnostic.String())
	}
	out.Reset()
	diagnostic.Reset()
	if got := Run(t.Context(), env, []string{"--bad", "--help"}); got != 2 || diagnostic.String() != "install.sh: unknown option '--bad' (see --help)\n" || out.Len() != 0 {
		t.Fatalf("unknown option: %d, %q, %q", got, out.String(), diagnostic.String())
	}
	f := newFixture(t)
	t.Setenv("BEAM_NO_CORE", "1")
	f.env.Home = "" // build-only needs no home at all
	f.commands.tools["omarchy-restart-shell"] = true
	f.commands.restartErr = fakeExit(9)
	f.wantCode(0, "--uninstall", "--force", "--dev", "--build-only")
	if f.out.String() != "built rimokon\n" || f.err.Len() != 0 || len(f.commands.commands) != 1 {
		t.Fatalf("build-only: %q, %q, %v", f.out.String(), f.err.String(), f.commandNames())
	}
	wantFile(t, f.srcPath(".local/bin/beam"), "new rimokon\n")
	entries, err := os.ReadDir(f.home)
	if err != nil || len(entries) != 0 {
		t.Fatalf("build-only changed its home: %v (%v)", entries, err)
	}
	wantAbsent(t, f.srcPath(".local/bin/beam.new"))
}

func TestBuildSuccessAndFailures(t *testing.T) {
	for _, tc := range []struct {
		name, old, wantErr string
		missingGo, fail    bool
	}{
		{"update", "old rimokon\n", "", false, false},
		{"failed update", "old rimokon\n", "install.sh: couldn't build Rimokon (go's errors are above), so this update wasn't applied: the binary and the install from before stay; Rimokon needs Go 1.24 or newer\n", false, true},
		{"failed first build", "", "install.sh: couldn't build Rimokon (go's errors are above), so nothing was installed; Rimokon needs Go 1.24 or newer\n", false, true},
		{"without Go", "old rimokon\n", "install.sh: Rimokon needs Go 1.24 or newer to build Rimokon.\nInstall Go (https://go.dev/dl/, or your distribution's golang package), then run ./install.sh again. Nothing was installed.\n", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			beam := f.srcPath(".local/bin/beam")
			if tc.old != "" {
				writeFile(t, beam, tc.old, 0o755)
			}
			if tc.missingGo {
				delete(f.commands.tools, "go")
			}
			if tc.fail {
				f.commands.buildErr = fakeExit(1)
				f.commands.buildOutput = "partial\n"
			}
			if tc.wantErr != "" {
				f.wantCode(1)
				if f.err.String() != tc.wantErr || f.out.Len() != 0 {
					t.Errorf("build failure: %q, %q", f.out.String(), f.err.String())
				}
				if tc.old == "" {
					wantAbsent(t, beam)
				} else {
					wantFile(t, beam, tc.old)
				}
				wantAbsent(t, f.homePath(".local"))
			} else {
				f.wantCode(0, "--build-only")
				wantFile(t, beam, "new rimokon\n")
				if f.out.String() != "built rimokon\n" || f.err.Len() != 0 {
					t.Errorf("build success: %q, %q", f.out.String(), f.err.String())
				}
			}
			wantAbsent(t, beam+".new")
		})
	}
}

func TestInstallUpdateUninstall(t *testing.T) {
	f := newFixture(t)
	settings := f.homePath(".config/beam/config.toml")
	writeFile(t, settings, "# my TV settings\n", 0o600)
	writeFile(t, f.srcPath(".local/bin/beam.new"), "partial\n", 0o600)
	writeFile(t, f.srcPath(".local/share/__pycache__/cache"), "scratch\n", 0o600)
	for _, rel := range []string{".local/bin/lgtv", ".local/share/bash-completion/completions/lgtv", ".local/bin/androidtv", ".local/bin/androidtv.lock", ".local/share/beam/atvadb.py", ".local/share/beam/tvcommon.py", ".local/share/beam/tvapps.py", ".local/share/bash-completion/completions/androidtv", ".config/fish/completions/androidtv.fish"} {
		symlink(t, f.srcPath(rel), f.homePath(rel))
	}
	foreign := f.homePath(".local/bin/mine")
	symlink(t, f.homePath("nowhere"), foreign)
	f.wantCode(0)
	for _, name := range []string{"beam", "cast", "dlna", "tv-screen"} {
		wantLink(t, f.homePath(".local/bin/"+name), f.srcPath(".local/bin/"+name))
	}
	for _, rel := range []string{".local/bin/lgtv", ".local/share/bash-completion/completions/lgtv", ".local/bin/androidtv", ".local/bin/androidtv.lock", ".local/share/beam", ".local/share/bash-completion/completions/androidtv", ".config/fish/completions/androidtv.fish", ".local/bin/beam.new", ".local/share/__pycache__"} {
		wantAbsent(t, f.homePath(rel))
	}
	wantLink(t, foreign, f.homePath("nowhere"))
	wantFile(t, f.homePath(plugin+"/.installed-from"), f.src+"\n")
	wantFile(t, f.homePath(plugin+"/Service.qml"), "plugin\n")
	// The directory is chmod'd explicitly, while copied files retain their
	// source mode subject to the current process umask. Probe that mask
	// without changing process-wide state or assuming a runner's default.
	modeProbe := filepath.Join(t.TempDir(), "umask-probe")
	if err := os.WriteFile(modeProbe, nil, 0o777); err != nil {
		t.Fatal(err)
	}
	probeInfo, err := os.Stat(modeProbe)
	if err != nil {
		t.Fatal(err)
	}
	allowed := probeInfo.Mode().Perm()
	for rel, mode := range map[string]os.FileMode{plugin: 0o755, plugin + "/Service.qml": 0o644 & allowed, plugin + "/tools/run": 0o755 & allowed} {
		info, err := os.Lstat(f.homePath(rel))
		if err != nil || info.Mode().Perm() != mode || info.Mode()&os.ModeSymlink != 0 {
			t.Errorf("plugin mode %s: %v, %v", rel, info, err)
		}
	}
	writeFile(t, f.srcPath(plugin+"/Service.qml"), "updated\n", 0o644)
	f.wantCode(0)
	wantFile(t, f.homePath(plugin+"/Service.qml"), "updated\n")
	if len(f.commands.commands) != 1 || strings.Contains(f.out.String(), "Omarchy menu") {
		t.Errorf("without Omarchy should build only: %v", f.commandNames())
	}
	share := f.homePath(".local/share/beam")
	writeFile(t, filepath.Join(share, "mine.txt"), "keep\n", 0o600)
	symlink(t, f.srcPath(".local/share/beam/tvcommon.py"), filepath.Join(share, "tvcommon.py"))
	delete(f.commands.tools, "go")
	f.wantCode(0, "--uninstall")
	wantAbsent(t, f.homePath(plugin))
	wantAbsent(t, f.homePath(".local/bin/beam"))
	wantAbsent(t, filepath.Join(share, "tvcommon.py"))
	wantFile(t, filepath.Join(share, "mine.txt"), "keep\n")
	wantFile(t, settings, "# my TV settings\n")
	wantLink(t, foreign, f.homePath("nowhere"))
	if len(f.commands.commands) != 0 || !strings.Contains(f.out.String(), "(your settings are kept, in ~/.config/rimokon or ~/.config/beam)") {
		t.Errorf("uninstall: %v, %q", f.commandNames(), f.out.String())
	}
}

func TestTrackedInventorySkipsScratch(t *testing.T) {
	f := newFixture(t)
	f.commands.tools["git"] = true
	f.commands.gitRoot = f.src
	f.commands.tracked = []string{".local/bin/dlna", ".local/bin/beam-core", ".local/bin/dlna", plugin + "/Service.qml"}
	f.wantCode(0)
	wantLink(t, f.homePath(".local/bin/beam"), f.srcPath(".local/bin/beam"))
	wantLink(t, f.homePath(".local/bin/dlna"), f.srcPath(".local/bin/dlna"))
	wantAbsent(t, f.homePath(".local/bin/cast"))
	wantAbsent(t, f.homePath(".local/bin/beam-core"))
	wantAbsent(t, f.homePath(plugin+"/tools"))
	wantFile(t, f.homePath(plugin+"/Service.qml"), "plugin\n")
}

func TestForeignEntriesAndForceBackups(t *testing.T) {
	f := newFixture(t)
	dest := f.homePath(".local/bin/dlna")
	writeFile(t, dest, "foreign file\n", 0o600)
	writeFile(t, dest+".bak", "earlier backup\n", 0o600)
	symlink(t, f.homePath("missing"), dest+".bak.1")
	writeFile(t, f.homePath(plugin+"/.installed-from"), "another checkout\n", 0o600)
	writeFile(t, f.homePath(plugin+"/mine"), "foreign plugin\n", 0o600)
	f.wantCode(1)
	wantFile(t, dest, "foreign file\n")
	wantFile(t, f.homePath(plugin+"/mine"), "foreign plugin\n")
	if !strings.Contains(f.err.String(), "skipped .local/bin/dlna: it exists and isn't a link into this repo (use --force to replace it)\n") ||
		!strings.Contains(f.err.String(), "skipped "+plugin+": it exists and isn't from this repo (use --force to replace it)\n") {
		t.Errorf("skip diagnostics: %q", f.err.String())
	}
	wantLink(t, f.homePath(".local/bin/beam"), f.srcPath(".local/bin/beam"))
	f.wantCode(0, "--force")
	wantLink(t, dest, f.srcPath(".local/bin/dlna"))
	wantFile(t, dest+".bak.2", "foreign file\n")
	wantFile(t, dest+".bak", "earlier backup\n")
	wantLink(t, dest+".bak.1", f.homePath("missing"))
	wantFile(t, f.homePath(plugin+".bak/mine"), "foreign plugin\n")
	wantFile(t, f.homePath(plugin+"/.installed-from"), f.src+"\n")
	if !strings.Contains(f.out.String(), "backed up .local/bin/dlna to .local/bin/dlna.bak.2\n") {
		t.Errorf("backup diagnostic: %q", f.out.String())
	}
}

func TestDevAndDroppedPlugin(t *testing.T) {
	f := newFixture(t)
	f.wantCode(0)
	f.wantCode(0, "--dev")
	wantAbsent(t, f.homePath(plugin+"/.installed-from"))
	wantLink(t, f.homePath(plugin+"/Service.qml"), f.srcPath(plugin+"/Service.qml"))
	wantLink(t, f.homePath(plugin+"/tools/run"), f.srcPath(plugin+"/tools/run"))
	if strings.Contains(f.out.String(), "After a git pull") {
		t.Error("dev mode gave the copy-update hint")
	}
	f.wantCode(0)
	wantFile(t, f.homePath(plugin+"/.installed-from"), f.src+"\n")
	dropped := ".config/omarchy/plugins/old.beam"
	writeFile(t, f.homePath(dropped+"/.installed-from"), f.src+"\n", 0o644)
	writeFile(t, f.homePath(dropped+"/Service.qml"), "old\n", 0o644)
	foreign := ".config/omarchy/plugins/other.beam"
	writeFile(t, f.homePath(foreign+"/.installed-from"), f.src+"-other\n", 0o644)
	writeFile(t, f.homePath(foreign+"/Service.qml"), "foreign\n", 0o644)
	f.wantCode(0)
	wantAbsent(t, f.homePath(dropped))
	wantFile(t, f.homePath(foreign+"/Service.qml"), "foreign\n")
	f.wantCode(0, "--uninstall")
	wantFile(t, f.homePath(foreign+"/Service.qml"), "foreign\n")
}

func TestOmarchyActionsAndFailures(t *testing.T) {
	f := newFixture(t)
	f.commands.tools["omarchy-restart-shell"] = true
	writeFile(t, f.homePath(".config/omarchy/themes/current"), "theme\n", 0o600)
	f.wantCode(0)
	menu := f.homePath(".config/omarchy/extensions/omarchy-menu.jsonc")
	wantFile(t, menu, "beam-tv\n")
	if got := f.commandNames(); len(got) != 3 || got[1] != "beam menu install" || got[2] != "omarchy-restart-shell " {
		t.Fatalf("menu and restart order: %v", got)
	}
	f.wantCode(0, "--uninstall")
	wantFile(t, menu, "mine\n")
	if got := f.commandNames(); !slices.Equal(got, []string{"beam menu remove"}) {
		t.Errorf("uninstall actions: %v", got)
	}
	f.commands.tools["omarchy"] = true
	for _, tc := range []struct {
		err  error
		hint bool
	}{{nil, false}, {fakeExit(1), true}, {fakeExit(2), false}, {errors.New("unknown"), false}} {
		f.commands.widgetErr = tc.err
		f.wantCode(0)
		if got := strings.Contains(f.out.String(), "Put the remote on the bar: omarchy plugin enable eyad.rimokon\n"); got != tc.hint {
			t.Errorf("widget hint for %v: %v, want %v", tc.err, got, tc.hint)
		}
		if strings.Contains(f.out.String()+f.err.String(), "widget output must be hidden") || strings.Contains(f.out.String()+f.err.String(), "widget detail must be hidden") {
			t.Error("widget output escaped suppression")
		}
	}
	f.commands.menuErr = fakeExit(5)
	f.wantCode(0)
	if !strings.Contains(f.err.String(), "couldn't update the Omarchy menu (rimokon menu install)\n") {
		t.Errorf("menu failure: %q", f.err.String())
	}
	f.commands.restartErr = fakeExit(9)
	f.wantCode(9)
	if strings.Contains(f.out.String(), "Installed Rimokon") || slices.Contains(f.commandNames(), "beam --widget-status") {
		t.Errorf("continued after failed restart: %q, %v", f.out.String(), f.commandNames())
	}
}

func TestPluginFailedCopyKeepsOldPlugin(t *testing.T) {
	f := newFixture(t)
	f.wantCode(0)
	symlink(t, f.srcPath("missing"), f.srcPath(plugin+"/broken"))
	f.wantCode(1)
	wantFile(t, f.homePath(plugin+"/Service.qml"), "plugin\n")
	wantFile(t, f.homePath(plugin+"/.installed-from"), f.src+"\n")
	entries, err := os.ReadDir(f.homePath(".config/omarchy/plugins"))
	if err != nil || len(entries) != 1 || entries[0].Name() != "eyad.rimokon" {
		t.Errorf("staging left behind: %v (%v)", entries, err)
	}
}

func TestArchiveInventoryIncludesBinaryOnce(t *testing.T) {
	f := newFixture(t)
	writeFile(t, f.srcPath(beamRel), "built\n", 0o755)
	writeFile(t, f.srcPath(beamRel+".new"), "partial\n", 0o600)
	writeFile(t, f.srcPath(".local/share/__pycache__/cache"), "cache\n", 0o600)
	// A source archive nested in an unrelated Git checkout is not itself a
	// Git checkout. Its local files, not the parent's inventory, are used.
	f.commands.tools["git"] = true
	f.commands.gitRoot = filepath.Dir(f.src)
	files, err := (&session{Environment: f.env}).inventory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.IsSorted(files.paths) || slices.Contains(files.paths, beamRel+".new") || slices.Contains(files.paths, ".local/share/__pycache__/cache") {
		t.Errorf("archive inventory: %v", files.paths)
	}
	count := 0
	for _, path := range files.paths {
		if path == beamRel {
			count++
		}
	}
	if count != 1 || !slices.Contains(files.paths, ".local/bin/dlna") || slices.Contains(files.paths, ".local/bin/beam-core") {
		t.Errorf("archive binary and aliases: %v", files.paths)
	}
}

func TestDevUninstallWithoutRepeatingDev(t *testing.T) {
	f := newFixture(t)
	f.wantCode(0, "--dev")
	wantLink(t, f.homePath(plugin+"/tools/run"), f.srcPath(plugin+"/tools/run"))
	f.wantCode(0, "--uninstall")
	wantAbsent(t, f.homePath(plugin))
}

func TestOmarchyPathAndPhysicalCheckout(t *testing.T) {
	f := newFixture(t)
	alias := filepath.Join(filepath.Dir(f.src), "checkout-link")
	symlink(t, f.src, alias)
	f.env.Source = alias
	f.env.OmarchyPath = "/fixture-omarchy"
	f.wantCode(0)
	wantLink(t, f.homePath(".local/bin/beam"), f.srcPath(".local/bin/beam"))
	wantFile(t, f.homePath(plugin+"/.installed-from"), f.src+"\n")
	wantFile(t, f.homePath(".config/omarchy/extensions/omarchy-menu.jsonc"), "beam-tv\n")
}

func TestDevDoesNotWriteThroughForeignPluginDirectory(t *testing.T) {
	f := newFixture(t)
	outside := filepath.Join(filepath.Dir(f.src), "foreign-plugin")
	writeFile(t, filepath.Join(outside, "Service.qml"), "foreign\n", 0o644)
	symlink(t, outside, f.homePath(plugin))
	f.wantCode(1, "--dev")
	wantFile(t, filepath.Join(outside, "Service.qml"), "foreign\n")
	wantAbsent(t, filepath.Join(outside, "tools"))
	wantLink(t, f.homePath(plugin), outside)
	f.wantCode(0, "--dev", "--force")
	wantFile(t, filepath.Join(outside, "Service.qml"), "foreign\n")
	wantAbsent(t, filepath.Join(outside, "tools"))
	wantLink(t, f.homePath(plugin+".bak"), outside)
	wantLink(t, f.homePath(plugin+"/Service.qml"), f.srcPath(plugin+"/Service.qml"))
	wantLink(t, f.homePath(plugin+"/tools/run"), f.srcPath(plugin+"/tools/run"))
}

func TestPluginOwnershipAndFileSymlinkCopy(t *testing.T) {
	f := newFixture(t)
	state := &session{Environment: f.env}
	dest := f.homePath(plugin)
	if err := os.MkdirAll(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	if !state.pluginOwned(dest) {
		t.Fatal("an empty plugin directory is an eligible old install")
	}
	symlink(t, f.srcPath(plugin+"/Service.qml"), filepath.Join(dest, "Service.qml"))
	if !state.pluginOwned(dest) {
		t.Fatal("a plugin containing only owned links must be eligible")
	}
	writeFile(t, filepath.Join(dest, marker), f.src+"-foreign\n", 0o644)
	if state.pluginOwned(dest) {
		t.Fatal("a foreign marker must override the link-only ownership rule")
	}
	if err := os.Remove(filepath.Join(dest, marker)); err != nil {
		t.Fatal(err)
	}
	symlink(t, "Service.qml", f.srcPath(plugin+"/alias.qml"))
	f.wantCode(0)
	wantFile(t, f.homePath(plugin+"/alias.qml"), "plugin\n")
	info, err := os.Lstat(f.homePath(plugin + "/alias.qml"))
	if err != nil || !info.Mode().IsRegular() {
		t.Errorf("normal plugin install must copy a file symlink's content: %v (%v)", info, err)
	}
}

func TestBuildCanceledAfterProducerKeepsPreviousExecutable(t *testing.T) {
	f := newFixture(t)
	f.wantCode(0, "--build-only")
	f.commands.buildOutput = "newer rimokon\n"
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.commands.afterBuild = cancel
	f.out.Reset()
	f.err.Reset()
	if got := Run(ctx, f.env, []string{"--build-only"}); got != 1 {
		t.Errorf("canceled successful producer: exit %d, want 1", got)
	}
	wantFile(t, f.srcPath(beamRel), "new rimokon\n")
	wantCapability(t, f)
	wantAbsent(t, f.srcPath(beamRel+".new"))
}

func TestInventoryCanceledBeforeHomeMutation(t *testing.T) {
	for _, mode := range []string{"--uninstall", "--dev"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t)
			f.wantCode(0)
			f.commands.tools["git"] = true
			f.commands.gitRoot = f.src
			f.commands.tracked = []string{plugin + "/Service.qml", plugin + "/tools/run"}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			f.commands.afterInventory = cancel
			f.out.Reset()
			f.err.Reset()
			f.commands.commands = nil
			if got := Run(ctx, f.env, []string{mode}); got != 1 || !strings.Contains(f.err.String(), "context canceled") {
				t.Errorf("canceled inventory: exit %d, stderr %q", got, f.err.String())
			}
			wantLink(t, f.homePath(beamRel), f.srcPath(beamRel))
			wantFile(t, f.homePath(plugin+"/Service.qml"), "plugin\n")
			wantFile(t, f.homePath(plugin+"/"+marker), f.src+"\n")
			if slices.Contains(f.commandNames(), "beam menu remove") {
				t.Error("canceled inventory reached menu removal")
			}
		})
	}
}

func TestCancellationDuringFinalCommandsDoesNotReportSuccess(t *testing.T) {
	for _, tc := range []struct {
		name, command string
		args          []string
	}{
		{"uninstall-menu", "beam menu remove", []string{"--uninstall"}},
		{"install-menu", "beam menu install", nil},
		{"install-widget", "beam --widget-status", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.commands.tools["omarchy"] = true
			if len(tc.args) != 0 {
				f.wantCode(0)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			f.commands.afterCommand = func(c Command) {
				if filepath.Base(c.Path)+" "+strings.Join(c.Args, " ") == tc.command {
					cancel()
				}
			}
			f.out.Reset()
			f.err.Reset()
			f.commands.commands = nil
			got := Run(ctx, f.env, tc.args)
			if got != 1 || !strings.Contains(f.err.String(), "context canceled") || strings.Contains(f.out.String(), "Installed Rimokon") || strings.Contains(f.out.String(), "Uninstalled Rimokon") {
				t.Errorf("canceled %s: exit %d, stdout %q, stderr %q", tc.command, got, f.out.String(), f.err.String())
			}
			if tc.name == "install-menu" && slices.Contains(f.commandNames(), "beam --widget-status") {
				t.Error("canceled menu install reached widget probe")
			}
		})
	}
}

// Observe the actual temporary stage or replacement at a context checkpoint.
// This models cancellation while a copy is complete but not yet published,
// without a clock race or a large file copy in the fixture.
type pluginCopyCancellation struct {
	context.Context
	cancel      context.CancelFunc
	destination string
}

func (c pluginCopyCancellation) Err() error {
	stages, _ := filepath.Glob(c.destination + ".new.*")
	for _, stage := range stages {
		if _, err := os.Stat(filepath.Join(stage, marker)); err == nil {
			c.cancel()
		}
	}
	if body, err := os.ReadFile(filepath.Join(c.destination, "Service.qml")); err == nil && string(body) == "updated\n" {
		c.cancel()
	}
	return c.Context.Err()
}

func TestCancellationDuringPluginCopyPreservesInstalledPlugin(t *testing.T) {
	f := newFixture(t)
	f.wantCode(0)
	writeFile(t, f.srcPath(plugin+"/Service.qml"), "updated\n", 0o644)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.out.Reset()
	f.err.Reset()
	got := Run(pluginCopyCancellation{Context: ctx, cancel: cancel, destination: f.homePath(plugin)}, f.env, nil)
	if got != 1 || !strings.Contains(f.err.String(), "context canceled") {
		t.Errorf("cancel copy: exit %d, stderr %q", got, f.err.String())
	}
	wantFile(t, f.homePath(plugin+"/Service.qml"), "plugin\n")
	if stages, err := filepath.Glob(f.homePath(plugin) + ".new.*"); err != nil || len(stages) != 0 {
		t.Errorf("partial plugin stages remain: %v (%v)", stages, err)
	}
}

func TestUninstallDisablesSchedulesBeforeRemovingBeam(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux schedules")
	}
	for _, tc := range []struct {
		name            string
		foreign, custom bool
	}{{"default", false, false}, {"custom state home", false, true}, {"after move", false, false}, {"new profile", false, false}, {"foreign", true, false}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.wantCode(0)
			base := f.homePath(".local/state")
			if tc.custom {
				base = f.homePath("custom state")
				f.env.StateHome = base
			}
			folder := "beam"
			if tc.name == "new profile" {
				folder = "rimokon"
			}
			store := schedule.Store{Dir: filepath.Join(base, folder, "schedule")}
			rule, _ := schedule.ParseRule("daily", "23:00", "UTC")
			plan := schedule.Plan{Actions: []schedule.Action{{Target: schedule.Target{Type: "tv", Name: "living", Revision: strings.Repeat("a", 64)}, Command: "off"}}}
			if _, err := store.Add(t.Context(), rule, plan, time.Now(), nil); err != nil {
				t.Fatal(err)
			}
			timer := filepath.Join(store.Dir, "rimokon-schedule.timer")
			writeFile(t, timer, "# Generated by Rimokon schedule\n", 0600)
			f.commands.tools["systemctl"] = true
			f.commands.scheduleFragment = timer
			if tc.name == "after move" {
				old := filepath.Join(base, "beam")
				if err := os.Rename(old, filepath.Join(base, "rimokon")); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("rimokon", old); err != nil {
					t.Fatal(err)
				}
				store.Dir = filepath.Join(base, "rimokon", "schedule")
			}
			if tc.foreign {
				f.commands.scheduleFragment = f.homePath("other/rimokon-schedule.timer")
				writeFile(t, f.commands.scheduleFragment, "foreign", 0600)
			}
			code := f.run("--uninstall")
			rows, err := store.List(t.Context())
			if err != nil || len(rows) != 1 {
				t.Fatal(rows, err)
			}
			stopped := slices.Contains(f.commandNames(), "systemctl --user stop rimokon-schedule.timer")
			if tc.foreign {
				if code == 0 || stopped || !rows[0].Enabled || !strings.Contains(f.err.String(), "another store") || !strings.Contains(f.err.String(), "XDG_STATE_HOME") {
					t.Fatal("foreign timer did not have safe actionable refusal")
				}
				if _, err := os.Lstat(f.homePath(".local/bin/beam")); err != nil {
					t.Fatal("removed Beam before safe timer stop")
				}
				return
			}
			calls := f.commandNames()
			if code != 0 || !stopped || rows[0].Enabled || slices.Index(calls, "systemctl --user disable rimokon-schedule.timer") <= slices.Index(calls, "systemctl --user stop rimokon-schedule.timer") {
				t.Fatalf("uninstall didn't disable recurring schedules: %d %v %+v", code, stopped, rows)
			}
		})
	}
}

func TestUninstallWarnsAndContinuesWhenScheduleStateCannotBeStopped(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux schedules")
	}
	for _, tc := range []struct {
		name, state      string
		manager, stopped bool
	}{{"missing systemctl", "active", false, false}, {"unreadable schedules", "unreadable", true, true}, {"versioned schedules", "versioned", true, true}, {"timer only", "none", false, false}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.wantCode(0)
			store := schedule.Store{Dir: f.homePath(".local/state/beam/schedule")}
			timer := filepath.Join(store.Dir, "rimokon-schedule.timer")
			if tc.state == "active" {
				rule, _ := schedule.ParseRule("daily", "23:00", "UTC")
				plan := schedule.Plan{Actions: []schedule.Action{{Target: schedule.Target{Type: "tv", Name: "living", Revision: strings.Repeat("a", 64)}, Command: "off"}}}
				if _, err := store.Add(t.Context(), rule, plan, time.Now(), nil); err != nil {
					t.Fatal(err)
				}
			}
			writeFile(t, timer, "# Generated by Rimokon schedule\n", 0600)
			switch tc.state {
			case "versioned":
				writeFile(t, filepath.Join(store.Dir, "schedules.json"), `{"version":2,"records":[]}`, 0600)
			case "unreadable":
				if err := os.Mkdir(filepath.Join(store.Dir, "schedules.json"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			f.commands.tools["systemctl"] = tc.manager
			f.commands.scheduleFragment = timer
			code := f.run("--uninstall")
			if code != 0 || !strings.Contains(f.err.String(), "rimokon-schedule.timer") || !strings.Contains(f.err.String(), "systemctl --user stop rimokon-schedule.timer && systemctl --user disable rimokon-schedule.timer") {
				t.Fatalf("uninstall should continue with manual timer instruction: %d %s", code, f.err.String())
			}
			if got := slices.Contains(f.commandNames(), "systemctl --user stop rimokon-schedule.timer"); got != tc.stopped {
				t.Errorf("stop calls %v, want stop=%t", f.commandNames(), tc.stopped)
			}
			if _, err := os.Lstat(f.homePath(".local/bin/beam")); !os.IsNotExist(err) {
				t.Fatal("Beam was left installed")
			}
			if tc.state == "active" {
				rows, err := store.List(t.Context())
				if err != nil || len(rows) != 1 || rows[0].Enabled {
					t.Fatal("saved schedules remained armed")
				}
			}
		})
	}
}

func TestRetiredBeamCoreLink(t *testing.T) {
	for _, owned := range []bool{true, false} {
		t.Run(fmt.Sprintf("owned_%t", owned), func(t *testing.T) {
			f := newFixture(t)
			// Simulate unpacking a new source archive over an older checkout.
			retired := ".local/bin/beam-core"
			symlink(t, "beam", f.srcPath(retired))
			target := f.homePath("foreign")
			if owned {
				target = f.srcPath(retired)
			}
			symlink(t, target, f.homePath(retired))
			f.wantCode(0)
			if owned {
				wantAbsent(t, f.homePath(retired))
			} else {
				wantLink(t, f.homePath(retired), target)
			}
			for _, name := range []string{"beam", "cast", "dlna", "tv-screen"} {
				wantLink(t, f.homePath(".local/bin/"+name), f.srcPath(".local/bin/"+name))
			}
		})
	}
}

func TestUninstallChecksTimerEvenWhenDefaultStoreIsAbsent(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux schedules")
	}
	for _, tc := range []struct {
		name                                    string
		storeExists, foreign, manager           bool
		queryFails, fragmentMissing, ownMissing bool
	}{
		{name: "absent store with foreign timer", foreign: true, manager: true},
		{name: "present store without own timer", storeExists: true, foreign: true, manager: true},
		{name: "absent store with loaded foreign timer", foreign: true, manager: true, fragmentMissing: true},
		{name: "present store with loaded foreign timer", storeExists: true, foreign: true, manager: true, fragmentMissing: true},
		{name: "manager reports own missing timer", manager: true, ownMissing: true},
		{name: "no saved store or timer", manager: true},
		{name: "no saved store or systemctl"},
		{name: "manager cannot answer", manager: true, queryFails: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.wantCode(0)
			dir := f.homePath(".local/state/rimokon/schedule")
			if tc.storeExists {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			f.commands.tools["systemctl"] = tc.manager
			if tc.queryFails {
				f.commands.scheduleShowErr = fakeExit(1)
			}
			if tc.foreign {
				f.commands.scheduleFragment = f.homePath("other/beam/schedule/rimokon-schedule.timer")
				if !tc.fragmentMissing {
					writeFile(t, f.commands.scheduleFragment, "# Generated by Rimokon schedule\n", 0600)
				}
			}
			if tc.ownMissing {
				f.commands.scheduleFragment = filepath.Join(dir, "rimokon-schedule.timer")
			}
			code := f.run("--uninstall")
			if tc.foreign {
				if code == 0 || !strings.Contains(f.err.String(), "another store") || !strings.Contains(f.err.String(), "XDG_STATE_HOME") {
					t.Fatalf("foreign timer should block uninstall: %d %s", code, f.err.String())
				}
				wantLink(t, f.homePath(".local/bin/beam"), f.srcPath(".local/bin/beam"))
			} else {
				if code != 0 {
					t.Fatalf("uninstall failed: %d %s", code, f.err.String())
				}
				wantAbsent(t, f.homePath(".local/bin/beam"))
				if (!tc.manager || tc.queryFails || tc.ownMissing) && !strings.Contains(f.err.String(), "systemctl --user stop rimokon-schedule.timer && systemctl --user disable rimokon-schedule.timer") {
					t.Fatal("unavailable manager did not give the manual stop instruction")
				}
			}
			if tc.manager && !slices.Contains(f.commandNames(), "systemctl --user show --property=FragmentPath --value rimokon-schedule.timer") {
				t.Fatal("systemd timer ownership wasn't checked")
			}
			if slices.Contains(f.commandNames(), "systemctl --user stop rimokon-schedule.timer") || slices.Contains(f.commandNames(), "systemctl --user disable rimokon-schedule.timer") {
				t.Fatal("stopped a timer without proving ownership")
			}
			if !tc.storeExists {
				wantAbsent(t, dir)
			}
		})
	}
}
