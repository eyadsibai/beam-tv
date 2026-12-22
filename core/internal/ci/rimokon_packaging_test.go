package ci

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestRimokonArchRenameBridge(t *testing.T) {
	for _, pkg := range []string{"rimokon", "rimokon-bin"} {
		t.Run(pkg, func(t *testing.T) {
			spec := aurPKGBUILD(t, pkg)
			for _, old := range []string{"beam-tv", "beam-tv-bin"} {
				if !strings.Contains(spec, old+"=$pkgver") ||
					!strings.Contains(spec, old+"<0.13.0") {
					t.Errorf("%s must provide and replace the pre-rename %s", pkg, old)
				}
				packagingRequireAll(t, unquoteFields(packageField(spec, "replaces")), old+"<0.13.0")
				packagingRequireAll(t, unquoteFields(packageField(spec, "conflicts")), old+"<0.13.0")
			}
		})
	}
	// Unversioned conflicts would prevent the dependency-only transition
	// package from coexisting with its replacement.
	for old, replacement := range map[string]string{"beam-tv": "rimokon", "beam-tv-bin": "rimokon-bin"} {
		text := aurPKGBUILD(t, old)
		if !reflect.DeepEqual(unquoteFields(packageField(text, "depends")), []string{replacement}) ||
			strings.Contains(text, "install-files.sh") || strings.Contains(text, "go build") {
			t.Errorf("%s must be a dependency-only transition", old)
		}
	}
}

func TestRimokonPackageRenameArtifacts(t *testing.T) {
	root := packagingRoot(t)
	for name, want := range map[string]map[string]string{
		"formula_renames.json": {"beam-tv": "rimokon"},
		"cask_renames.json":    {"beam": "rimokon"},
	} {
		data, err := os.ReadFile(filepath.Join(root, "packaging/homebrew", name))
		var got map[string]string
		if err != nil || json.Unmarshal(data, &got) != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s must retain old name mapping: %s (%v)", name, data, err)
		}
	}
	brew := packagingRead(t, filepath.Join(root, "packaging/homebrew/Formula/rimokon.rb"))
	packagingRequireContains(t, brew, "class Rimokon < Formula", "bin_dir/\"rimokon\"", "%w[rimokon beam cast dlna]")
	cask := packagingRead(t, filepath.Join(root, "packaging/homebrew/Casks/rimokon.rb"))
	packagingRequireContains(t, cask, "cask \"rimokon\"", "Rimokon-macOS.zip", "app \"Rimokon.app\"", "uninstall quit: \"tv.beam.Beam\"")
	nix := packagingRead(t, filepath.Join(root, "flake.nix"))
	packagingRequireContains(t, nix, "pname = \"rimokon\";", "mainProgram = \"rimokon\";", "beam-tv = rimokon;", "default = rimokon;", "$lib/bin/rimokon")
	w := ciWorkflowRead(t, ".github/workflows/release.yml")
	ciWorkflowContains(t, "compatible asset verification", w.jobs["release"], "rimokon-linux-amd64", "rimokon-linux-arm64", "beam-linux-amd64", "beam-linux-arm64", "Rimokon-macOS.zip", "Beam-macOS.zip", "cmp")
	ciWorkflowContains(t, "new package publisher", w.jobs["aur"], "rimokon rimokon-bin", "beam-tv beam-tv-bin", "git ls-remote")
	ciWorkflowContains(t, "brew rename setup", w.jobs["tap"], "formula_renames.json", "cask_renames.json", "Formula/rimokon.rb", "Casks/rimokon.rb")
	unit := packagingRead(t, filepath.Join(root, "examples/systemd/rimokon-mpris.service"))
	packagingRequireContains(t, unit, "ExecStart=%h/.local/bin/rimokon mpris", "Alias=beam-mpris.service")
}

func TestRimokonBinaryPackageKeepsVerifiedBytes(t *testing.T) {
	packagingRequireAll(t, unquoteFields(packageField(aurPKGBUILD(t, "rimokon-bin"), "options")), "!debug", "!strip")
	for _, workflow := range []string{".github/workflows/aur.yml", ".github/workflows/release.yml"} {
		text := ciPlanRead(t, workflow)
		packagingRequireContains(t, text, "cmp \"$stage/usr/lib/beam-tv/bin/rimokon\"")
	}
}

func TestRimokonHostedPackageUpgrade(t *testing.T) {
	w := ciWorkflowRead(t, ".github/workflows/ci.yml")
	ciWorkflowContains(t, "Homebrew local upgrade fixture", w.jobs["homebrew"], "brew install --formula beam/local/beam-tv", "formula_renames.json", "brew migrate --formula beam/local/beam-tv", "brew upgrade --formula --build-from-source beam/local/rimokon", "brew test beam/local/rimokon")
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
		{name: "old tag", tag: "v0.12.1", want: "renamed=no\n"},
		{name: "missing", tag: "v0.13.0"},
		{name: "partial", tag: "v0.13.0", files: []string{"packaging/aur/rimokon/PKGBUILD"}},
		{name: "future missing", tag: "v1.0.0"},
		{name: "complete", tag: "v0.13.0", want: "renamed=yes\n", files: []string{
			"packaging/aur/rimokon/PKGBUILD", "packaging/aur/rimokon-bin/PKGBUILD",
			"packaging/aur/beam-tv/PKGBUILD", "packaging/aur/beam-tv-bin/PKGBUILD",
			"packaging/aur/install-files.sh", "packaging/aur/check-files.sh", "packaging/aur/rimokon.install",
			"packaging/homebrew/Formula/rimokon.rb", "packaging/homebrew/Casks/rimokon.rb",
			"packaging/homebrew/formula_renames.json", "packaging/homebrew/cask_renames.json",
			"examples/systemd/rimokon-mpris.service",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for _, file := range tc.files {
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
			if (err == nil) != (tc.want != "") || string(got) != tc.want {
				t.Errorf("rename approval = %q, err = %v (%s), want %q", got, err, out, tc.want)
			}
		})
	}
}
