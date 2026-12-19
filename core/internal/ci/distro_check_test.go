package ci

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func distroPrintTools(t *testing.T) string {
	t.Helper()
	return packagingTools(t, "bash", "dirname", "awk", "tail", "sed", "grep", "id")
}

func distroCheck(t *testing.T, args ...string) packagingResult {
	t.Helper()
	root := packagingRoot(t)
	return runPackaging(t, root, distroPrintTools(t), nil, false, append([]string{filepath.Join(root, "scripts", "distro-check")}, args...)...)
}

func TestDistroCheckFindsGuidesCommands(t *testing.T) {
	for _, test := range []struct{ pm, prefix string }{{"apt", "sudo apt install "}, {"dnf", "sudo dnf install "}} {
		t.Run(test.pm, func(t *testing.T) {
			result := distroCheck(t, "--print", test.pm)
			if result.code != 0 {
				t.Fatal(result.err)
			}
			lines := strings.Split(strings.TrimSuffix(result.out, "\n"), "\n")
			var commands []string
			for _, line := range lines {
				if strings.HasPrefix(line, test.prefix) {
					commands = append(commands, line)
				}
			}
			if len(commands) == 0 {
				t.Fatalf("no install command in %q", lines)
			}
			packages := strings.Fields(strings.Join(commands, " "))
			for _, forbidden := range []string{"python", "python3", "jq", "uv", "yt-dlp", "iproute", "iproute2"} {
				if slices.Contains(packages, forbidden) {
					t.Errorf("default install contains %s: %q", forbidden, lines)
				}
			}
			if !slices.Contains(packages, "ffmpeg") && !slices.Contains(packages, "ffmpeg-free") {
				t.Errorf("missing FFmpeg in %q", lines)
			}
			if strings.Contains(result.out, "uv tool install") || strings.Contains(result.out, "github.com") {
				t.Errorf("unexpected installation or external checkout: %s", result.out)
			}
			if !slices.Contains(lines, "git clone "+packagingRoot(t)+" ~/dev/beam-tv") {
				t.Errorf("missing local clone: %q", lines)
			}
			want := []string{"~/dev/beam-tv/install.sh", `export PATH="$HOME/.local/bin:$PATH"`}
			if len(lines) < 2 || !slices.Equal(lines[len(lines)-2:], want) {
				t.Errorf("want last two lines %q, got %q", want, lines)
			}
		})
	}
}

func TestDistroCheckEveryMarkedBlockRuns(t *testing.T) {
	doc := packagingRead(t, filepath.Join(packagingRoot(t), "docs", "install.md"))
	var marks []string
	for _, line := range strings.Split(doc, "\n") {
		if strings.HasPrefix(line, "<!-- distro-check:") {
			marks = append(marks, line)
		}
	}
	if !slices.Equal(marks, []string{"<!-- distro-check: apt -->", "<!-- distro-check: dnf -->"}) {
		t.Fatalf("marked blocks %q", marks)
	}
}

func TestDistroCheckUnknownPackageManagerSaysSo(t *testing.T) {
	result := distroCheck(t, "--print", "zypper")
	if result.code == 0 || !strings.Contains(result.err, "no '<!-- distro-check: zypper -->'") {
		t.Fatalf("unknown manager: %+v", result)
	}
}

func TestDistroCheckRefusesOutsideContainer(t *testing.T) {
	for _, marker := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(marker); err == nil {
			t.Skip("inside a container, where it would really run")
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	// Even a regression that bypasses the guard can't find apt/dnf or sudo
	// on this execution PATH. The home has no cloned installer to invoke.
	result := distroCheck(t)
	if result.code != 2 || !strings.Contains(result.err, "only inside a throwaway container") {
		t.Fatalf("outside container: %+v", result)
	}
}
