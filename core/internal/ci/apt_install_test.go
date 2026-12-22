package ci

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// Ubuntu and GitHub's runner sources, in both formats.
var ubuntuSources = map[string]string{
	"ubuntu.sources": "Types: deb\nURIs: http://archive.ubuntu.com/ubuntu/\nSuites: noble\n",
	"runner.sources": "Types: deb\nURIs: mirror+file:/etc/apt/apt-mirrors.txt\nSuites: noble\n",
	"ports.list":     "deb [arch=arm64] http://ports.ubuntu.com noble main\n",
}
var otherSources = map[string]string{
	"microsoft-prod.list": "deb [arch=amd64] https://packages.microsoft.com/ubuntu/24.04/prod noble main\n",
	"a-ppa.sources":       "# not http://archive.ubuntu.com/ubuntu\nURIs: https://ppa.launchpadcontent.net/x/ppa/ubuntu/\n",
}

type aptFixture struct {
	t       *testing.T
	root    string
	sources string
	bin     string
	log     string
	script  string
}

func newAptFixture(t *testing.T) *aptFixture {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("apt is Linux's")
	}
	root := t.TempDir()
	f := &aptFixture{t: t, root: root, sources: filepath.Join(root, "sources.list.d"), log: filepath.Join(root, "log"),
		script: filepath.Join(packagingRoot(t), ".github", "apt-install.sh")}
	if _, err := os.Stat(f.script); os.IsNotExist(err) {
		t.Skip("a package's source without .github")
	} else if err != nil {
		t.Fatal(err)
	}
	f.bin = packagingTools(t, "bash", "env", "grep", "mv", "sleep", "timeout", "wc")
	packagingMkdir(t, f.sources)
	f.stub("sudo", `exec "$@"`)
	f.stub("dpkg-query", `for p; do :; done; [ -e "$APT_TEST_ROOT/has-$p" ] && echo installed`)
	f.apt(0, "")
	return f
}

func (f *aptFixture) stub(name, script string) {
	f.t.Helper()
	testFile(f.t, filepath.Join(f.bin, name), "#!/bin/sh\n"+script+"\n", 0o755)
}

// apt-get fails its first fails calls, and cannot install lacks. It records all
// arguments and models dpkg's installed-state response by creating scratch files.
func (f *aptFixture) apt(fails int, lacks string) {
	f.t.Helper()
	f.stub("apt-get", fmt.Sprintf(`echo "$*" >> "$APT_TEST_LOG"
[ "$(wc -l < "$APT_TEST_LOG")" -gt %d ] || exit 100
case "$*" in *" install "*) for p; do [ "$p" = %q ] && exit 100; : > "$APT_TEST_ROOT/has-${p##*/}"; done ;; esac`, fails, lacks))
}

var aptCommand = regexp.MustCompile(`(update|install).*`)

// install runs the script; leading NAME=value arguments are added to its environment.
func (f *aptFixture) install(args ...string) (int, string, []string) {
	f.t.Helper()
	testFile(f.t, f.log, "", 0o600)
	env := []string{"APT_SOURCES_DIR=" + f.sources, "APT_PAUSES=0 0", "APT_TEST_LOG=" + f.log, "APT_TEST_ROOT=" + f.root}
	for len(args) > 0 && strings.Contains(args[0], "=") {
		env, args = append(env, args[0]), args[1:]
	}
	result := runPackaging(f.t, f.root, f.bin, env, true, append([]string{f.script}, args...)...)
	var asked []string
	for _, line := range strings.Split(strings.TrimSuffix(packagingRead(f.t, f.log), "\n"), "\n") {
		if line == "" {
			continue
		}
		command := aptCommand.FindString(line)
		if command == "" {
			f.t.Fatalf("unexpected apt-get call %q", line)
		}
		asked = append(asked, command)
	}
	return result.code, result.out, asked
}

func expectApt(t *testing.T, code int, out string, asked []string, wantCode int, want []string) {
	t.Helper()
	if code != wantCode || !slices.Equal(asked, want) {
		t.Fatalf("apt exit %d, calls %q; want %d, %q\n%s", code, asked, wantCode, want, out)
	}
}

func TestAptFromUbuntuAlone(t *testing.T) {
	f := newAptFixture(t)
	var want []string
	for name, body := range ubuntuSources {
		testFile(t, filepath.Join(f.sources, name), body, 0o600)
		want = append(want, name)
	}
	for name, body := range otherSources {
		testFile(t, filepath.Join(f.sources, name), body, 0o600)
		want = append(want, name+".disabled")
	}
	code, out, asked := f.install("--no-install-recommends", "ffmpeg", "yt-dlp")
	expectApt(t, code, out, asked, 0, []string{"update", "install -y --download-only --no-install-recommends ffmpeg yt-dlp", "install -y --no-install-recommends ffmpeg yt-dlp"})
	entries, err := os.ReadDir(f.sources)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	slices.Sort(want)
	if !slices.Equal(names, want) {
		t.Fatalf("sources %q; want %q", names, want)
	}
}

func TestAptWithoutOtherSources(t *testing.T) {
	f := newAptFixture(t)
	if code, out, _ := f.install("zsh"); code != 0 {
		t.Fatalf("empty sources folder: %d %s", code, out)
	}
	if err := os.Remove(f.sources); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := f.install("zsh"); code != 0 {
		t.Fatalf("no sources folder: %d %s", code, out)
	}
}

func TestAptTriesAgain(t *testing.T) {
	f := newAptFixture(t)
	f.apt(2, "")
	code, out, asked := f.install("zsh")
	expectApt(t, code, out, asked, 0, []string{"update", "update", "update", "install -y --download-only zsh", "install -y zsh"})
	f.apt(9, "")
	code, out, asked = f.install("zsh")
	expectApt(t, code, out, asked, 1, []string{"update", "update", "update"})
	if !strings.Contains(out, "::error::apt-get update failed\n") {
		t.Fatal(out)
	}
}

// A mirror that stalls must not spend the job's own limit (#671: 9.5 min on one run, and
// e2e/real was cancelled): each try that reaches the network has a limit of its own, and
// the next try may get another mirror. The install itself runs from what was downloaded.
func TestAptGivesUpOnAStalledTry(t *testing.T) {
	f := newAptFixture(t)
	f.stub("apt-get", `echo "$*" >> "$APT_TEST_LOG"
n=$(wc -l < "$APT_TEST_LOG")
[ "$n" = 1 ] && exec sleep 30   # the update stalls once
[ "$n" = 3 ] && exec sleep 30   # and so does the first download
case "$*" in *" install "*) for p; do : > "$APT_TEST_ROOT/has-${p##*/}"; done ;; esac
exit 0`)
	start := time.Now()
	code, out, asked := f.install("APT_TRY_SECONDS=1", "zsh")
	expectApt(t, code, out, asked, 0, []string{"update", "update", "install -y --download-only zsh", "install -y --download-only zsh", "install -y zsh"})
	if took := time.Since(start); took > 15*time.Second {
		t.Fatalf("a stalled try held it for %s", took)
	}
	if !strings.Contains(out, "timed out after 1 s") {
		t.Fatalf("a stalled try should say so:\n%s", out)
	}
}

func TestAptMissingPackageFailsByName(t *testing.T) {
	f := newAptFixture(t)
	f.apt(0, "ffmpeg")
	code, out, _ := f.install("zsh", "ffmpeg")
	if code != 1 || !strings.Contains(out, "::error::not installed: ffmpeg\n") {
		t.Fatalf("exit %d: %s", code, out)
	}
}

func TestAptListsAlone(t *testing.T) {
	f := newAptFixture(t)
	code, out, asked := f.install()
	expectApt(t, code, out, asked, 0, []string{"update"})
}

func packagingWorkflows(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(packagingRoot(t), ".github", "workflows", "*.yml"))
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestAptWorkflowsUseIt(t *testing.T) {
	// This test was part of the Linux apt suite, with the same skip conditions.
	script := filepath.Join(packagingRoot(t), ".github", "apt-install.sh")
	if runtime.GOOS != "linux" {
		t.Skip("apt is Linux's")
	}
	if _, err := os.Stat(script); os.IsNotExist(err) {
		t.Skip("a package's source without .github")
	} else if err != nil {
		t.Fatal(err)
	}
	joined := regexp.MustCompile(`&&|\|`)
	aptInstall := regexp.MustCompile(`\bapt(-get)?\b.* install\b`)
	for _, workflow := range packagingWorkflows(t) {
		for _, line := range strings.Split(packagingRead(t, workflow), "\n") {
			if strings.Contains(line, "apt-install.sh") && !strings.Contains(line, "shellcheck") && joined.MatchString(line) {
				t.Errorf("%s: apt-install.sh must have a line of its own: %s", filepath.Base(workflow), line)
			}
			if aptInstall.MatchString(line) && !strings.Contains(line, "command -v apt-get") {
				t.Errorf("%s: apt install without checkout guard: %s", filepath.Base(workflow), line)
			}
		}
	}
}

var (
	joinedChecks  = regexp.MustCompile(`(?:^|[;({]|\b(?:run:|do|then|else))\s*(?:!\s*)?(?:test\s[^|]*&&|\[\[?\s[^|]*&&\s*(?:!\s*)?(?:test|\[\[?)\s)`)
	continuedAnd  = regexp.MustCompile(`&&[ \t]*\n\s*`)
	continuedLine = regexp.MustCompile(`\\\n\s*`)
)

// bash -e can go on after a failed check in an && list. A line of its own
// makes each workflow check fail the step, even if another is added later.
func joinedWorkflowChecks(script string) []string {
	script = continuedLine.ReplaceAllString(continuedAnd.ReplaceAllString(script, "&& "), " ")
	var lines []string
	for _, line := range strings.Split(script, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "#") && !strings.Contains(line, "||") && joinedChecks.MatchString(line) {
			lines = append(lines, line)
		}
	}
	return lines
}

func TestWorkflowEachCheckCanFail(t *testing.T) {
	for _, workflow := range packagingWorkflows(t) {
		if got := joinedWorkflowChecks(packagingRead(t, workflow)); len(got) != 0 {
			t.Errorf("%s: give each check a line of its own: %q", filepath.Base(workflow), got)
		}
	}
}

func TestWorkflowWhatCountsAsJoined(t *testing.T) {
	for _, bad := range []string{"  test -L a && test -L b", "run: test -f a && echo ok", "test -L a \\\n  && test -L b", "test -L a &&\n  test -L b",
		"for f in a b; do test -f $f && test -s $f; done", "[ -n a ] && [ -n b ]", "! test -e a && test -e b", "[[ a ]] && test b"} {
		if got := joinedWorkflowChecks(bad); len(got) != 1 {
			t.Errorf("%q: got %q, want one joined check", bad, got)
		}
	}
	for _, good := range []string{"test -L a\ntest -L b", "[ -n a ] && [ -n b ] || exit 1", "[ $n = 5 ] && { echo no; exit 1; }", "# test a && test b", "cd core && go test ./...", "a=$(b) && break"} {
		if got := joinedWorkflowChecks(good); len(got) != 0 {
			t.Errorf("%q: unexpected joined check %q", good, got)
		}
	}
}
