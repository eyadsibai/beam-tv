package ci

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// The new packages take the old ones' place when someone asks for them.
func TestRimokonArchPackagesStandInForTheOldOnes(t *testing.T) {
	for _, pkg := range aurPackages {
		spec := aurPKGBUILD(t, pkg)
		for _, old := range []string{"beam-tv", "beam-tv-bin"} {
			packagingRequireAll(t, unquoteFields(packageField(spec, "provides")), old+"=$pkgver")
			packagingRequireAll(t, unquoteFields(packageField(spec, "replaces")), old)
		}
	}
}

// oldAURPackages are the names from before the rename, with the package that each is the same as.
var oldAURPackages = map[string]string{"beam-tv": "rimokon", "beam-tv-bin": "rimokon-bin"}

// Omarchy updates the AUR's packages with yay --noconfirm, which answers no when pacman asks
// whether to remove a package. An old package that only depends on the new one would need that,
// and would end everybody's update, other packages' too. So each stays a package of its own.
func TestOldAURPackagesAreTheSameProgramUnderTheirOldName(t *testing.T) {
	own := regexp.MustCompile(`(?m)^(?:#.*|(?:pkgname|pkgdesc|provides|conflicts|replaces|install)=.*)\n`)
	for old, renamed := range oldAURPackages {
		text := aurPKGBUILD(t, old)
		if got, want := own.ReplaceAllString(text, ""), own.ReplaceAllString(aurPKGBUILD(t, renamed), ""); got != want {
			t.Errorf("%s differs from %s in more than its name:\n%s\nwant\n%s", old, renamed, got, want)
		}
		packagingRequireContains(t, text, "\npkgname="+old+"\n", "\ninstall=beam-tv.install\n")
		if deps := unquoteFields(packageField(text, "depends")); !reflect.DeepEqual(deps, []string{"ffmpeg"}) {
			t.Errorf("%s depends on %q: an update would have to bring another package in its place", old, deps)
		}
		if packageField(text, "replaces") != nil {
			t.Errorf("%s would take the new package's place", old)
		}
	}
}

// Their message is the new packages', and says where to find those.
func TestOldAURPackagesSayTheNewName(t *testing.T) {
	const says = `==> Beam is now called Rimokon. This package goes on getting every release under the old name.
==> To move to the new name whenever you like: yay -S rimokon-bin (or rimokon, built from source).
`
	tools := packagingTools(t, "bash", "cat", "grep")
	for _, hook := range []string{"post_install", "post_upgrade"} {
		run := func(file string) string {
			r := runPackaging(t, t.TempDir(), tools, nil, false, "-e", "-c", `source "$1"; `+hook, "_", aurFile(t, file))
			if r.code != 0 {
				t.Fatalf("%s of %s: %+v", hook, file, r)
			}
			return r.out
		}
		if got, want := run("beam-tv.install"), run("rimokon.install")+says; got != want {
			t.Errorf("%s of the old packages says\n%s\nwant\n%s", hook, got, want)
		}
	}
	for old := range oldAURPackages {
		if got, err := os.Readlink(aurFile(t, old, "beam-tv.install")); err != nil || got != "../beam-tv.install" {
			t.Errorf("%s hasn't the old packages' message: %q, %v", old, got, err)
		}
	}
}

func TestRimokonPackageRenameArtifacts(t *testing.T) {
	root := packagingRoot(t)
	brew := packagingRead(t, filepath.Join(root, "packaging/homebrew/Formula/rimokon.rb"))
	packagingRequireContains(t, brew, "class Rimokon < Formula", "bin_dir/\"rimokon\"", "%w[rimokon beam cast dlna]", `(share/"beam-tv/apps").install "apps/linux"`, `(share/"beam-tv/apps/linux").install_symlink`, `assert_path_exists share/"beam-tv/apps/linux/shell.qml"`)
	cask := packagingRead(t, filepath.Join(root, "packaging/homebrew/Casks/rimokon.rb"))
	packagingRequireContains(t, cask, "cask \"rimokon\"", "Rimokon-macOS.zip", "app \"Rimokon.app\"", "uninstall quit: \"tv.beam.Beam\"")
	nix := packagingRead(t, filepath.Join(root, "flake.nix"))
	packagingRequireContains(t, nix, "pname = \"rimokon\";", "mainProgram = \"rimokon\";", "beam-tv = rimokon;", "default = rimokon;", "$lib/bin/rimokon")
	w := ciWorkflowRead(t, ".github/workflows/release.yml")
	ciWorkflowContains(t, "compatible asset verification", w.jobs["release"], "rimokon-linux-amd64", "rimokon-linux-arm64", "beam-linux-amd64", "beam-linux-arm64", "Rimokon-macOS.zip", "Beam-macOS.zip", "cmp")
	ciWorkflowContains(t, "new package publisher", w.jobs["aur"], `primary="rimokon rimokon-bin beam-tv beam-tv-bin"`)
	unit := packagingRead(t, filepath.Join(root, "examples/systemd/rimokon-mpris.service"))
	packagingRequireContains(t, unit, "ExecStart=%h/.local/bin/rimokon mpris", "Alias=beam-mpris.service")
}

func TestRimokonBinaryPackageKeepsVerifiedBytes(t *testing.T) {
	packagingRequireAll(t, unquoteFields(packageField(aurPKGBUILD(t, "rimokon-bin"), "options")), "!debug", "!strip")
	for _, workflow := range []string{".github/workflows/aur.yml", ".github/workflows/release.yml"} {
		text := ciPlanRead(t, workflow)
		packagingRequireContains(t, text, "check-arm64.sh")
		packagingRequireContains(t, text, "cmp \"$stage/usr/lib/beam-tv/bin/rimokon\"")
	}
	arm := packagingRead(t, filepath.Join(packagingRoot(t), "packaging/aur/check-arm64.sh"))
	packagingRequireContains(t, arm, `PKGDEST="$scratch" makepkg --config "$scratch/makepkg.conf"`, `bsdtar -xf "${archives[0]}"`, `grep -Fxq 'arch = aarch64'`, `cmp "$scratch/stage/usr/lib/beam-tv/bin/rimokon" "${input[0]}"`)
}

func TestRimokonHostedPackageUpgrade(t *testing.T) {
	w := ciWorkflowRead(t, ".github/workflows/ci.yml")
	ciWorkflowContains(t, "Homebrew local upgrade fixture", w.jobs["homebrew"], "run: packaging/homebrew/check-upgrade.sh")
	// A name or a flag after upgrade would hide that a plain one does nothing (homebrew_tap_test.go)
	check := "\n" + packagingRead(t, filepath.Join(packagingRoot(t), "packaging/homebrew/check-upgrade.sh"))
	packagingRequireContains(t, check, "\n  brew install eyadsibai/tap/beam-tv\n", "\nuntrusted \"rimokon is trusted before the upgrade, so this would prove nothing\"\nbrew update\nbrew upgrade\nupgraded ", "  brew install --cask eyadsibai/tap/beam\n",
		// from a tap that isn't trusted: skipped, then updated by the guide's own steps
		"\nbrew untrust --formula eyadsibai/tap/beam-tv\n", "\nbrew update\nbrew upgrade\ninstalled formula beam-tv 0.12.0\n", `docs/install.md >"$scratch/guide"`, "\nbash -euxo pipefail \"$scratch/guide\" </dev/null\nupgraded ")
	if strings.Contains(check, "brew migrate") || regexp.MustCompile(`brew trust [-a-z]`).MatchString(check) {
		t.Error("the Homebrew check does what nobody who upgrades does")
	}
	ciWorkflowContains(t, "Nix old and new attributes", w.jobs["nix"], "packages.x86_64-linux.rimokon.drvPath", "packages.x86_64-linux.beam-tv.drvPath")
}

func TestRimokonReleaseRequiresCompleteRenameInputs(t *testing.T) {
	w := ciWorkflowRead(t, ".github/workflows/release.yml")
	verify := ciWorkflowScript(t, proofStep(t, w.jobs["linux-ci"], "Require successful Linux CI on the tag"))
	_, script, ok := strings.Cut(verify, `echo "sha=$target" >> "$GITHUB_OUTPUT"`)
	if !ok {
		t.Fatal("missing approved tag verification")
	}
	for _, tc := range []struct {
		name, tag, want string
		files           []string
	}{
		{name: "old tag", tag: "v0.12.1", want: "packages=no\nrenamed=no\n"}, // the packages' part comes first: this one ends the step
		{name: "missing", tag: "v0.13.0"},
		{name: "partial", tag: "v0.13.0", files: []string{"packaging/aur/rimokon/PKGBUILD"}},
		{name: "future missing", tag: "v1.0.0"},
		{name: "complete", tag: "v0.13.0", want: "packages=yes\nrenamed=yes\n", files: []string{
			"packaging/aur/rimokon/PKGBUILD", "packaging/aur/rimokon-bin/PKGBUILD",
			"packaging/aur/beam-tv/PKGBUILD", "packaging/aur/beam-tv-bin/PKGBUILD",
			"packaging/aur/install-files.sh", "packaging/aur/check-files.sh", "packaging/aur/check-arm64.sh", "packaging/aur/rimokon.install", "packaging/aur/beam-tv.install",
			"packaging/homebrew/Formula/rimokon.rb", "packaging/homebrew/Casks/rimokon.rb",
			"packaging/homebrew/tap.sh",
			"examples/systemd/rimokon-mpris.service",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			files := tc.files
			if tc.name != "old tag" { // the packages' inputs are TestNativePackageEligibilityFailsClosed's
				files = append([]string{"packaging/linux/nfpm.yaml", "packaging/linux/upgrade-fixture.yaml", "packaging/linux/build-and-check.sh", "packaging/linux/check-installed.sh"}, files...)
			}
			for _, file := range files {
				if err := os.MkdirAll(filepath.Join(root, filepath.Dir(file)), 0700); err != nil {
					t.Fatal(err)
				}
				testFile(t, filepath.Join(root, file), "fixture\n", 0600)
			}
			outPath := filepath.Join(root, "output")
			cmd := exec.Command("bash", "-eu", "-c", script)
			cmd.Dir = root
			cmd.Env = append(os.Environ(), "TAG="+tc.tag, "GITHUB_OUTPUT="+outPath)
			out, err := cmd.CombinedOutput()
			got, _ := os.ReadFile(outPath)
			if (err == nil) != (tc.want != "") || tc.want != "" && string(got) != tc.want || tc.want == "" && strings.Contains(string(got), "renamed=") {
				t.Errorf("rename approval = %q, err = %v (%s), want %q", got, err, out, tc.want)
			}
		})
	}
}

func TestRimokonSourceCheckUsesHermeticFastUnits(t *testing.T) {
	for _, tc := range []struct {
		name, version string
		goStatus      string
		pass          bool
		wantGo        bool
	}{
		{"valid", "Rimokon v0.13.0", "0", true, true},
		{"wrong version", "Rimokon v0.12.0", "0", false, false},
		{"unit failure", "Rimokon v0.13.0", "3", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, tools := t.TempDir(), packagingTools(t, "bash", "mktemp", "rm")
			core := filepath.Join(root, "rimokon-0.13.0/core")
			packagingMkdir(t, core)
			shell := "#!" + filepath.Join(tools, "bash") + "\nset -eu\n"
			testFile(t, filepath.Join(core, "rimokon"), shell+`[[ "$1" = version && $BEAM_NO_DISCOVERY = 1 && $HOME = "$SOURCE"/.rimokon-check.* ]]
printf '%s\n' "$VERSION"`, 0700)
			testFile(t, filepath.Join(tools, "go"), shell+`[[ "$*" = 'test ./internal/version ./internal/shared/apps ./internal/shared/config' ]]
[[ "$BEAM_NO_DISCOVERY" = 1 && $HOME = "$SOURCE"/.rimokon-check.* && $XDG_CONFIG_HOME = "$HOME/config" ]]
printf 'go\n' > "$RECEIPT"
exit "$GO_STATUS"`, 0700)
			receipt := filepath.Join(root, "calls")
			env := []string{"SOURCE=" + root, "VERSION=" + tc.version, "GO_STATUS=" + tc.goStatus, "RECEIPT=" + receipt}
			r := runPackaging(t, root, tools, env, false, "-e", "-c", `source "$1"; pkgver=0.13.0; srcdir="$SOURCE"; check`, "_", aurFile(t, "rimokon", "PKGBUILD"))
			if (r.code == 0) != tc.pass {
				t.Errorf("check result = %+v, want pass %t", r, tc.pass)
			}
			calls, _ := os.ReadFile(receipt)
			if (string(calls) == "go\n") != tc.wantGo {
				t.Errorf("check called go: %q, want %t", calls, tc.wantGo)
			}
		})
	}
}

func TestRimokonLinuxDesktopEntryIsPackagedWhenPresent(t *testing.T) {
	root := packagingRoot(t)
	install := packagingRead(t, filepath.Join(root, "packaging/aur/install-files.sh"))
	packagingRequireContains(t, install, "desktop=.local/share/applications/rimokon.desktop", `[[ -f "$desktop" ]]`, `install -Dm644 "$desktop" "$pkgdir/usr/share/applications/rimokon.desktop"`)
	nix := packagingRead(t, filepath.Join(root, "flake.nix"))
	packagingRequireContains(t, nix, "desktop=.local/share/applications/rimokon.desktop", `[ -f "$desktop" ]`, `install -Dm644 "$desktop" $out/share/applications/rimokon.desktop`)
	brew := packagingRead(t, filepath.Join(root, "packaging/homebrew/Formula/rimokon.rb"))
	packagingRequireContains(t, brew, `desktop = completions/"applications/rimokon.desktop"`, `(share/"applications").install desktop if desktop.file?`)
}
