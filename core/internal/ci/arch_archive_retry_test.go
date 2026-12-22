package ci

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Run the actual container's setup and test commands against fake tools. The
// only redirected file is the mirror list, which belongs to the test's HOME.
// No Docker, package manager, network, or actual QML tests run in this fixture.
func TestPluginQMLRetriesPinnedArchTransaction(t *testing.T) {
	w := ciWorkflowRead(t, ".github/workflows/ci.yml")
	step := proofStep(t, w.jobs["checks"], "Plugin QML with Quickshell and qmllint")
	containerStart := regexp.MustCompile(`archlinux@sha256:[0-9a-f]{64} bash -euc '`)
	at := containerStart.FindStringIndex(step)
	if at == nil {
		t.Fatal("plugin QML container must use a pinned Arch image and fail-closed Bash")
	}
	script, _, ok := strings.Cut(step[at[1]:], "'\n")
	const mirror = ">/etc/pacman.d/mirrorlist"
	if !ok || strings.Count(script, mirror) != 1 {
		t.Fatal("cannot safely extract the pinned container script")
	}
	script = "set -u\n" + strings.Replace(script, mirror, `>"$FIXTURE/mirrorlist"`, 1)

	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	bash, err = filepath.Abs(bash)
	if err != nil {
		t.Fatal(err)
	}
	shebang := "#!" + bash + "\nset -eu\n"
	const install = "pacman -Syyuu --noconfirm --needed -q git go jq quickshell qt6-declarative\n"
	const tests = "git config --global --add safe.directory *\ngo -C core mod download\ngo -C core test -count=1 -v ./internal/contract/plugin -run ^(TestTidy_QMLLint|TestLog_ABlockedLogNeverPilesUpProcesses)$\n"
	for _, tc := range []struct {
		name  string
		fails int
		want  string
		pass  bool
	}{
		{"first try", 0, install + tests, true},
		{"one transient download", 1, install + "sleep 5\n" + install + tests, true},
		{"two transient downloads", 2, install + "sleep 5\n" + install + "sleep 10\n" + install + tests, true},
		{"permanent failure", 9, install + "sleep 5\n" + install + "sleep 10\n" + install, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			stub := func(name, body string) {
				testFile(t, filepath.Join(dir, name), shebang+body, 0700)
			}
			stub("pacman", `printf 'pacman %s\n' "$*" >> "$FIXTURE/calls"
count=0
if [[ -f "$FIXTURE/attempts" ]]; then read -r count < "$FIXTURE/attempts"; fi
count=$((count + 1))
printf '%s\n' "$count" > "$FIXTURE/attempts"
if ((count <= FAILS)); then echo 'archive download failed' >&2; exit 1; fi
`)
			for _, tool := range []string{"sleep", "git", "go"} {
				stub(tool, `printf '%s %s\n' "${0##*/}" "$*" >> "$FIXTURE/calls"`+"\n")
			}
			env := ciPlanEnv(dir, "PATH="+dir, "BEAM_CONTRACT_STRICT=1", "FIXTURE="+dir, "FAILS="+strconv.Itoa(tc.fails))
			code, out, errOut := ciWorkflowRunScript(t, dir, script, env)
			calls, err := os.ReadFile(filepath.Join(dir, "calls"))
			if err != nil || string(calls) != tc.want || (code == 0) != tc.pass {
				t.Fatalf("exit=%d calls=%q (want %q), stdout=%q stderr=%q err=%v", code, calls, tc.want, out, errOut, err)
			}
			mirrorList, err := os.ReadFile(filepath.Join(dir, "mirrorlist"))
			if err != nil || string(mirrorList) != "Server = https://archive.archlinux.org/repos/2026/12/13/$repo/os/$arch\n" {
				t.Fatalf("unexpected pinned mirror list %q: %v", mirrorList, err)
			}
		})
	}
}
