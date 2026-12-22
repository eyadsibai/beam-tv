package ci

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestAURCurrentCheckToolsAreProvisioned(t *testing.T) {
	workflow := ciWorkflowRead(t, ".github/workflows/aur.yml")
	job := workflow.jobs["aur"]
	_, after, found := strings.Cut(job, "      - name: Install build, test and FFmpeg tools")
	if !found {
		t.Fatal("AUR test tools step is missing")
	}
	step, _, _ := strings.Cut(after, "\n      - ")
	_, command, found := strings.Cut(step, "        run: pacman -Syu --noconfirm --needed ")
	if !found {
		t.Fatal("AUR test tools step does not install the tools")
	}
	tools := strings.Fields(command)
	// Preserve the full Arch test environment even though the source package
	// only checks fast native units locally.
	declared := []string{"go", "ffmpeg", "jq", "iproute2", "openssl", "dbus", "git", "nodejs", "fish", "zsh", "procps-ng"}
	for _, tool := range declared {
		if !slices.Contains(tools, tool) {
			t.Errorf("full Arch CI requires %s but CI does not provision it", tool)
		}
	}
	for _, tool := range []string{"python", "python3", "uv", "yt-dlp"} {
		if slices.Contains(tools, tool) {
			t.Errorf("current AUR CI installs unnecessary %s", tool)
		}
	}
}

// Test only the selected-tag metadata step. The package manager, su and uname
// are stand-ins in a private PATH. No real recipe or installer is executed.
func TestReleaseProvisionsSelectedPackageDependencies(t *testing.T) {
	job := ciWorkflowRead(t, ".github/workflows/release.yml").jobs["aur"]
	const stepName = "      - name: Provision selected AUR package dependencies\n"
	fill, marker, build := strings.Index(job, "      - name: Fill in the release\n"),
		strings.Index(job, stepName), strings.Index(job, "      - name: Build both packages\n")
	if fill < 0 || marker <= fill || build <= marker {
		t.Fatal("dependency metadata must be read after the selected-tag recipes are prepared and before building")
	}
	if strings.Count(job, stepName) != 1 {
		t.Fatal("release must provision selected-tag dependencies exactly once")
	}
	before := job[:marker]
	ciWorkflowExcludes(t, "release build tools", before[:fill], " python ", " python3 ", " uv ")
	prepared := before[fill:]
	ciWorkflowContains(t, "release preparation", prepared, "TAG=$latest", "packaging/aur/$p/PKGBUILD > /home/builder/$p/PKGBUILD", "chown -R builder: /home/builder")
	step, _, _ := strings.Cut(job[marker+len(stepName):], "\n      - ")
	if !strings.HasPrefix(step, "        shell: bash\n        run: |\n") {
		t.Fatal("dependency step must run in Bash without conditional or suppressed failure")
	}
	script := ciWorkflowScript(t, step)

	info := func(name, fields string) string {
		return "pkgbase = " + name + "\n" + fields + "\npkgname = " + name + "\n"
	}
	// These are historical tag metadata fixtures; they prove generic selection
	// without bringing their old dependencies into current package declarations.
	legacy := "\tdepends = python\n\tdepends = uv\n\tdepends = jq\n\tdepends = bash\n\tdepends = ffmpeg\n\tdepends = yt-dlp\n\tdepends = iproute2"
	native := "\tdepends = ffmpeg\n\tmakedepends = go\n\tcheckdepends = jq\n\tcheckdepends_x86_64 = nodejs\n\tcheckdepends_aarch64 = ignored\n\toptdepends = yt-dlp: optional"
	cases := []struct {
		name, source, binary, arch string
		want                       string
		suStatus, install, verify  int
		code                       int
		diagnostic                 string
	}{
		{name: "selected_current", source: info("beam-tv", native), binary: info("beam-tv-bin", "\tdepends = ffmpeg"), want: "ffmpeg go jq nodejs"},
		{name: "selected_current_arm", source: info("beam-tv", native), binary: info("beam-tv-bin", "\tdepends = ffmpeg"), arch: "aarch64", want: "ffmpeg go jq ignored"},
		{name: "selected_v0.8_runtime_deps", source: info("beam-tv", legacy+"\n\tmakedepends = go"), binary: info("beam-tv-bin", legacy), want: "python uv jq bash ffmpeg yt-dlp iproute2 go"},
		{name: "selected_v0.9_check_deps", source: info("beam-tv", "\tdepends = ffmpeg\n\tmakedepends = go\n\tcheckdepends = python\n\tcheckdepends = jq\n\tcheckdepends = iproute2\n\tcheckdepends = openssl\n\tcheckdepends = dbus"), binary: info("beam-tv-bin", "\tdepends = ffmpeg"), want: "ffmpeg go python jq iproute2 openssl dbus"},
		{name: "missing_source_metadata", source: "", binary: info("beam-tv-bin", "\tdepends = ffmpeg"), code: 1, diagnostic: "expected one beam-tv pkgname"},
		{name: "wrong_binary_name", source: info("beam-tv", native), binary: info("another-package", "\tdepends = ffmpeg"), code: 1, diagnostic: "unexpected package name"},
		{name: "duplicate_package_name", source: info("beam-tv", native) + "pkgname = beam-tv\n", binary: info("beam-tv-bin", ""), code: 1, diagnostic: "expected one beam-tv pkgname"},
		{name: "no_deps", source: info("beam-tv", ""), binary: info("beam-tv-bin", ""), code: 1, diagnostic: "no mandatory package dependencies"},
		{name: "version_constraint", source: info("beam-tv", "\tcheckdepends = go>=1.24"), binary: info("beam-tv-bin", ""), code: 1, diagnostic: "unsupported dependency declaration"},
		{name: "option", source: info("beam-tv", "\tcheckdepends = --config"), binary: info("beam-tv-bin", ""), code: 1, diagnostic: "unsupported dependency declaration"},
		{name: "path", source: info("beam-tv", "\tcheckdepends = /tmp/pkg"), binary: info("beam-tv-bin", ""), code: 1, diagnostic: "unsupported dependency declaration"},
		{name: "shell", source: info("beam-tv", "\tcheckdepends = $(echo unsafe)"), binary: info("beam-tv-bin", ""), code: 1, diagnostic: "unsupported dependency declaration"},
		{name: "wrong_arch", source: info("beam-tv", native), binary: info("beam-tv-bin", ""), arch: "riscv64", code: 1, diagnostic: "unsupported AUR build architecture"},
		{name: "makepkg_fails", source: info("beam-tv", native), binary: info("beam-tv-bin", ""), suStatus: 41, code: 1, diagnostic: "could not read beam-tv-bin package metadata"},
		{name: "install_fails", source: info("beam-tv", native), binary: info("beam-tv-bin", "\tdepends = ffmpeg"), want: "ffmpeg go jq nodejs", install: 37, code: 37},
		{name: "verify_fails", source: info("beam-tv", native), binary: info("beam-tv-bin", "\tdepends = ffmpeg"), want: "ffmpeg go jq nodejs", verify: 38, code: 38},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tools := packagingTools(t, "bash", "cat")
			root := t.TempDir()
			source, binary, receipt := filepath.Join(root, "source.info"), filepath.Join(root, "bin.info"), filepath.Join(root, "calls")
			testFile(t, source, tc.source, 0o600)
			testFile(t, binary, tc.binary, 0o600)
			testFile(t, receipt, "", 0o600)
			shell := "#!" + filepath.Join(tools, "bash") + "\nset -euo pipefail\n"
			testFile(t, filepath.Join(tools, "uname"), shell+`[[ "$*" == -m ]] || exit 91
printf '%s\n' "$ARCH"
`, 0o700)
			testFile(t, filepath.Join(tools, "su"), shell+`[[ "$#" == 3 && "$1" == builder && "$2" == -c ]] || exit 92
case "$3" in
  'cd /home/builder/beam-tv && makepkg --printsrcinfo')
    printf '%s\n' 'read:beam-tv' >>"$RECEIPT"
    cat "$SOURCE_INFO" ;;
  'cd /home/builder/beam-tv-bin && makepkg --printsrcinfo')
    printf '%s\n' 'read:beam-tv-bin' >>"$RECEIPT"
    (( SU_STATUS == 0 )) || exit "$SU_STATUS"
    cat "$BIN_INFO" ;;
  *) exit 93 ;;
esac
`, 0o700)
			testFile(t, filepath.Join(tools, "pacman"), shell+`printf 'pacman:%s\n' "$*" >>"$RECEIPT"
case "$1" in
  -S) exit "$INSTALL_STATUS" ;;
  -T) exit "$VERIFY_STATUS" ;;
  *) exit 94 ;;
esac
`, 0o700)
			architecture := tc.arch
			if architecture == "" {
				architecture = "x86_64"
			}
			env := []string{"ARCH=" + architecture, "SOURCE_INFO=" + source, "BIN_INFO=" + binary, "RECEIPT=" + receipt,
				"SU_STATUS=" + strconv.Itoa(tc.suStatus), "INSTALL_STATUS=" + strconv.Itoa(tc.install), "VERIFY_STATUS=" + strconv.Itoa(tc.verify)}
			result := runPackaging(t, root, tools, env, false, "-c", script)
			if result.code != tc.code || !strings.Contains(result.err, tc.diagnostic) {
				t.Errorf("status / diagnostic: %+v, want code %d containing %q", result, tc.code, tc.diagnostic)
			}
			calls, err := os.ReadFile(receipt)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				if strings.Contains(string(calls), "pacman:") {
					t.Errorf("invalid metadata reached package manager: %s", calls)
				}
				return
			}
			want := "read:beam-tv\nread:beam-tv-bin\npacman:-S --needed --noconfirm -- " + tc.want + "\n"
			if tc.install == 0 {
				want += "pacman:-T -- " + tc.want + "\n"
			}
			if string(calls) != want {
				t.Errorf("metadata / package manager arguments:\n%s\nwant:\n%s", calls, want)
			}
		})
	}
}
