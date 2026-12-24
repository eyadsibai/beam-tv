package ci

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
)

var aurPackages = []string{"rimokon-bin", "rimokon"}
var quotedFieldItem = regexp.MustCompile(`'[^']*'|"[^"]*"`)

// packageField reads the quoted items as the PKGBUILD writes them (one per
// line or on one line), distinguishing an absent field from an empty array.
func packageField(pkgbuild, name string) []string {
	m := regexp.MustCompile(`(?ms)^` + regexp.QuoteMeta(name) + `=\((.*?)\)\s*$`).FindStringSubmatch(pkgbuild)
	if m == nil {
		return nil
	}
	return append([]string{}, quotedFieldItem.FindAllString(m[1], -1)...)
}

func aurFile(t *testing.T, parts ...string) string {
	t.Helper()
	return filepath.Join(append([]string{packagingRoot(t), "packaging", "aur"}, parts...)...)
}

func aurPKGBUILD(t *testing.T, name string) string {
	t.Helper()
	return packagingRead(t, aurFile(t, name, "PKGBUILD"))
}

func packagingRequireContains(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Errorf("missing %q in %s", part, text)
		}
	}
}

func packagingRequireAll(t *testing.T, got []string, expected ...string) {
	t.Helper()
	for _, want := range expected {
		if !slices.Contains(got, want) {
			t.Errorf("%q missing %q", got, want)
		}
	}
}

func unquoteFields(fields []string) []string {
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		out = append(out, strings.Trim(field, `'"`))
	}
	return out
}

func packagingSortedSet(values []string) []string {
	out := slices.Clone(values)
	slices.Sort(out)
	return slices.Compact(out)
}

func TestAURPackagesNeedSamePrograms(t *testing.T) {
	// The same Beam, so both packages have the same dependency arrays.
	for _, name := range []string{"depends", "optdepends"} {
		want := packageField(aurPKGBUILD(t, "rimokon"), name)
		got := packageField(aurPKGBUILD(t, "rimokon-bin"), name)
		if len(want) == 0 || !slices.Equal(got, want) {
			t.Errorf("%s: beam-tv-bin %q, beam-tv %q", name, got, want)
		}
	}
}

func TestAURDefaultInstallKeepsFFmpegAndOptionalExtractor(t *testing.T) {
	for _, name := range aurPackages {
		t.Run(name, func(t *testing.T) {
			text := aurPKGBUILD(t, name)
			if got := packageField(text, "depends"); !slices.Equal(got, []string{"'ffmpeg'"}) {
				t.Errorf("depends = %q, want ['ffmpeg']", got)
			}
			var optional []string
			for _, item := range unquoteFields(packageField(text, "optdepends")) {
				pkg, _, _ := strings.Cut(item, ":")
				optional = append(optional, pkg)
			}
			packagingRequireAll(t, optional, "yt-dlp", "iproute2", "quickshell", "ttf-jetbrains-mono-nerd")
		})
	}
	if packageField(aurPKGBUILD(t, "rimokon"), "checkdepends") != nil {
		t.Error("fast source check should not require full-CI dependencies")
	}
	if packageField(aurPKGBUILD(t, "rimokon-bin"), "checkdepends") != nil {
		t.Error("prebuilt package unexpectedly declares test dependencies")
	}
}

func TestOtherPackagesDoNotWrapOptionalOrTestTools(t *testing.T) {
	root := packagingRoot(t)
	brew := packagingRead(t, filepath.Join(root, "packaging", "homebrew", "Formula", "rimokon.rb"))
	var deps []string
	for _, m := range regexp.MustCompile(`(?m)^  depends_on "([^"]+)"(.*)$`).FindAllStringSubmatch(brew, -1) {
		if m[2] == "" {
			deps = append(deps, m[1])
		}
	}
	if got := packagingSortedSet(deps); !slices.Equal(got, []string{"ffmpeg"}) {
		t.Errorf("Homebrew runtime dependencies %q, want ffmpeg", got)
	}
	packagingRequireContains(t, brew, "brew install yt-dlp")
	nix := packagingRead(t, filepath.Join(root, "flake.nix"))
	packagingRequireContains(t, nix, "nativeBuildInputs = [ makeBinaryWrapper ];")
	var pathLines []string
	for _, line := range strings.Split(nix, "\n") {
		if strings.Contains(line, "--prefix PATH") || strings.Contains(line, "--suffix PATH") {
			pathLines = append(pathLines, line)
		}
	}
	if len(pathLines) == 0 {
		t.Fatal("no wrapped PATH")
	}
	paths := strings.Join(pathLines, "\n")
	packagingRequireContains(t, paths, "ffmpeg-headless")
	if regexp.MustCompile(`\b(?:python3?|uv|jq|yt-dlp|iproute2|bash|fish|zsh|nodejs|go|quickshell)\b`).MatchString(paths) {
		t.Errorf("Nix wrapped optional/test tool in PATH: %s", paths)
	}
}

// Arch's makepkg makes a -debug package beside each by default, and yay installs it. Any two of
// those have the same file, so a move between the names would fail.
func TestAURPackagesHaveNoDebugPackages(t *testing.T) {
	for _, pkg := range allAURPackages {
		packagingRequireAll(t, unquoteFields(packageField(aurPKGBUILD(t, pkg), "options")), "!debug")
	}
}

// Any two of them are the same program in the same places. The old names have no version there:
// those packages go on getting every release.
func TestAURPackagesReplaceEachOtherAndOldGitPackage(t *testing.T) {
	for _, pkg := range allAURPackages {
		var want []string
		for _, other := range append(slices.Clone(allAURPackages), "beam-tv-git") {
			if other != pkg {
				want = append(want, other)
			}
		}
		got := packagingSortedSet(unquoteFields(packageField(aurPKGBUILD(t, pkg), "conflicts")))
		if !slices.Equal(got, packagingSortedSet(want)) {
			t.Errorf("%s: conflicts %q, want %q", pkg, got, want)
		}
	}
}

func TestAURReleaseWorkflowLinesToFillIn(t *testing.T) {
	for _, tc := range []struct {
		pkg      string
		prefixes []string
	}{
		{"rimokon", []string{"pkgver=", "sha256sums="}},
		{"rimokon-bin", []string{"pkgver=", "sha256sums=", "sha256sums_x86_64=", "sha256sums_aarch64="}},
	} {
		text := aurPKGBUILD(t, tc.pkg)
		for _, prefix := range tc.prefixes {
			matches := regexp.MustCompile(`(?m)^`+regexp.QuoteMeta(prefix)).FindAllString(text, -1)
			if len(matches) != 1 {
				t.Errorf("%s: %s appears %d times, want 1", tc.pkg, prefix, len(matches))
			}
		}
	}
	workflow := packagingRead(t, filepath.Join(packagingRoot(t), ".github", "workflows", "release.yml"))
	for _, asset := range []string{"rimokon-linux-amd64", "rimokon-linux-arm64"} {
		packagingRequireContains(t, workflow, asset)
		packagingRequireContains(t, aurPKGBUILD(t, "rimokon-bin"), asset)
	}
}

func TestReleaseLayoutComesFromCheckedOutTag(t *testing.T) {
	workflow := packagingRead(t, filepath.Join(packagingRoot(t), ".github", "workflows", "release.yml"))
	// Execute just the two local layout selection blocks, never a release step.
	selections := regexp.MustCompile(`(?ms)^          if \[ -f packaging/aur/rimokon/PKGBUILD \]; then\n.*?^          fi$`).FindAllString(workflow, -1)
	selections = slices.DeleteFunc(selections, func(block string) bool { return !strings.Contains(block, "program=rimokon") })
	if len(selections) != 2 {
		t.Fatalf("found %d layout selections, want 2", len(selections))
	}
	tools := packagingTools(t, "bash")
	for i, selection := range selections {
		// The regex matches the YAML block's ten-space indentation.
		script := strings.TrimPrefix(strings.ReplaceAll(selection, "\n          ", "\n"), "          ") + `
printf "%s\n" "$program"`
		for _, program := range []string{"rimokon", "beam", "beam-core", ""} {
			name := program
			if name == "" {
				name = "missing"
			}
			t.Run(fmt.Sprintf("selection%d/%s", i+1, name), func(t *testing.T) {
				dir := t.TempDir()
				if program == "rimokon" {
					packagingMkdir(t, filepath.Join(dir, "packaging", "aur", "rimokon"))
					testFile(t, filepath.Join(dir, "packaging", "aur", "rimokon", "PKGBUILD"), "fixture", 0600)
					packagingMkdir(t, filepath.Join(dir, "core", "cmd", "rimokon"))
				} else if program != "" {
					packagingMkdir(t, filepath.Join(dir, "core", "cmd", program))
				}
				result := runPackaging(t, dir, tools, nil, false, "-e", "-c", script)
				if program == "" {
					if result.code == 0 || !strings.Contains(result.err, "no Beam command") {
						t.Fatalf("missing program: %+v", result)
					}
				} else if result.code != 0 || result.out != program+"\n" {
					t.Fatalf("want %q, got %+v", program, result)
				}
			})
		}
	}
	packagingRequireContains(t, workflow, "beam-core-linux-amd64", "beam-core-linux-arm64", "beam-linux-amd64", "beam-linux-arm64", `elif [ "$RELEASE_PROGRAM" = beam ]; then`, "usr/lib/beam-tv/bin/beam-core")
}

func TestAURUpgradeMessageExplainsPersistedMenuRows(t *testing.T) {
	tools := packagingTools(t, "bash", "cat", "grep")
	result := runPackaging(t, t.TempDir(), tools, nil, false, "-c", `source "$1"; post_upgrade`, "_", aurFile(t, "rimokon.install"))
	if result.code != 0 {
		t.Fatal(result.err)
	}
	packagingRequireContains(t, result.out, "Keep jq installed until", "rimokon menu install as your normal user", "rolling back", "reinstall jq", "rimokon remote --window, rimokon cast --window", "ttf-jetbrains-mono-nerd", "/usr/share/rimokon/skills/rimokon/SKILL.md")
	if strings.Contains(result.out, "cp -r /usr/share/rimokon/skills/rimokon") {
		t.Error("copying the skill directory would copy a dangling relative symlink")
	}
	if strings.Contains(result.out, "omarchy-rimokon-plugin") {
		t.Error("package hook names a mirror that may not have been published")
	}
}

func TestAURWidgetMessageOnlyNamesShippedPlugin(t *testing.T) {
	for _, tc := range []struct{ manifest, want, absent string }{
		{`{"id":"eyad.beam"}`, "omarchy plugin enable eyad.beam", "eyad.rimokon"},
		{`{"id":"eyad.rimokon"}`, "omarchy plugin enable eyad.rimokon", "omarchy plugin enable eyad.beam"},
		{"", "rimokon setup", "omarchy plugin enable"},
	} {
		t.Run(tc.manifest, func(t *testing.T) {
			dir, tools := t.TempDir(), packagingTools(t, "bash", "grep", "cat")
			manifest := filepath.Join(dir, "manifest.json")
			if tc.manifest != "" {
				testFile(t, manifest, tc.manifest, 0600)
			}
			r := runPackaging(t, dir, tools, nil, false, "-e", "-c", `source "$1"; package_widget_message "$2"`, "_", aurFile(t, "rimokon.install"), manifest)
			if r.code != 0 || !strings.Contains(r.out, tc.want) || strings.Contains(r.out, tc.absent) {
				t.Fatalf("widget message = %+v, want %q, absent %q", r, tc.want, tc.absent)
			}
			// Only a renamed widget has an old one to replace, and it's said first: enabling the
			// new one and removing the old one loses the old one's place and settings.
			before, _, _ := strings.Cut(r.out, "omarchy plugin enable")
			if strings.Contains(before, "rimokon --widget-migrate") != strings.Contains(tc.manifest, "eyad.rimokon") {
				t.Errorf("when to run rimokon --widget-migrate: %q", r.out)
			}
			for _, loses := range []string{"remove", "disable"} {
				if strings.Contains(r.out, loses) {
					t.Errorf("the message says to %s a widget: %q", loses, r.out)
				}
			}
		})
	}
}

func TestAURPackagesShareInstallMessage(t *testing.T) {
	want := packagingRead(t, aurFile(t, "rimokon.install"))
	for _, name := range aurPackages {
		if got := packagingRead(t, aurFile(t, name, "rimokon.install")); got != want {
			t.Errorf("%s: install message differs from common hook", name)
		}
	}
}

func TestAURInstallFilesLaysOutBeam(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("GNU install and find")
	}
	if _, err := exec.LookPath("install"); err != nil {
		t.Skip("GNU install and find")
	}
	tmp := t.TempDir()
	pkgdir, beam := filepath.Join(tmp, "pkg"), filepath.Join(tmp, "beam")
	testFile(t, beam, "#!/bin/sh\n", 0o600)
	// This is the package() layout helper, not install.sh. The only destination
	// is a temporary package tree, and the input program is a dummy file.
	tools := packagingTools(t, "bash", "install", "ln", "find", "sed", "mkdir", "cat", "grep")
	home := t.TempDir()
	xdg := filepath.Join(home, "managed-config")
	for _, dir := range []string{filepath.Join(home, ".config"), xdg} {
		packagingMkdir(t, filepath.Join(dir, "beam", "keys"))
		testFile(t, filepath.Join(dir, "beam", "keys", "sentinel"), "paired", 0600)
	}
	env := []string{"HOME=" + home, "XDG_CONFIG_HOME=" + xdg}
	result := runPackaging(t, packagingRoot(t), tools, env, false, aurFile(t, "install-files.sh"), pkgdir, beam, "rimokon-bin")
	if result.code != 0 {
		t.Fatalf("install-files.sh: %+v", result)
	}
	hook := runPackaging(t, packagingRoot(t), tools, env, false, "-c", `source "$1"; post_install; post_upgrade`, "_", aurFile(t, "rimokon.install"))
	if hook.code != 0 {
		t.Fatalf("package hook: %+v", hook)
	}
	manifestPath := filepath.Join(pkgdir, "usr/share/beam-tv/omarchy-plugin/manifest.json")
	var installedPlugin struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(packagingRead(t, manifestPath)), &installedPlugin); err != nil {
		t.Fatal(err)
	}
	widget := runPackaging(t, packagingRoot(t), tools, env, false, "-e", "-c", `source "$1"; package_widget_message "$2"`, "_", aurFile(t, "rimokon.install"), manifestPath)
	if widget.code != 0 || !strings.Contains(widget.out, "omarchy plugin enable "+installedPlugin.ID) ||
		strings.Contains(widget.out, "rimokon --widget-migrate") != (installedPlugin.ID == "eyad.rimokon") {
		t.Errorf("installed widget %q got incorrect instructions: %+v", installedPlugin.ID, widget)
	}
	for _, dir := range []string{filepath.Join(home, ".config"), xdg} {
		if _, err := os.Lstat(filepath.Join(dir, "rimokon")); !os.IsNotExist(err) {
			t.Fatalf("package or hook created new settings directory: %v", err)
		}
		if got := packagingRead(t, filepath.Join(dir, "beam", "keys", "sentinel")); got != "paired" {
			t.Fatalf("legacy pairing changed: %q", got)
		}
	}
	if err := filepath.WalkDir(pkgdir, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && (strings.HasSuffix(path, "/.config/rimokon") || strings.HasSuffix(path, "/etc/xdg/rimokon")) {
			t.Errorf("package contains a new settings directory: %s", path)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	lib := filepath.Join(pkgdir, "usr", "lib", "beam-tv", "bin")
	installed := filepath.Join(lib, "rimokon")
	info, err := os.Lstat(installed)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o100 == 0 || packagingRead(t, installed) != packagingRead(t, beam) {
		t.Fatalf("beam is not the executable input file: %v", info.Mode())
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(lib), "share", "beam")); !os.IsNotExist(err) {
		t.Fatalf("legacy share/beam exists: %v", err)
	}
	examples := filepath.Join(pkgdir, "usr", "share", "beam-tv", "examples")
	configFile := filepath.Join(examples, "config.toml")
	if info, err := os.Lstat(configFile); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("packaged TOML example is not a regular file: %v", err)
	}
	if got, err := os.ReadFile(configFile); err != nil || string(got) != packagingRead(t, filepath.Join(packagingRoot(t), "examples", "config.toml")) {
		t.Errorf("packaged TOML example is missing or differs from the source: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(examples, "config")); !os.IsNotExist(err) {
		t.Errorf("legacy settings example exists: %v", err)
	}
	license, err := os.Stat(filepath.Join(pkgdir, "usr", "share", "licenses", "rimokon-bin", "LICENSE"))
	if err != nil || !license.Mode().IsRegular() {
		t.Fatalf("license missing: %v", err)
	}
	for _, path := range []string{filepath.Join(pkgdir, "usr/bin/beam-core"), filepath.Join(lib, "beam-core")} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("retired packaged alias %s exists: %v", path, err)
		}
	}
	for _, tool := range []string{"rimokon", "beam", "cast", "dlna", "tv-screen"} {
		path := filepath.Join(pkgdir, "usr", "bin", tool)
		if got, err := os.Readlink(path); err != nil || got != "/usr/lib/beam-tv/bin/"+tool {
			t.Errorf("%s link = %q, %v", tool, got, err)
		}
		if tool != "rimokon" {
			if got, err := os.Readlink(filepath.Join(lib, tool)); err != nil || got != "rimokon" {
				t.Errorf("lib %s link = %q, %v", tool, got, err)
			}
		}
	}
	if err := filepath.WalkDir(pkgdir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		for _, prefix := range []string{"lgtv", "samsungtv", "androidtv", "cectv", "atvadb"} {
			if strings.HasPrefix(entry.Name(), prefix) && !strings.HasPrefix(entry.Name(), "lgtv-devmode") {
				t.Errorf("legacy packaged file %s", path)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// The native compatibility entry point is a relative link to the
	// packaged executable. It must resolve within the temporary package
	// tree exactly as the installed Beam resolves its app directory.
	app := filepath.Join(pkgdir, "usr", "share", "beam-tv", "apps", "linux")
	openWindow := filepath.Join(app, "open-window")
	if target, err := os.Readlink(openWindow); err != nil || target != "../../../../lib/beam-tv/bin/beam" {
		t.Fatalf("open-window: link %q, %v", target, err)
	}
	if launcher, err := os.Stat(openWindow); err != nil || launcher.Mode().Perm()&0o100 == 0 || !os.SameFile(launcher, info) {
		t.Fatalf("open-window does not resolve to the installed executable: %v", err)
	}
	for _, name := range []string{"shell.qml", "RemoteWindow.qml", "CastWindow.qml", "Rimokon/Style.qml", "i18n/ar.json"} {
		file := filepath.Join(app, name)
		stat, err := os.Lstat(file)
		if err != nil || !stat.Mode().IsRegular() || stat.Mode().Perm()&0o111 != 0 {
			t.Fatalf("%s is not an ordinary nonexecutable app file: %v", name, err)
		}
		if packagingRead(t, file) != packagingRead(t, filepath.Join(packagingRoot(t), "apps", "linux", name)) {
			t.Errorf("%s: installed contents differ from the app source", name)
		}
	}
	desktop := filepath.Join(packagingRoot(t), ".local/share/applications/rimokon.desktop")
	if _, err := os.Stat(desktop); err == nil {
		path := filepath.Join(pkgdir, "usr/share/applications/rimokon.desktop")
		if packagingRead(t, path) != packagingRead(t, desktop) {
			t.Error("installed desktop entry differs from the source")
		}
	} else if !os.IsNotExist(err) {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(filepath.Join(lib, "../../../share/beam-tv/apps/linux"))
	resolvedApp, appErr := filepath.EvalSymlinks(app)
	if err != nil || appErr != nil || resolved != resolvedApp {
		t.Errorf("application directory relative to the installed binary: %q, %v; expected %q, %v", resolved, err, resolvedApp, appErr)
	}

	skills := filepath.Join(pkgdir, "usr/share/beam-tv/skills")
	if legacy, err := os.Lstat(filepath.Join(skills, "beam")); err != nil || !legacy.IsDir() {
		t.Fatalf("old packaged skill must remain a real directory: %v", err)
	}
	if link, err := os.Readlink(filepath.Join(skills, "rimokon")); err != nil || link != "beam" {
		t.Fatalf("new skill should be a link to the preserved directory: %q, %v", link, err)
	}
	sourceSkill := filepath.Join(packagingRoot(t), "skills/rimokon/SKILL.md")
	if _, err := os.Stat(sourceSkill); os.IsNotExist(err) {
		sourceSkill = filepath.Join(packagingRoot(t), "skills/beam/SKILL.md")
	}
	if packagingRead(t, filepath.Join(skills, "rimokon/SKILL.md")) != packagingRead(t, sourceSkill) {
		t.Error("installed skill is not the current source skill")
	}
	unit := packagingRead(t, filepath.Join(pkgdir, "usr", "lib", "systemd", "user", "rimokon-mpris.service"))
	packagingRequireContains(t, unit, "\nExecStart=/usr/bin/rimokon mpris\n")
}

func TestNativeContributorAndAURDocumentation(t *testing.T) {
	readme := packagingRead(t, filepath.Join(packagingRoot(t), "README.md"))
	if strings.Contains(readme, "uvx ruff") || !strings.Contains(readme, "go vet") {
		t.Error("contributor checks should name Go checks")
	}
	aur := packagingRead(t, aurFile(t, "README.md"))
	if !strings.Contains(aur, "rimokon-linux-") || strings.Contains(aur, "the `beam-core` the release attached") {
		t.Error("AUR documentation still names the legacy artifact")
	}
}

func TestReleaseBuildsEmbedBeamVersion(t *testing.T) {
	for _, path := range []string{".github/workflows/release.yml", "flake.nix", "packaging/aur/rimokon/PKGBUILD", "packaging/homebrew/Formula/rimokon.rb"} {
		if source := packagingRead(t, filepath.Join(packagingRoot(t), path)); !strings.Contains(source, "internal/version.release=") {
			t.Errorf("%s does not set the Beam version at build time", path)
		}
	}
}

func TestVersionIsDocumented(t *testing.T) {
	for _, path := range []string{"README.md", "docs/using-beam.md", "skills/rimokon/SKILL.md", "site/index.html"} {
		if text := packagingRead(t, filepath.Join(packagingRoot(t), path)); !strings.Contains(text, "rimokon version") && !strings.Contains(text, "beam version") {
			t.Errorf("%s omits the installed version command", path)
		}
	}
}

func TestNixVersionNamesRevision(t *testing.T) {
	flake := packagingRead(t, filepath.Join(packagingRoot(t), "flake.nix"))
	declaration := regexp.MustCompile(`(?m)^\s*version = [^;]+;`).FindString(flake)
	if !strings.Contains(declaration, "self.shortRev") || !strings.Contains(declaration, "self.dirtyShortRev") || strings.Contains(declaration, "lastModifiedDate") {
		t.Errorf("Nix version does not identify its commit: %q", declaration)
	}
	// A flake can't see its tag, so the release is the newest one with notes (#803)
	ciWorkflowContains(t, "Nix version", declaration, `"${release}+${`)
	ciWorkflowContains(t, "Nix release", flake, "builtins.readDir ./docs/release-notes", "builtins.compareVersions a b > 0")
	notes, err := os.ReadDir(filepath.Join(packagingRoot(t), "docs/release-notes"))
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range notes {
		if !regexp.MustCompile(`^v\d+\.\d+\.\d+\.md$`).MatchString(n.Name()) {
			t.Errorf("docs/release-notes/%s: Nix takes the names in this folder for releases", n.Name())
		}
	}
}

func TestHomebrewHintsSayRimokon(t *testing.T) {
	formula := packagingRead(t, filepath.Join(packagingRoot(t), "packaging/homebrew/Formula/rimokon.rb"))
	_, hints, _ := strings.Cut(formula, "def caveats")
	hints, _, _ = strings.Cut(hints, "\n    EOS")
	if !strings.Contains(hints, "rimokon setup") || strings.Contains(hints, "Beam") {
		t.Errorf("the formula's hints say Beam, or aren't found:\n%s", hints)
	}
}

func TestOtherPackagesRetireBeamCoreLink(t *testing.T) {
	root := packagingRoot(t)
	for _, tc := range []struct {
		path    string
		retired []string
	}{
		{"flake.nix", []string{"ln -s beam $out/bin/beam-core", "for t in beam-core $tools"}},
		{"packaging/homebrew/Formula/rimokon.rb", []string{`tools + ["beam-core"]`}},
	} {
		text := packagingRead(t, filepath.Join(root, tc.path))
		for _, old := range tc.retired {
			if strings.Contains(text, old) {
				t.Errorf("%s installs the retired alias: %q", tc.path, old)
			}
		}
	}
}

// The Mac permission instructions must name the executable shipped by Brew
// and the release. Keep this check runnable on Linux as well.
func TestMacFirewallNamesInstalledBeam(t *testing.T) {
	source := packagingRead(t, filepath.Join(packagingRoot(t), "core/internal/cli/firewall.go"))
	if strings.Contains(source, "allow beam for casting") || !strings.Contains(source, "allow rimokon for casting") {
		t.Error("the Mac firewall advice must name rimokon")
	}
}

// These clients ship separately from the executable. A surviving reference
// to the old command could pass Go tests and fail after a package upgrade.
func TestShippedClientsDoNotReferenceBeamCore(t *testing.T) {
	root := packagingRoot(t)
	for _, dir := range []string{".config/omarchy/plugins/eyad.rimokon", ".config/fish/completions", "macos/Sources/Beam", "extension", "examples/systemd", "apps/linux"} {
		path := filepath.Join(root, dir)
		if dir == "apps/linux" {
			if _, err := os.Stat(path); os.IsNotExist(err) {
				continue // the Linux app is not present on every release branch
			}
		}
		if err := filepath.WalkDir(path, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !entry.Type().IsRegular() {
				return nil
			}
			switch filepath.Ext(path) {
			case ".qml", ".swift", ".fish", ".sh", ".js", ".json", ".html", ".go", ".cpp", ".h", ".service", ".timer":
				if strings.Contains(packagingRead(t, path), "beam-core") {
					t.Errorf("retired beam-core reference in %s", path)
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
}
