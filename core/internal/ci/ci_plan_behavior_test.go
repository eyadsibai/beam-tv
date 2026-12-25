package ci

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Keep the exact output order consumed by GitHub's plan step.
func ciPlanWords(code, mac, draft, full, pkg, twice, arm bool) string {
	return fmt.Sprintf("code=%t\nmac=%t\ndraft=%t\nfull=%t\npkg=%t\ntwice=%t\nraycast=false\narm=%t\n", code, mac, draft, full, pkg, twice, arm)
}

func withRaycast(plan string) string {
	return strings.Replace(plan, "raycast=false", "raycast=true", 1)
}

var (
	ciPlanAll         = withRaycast(ciPlanWords(true, true, false, true, true, true, true))
	ciPlanPush        = withRaycast(ciPlanWords(true, false, false, true, true, true, false))
	ciPlanPR          = ciPlanWords(true, false, false, true, false, false, false)
	ciPlanRelease     = ciPlanWords(true, false, false, true, false, false, true)
	ciPlanPackage     = ciPlanWords(true, false, false, true, true, false, false)
	ciPlanMac         = ciPlanWords(true, true, false, true, false, false, false)
	ciPlanMacPackage  = ciPlanWords(true, true, false, true, true, false, false)
	ciPlanEverything  = withRaycast(ciPlanWords(true, true, false, true, true, false, true))
	ciPlanChecks      = ciPlanWords(false, false, false, false, false, false, false)
	ciPlanDraft       = ciPlanWords(true, false, true, false, false, false, false)
	ciPlanDraftChecks = ciPlanWords(false, false, true, false, false, false, false)
)

func ciPlanRead(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join(packagingRoot(t), name)
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) && strings.HasPrefix(name, ".github/") {
		t.Skip("a package's source without .github")
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func ciPlanEnv(home string, extra ...string) []string {
	return append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + home,
		"XDG_CONFIG_HOME=" + filepath.Join(home, "config"), "BEAM_NO_DISCOVERY=1", "LC_ALL=C",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_ALLOW_PROTOCOL=file"}, extra...)
}

func ciPlanRawChanges(changes []string) string {
	modes := map[byte]string{
		'M': ":100644 100644 1a2b 3c4d M",
		'A': ":000000 100644 0000 3c4d A",
		'D': ":100644 000000 1a2b 0000 D",
		'T': ":100644 120000 1a2b 3c4d T",
		'X': ":100755 100755 1a2b 3c4d M",
	}
	var raw strings.Builder
	for _, change := range changes {
		if len(change) >= 2 && change[1] == '\t' {
			change = modes[change[0]] + "\t" + change[2:]
		}
		raw.WriteString(change + "\n")
	}
	return raw.String()
}

// Execute only the checked-in plan script, copied to its own fixture directory.
// Its input is Git's raw diff format, not a substitute Go implementation.
func TestCIPlanClassification(t *testing.T) {
	_ = ciPlanRead(t, ".github/workflows/ci.yml")
	home := t.TempDir()
	path := filepath.Join(home, "ci-plan.sh")
	if err := os.WriteFile(path, []byte(ciPlanRead(t, ".github/ci-plan.sh")), 0600); err != nil {
		t.Fatal(err)
	}
	check := func(t *testing.T, event, base, draft, want string, changes ...string) {
		t.Helper()
		args := []string{path}
		if event != "" {
			args = append(args, event, base)
			if draft != "<unset>" {
				args = append(args, draft)
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "bash", args...)
		cmd.Dir, cmd.Env = home, ciPlanEnv(home)
		cmd.Stdin = strings.NewReader(ciPlanRawChanges(changes))
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		got, err := cmd.Output()
		if err != nil || string(got) != want {
			t.Errorf("%q base=%q draft=%q changes=%q: %v\nstdout=%q\nstderr=%q\nwant=%q", event, base, draft, changes, err, got, stderr.String(), want)
		}
	}
	const unset = "<unset>"
	pr := func(t *testing.T, want string, changes ...string) {
		check(t, "pull_request", "main", unset, want, changes...)
	}
	t.Run("events", func(t *testing.T) {
		check(t, "push", "main", unset, ciPlanPush)
		for _, event := range []string{"schedule", "workflow_dispatch", "merge_group", ""} {
			check(t, event, "main", unset, ciPlanAll)
		}
	})
	t.Run("documentation_alone", func(t *testing.T) {
		pr(t, ciPlanChecks, "M\tdocs/go-redesign.md")
		pr(t, ciPlanChecks, "M\tREADME.md", "A\tdocs/new.md")
	})
	t.Run("draft_gets_checks_unit_and_go", func(t *testing.T) {
		for _, tc := range []struct{ change, base string }{
			{"M\t.local/bin/beam", "main"}, {"M\tdocs/install.md", "main"},
			{"M\tflake.nix", "main"}, {"M\tmacos/Package.swift", "main"},
		} {
			check(t, "pull_request", tc.base, "true", ciPlanDraft, tc.change)
		}
		check(t, "pull_request", "main", "false", ciPlanPR, "M\t.local/bin/beam")
		check(t, "pull_request", "other", "false", ciPlanAll, "M\tREADME.md")
		check(t, "pull_request", "main", "true", withRaycast(ciPlanDraft))
		check(t, "pull_request", "other", "true", withRaycast(ciPlanDraft), "M\tREADME.md")
		check(t, "pull_request", "main", "true", ciPlanDraftChecks, "M\tREADME.md")
		check(t, "pull_request", "main", "false", ciPlanChecks, "M\tREADME.md")
	})
	t.Run("unknown_draft_state", func(t *testing.T) {
		for _, draft := range []string{"", "True", "null", "1", "draft"} {
			check(t, "pull_request", "main", draft, ciPlanPR, "M\t.local/bin/beam")
			check(t, "pull_request", "main", draft, ciPlanMac, "M\tmacos/Package.swift")
		}
	})
	t.Run("mac_paths", func(t *testing.T) {
		for _, change := range []string{"M\tmacos/Sources/Beam/Shell.swift", "A\tmacos/README.md", "D\tmacos/test-shell.sh", "M\tcore/internal/shared/term/term_darwin.go",
			"A\tcore/internal/contract/cec/offlinux_darwin_test.go", "M\tdocs/macOS.sh", "M\tapps/Panel.swift"} {
			pr(t, ciPlanMac, change)
			pr(t, ciPlanMac, "M\tREADME.md", change, "M\tcore/internal/cli/cli.go")
		}
		pr(t, ciPlanMacPackage, "M\tpackaging/homebrew/Casks/rimokon.rb")
		pr(t, ciPlanMacPackage, "M\tpackaging/homebrew/Formula/rimokon.rb")
		for _, change := range []string{"M\t.github/workflows/ci.yml", ":100644 100644 1a2b 3c4d M\t\"docs/caf\\303\\251.md\"", "README.md", ""} {
			pr(t, ciPlanEverything, change)
		}
		pr(t, ciPlanChecks, "M\tdocs/macos.md")
	})
	t.Run("raycast_paths", func(t *testing.T) {
		for _, change := range []string{"M\traycast/src/ui.tsx", "A\traycast/tests/new.test.mjs", "D\traycast/package-lock.json", "M\tassets/logo.png"} {
			pr(t, withRaycast(ciPlanPR), "M\tREADME.md", change)
			check(t, "pull_request", "main", "true", withRaycast(ciPlanDraft), change)
		}
		pr(t, withRaycast(ciPlanPackage), "M\t.github/ci-plan.sh")
		check(t, "pull_request", "main", "true", withRaycast(ciPlanDraft), "M\t.github/ci-plan.sh")
		pr(t, ciPlanPR, "M\traycast-old/file.ts")
	})
	t.Run("package_paths", func(t *testing.T) {
		for _, change := range []string{"M\tflake.nix", "M\tflake.lock", "M\tinstall.sh", "M\t.stow-local-ignore", "M\tdocs/install.md", "M\tscripts/distro-check", "A\tnix/module.nix",
			"M\tpackaging/aur/beam-tv/PKGBUILD", "M\tpackaging/aur/install-files.sh", "M\tpackaging/aur/beam-tv-bin/PKGBUILD", "M\tpackaging/aur/rimokon/PKGBUILD", "M\tpackaging/aur/rimokon-bin/PKGBUILD", "A\tpackaging/aur/check-arm64.sh", "M\tcore/go.mod", "M\tcore/go.sum",
			"M\ttests/own-network.sh", "M\t.github/apt-install.sh", "A\t.local/bin/newtool", "D\t.local/share/beam/tvcommon.py",
			"A\t.config/fish/completions/x.fish", "D\t.config/omarchy/plugins/eyad.beam/Old.qml", "A\texamples/scenes/movie", "A\tskills/beam/extra.md", "T\t.local/bin/cast",
			":100644 100755 1a2b 3c4d M\t.local/share/beam/tvcommon.py", ":100755 100644 1a2b 3c4d M\t.local/bin/beam"} {
			pr(t, ciPlanPackage, change)
			pr(t, ciPlanPackage, "M\tREADME.md", change, "M\tcore/internal/cli/cli.go")
			check(t, "pull_request", "main", "true", ciPlanDraft, change)
		}
	})
	// The release workflow, and the CI one that copies its arm64 run, get that run.
	t.Run("release_paths", func(t *testing.T) {
		pr(t, ciPlanRelease, "M\t.github/workflows/release.yml")
		pr(t, ciPlanRelease, "M\t.github/release-files.sh")
		pr(t, ciPlanRelease, "M\tREADME.md", "M\t.github/workflows/release.yml", "M\tcore/internal/cli/cli.go")
		pr(t, ciPlanEverything, "M\t.github/workflows/ci.yml")
		for _, change := range []string{"M\t.github/linux-check.sh", "M\t.github/workflows/aur.yml", "M\tdocs/release.yml"} {
			pr(t, ciPlanPR, change)
		}
		pr(t, ciPlanPackage, "M\tpackaging/aur/check-files.sh")
		check(t, "pull_request", "main", "true", ciPlanDraft, "M\t.github/workflows/release.yml")
		check(t, "push", "main", unset, ciPlanPush, "M\t.github/workflows/release.yml")
		pr(t, ciPlanChecks, "M\tdocs/release.md")
	})
	t.Run("contents_of_package_files", func(t *testing.T) {
		for _, change := range []string{"M\t.local/share/beam/tvcommon.py", "X\t.local/bin/beam", "M\t.config/fish/completions/beam.fish", "M\t.config/omarchy/plugins/eyad.beam/Service.qml",
			"M\texamples/config.toml", "M\tskills/beam/SKILL.md", "M\tcore/internal/cli/cli.go", "A\tcore/x.go", "M\ttests/test_beam.py", "M\tscripts/tv-emulator", "M\trequirements-dev.txt",
			"M\t.github/test-shards.py", "M\t.github/workflows/emulators.yml", "M\tLICENSE"} {
			pr(t, ciPlanPR, change)
		}
	})
	t.Run("marking_ready", func(t *testing.T) {
		for _, tc := range []struct{ change, want string }{
			{"M\tcore/internal/cli/cli.go", ciPlanPR}, {"M\tinstall.sh", ciPlanPackage}, {"M\tmacos/Sources/Beam/Shell.swift", ciPlanMac}, {"M\t.github/workflows/ci.yml", ciPlanEverything}, {"M\t.github/workflows/release.yml", ciPlanRelease},
		} {
			draft := ciPlanDraft
			if tc.want == ciPlanEverything {
				draft = withRaycast(draft)
			}
			check(t, "pull_request", "main", "true", draft, tc.change)
			check(t, "pull_request", "main", "false", tc.want, tc.change)
		}
	})
	t.Run("only_pull_requests_are_drafts", func(t *testing.T) {
		check(t, "push", "main", "true", ciPlanPush)
		for _, event := range []string{"schedule", "workflow_dispatch", "merge_group"} {
			check(t, event, "main", "true", ciPlanAll)
		}
	})
	t.Run("other_base", func(t *testing.T) {
		for _, base := range []string{"go-beam-2e", "master", "main2", ""} {
			check(t, "pull_request", base, unset, ciPlanAll, "M\tdocs/go-redesign.md")
		}
	})
	t.Run("other_changes_get_linux", func(t *testing.T) {
		for _, change := range []string{"M\tcore/internal/cli/cli.go", "M\t.local/bin/beam", "M\trequirements-dev.txt", "M\tLICENSE", "M\tskills/beam/SKILL.md", "M\ttests/README.md", "M\tdocs/x.sh",
			"M\tdocs/md", "D\tREADME.md", "D\tdocs/configuration.md", "T\tREADME.md", ":000000 120000 0000 3c4d A\tdocs/link.md", ":000000 160000 0000 3c4d A\tdocs/module.md",
			":100644 100755 1a2b 3c4d M\tREADME.md", ":100755 100644 1a2b 3c4d M\tREADME.md"} {
			pr(t, ciPlanPR, change)
			pr(t, ciPlanPR, "M\tREADME.md", change, "M\tdocs/a.md")
		}
	})
	t.Run("missing_changes", func(t *testing.T) {
		pr(t, ciPlanAll)
		check(t, "pull_request", "main", "false", ciPlanAll)
	})
}
