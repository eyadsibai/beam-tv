package ci

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var allAURPackages = []string{"rimokon", "rimokon-bin", "beam-tv", "beam-tv-bin"}

// aurPublish runs the release's own push with the real git, on repositories in a folder in place
// of the AUR's. It says how it ended, and each package's version there ("" for none).
func aurPublish(t *testing.T, prepare func(aur, built string)) (code int, said string, versions map[string]string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("needs git")
	}
	script := ciWorkflowScript(t, proofStep(t, ciWorkflowRead(t, ".github/workflows/release.yml").jobs["aur"], "Push to the AUR"))
	dir := t.TempDir()
	aur, built, home := filepath.Join(dir, "aur"), filepath.Join(dir, "built"), filepath.Join(dir, "home")
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "AUR_KEY=key", "RELEASE_PROGRAM=rimokon",
		"AUR_PRIMARY_PACKAGES=" + strings.Join(allAURPackages, " "), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_COUNT=2",
		"GIT_CONFIG_KEY_0=url." + aur + "/.insteadOf", "GIT_CONFIG_VALUE_0=ssh://aur@aur.archlinux.org/",
		"GIT_CONFIG_KEY_1=init.defaultBranch", "GIT_CONFIG_VALUE_1=main"}
	packagingMkdir(t, home)
	srcinfo := func(p, version string) string {
		return "pkgbase = " + p + "\n\tpkgver = " + version + "\n\npkgname = " + p + "\n"
	}
	for _, p := range allAURPackages {
		ciWorkflowWrite(t, built, p+"/PKGBUILD", "pkgname="+p+"\n")
		ciWorkflowWrite(t, built, p+"/"+strings.TrimSuffix(p, "-bin")+".install", "")
		ciWorkflowWrite(t, built, p+"/.SRCINFO", srcinfo(p, "0.13.0"))
		aurGit(t, "init", "-q", "--bare", filepath.Join(aur, p+".git")) // the AUR gives an empty one for a new name too
		if strings.HasPrefix(p, "beam-tv") {
			before := t.TempDir()
			ciWorkflowWrite(t, before, ".SRCINFO", srcinfo(p, "0.12.0"))
			aurHas(t, aur, p, before)
		}
	}
	prepare(aur, built)
	code, out, errs := ciWorkflowRunScript(t, t.TempDir(), strings.ReplaceAll(script, "/home/builder", built), env)
	versions = map[string]string{}
	for _, p := range allAURPackages {
		show := exec.Command("git", "--git-dir="+filepath.Join(aur, p+".git"), "show", "master:.SRCINFO")
		text, _ := show.Output() // fails when it isn't published
		_, rest, _ := strings.Cut(string(text), "pkgver = ")
		versions[p], _, _ = strings.Cut(rest, "\n")
	}
	return code, out + errs, versions
}

func aurGit(t *testing.T, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=a", "-c", "user.email=a", "-c", "commit.gpgsign=false"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %q: %v: %s", args, err, out)
	}
}

// aurHas has a package published before, with the files in a folder.
func aurHas(t *testing.T, aur, p, files string) {
	t.Helper()
	aurGit(t, "-C", files, "init", "-q")
	aurGit(t, "-C", files, "add", ".")
	aurGit(t, "-C", files, "commit", "-qm", "before")
	aurGit(t, "-C", files, "push", "-q", "--force", filepath.Join(aur, p+".git"), "HEAD:master")
	if err := os.RemoveAll(filepath.Join(files, ".git")); err != nil {
		t.Fatal(err)
	}
}

// aurHasTheNewNames has both new names published once, as they are after their first release.
func aurHasTheNewNames(t *testing.T, aur string) {
	t.Helper()
	for _, p := range aurPackages {
		before := t.TempDir()
		ciWorkflowWrite(t, before, ".SRCINFO", "\tpkgver = 0.12.9\n")
		aurHas(t, aur, p, before)
	}
}

func TestReleasePublishesAllFourAURPackages(t *testing.T) {
	code, said, versions := aurPublish(t, func(aur, _ string) { aurHasTheNewNames(t, aur) })
	for p, v := range versions {
		if v != "0.13.0" {
			t.Errorf("%s is at %q on the AUR", p, v)
		}
	}
	if code != 0 {
		t.Errorf("exit %d: %s", code, said)
	}
}

// The job can be run again: what's published already isn't a failure.
func TestReleasePublishesTheAURPackagesAgain(t *testing.T) {
	code, said, _ := aurPublish(t, func(aur, built string) {
		for _, p := range allAURPackages {
			aurHas(t, aur, p, filepath.Join(built, p))
		}
	})
	if code != 0 {
		t.Errorf("exit %d: %s", code, said)
	}
}

// One of them that can't be published stops the job, before any of the others is.
func TestReleaseStopsWhenAnAURPackageCantBePublished(t *testing.T) {
	for _, bad := range allAURPackages {
		for _, tc := range []struct {
			name string
			done func(aur, built string) error
		}{
			{"the AUR doesn't let it in", func(aur, _ string) error {
				return os.Rename(filepath.Join(aur, bad+".git"), filepath.Join(aur, "gone"))
			}},
			{"it isn't built", func(_, built string) error { return os.Remove(filepath.Join(built, bad, ".SRCINFO")) }},
		} {
			t.Run(bad+"/"+tc.name, func(t *testing.T) {
				code, said, versions := aurPublish(t, func(aur, built string) {
					aurHasTheNewNames(t, aur)
					if err := tc.done(aur, built); err != nil {
						t.Fatal(err)
					}
				})
				if code == 0 {
					t.Errorf("exit 0: %s", said)
				}
				for p, v := range versions {
					if v == "0.13.0" {
						t.Errorf("%s was published, and %s can't be", p, bad)
					}
				}
			})
		}
	}
}

// What the AUR refuses only as it's sent stops the job too.
func TestReleaseFailsWhenTheAURRefusesAPackage(t *testing.T) {
	for _, bad := range allAURPackages {
		t.Run(bad, func(t *testing.T) {
			code, said, versions := aurPublish(t, func(aur, _ string) {
				aurHasTheNewNames(t, aur)
				testFile(t, filepath.Join(aur, bad+".git", "hooks", "pre-receive"), "#!/bin/sh\nexit 1\n", 0o700)
			})
			if code == 0 || versions[bad] == "0.13.0" {
				t.Errorf("exit %d, %s at %q: %s", code, bad, versions[bad], said)
			}
		})
	}
}

// The first publication of a name is the owner's.
func TestReleaseLeavesTheFirstAURPublicationToTheOwner(t *testing.T) {
	code, said, versions := aurPublish(t, func(string, string) {})
	if code != 0 || !strings.Contains(said, "Owner must publish rimokon first") {
		t.Errorf("exit %d: %s", code, said)
	}
	for p, v := range versions {
		if v == "0.13.0" {
			t.Errorf("%s was published", p)
		}
	}
}
