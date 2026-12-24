package ci

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
)

var versionStamp = regexp.MustCompile(`-X"?\s+"?([^\s"=]+)/internal/version\.release=`)

// go build says nothing when -X names a variable that isn't there, and the program then doesn't know
// its version. So each stamp is taken as its file has it, and the program built with it is asked.
func TestEveryVersionStampReachesTheProgram(t *testing.T) {
	root := packagingRoot(t)
	gomod := packagingRead(t, filepath.Join(root, "core/go.mod"))
	module := regexp.MustCompile(`(?m)^module (\S+)$`).FindStringSubmatch(gomod)[1]
	printed := map[string]string{}
	known := []string{
		".github/workflows/ci.yml", ".github/workflows/linux-packages.yml", ".github/workflows/release.yml", "flake.nix",
		"packaging/aur/beam-tv/PKGBUILD", "packaging/aur/rimokon/PKGBUILD", "packaging/homebrew/Formula/rimokon.rb",
	}
	if got := filesWithVersionStamps(t, root); !slices.Equal(got, known) {
		t.Errorf("files with a version stamp: %q, want %q", got, known)
	}
	for _, path := range known {
		stamps := versionStamp.FindAllStringSubmatch(packagingRead(t, filepath.Join(root, path)), -1)
		if len(stamps) != 1 {
			t.Errorf("%s: %d version stamps, want 1", path, len(stamps))
			continue
		}
		// (a workflow that has $module reads it from go.mod: TestEachTagIsBuiltAsWhatItIs)
		stamp := strings.Replace(stamps[0][1], "$module", module, 1)
		if printed[stamp] == "" {
			bin := filepath.Join(t.TempDir(), "rimokon")
			build := exec.Command("go", "build", "-ldflags=-X "+stamp+"/internal/version.release=v9.8.7", "-o", bin, "./cmd/rimokon")
			build.Dir = filepath.Join(root, "core")
			if out, err := build.CombinedOutput(); err != nil {
				t.Fatalf("go build: %v\n%s", err, out)
			}
			ask := exec.Command(bin, "version")
			ask.Env = append(os.Environ(), "HOME="+t.TempDir())
			out, err := ask.CombinedOutput()
			if err != nil {
				t.Fatalf("version: %v\n%s", err, out)
			}
			printed[stamp] = strings.TrimSpace(string(out))
		}
		if !strings.HasSuffix(printed[stamp], " v9.8.7") {
			t.Errorf("%s: a program built with %s for v9.8.7 says %q", path, stamp, printed[stamp])
		}
	}
}

// A release can be run again for an older tag, by this workflow with that tag's source. This runs
// the workflow's own steps up to its build, on a small source laid out as each tag's.
func TestEachTagIsBuiltAsWhatItIs(t *testing.T) {
	const was, renamed = "beam", "packaging/aur/rimokon/PKGBUILD"
	before := "github.com/eyadsibai/" + was + "-tv/core"
	for _, workflow := range []string{".github/workflows/ci.yml", ".github/workflows/release.yml"} {
		text := packagingRead(t, filepath.Join(packagingRoot(t), workflow))
		at := versionStamp.FindStringIndex(text)
		if at == nil {
			t.Fatalf("%s has no version stamp", workflow)
		}
		step := ciWorkflowScript(t, text[strings.LastIndex(text[:at[0]], "        run: |\n"):])
		const end = `"./cmd/$source_program")` + "\n"
		script, _, ok := strings.Cut(step, end)
		if !ok {
			t.Fatalf("%s: no build in the step", workflow)
		}
		script = strings.Replace(script+end, "GOOS=linux", "GOOS="+runtime.GOOS, 1) + `"dist/$program-linux-$ARCH"`
		for _, tag := range []struct{ name, module, command, asset, file string }{
			{"v0.14.0", "github.com/eyadsibai/rimokon/core", "rimokon", "rimokon", renamed},
			{"v0.13.1", before, was, "rimokon", renamed},
			{"v0.12.0", before, was, was, ""},
			{"v0.8.0", before, was + "-core", was + "-core", ""},
		} {
			t.Run(filepath.Base(workflow)+"/"+tag.name, func(t *testing.T) {
				tree := t.TempDir()
				ciWorkflowWrite(t, tree, "core/go.mod", "module "+tag.module+"\n\ngo 1.24\n")
				ciWorkflowWrite(t, tree, "core/internal/version/version.go", "package version\n\nvar release string\n\nfunc Current() string { return release }\n")
				ciWorkflowWrite(t, tree, "core/cmd/"+tag.command+"/main.go",
					"package main\n\nimport \""+tag.module+"/internal/version\"\n\nfunc main() { println(\"built for\", version.Current()) }\n")
				if tag.file != "" {
					ciWorkflowWrite(t, tree, tag.file, "")
				}
				code, _, errs := ciWorkflowRunScript(t, tree, script, append(os.Environ(), "TAG="+tag.name, "ARCH="+runtime.GOARCH))
				if code != 0 || !strings.HasSuffix(errs, "built for "+tag.name+"\n") {
					t.Fatalf("exit %d, %s", code, errs)
				}
				if _, err := os.Stat(filepath.Join(tree, "dist", tag.asset+"-linux-"+runtime.GOARCH)); err != nil {
					t.Error(err)
				}
			})
		}
	}
}

// filesWithVersionStamps are those that build this source's program for a release or a package.
func filesWithVersionStamps(t *testing.T, root string) []string {
	var found []string
	for _, top := range []string{".github", "flake.nix", "install.sh", "macos", "packaging", "scripts"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, d os.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			rel, err := filepath.Rel(root, path)
			// (check-upgrade.sh builds v0.12.0's source, which has the module's old name)
			if err == nil && rel != "packaging/aur/check-upgrade.sh" && versionStamp.MatchString(packagingRead(t, path)) {
				found = append(found, rel)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	slices.Sort(found)
	return found
}
