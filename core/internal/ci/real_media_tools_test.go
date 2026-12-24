package ci

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// The caster's real-media contracts require FFmpeg, ffprobe and yt-dlp in strict mode.
// Check the jobs that actually run those contracts, not another job's tools.
func TestStrictCasterContractsProvisionRealMediaTools(t *testing.T) {
	workflow, err := os.ReadFile("../../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		job, provision, execution, install, ytdlp string
	}{
		{"contract-go", "FFmpeg, ffprobe and yt-dlp", "Go contract tests against the release-style beam", ".github/apt-install.sh --no-install-recommends ffmpeg", ".github/apt-install.sh --no-install-recommends yt-dlp"},
		{"contract-one-loopback", "FFmpeg, ffprobe and yt-dlp", "Contract tests in Go, with one loopback address, as on a Mac", ".github/apt-install.sh --no-install-recommends ffmpeg", ".github/apt-install.sh --no-install-recommends yt-dlp"},
		{"go", "ffmpeg and yt-dlp", "go test", ".github/apt-install.sh --no-install-recommends ffmpeg", ".github/apt-install.sh --no-install-recommends yt-dlp"},
		{"macos-contract-go", "Bash 4+ and jq", "Sharded Go contract tests against the built beam", "brew install ffmpeg", "brew install yt-dlp"},
	} {
		t.Run(tc.job, func(t *testing.T) {
			job := nativeJob(t, string(workflow), tc.job)
			provision := "\n      - name: " + tc.provision + "\n"
			execution := "\n      - name: " + tc.execution + "\n"
			before, run, found := strings.Cut(job, execution)
			if !found || !strings.Contains(strings.SplitN(run, "\n      - ", 2)[0], "RIMOKON_CONTRACT_STRICT") {
				t.Fatal("missing strict Go contract execution")
			}
			_, step, found := strings.Cut(before, provision)
			if !found {
				t.Fatal("missing real-media tool provisioning before strict contracts")
			}
			step, _, _ = strings.Cut(step, "\n      - ")
			for _, line := range strings.Split(step, "\n") {
				value, continueOnError := strings.CutPrefix(line, "        continue-on-error:")
				if strings.HasPrefix(line, "        if:") || continueOnError && strings.TrimSpace(value) != "false" {
					t.Fatal("real-media provisioning must run and fail its job if unsuccessful")
				}
			}
			if tc.job != "macos-contract-go" {
				if strings.Count(step, ".github/apt-install.sh") != 1 || !strings.Contains(step, `          .github/apt-install.sh --no-install-recommends "${packages[@]}"`) ||
					!strings.Contains(step, "packages+=(ffmpeg)") || !strings.Contains(step, "packages+=(yt-dlp)") {
					t.Fatal("the Linux media tools must share one package-install budget")
				}
				for _, binary := range []string{"ffmpeg", "ffprobe", "yt-dlp"} {
					if !strings.Contains(step, "          command -v "+binary+" >/dev/null") {
						t.Errorf("missing %s verification", binary)
					}
				}
				return
			}
			want := "          if ! command -v ffmpeg >/dev/null || ! command -v ffprobe >/dev/null; then\n" +
				"            " + tc.install + "\n" +
				"          fi\n" +
				"          command -v ffmpeg >/dev/null\n" +
				"          command -v ffprobe >/dev/null\n"
			if !strings.Contains(step+"\n", want) {
				t.Fatal("provision FFmpeg when either binary is missing and verify both before testing")
			}
			// TestMediaRealYtDlpLink runs the real yt-dlp
			want = "          if ! command -v yt-dlp >/dev/null; then\n" +
				"            " + tc.ytdlp + "\n" +
				"          fi\n" +
				"          command -v yt-dlp >/dev/null\n"
			if !strings.Contains(step+"\n", want) {
				t.Fatal("provision yt-dlp when it's missing and verify it before testing")
			}
		})
	}
}

// Execute the actual Linux provisioning step with fake package installation,
// including a partial toolset and a helper that falsely reports success.
func TestLinuxMediaProvisioningUsesOneSharedInstall(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux workflow")
	}
	workflow := packagingRead(t, filepath.Join(packagingRoot(t), ".github", "workflows", "ci.yml"))
	for _, jobName := range []string{"go", "contract-go", "contract-one-loopback"} {
		name := "FFmpeg, ffprobe and yt-dlp"
		if jobName == "go" {
			name = "ffmpeg and yt-dlp"
		}
		job := nativeJob(t, workflow, jobName)
		script := ciWorkflowScript(t, proofStep(t, job, name))
		for _, tc := range []struct {
			name, existing, want string
			fail                 bool
		}{{"none", "", "--no-install-recommends ffmpeg yt-dlp\n", false}, {"missing ffprobe", "ffmpeg yt-dlp", "--no-install-recommends ffmpeg\n", false}, {"missing yt-dlp", "ffmpeg ffprobe", "--no-install-recommends yt-dlp\n", false}, {"all", "ffmpeg ffprobe yt-dlp", "", false}, {"failed install", "", "--no-install-recommends ffmpeg yt-dlp\n", true}} {
			t.Run(jobName+"/"+tc.name, func(t *testing.T) {
				root := t.TempDir()
				bin := packagingTools(t, "bash", "chmod")
				for _, tool := range strings.Fields(tc.existing) {
					testFile(t, filepath.Join(bin, tool), "#!/bin/sh\nexit 0\n", 0700)
				}
				log := filepath.Join(root, "apt.log")
				testFile(t, log, "", 0600)
				packagingMkdir(t, filepath.Join(root, ".github"))
				testFile(t, filepath.Join(root, ".github", "apt-install.sh"), `#!/bin/sh
printf '%s\n' "$*" >> "$APT_TEST_LOG"
[ "$APT_TEST_FAIL" = 1 ] && exit 0
for p; do
 case "$p" in ffmpeg) for tool in ffmpeg ffprobe; do printf '#!/bin/sh\nexit 0\n' > "$APT_TEST_BIN/$tool"; chmod +x "$APT_TEST_BIN/$tool"; done ;; yt-dlp) printf '#!/bin/sh\nexit 0\n' > "$APT_TEST_BIN/yt-dlp"; chmod +x "$APT_TEST_BIN/yt-dlp" ;; esac
done
`, 0700)
				scriptPath := filepath.Join(root, "provision.sh")
				testFile(t, scriptPath, "#!/bin/bash\nset -euo pipefail\n"+script, 0700)
				fail := "0"
				if tc.fail {
					fail = "1"
				}
				result := runPackaging(t, root, bin, []string{"APT_TEST_BIN=" + bin, "APT_TEST_LOG=" + log, "APT_TEST_FAIL=" + fail}, true, scriptPath)
				if (result.code != 0) != tc.fail || packagingRead(t, log) != tc.want {
					t.Fatalf("exit %d calls %q want %q\n%s", result.code, packagingRead(t, log), tc.want, result.out)
				}
			})
		}
	}
}

// The release runs the same strict contracts on each native Linux binary, so
// its runners need the real-media tools too: the arm64 image has no yt-dlp,
// and TestMediaRealYtDlpLink failed there (#626's first release-arm64 run).
func TestReleaseContractsProvisionRealMediaTools(t *testing.T) {
	w := ciWorkflowRead(t, ".github/workflows/release.yml")
	job := w.jobs["linux"]
	const provision, execution = "Prepare sealed native contract tools", "Build, test and smoke-test the release binary"
	if strings.Index(job, "      - name: "+provision+"\n") > strings.Index(job, "      - name: "+execution+"\n") {
		t.Fatal("the tools must be ready before the strict contracts")
	}
	ciWorkflowContains(t, "release contracts", proofStep(t, job, execution), "RIMOKON_CONTRACT_STRICT=1")
	script := ciWorkflowScript(t, proofStep(t, job, provision))
	var install []string
	for _, line := range strings.Split(script, "\n") {
		if words, ok := strings.CutPrefix(line, ".github/apt-install.sh --no-install-recommends "); ok {
			install = append(install, strings.Fields(words)...)
		}
	}
	for _, tool := range []string{"ffmpeg", "yt-dlp"} {
		if !slices.Contains(install, tool) {
			t.Errorf("the release's runners don't install %s", tool)
		}
	}
	proofLines(t, script, "command -v ffmpeg >/dev/null", "command -v ffprobe >/dev/null", "command -v yt-dlp >/dev/null")
}
