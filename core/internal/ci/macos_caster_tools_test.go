package ci

import (
	"path/filepath"
	"strings"
	"testing"
)

// The caster's real proxy-denial tests use a DASH demuxer. Some FFmpeg builds
// can encode media but lack that demuxer, so checking only the binary is not enough.
func macCasterDASHSetup(t *testing.T) string {
	t.Helper()
	workflow := packagingRead(t, "../../../.github/workflows/ci.yml")
	job := nativeJob(t, workflow, "macos-contract-go")
	before, caster := beforeAndStep(t, job, "go test -race ./internal/caster/")
	if !strings.HasPrefix(caster, "        if: strategy.job-index == 2\n") {
		t.Fatal("missing the caster's separate Mac test shard")
	}
	_, after, _ := strings.Cut(before, macContractRun) // (message has it installed before, off the PATH)
	setup := proofStep(t, after, "brew install ffmpeg-full")
	const start = "        if: strategy.job-index == 2\n        shell: bash\n        run: |\n"
	script, found := strings.CutPrefix(setup, start)
	if !found {
		t.Fatal("DASH provisioning must run on the same shard with Bash's failure checking")
	}
	var lines []string
	for _, line := range strings.Split(strings.TrimRight(script, "\n"), "\n") {
		lines = append(lines, strings.TrimPrefix(line, "          "))
	}
	return strings.Join(lines, "\n")
}

// Homebrew's normal FFmpeg has no libass, and message finds ffmpeg-full off the PATH: every shard has it
// there, before any test that draws.
func TestMacMessageProvisioning(t *testing.T) {
	job := nativeJob(t, packagingRead(t, "../../../.github/workflows/ci.yml"), "macos-contract-go")
	before, _ := beforeAndStep(t, job, macContractRun)
	if got := proofStep(t, before, "brew install ffmpeg-full"); !strings.HasPrefix(got, "        run: brew install ffmpeg-full\n") {
		t.Errorf("message's FFmpeg on a Mac: %q", got)
	}
	before, pictures := beforeAndStep(t, job, "go test ./internal/message/")
	if strings.Contains(before, "GITHUB_PATH") || !strings.Contains(pictures, `RIMOKON_CONTRACT_STRICT: "1"`) {
		t.Errorf("the pictures' tests: %q", pictures)
	}
}

func TestMacCasterDASHProvisioning(t *testing.T) {
	script := macCasterDASHSetup(t)
	for _, tc := range []struct {
		name, existing, full, install, probe string
		wantInstall, wantPath, wantPass      bool
	}{
		{name: "existing demuxer", existing: "yes", full: "yes", install: "yes", probe: "yes", wantPass: true},
		{name: "default lacks demuxer", full: "yes", install: "yes", probe: "yes", wantInstall: true, wantPath: true, wantPass: true},
		{name: "full still lacks demuxer", install: "yes", probe: "yes", wantInstall: true},
		{name: "full lacks ffprobe", full: "yes", install: "yes", wantInstall: true},
		{name: "installation fails", full: "yes", probe: "yes", wantInstall: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			tools := packagingTools(t, "bash", "awk")
			full := filepath.Join(root, "full", "bin")
			packagingMkdir(t, full)
			fixtureScript := func(path, body string) {
				testFile(t, path, "#!/bin/sh\n"+body+"\n", 0o755)
			}
			// Keep all package-manager and media-tool calls in this fixture. In
			// particular, never let a regression fall through to the host's brew.
			const media = `printf '%s\n' ' D   hls Apple HTTP Live Streaming' ' D   webm_dash_manifest Matroska'
[ "$1" = "-hide_banner" ] && [ "$2" = "-demuxers" ] || exit 2
if [ "$CAPABILITY" = yes ]; then printf '%s\n' ' D   dash Dynamic Adaptive Streaming over HTTP'; fi`
			fixtureScript(filepath.Join(tools, "ffmpeg"), "CAPABILITY=$EXISTING_DASH\n"+media)
			fixtureScript(filepath.Join(tools, "ffprobe"), "exit 0")
			fixtureScript(filepath.Join(full, "ffmpeg"), "CAPABILITY=$FULL_DASH\n"+media)
			if tc.probe == "yes" {
				fixtureScript(filepath.Join(full, "ffprobe"), "exit 0")
			}
			fixtureScript(filepath.Join(tools, "brew"), `printf '%s\n' "$*" >> "$BREW_CALLS"
case "$*" in
    'install ffmpeg-full') [ "$INSTALL_OK" = yes ] ;;
    '--prefix ffmpeg-full') printf '%s\n' "$FULL_PREFIX" ;;
    *) exit 2 ;;
esac`)
			calls, githubPath := filepath.Join(root, "brew-calls"), filepath.Join(root, "github-path")
			testFile(t, calls, "", 0o600)
			testFile(t, githubPath, "", 0o600)
			result := runPackaging(t, root, tools, []string{
				"EXISTING_DASH=" + tc.existing, "FULL_DASH=" + tc.full, "INSTALL_OK=" + tc.install,
				"BREW_CALLS=" + calls, "FULL_PREFIX=" + filepath.Dir(full), "GITHUB_PATH=" + githubPath,
			}, true, "-e", "-o", "pipefail", "-c", script)
			if (result.code == 0) != tc.wantPass {
				t.Errorf("provisioning exit %d, want success %t: %s", result.code, tc.wantPass, result.out)
			}
			wantCalls := ""
			if tc.wantInstall {
				wantCalls = "install ffmpeg-full\n"
				if tc.install == "yes" {
					wantCalls += "--prefix ffmpeg-full\n"
				}
			}
			if got := packagingRead(t, calls); got != wantCalls {
				t.Errorf("brew calls: %q, want %q", got, wantCalls)
			}
			wantPath := ""
			if tc.wantPath {
				wantPath = full + "\n"
			}
			if got := packagingRead(t, githubPath); got != wantPath {
				t.Errorf("next step's PATH entry: %q, want %q", got, wantPath)
			}
		})
	}
}
