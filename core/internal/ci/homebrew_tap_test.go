package ci

import (
	"cmp"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var (
	tapSourceSHA = strings.Repeat("a", 64)
	tapAppSHA    = strings.Repeat("b", 64)
)

func homebrewFile(t *testing.T, parts ...string) string {
	t.Helper()
	return filepath.Join(append([]string{packagingRoot(t), "packaging", "homebrew"}, parts...)...)
}

func runTap(t *testing.T, script string, args ...string) packagingResult {
	t.Helper()
	return runPackaging(t, t.TempDir(), packagingTools(t, "bash", "dirname", "basename", "mkdir", "cp"), nil, true, append([]string{script}, args...)...)
}

// onlyIn is the lines of a that b hasn't, in a's order, without the blank ones.
func onlyIn(a, b string) (lines []string) {
	left := map[string]int{}
	for _, line := range strings.Split(b, "\n") {
		left[line]++
	}
	for _, line := range strings.Split(a, "\n") {
		if left[line]--; left[line] < 0 && line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

// Homebrew's trust doesn't follow a rename: brew upgrade would leave people on v0.12.0 without a
// word. So the old packages stay, and are the new ones in all but what's listed here.
func TestHomebrewTapKeepsTheOldNames(t *testing.T) {
	tap := t.TempDir()
	if r := runTap(t, homebrewFile(t, "tap.sh"), tap, "0.13.0", tapSourceSHA, tapAppSHA); r.code != 0 {
		t.Fatalf("tap.sh: %+v", r)
	}
	files, err := filepath.Glob(filepath.Join(tap, "*", "*"))
	want := []string{"Casks/beam.rb", "Casks/rimokon.rb", "Formula/beam-tv.rb", "Formula/rimokon.rb"}
	for i := range files {
		files[i], _ = filepath.Rel(tap, files[i])
	}
	if err != nil || !reflect.DeepEqual(files, want) {
		t.Fatalf("the tap has %q (%v), want %q", files, err, want)
	}
	read := func(name string) string { return packagingRead(t, filepath.Join(tap, name)) }
	for _, name := range want {
		if text := read(name); strings.Contains(text, "0.0.0") || strings.Contains(text, strings.Repeat("0", 64)) {
			t.Errorf("%s has a placeholder left:\n%s", name, text)
		}
	}
	for _, name := range []string{"Formula/rimokon.rb", "Formula/beam-tv.rb"} {
		packagingRequireContains(t, read(name), `url "https://github.com/eyadsibai/rimokon/archive/refs/tags/v0.13.0.tar.gz"`, `sha256 "`+tapSourceSHA+`"`)
	}
	for _, name := range []string{"Casks/rimokon.rb", "Casks/beam.rb"} {
		packagingRequireContains(t, read(name), `version "0.13.0"`, `sha256 "`+tapAppSHA+`"`, `app "Rimokon.app"`)
	}

	for _, tc := range []struct {
		new, old string
		gone     []string
		added    []string
	}{
		{"Formula/rimokon.rb", "Formula/beam-tv.rb", []string{
			"# Formula/rimokon.rb) is this file with the release's url and sha256 filled in;",
			"class Rimokon < Formula",
			`  conflicts_with "eyadsibai/tap/beam-tv", because: "both install rimokon and beam"`,
			"      The menu-bar app: brew install --cask eyadsibai/tap/rimokon",
		}, []string{
			"# Formula/beam-tv.rb) is this file with the release's url and sha256 filled in;",
			"class BeamTv < Formula",
			`  conflicts_with "eyadsibai/tap/rimokon", because: "both install rimokon and beam"`,
			"      Beam is now Rimokon. This package has the same programs, so nothing changes until",
			"      you move to the new name. Your settings and TVs stay when you do:",
			"        brew uninstall --formula --force beam-tv",
			"        brew install --formula eyadsibai/tap/rimokon",
			"      With the menu-bar app, follow `brew info --cask eyadsibai/tap/beam` instead.",
			"      The menu-bar app: brew install --cask eyadsibai/tap/beam",
		}},
		{"Casks/rimokon.rb", "Casks/beam.rb", []string{
			"# Casks/rimokon.rb) gets the release's version and sha256 from release.yml.",
			`cask "rimokon" do`,
			`  conflicts_with cask: "eyadsibai/tap/beam"`,
			// (rimokon isn't trusted where only the old packages are)
			`  depends_on formula: "eyadsibai/tap/rimokon"`,
		}, []string{
			"# Casks/beam.rb) gets the release's version and sha256 from release.yml.",
			`cask "beam" do`,
			`  conflicts_with cask: "eyadsibai/tap/rimokon"`,
			`  depends_on formula: "eyadsibai/tap/beam-tv"`,
			"  caveats <<~EOS",
			"    Beam is now Rimokon, and this app is Rimokon.app. To move to the new name, with",
			"    your settings and TVs as they are:",
			"      brew uninstall --cask beam",
			"      brew uninstall --formula --force beam-tv",
			"      brew install --formula eyadsibai/tap/rimokon",
			"      brew install --cask eyadsibai/tap/rimokon",
			"  EOS",
		}},
	} {
		if gone := onlyIn(read(tc.new), read(tc.old)); !reflect.DeepEqual(gone, tc.gone) {
			t.Errorf("%s lacks these lines of %s:\n%s", tc.old, tc.new, strings.Join(gone, "\n"))
		}
		if added := onlyIn(read(tc.old), read(tc.new)); !reflect.DeepEqual(added, tc.added) {
			t.Errorf("%s has these lines of its own:\n%s", tc.old, strings.Join(added, "\n"))
		}
	}
	for _, name := range []string{"formula_renames.json", "cask_renames.json"} {
		if _, err := os.Lstat(homebrewFile(t, name)); err == nil {
			t.Errorf("%s would take the old package away from brew upgrade", name)
		}
	}
}

func TestHomebrewTapRefusesWhatItCantFillIn(t *testing.T) {
	const empty = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	for name, args := range map[string][]string{
		"no version":        {"", tapSourceSHA, tapAppSHA},
		"a tag":             {"v0.13.0", tapSourceSHA, tapAppSHA},
		"no source hash":    {"0.13.0", "", tapAppSHA},
		"short app hash":    {"0.13.0", tapSourceSHA, tapAppSHA[1:]},
		"a failed download": {"0.13.0", empty, tapAppSHA},
		"an argument less":  {"0.13.0", tapSourceSHA},
	} {
		t.Run(name, func(t *testing.T) {
			tap := t.TempDir()
			if r := runTap(t, homebrewFile(t, "tap.sh"), append([]string{tap}, args...)...); r.code == 0 {
				t.Errorf("accepted: %+v", r)
			}
			if files, _ := os.ReadDir(tap); len(files) > 0 {
				t.Errorf("wrote %v", files)
			}
		})
	}
	// A recipe whose lines changed: the old package would keep the new one's
	for _, tc := range []struct{ file, line, instead string }{
		{"Formula/rimokon.rb", "class Rimokon < Formula", "class Rimokon  < Formula"},
		{"Formula/rimokon.rb", `  conflicts_with "eyadsibai/tap/beam-tv"`, `  # conflicts_with "beam-tv"`},
		{"Casks/rimokon.rb", `depends_on formula: "eyadsibai/tap/rimokon"`, `depends_on formula: "rimokon"`},
		{"Casks/rimokon.rb", `cask "rimokon" do`, "cask \"rimokon\" do\n  # cask \"rimokon\" do"},
	} {
		t.Run(tc.line, func(t *testing.T) {
			dir := t.TempDir()
			for _, file := range []string{"tap.sh", "Formula/rimokon.rb", "Casks/rimokon.rb"} {
				text := packagingRead(t, homebrewFile(t, file))
				if file == tc.file {
					packagingRequireContains(t, text, tc.line)
					text = strings.Replace(text, tc.line, tc.instead, 1)
				}
				packagingMkdir(t, filepath.Dir(filepath.Join(dir, file)))
				testFile(t, filepath.Join(dir, file), text, 0600)
			}
			if r := runTap(t, filepath.Join(dir, "tap.sh"), t.TempDir(), "0.13.0", tapSourceSHA, tapAppSHA); r.code == 0 || !strings.Contains(r.out, "must have this once") {
				t.Errorf("accepted: %+v", r)
			}
		})
	}
}

// releaseTapStep is a step of the release's tap job: its name, the variables it's given and its shell.
type releaseTapStep struct {
	name, env, script string
}

func releaseTapSteps(t *testing.T) (steps []releaseTapStep) {
	t.Helper()
	for _, step := range strings.Split(ciWorkflowRead(t, ".github/workflows/release.yml").jobs["tap"], "\n      - ")[1:] {
		if strings.HasPrefix(step, "uses: ") {
			continue
		}
		name, _, _ := strings.Cut(step, "\n")
		body := withoutName(step)
		env, _, _ := strings.Cut(body, "        run: |\n")
		steps = append(steps, releaseTapStep{name, env, ciWorkflowScript(t, body)})
	}
	return steps
}

const releaseTapKey = "${{ secrets.HOMEBREW_TAP_DEPLOY_KEY }}"

// The rest runs what's in the release's checkout (tap.sh, and Ruby on the packages): not with
// the key, which only the push needs.
func TestOnlyThePushToTheTapHasItsKey(t *testing.T) {
	w := ciWorkflowRead(t, ".github/workflows/release.yml")
	secret := regexp.MustCompile(`secrets\.HOMEBREW_TAP_DEPLOY_KEY|secrets\[|toJSON\(secrets\)|secrets: inherit`)
	// Whether there is a key isn't the key
	said := strings.ReplaceAll(w.raw, "${{ secrets.HOMEBREW_TAP_DEPLOY_KEY != '' }}", "")
	if n := len(secret.FindAllString(said, -1)); n != 1 {
		t.Errorf("release.yml has the tap's key in %d places, want one", n)
	}
	var with []string
	for _, step := range releaseTapSteps(t) {
		if !strings.Contains(step.env, "TAP_KEY: "+releaseTapKey+"\n") {
			continue
		}
		with = append(with, step.name)
		if !strings.Contains(step.script, "git push --no-verify git@github.com:eyadsibai/homebrew-tap.git HEAD\n") {
			t.Errorf("step %q has the tap's key and doesn't push", step.name)
		}
		for _, other := range []string{"packaging", "ruby", "tap.sh", "gh ", "curl", "git clone", "git checkout", "git commit"} {
			if strings.Contains(step.script, other) {
				t.Errorf("step %q has the tap's key and runs more than the push: %s", step.name, other)
			}
		}
	}
	if len(with) != 1 {
		t.Errorf("the steps with the tap's key are %q, want one", with)
	}
}

// The release's steps in their order, each with the variables it's given and no more. The git
// commands are real, in folders of the test's own, but for the clone (of a folder here), the
// fetch and the push: those are only written down, and nothing is sent anywhere.
func TestReleaseUpdatesTheHomebrewTap(t *testing.T) {
	const (
		oldNames  = "Casks/beam.rb Formula/beam-tv.rb"
		bothNames = "Casks/beam.rb Casks/rimokon.rb Formula/beam-tv.rb Formula/rimokon.rb"
		noKey     = "no HOMEBREW_TAP_DEPLOY_KEY secret; skipping the tap\n"
	)
	for _, tc := range []struct {
		name, tag, latest string
		curl, ruby, key   string // what these stand-ins end with, and the secret
		packages          string // that are pushed, at the latest version ("": nothing is)
		code              int
		says              string
	}{
		{name: "a release", tag: "v0.13.0", latest: "v0.13.0", packages: bothNames},
		{name: "one before the new name", tag: "v0.12.0", latest: "v0.12.0", packages: oldNames},
		{name: "v0.12 again, after v0.13", tag: "v0.12.0", latest: "v0.13.0", packages: bothNames, says: "v0.12.0 isn't the latest release; updating the tap to v0.13.0\n"},
		{name: "v0.11 again, after v0.12", tag: "v0.11.0", latest: "v0.12.0", packages: oldNames, says: "v0.11.0 isn't the latest release; updating the tap to v0.12.0\n"},
		{name: "v0.13 again, after v0.13.1", tag: "v0.13.0", latest: "v0.13.1", packages: bothNames, says: "v0.13.0 isn't the latest release; updating the tap to v0.13.1\n"},
		{name: "no key", tag: "v0.13.0", latest: "v0.13.0", key: "none", says: noKey},
		{name: "the source can't be downloaded", tag: "v0.13.0", latest: "v0.13.0", curl: "22", code: 22},
		{name: "a package that isn't Ruby", tag: "v0.13.0", latest: "v0.13.0", ruby: "1", code: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, home, pushed := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "pushed")
			git := func(dir string, args ...string) { t.Helper(); ciWorkflowGit(t, home, dir, args...) }

			git(root, "init", "-q", "-b", "main")
			ciWorkflowWrite(t, root, "packaging/homebrew/beam-tv.rb", "class BeamTv < Formula\n  url \"https://example.invalid/archive/refs/tags/v0.0.0.tar.gz\"\n  sha256 \""+strings.Repeat("0", 64)+"\"\nend\n")
			ciWorkflowWrite(t, root, "packaging/homebrew/beam.rb", "cask \"beam\" do\n  version \"0.0.0\"\n  sha256 \""+strings.Repeat("0", 64)+"\"\nend\n")
			git(root, "add", "-A")
			git(root, "commit", "-qm", "before the new name")
			git(root, "tag", "v0.11.0")
			git(root, "tag", "v0.12.0")
			git(root, "rm", "-rq", "packaging")
			if err := os.CopyFS(filepath.Join(root, "packaging/homebrew"), os.DirFS(homebrewFile(t))); err != nil {
				t.Fatal(err)
			}
			git(root, "add", "-A")
			git(root, "commit", "-qm", "both names")
			git(root, "tag", "v0.13.0")
			git(root, "tag", "v0.13.1")
			git(root, "checkout", "-q", tc.tag)

			remote := t.TempDir()
			git(remote, "init", "-q", "-b", "main")
			ciWorkflowWrite(t, remote, "README.md", "readme\n")
			git(remote, "add", "-A")
			git(remote, "commit", "-qm", "the tap")

			tools := packagingTools(t, "bash", "dirname", "basename", "mkdir", "cp", "chmod", "cut", "sed", "cat")
			realGit, err := exec.LookPath("git")
			if err != nil {
				t.Fatal(err)
			}
			tool := func(name, script string) {
				testFile(t, filepath.Join(tools, name), "#!"+filepath.Join(tools, "bash")+`
set -eu
if [[ -n ${TAP_KEY:-} ]]; then echo "`+name+` $* had the tap's key" >> "$PUSHED.key"; fi
`+script, 0700)
			}
			tool("sleep", "")
			tool("gh", `case "$2" in
view) echo "$LATEST";;
download)
  app=Beam-macOS.zip; [[ $LATEST = v0.13.* ]] && app=Rimokon-macOS.zip
  [[ "$*" = "release download $LATEST --pattern $app "* ]]; echo app > "macos/build/$app";;
esac`)
			tool("curl", `[[ "$*" = *"/refs/tags/$LATEST.tar.gz" ]]; echo source; exit `+cmp.Or(tc.curl, "0"))
			tool("shasum", `[[ "$1 $2" = "-a 256" ]]; read -r line < "${3:-/dev/stdin}"; case "$line" in source) echo `+tapSourceSHA+`;; app) echo `+tapAppSHA+`;; esac`)
			tool("ruby", `[[ $1 = -c && -s $2 ]]; exit `+cmp.Or(tc.ruby, "0"))
			testFile(t, filepath.Join(tools, "git"), "#!"+filepath.Join(tools, "bash")+`
set -eu
case "$1" in
clone) echo "$2" > "$PUSHED.cloned"; exec "`+realGit+`" clone -q "$REMOTE" "$3";;
fetch) [[ "$*" = "fetch --depth 1 origin tag $LATEST" ]];;
push)
  shift
  [[ $GIT_SSH_COMMAND = "ssh -i $HOME/.ssh/tap -o IdentitiesOnly=yes -o UserKnownHostsFile=$HOME/.ssh/known_hosts -o StrictHostKeyChecking=yes" ]]
  [[ $(cat "$HOME/.ssh/tap") = a-key && $(cat "$HOME/.ssh/known_hosts") = "github.com ssh-ed25519 "* ]]
  echo "$*" > "$PUSHED";;
*) if [[ -n ${TAP_KEY:-} ]]; then echo "git $* had the tap's key" >> "$PUSHED.key"; fi
  exec "`+realGit+`" "$@";;
esac`, 0700)

			key := map[string]string{"": "a-key"}[tc.key]
			values := map[string]string{
				"${{ github.token }}":                          "a-token",
				"${{ inputs.tag || github.ref_name }}":         tc.tag,
				releaseTapKey:                                  key,
				"${{ secrets.HOMEBREW_TAP_DEPLOY_KEY != '' }}": strconv.FormatBool(key != ""),
			}
			code, out := 0, ""
			for _, step := range releaseTapSteps(t) {
				env := append(ciPlanEnv(home), "GITHUB_REPOSITORY=eyadsibai/rimokon", "PUSHED="+pushed, "REMOTE="+remote, "LATEST="+tc.latest, "PATH="+tools)
				for _, v := range ciStepEnv.FindAllStringSubmatch(step.env, -1) {
					value, ok := values[v[2]]
					if !ok {
						t.Fatalf("step %q has %s, which this test doesn't know", step.name, v[0])
					}
					env = append(env, v[1]+"="+value)
				}
				r := runPackaging(t, root, tools, env, true, "-e", "-c", step.script)
				if code, out = r.code, out+r.out; code != 0 {
					break
				}
			}
			if code != tc.code || tc.says != "" && !strings.Contains(out, tc.says) {
				t.Errorf("ended with %d, want %d, and said %q; want %q in it", code, tc.code, out, tc.says)
			}
			if had, err := os.ReadFile(pushed + ".key"); err == nil {
				t.Errorf("not the push, and it had the key:\n%s", had)
			}
			if tc.packages == "" {
				if got, err := os.ReadFile(pushed); err == nil {
					t.Errorf("pushed %q", got)
				}
				return
			}
			if got := packagingRead(t, pushed+".cloned"); got != "https://github.com/eyadsibai/homebrew-tap.git\n" {
				t.Errorf("cloned %q: that needs the key", got)
			}
			if got := packagingRead(t, pushed); got != "--no-verify git@github.com:eyadsibai/homebrew-tap.git HEAD\n" {
				t.Errorf("pushed %q", got)
			}
			// What was pushed is the clone's commit
			version := strings.TrimPrefix(tc.latest, "v")
			show := exec.Command(realGit, "-C", filepath.Join(root, "tap"), "show", "--format=%s", "--name-only", "HEAD")
			show.Env = ciPlanEnv(home)
			committed, err := show.Output()
			if err != nil || strings.Join(strings.Fields(string(committed)), " ") != "beam-tv "+version+" "+tc.packages {
				t.Errorf("committed %q (%v), want beam-tv %s with %s", committed, err, version, tc.packages)
			}
			for _, name := range strings.Fields(tc.packages) {
				text := packagingRead(t, filepath.Join(root, "tap", name))
				want := []string{"refs/tags/" + tc.latest + ".tar.gz", `sha256 "` + tapSourceSHA + `"`}
				if strings.HasPrefix(name, "Casks/") {
					want = []string{`version "` + version + `"`, `sha256 "` + tapAppSHA + `"`}
				}
				packagingRequireContains(t, text, want...)
			}
		})
	}
}
