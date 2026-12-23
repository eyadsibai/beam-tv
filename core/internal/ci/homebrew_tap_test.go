package ci

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

var (
	tapSourceSHA = strings.Repeat("a", 64)
	tapAppSHA    = strings.Repeat("b", 64)
)

func homebrewFile(t *testing.T, parts ...string) string {
	t.Helper()
	return filepath.Join(append([]string{packagingRoot(t), "packaging", "homebrew"}, parts...)...)
}

func runTap(t *testing.T, script string, args ...string) packagingResult {
	t.Helper()
	return runPackaging(t, t.TempDir(), packagingTools(t, "bash", "dirname", "basename", "mkdir", "cp"), nil, true, append([]string{script}, args...)...)
}

// onlyIn is the lines of a that b hasn't, in a's order, without the blank ones.
func onlyIn(a, b string) (lines []string) {
	left := map[string]int{}
	for _, line := range strings.Split(b, "\n") {
		left[line]++
	}
	for _, line := range strings.Split(a, "\n") {
		if left[line]--; left[line] < 0 && line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

// Homebrew's trust doesn't follow a rename: brew upgrade would leave people on v0.12.0 without a
// word. So the old packages stay, and are the new ones in all but what's listed here.
func TestHomebrewTapKeepsTheOldNames(t *testing.T) {
	tap := t.TempDir()
	if r := runTap(t, homebrewFile(t, "tap.sh"), tap, "0.13.0", tapSourceSHA, tapAppSHA); r.code != 0 {
		t.Fatalf("tap.sh: %+v", r)
	}
	files, err := filepath.Glob(filepath.Join(tap, "*", "*"))
	want := []string{"Casks/beam.rb", "Casks/rimokon.rb", "Formula/beam-tv.rb", "Formula/rimokon.rb"}
	for i := range files {
		files[i], _ = filepath.Rel(tap, files[i])
	}
	if err != nil || !reflect.DeepEqual(files, want) {
		t.Fatalf("the tap has %q (%v), want %q", files, err, want)
	}
	read := func(name string) string { return packagingRead(t, filepath.Join(tap, name)) }
	for _, name := range want {
		if text := read(name); strings.Contains(text, "0.0.0") || strings.Contains(text, strings.Repeat("0", 64)) {
			t.Errorf("%s has a placeholder left:\n%s", name, text)
		}
	}
	for _, name := range []string{"Formula/rimokon.rb", "Formula/beam-tv.rb"} {
		packagingRequireContains(t, read(name), `url "https://github.com/eyadsibai/beam-tv/archive/refs/tags/v0.13.0.tar.gz"`, `sha256 "`+tapSourceSHA+`"`)
	}
	for _, name := range []string{"Casks/rimokon.rb", "Casks/beam.rb"} {
		packagingRequireContains(t, read(name), `version "0.13.0"`, `sha256 "`+tapAppSHA+`"`, `app "Rimokon.app"`)
	}

	for _, tc := range []struct {
		new, old string
		gone     []string
		added    []string
	}{
		{"Formula/rimokon.rb", "Formula/beam-tv.rb", []string{
			"# Formula/rimokon.rb) is this file with the release's url and sha256 filled in;",
			"class Rimokon < Formula",
			`  conflicts_with "eyadsibai/tap/beam-tv", because: "both install rimokon and beam"`,
			"      The menu-bar app: brew install --cask eyadsibai/tap/rimokon",
		}, []string{
			"# Formula/beam-tv.rb) is this file with the release's url and sha256 filled in;",
			"class BeamTv < Formula",
			`  conflicts_with "eyadsibai/tap/rimokon", because: "both install rimokon and beam"`,
			"      Beam is now Rimokon. This package has the same programs, so nothing changes until",
			"      you move to the new name. Your settings and TVs stay when you do:",
			"        brew uninstall --formula --force beam-tv",
			"        brew install --formula eyadsibai/tap/rimokon",
			"      With the menu-bar app, follow `brew info --cask eyadsibai/tap/beam` instead.",
			"      The menu-bar app: brew install --cask eyadsibai/tap/beam",
		}},
		{"Casks/rimokon.rb", "Casks/beam.rb", []string{
			"# Casks/rimokon.rb) gets the release's version and sha256 from release.yml.",
			`cask "rimokon" do`,
			`  conflicts_with cask: "eyadsibai/tap/beam"`,
			// (rimokon isn't trusted where only the old packages are)
			`  depends_on formula: "eyadsibai/tap/rimokon"`,
		}, []string{
			"# Casks/beam.rb) gets the release's version and sha256 from release.yml.",
			`cask "beam" do`,
			`  conflicts_with cask: "eyadsibai/tap/rimokon"`,
			`  depends_on formula: "eyadsibai/tap/beam-tv"`,
			"  caveats <<~EOS",
			"    Beam is now Rimokon, and this app is Rimokon.app. To move to the new name, with",
			"    your settings and TVs as they are:",
			"      brew uninstall --cask beam",
			"      brew uninstall --formula --force beam-tv",
			"      brew install --formula eyadsibai/tap/rimokon",
			"      brew install --cask eyadsibai/tap/rimokon",
			"  EOS",
		}},
	} {
		if gone := onlyIn(read(tc.new), read(tc.old)); !reflect.DeepEqual(gone, tc.gone) {
			t.Errorf("%s lacks these lines of %s:\n%s", tc.old, tc.new, strings.Join(gone, "\n"))
		}
		if added := onlyIn(read(tc.old), read(tc.new)); !reflect.DeepEqual(added, tc.added) {
			t.Errorf("%s has these lines of its own:\n%s", tc.old, strings.Join(added, "\n"))
		}
	}
	for _, name := range []string{"formula_renames.json", "cask_renames.json"} {
		if _, err := os.Lstat(homebrewFile(t, name)); err == nil {
			t.Errorf("%s would take the old package away from brew upgrade", name)
		}
	}
}

func TestHomebrewTapRefusesWhatItCantFillIn(t *testing.T) {
	const empty = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	for name, args := range map[string][]string{
		"no version":        {"", tapSourceSHA, tapAppSHA},
		"a tag":             {"v0.13.0", tapSourceSHA, tapAppSHA},
		"no source hash":    {"0.13.0", "", tapAppSHA},
		"short app hash":    {"0.13.0", tapSourceSHA, tapAppSHA[1:]},
		"a failed download": {"0.13.0", empty, tapAppSHA},
		"an argument less":  {"0.13.0", tapSourceSHA},
	} {
		t.Run(name, func(t *testing.T) {
			tap := t.TempDir()
			if r := runTap(t, homebrewFile(t, "tap.sh"), append([]string{tap}, args...)...); r.code == 0 {
				t.Errorf("accepted: %+v", r)
			}
			if files, _ := os.ReadDir(tap); len(files) > 0 {
				t.Errorf("wrote %v", files)
			}
		})
	}
	// A recipe whose lines changed: the old package would keep the new one's
	for _, tc := range []struct{ file, line, instead string }{
		{"Formula/rimokon.rb", "class Rimokon < Formula", "class Rimokon  < Formula"},
		{"Formula/rimokon.rb", `  conflicts_with "eyadsibai/tap/beam-tv"`, `  # conflicts_with "beam-tv"`},
		{"Casks/rimokon.rb", `depends_on formula: "eyadsibai/tap/rimokon"`, `depends_on formula: "rimokon"`},
		{"Casks/rimokon.rb", `cask "rimokon" do`, "cask \"rimokon\" do\n  # cask \"rimokon\" do"},
	} {
		t.Run(tc.line, func(t *testing.T) {
			dir := t.TempDir()
			for _, file := range []string{"tap.sh", "Formula/rimokon.rb", "Casks/rimokon.rb"} {
				text := packagingRead(t, homebrewFile(t, file))
				if file == tc.file {
					packagingRequireContains(t, text, tc.line)
					text = strings.Replace(text, tc.line, tc.instead, 1)
				}
				packagingMkdir(t, filepath.Dir(filepath.Join(dir, file)))
				testFile(t, filepath.Join(dir, file), text, 0600)
			}
			if r := runTap(t, filepath.Join(dir, "tap.sh"), t.TempDir(), "0.13.0", tapSourceSHA, tapAppSHA); r.code == 0 || !strings.Contains(r.out, "must have this once") {
				t.Errorf("accepted: %+v", r)
			}
		})
	}
}

// The release's step, with stand-ins for gh, curl, git and ruby.
func TestReleasePublishesBothHomebrewNames(t *testing.T) {
	script := ciWorkflowScript(t, proofStep(t, ciWorkflowRead(t, ".github/workflows/release.yml").jobs["tap"], "Update the Homebrew tap"))
	script = strings.ReplaceAll(script, "sleep", ":")
	for _, tc := range []struct {
		name, curl, ruby string
		want             string
	}{
		{"published", "0", "0", "Casks/beam.rb Casks/rimokon.rb Formula/beam-tv.rb Formula/rimokon.rb README.md"},
		{"the source can't be downloaded", "22", "0", ""},
		{"a package that isn't Ruby", "0", "1", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, tools := t.TempDir(), packagingTools(t, "bash", "dirname", "basename", "mkdir", "cp", "chmod", "cut", "sed")
			packagingMkdir(t, filepath.Join(root, "packaging"))
			if err := os.CopyFS(filepath.Join(root, "packaging/homebrew"), os.DirFS(homebrewFile(t))); err != nil {
				t.Fatal(err)
			}
			pushed := filepath.Join(root, "pushed")
			shell := "#!" + filepath.Join(tools, "bash") + "\nset -eu\n"
			testFile(t, filepath.Join(tools, "gh"), shell+`case "$2" in view) echo v0.13.0;; download) [[ "$*" = *Rimokon-macOS.zip* ]]; echo app > macos/build/Rimokon-macOS.zip;; esac`, 0700)
			testFile(t, filepath.Join(tools, "curl"), shell+`[[ "$*" = *v0.13.0.tar.gz ]]; echo source; exit `+tc.curl, 0700)
			testFile(t, filepath.Join(tools, "shasum"), shell+`[[ "$1 $2" = "-a 256" ]]; read -r line < "${3:-/dev/stdin}"; case "$line" in source) echo `+tapSourceSHA+`;; app) echo `+tapAppSHA+`;; esac`, 0700)
			testFile(t, filepath.Join(tools, "ruby"), shell+`[[ $1 = -c && -s $2 ]]; exit `+tc.ruby, 0700)
			testFile(t, filepath.Join(tools, "git"), shell+`case "$1" in
clone) mkdir tap; echo readme > tap/README.md;;
push) echo Casks/* Formula/* README.md > "$PUSHED";;
esac`, 0700)
			r := runPackaging(t, root, tools, []string{"TAP_KEY=key", "TAG=v0.13.0", "GITHUB_REPOSITORY=eyadsibai/beam-tv", "PUSHED=" + pushed}, true, "-e", "-c", script)
			got, _ := os.ReadFile(pushed)
			if strings.TrimSpace(string(got)) != tc.want || (r.code == 0) != (tc.want != "") {
				t.Errorf("pushed %q, want %q: %+v", got, tc.want, r)
			}
		})
	}
}
