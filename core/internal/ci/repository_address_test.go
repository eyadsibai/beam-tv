package ci

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The repository was renamed. Its old address leads to the new one only while nobody makes a
// repository of the old name, and the website's old address (github.io) leads nowhere.
var oldAddress = regexp.MustCompile(`(?i)eyadsibai[\\/.]+(?:github\.io[\\/]+)?` + "beam" + `-tv(/core\b)?`)

// oldAddressStays is where it may stand: files by the start of their path, and there only lines
// that have the text, if there's one.
var oldAddressStays = []struct{ path, line, why string }{
	{"docs/design/", "", "what was decided, with the links of then"},
	{"docs/release-notes/v0.12.0.md", "", "published as it is"},
	{"docs/go-redesign.md", "", "a design, as those in docs/design"},
	{"docs/dependency-audit.md", "", "what was looked at then"},
	{"core/internal/dlna/testdata/mime-python314.md", "", "where a test's data came from"},
	{"core/internal/sim/cast/testdata/provenance.md", "", "where a test's data came from"},
	{".github/workflows/ci.yml", "/releases/download/v0.12.0/", "v0.12.0's program, which was published there"},
	{"core/internal/ci/upgrade_suite_test.go", "/releases/download/v0.12.0/", "the same line of ci.yml"},
	{"core/internal/ci/install_commands_test.go", "", "old install commands, which that test must refuse"},
	{"core/internal/ci/old_name_docs_test.go", "", "an example that the test must find"},
}

func TestTheRepositorysOldAddressIsGone(t *testing.T) {
	root := packagingRoot(t)
	paths, err := noPythonPaths(root)
	if err != nil {
		t.Fatal(err)
	}
	needed := make([]bool, len(oldAddressStays))
	for _, path := range paths {
		if strings.HasPrefix(path, "core/vendor/") {
			continue
		}
		full := filepath.Join(root, path)
		if st, err := os.Lstat(full); err != nil || !st.Mode().IsRegular() {
			continue // a link, or a file that's deleted and not committed yet
		}
		data, err := os.ReadFile(full)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.IndexByte(data, 0) >= 0 {
			continue
		}
	lines:
		for i, line := range strings.Split(string(data), "\n") {
			for _, found := range oldAddress.FindAllStringSubmatch(line, -1) {
				if found[1] != "" {
					continue // the Go module's path, which #736 changes
				}
				for j, stays := range oldAddressStays {
					if strings.HasPrefix(path, stays.path) && strings.Contains(line, stays.line) {
						needed[j] = true
						continue lines
					}
				}
				t.Errorf("%s:%d has the repository's old address: %s", path, i+1, strings.TrimSpace(line[:min(len(line), 160)]))
				continue lines
			}
		}
	}
	for j, stays := range oldAddressStays {
		if !needed[j] {
			t.Errorf("%s (%s) hasn't the old address any more: delete its line from oldAddressStays", stays.path, stays.why)
		}
	}
}

// The release's own loop: sed says nothing when a line isn't there.
func TestReleaseStopsOnAnAURPackageItCantFillIn(t *testing.T) {
	workflow := packagingRead(t, filepath.Join(packagingRoot(t), ".github/workflows/release.yml"))
	loop := regexp.MustCompile(`(?s)          for p in \$primary; do\n.*?\n          done\n`).FindString(workflow)
	if loop == "" {
		t.Fatal("release.yml doesn't fill in the AUR packages as it did")
	}
	for _, tc := range []struct {
		name, line, instead string
		stops               bool
	}{
		{"as they are", "", "", false},
		{"the version", "\npkgver=0.0.0", "\n pkgver=0.0.0", true},
		{"the source's checksum", "\nsha256sums=(", "\n sha256sums=(", true},
		{"a program's checksum", "\nsha256sums_aarch64=(", "\nsha256sums_aarch64+=(", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, home := t.TempDir(), t.TempDir()
			for _, p := range []string{"rimokon", "rimokon-bin"} {
				text := packagingRead(t, aurFile(t, p, "PKGBUILD"))
				ciWorkflowWrite(t, dir, "packaging/aur/"+p+"/PKGBUILD", strings.Replace(text, tc.line, tc.instead, 1))
			}
			ciWorkflowWrite(t, dir, "packaging/aur/rimokon.install", "")
			env := []string{"PATH=" + os.Getenv("PATH"), "TAG=v0.13.0", "primary=rimokon rimokon-bin", "install_file=rimokon.install", "src=aa", "amd64=bb", "arm64=cc"}
			code, out, errs := ciWorkflowRunScript(t, dir, strings.ReplaceAll(loop, "/home/builder", home), env)
			if (code != 0) != tc.stops {
				t.Errorf("exit %d, want it to stop: %t\n%s%s", code, tc.stops, out, errs)
			}
		})
	}
}

// The release may only run once the repository has the name that its packages have.
func TestReleaseWaitsForTheRepositorysNewName(t *testing.T) {
	script := ciWorkflowScript(t, proofStep(t, ciWorkflowRead(t, ".github/workflows/release.yml").jobs["linux-ci"], "Require the repository to have the packages' address"))
	for repository, goesOn := range map[string]bool{
		"eyadsibai/rimokon": true, "eyadsibai/" + "beam-tv": false, "eyadsibai/rimo": false,
	} {
		code, out, errs := ciWorkflowRunScript(t, packagingRoot(t), script, []string{"PATH=" + os.Getenv("PATH"), "GITHUB_REPOSITORY=" + repository})
		if (code == 0) != goesOn {
			t.Errorf("in %s: exit %d, want it to go on: %t\n%s%s", repository, code, goesOn, out, errs)
		}
	}
}
