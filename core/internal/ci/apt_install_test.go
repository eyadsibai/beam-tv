package ci

import (
	"crypto/sha256"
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
	f.bin = packagingTools(t, "bash", "env", "grep", "mv", "sleep", "timeout", "wc", "mkdir", "mktemp", "chmod", "rm", "cp", "sha256sum", "stat", "cat")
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
case "$*" in
 *" install "*) for p; do [ "$p" = %q ] && exit 100; done
   case "$*" in *" --download-only "*) exit 0 ;; esac
   for p; do : > "$APT_TEST_ROOT/has-${p##*/}"; done ;;
esac`, fails, lacks))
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
	expectApt(t, code, out, asked, 0, []string{"update", "install -y --download-only --no-install-recommends ffmpeg yt-dlp", "install -y --no-download --no-install-recommends ffmpeg yt-dlp"})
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
	expectApt(t, code, out, asked, 0, []string{"update", "update", "update", "install -y --download-only zsh", "install -y --no-download zsh"})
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
	expectApt(t, code, out, asked, 0, []string{"update", "update", "install -y --download-only zsh", "install -y --download-only zsh", "install -y --no-download zsh"})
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
	testFile(t, filepath.Join(f.root, "has-zsh"), "", 0o600)
	code, out, _ := f.install("zsh", "ffmpeg")
	if code != 1 || !strings.Contains(out, "::error::not installed: ffmpeg\n") {
		t.Fatalf("exit %d: %s", code, out)
	}
}

func TestAptFailedAcquisitionNeverInstalls(t *testing.T) {
	f := newAptFixture(t)
	f.stub("apt-get", `echo "$*" >> "$APT_TEST_LOG"
case "$*" in *" --download-only "*) exit 100 ;; *" install "*) : > "$APT_TEST_ROOT/has-ffmpeg" ;; esac`)
	code, out, asked := f.install("ffmpeg")
	expectApt(t, code, out, asked, 1, []string{"update", "install -y --download-only ffmpeg", "install -y --download-only ffmpeg", "install -y --download-only ffmpeg"})
	if !strings.Contains(out, "ffmpeg") || !strings.Contains(out, "not installed") {
		t.Fatal(out)
	}
}

func TestAptBoundsAcquisitionAcrossRetries(t *testing.T) {
	f := newAptFixture(t)
	f.stub("apt-get", `echo "$*" >> "$APT_TEST_LOG"
case "$*" in *" update") sleep 1 ;; *" --download-only "*) exec sleep 30 ;; *" install "*) exit 99 ;; esac`)
	start := time.Now()
	code, out, asked := f.install("APT_TRY_SECONDS=3", "APT_ACQUIRE_SECONDS=2", "ffmpeg")
	if code != 1 || time.Since(start) > 15*time.Second || len(asked) > 2 || strings.Contains(out, "timed out after 3 s") || !strings.Contains(out, "not installed: ffmpeg") {
		t.Fatalf("acquisition budget: exit %d calls %v elapsed %s\n%s", code, asked, time.Since(start), out)
	}
}

func TestAptBoundsStalledOfflineConfiguration(t *testing.T) {
	f := newAptFixture(t)
	f.stub("apt-get", `echo "$*" >> "$APT_TEST_LOG"
case "$*" in *" --download-only "*) exit 0 ;; *" install "*) exec sleep 8 ;; esac`)
	start := time.Now()
	code, out, asked := f.install("APT_CONFIGURE_SECONDS=1", "ffmpeg")
	if code != 1 || time.Since(start) > 15*time.Second || !slices.Contains(asked, "install -y --no-download ffmpeg") || !strings.Contains(out, "timed out after 1 s") || !strings.Contains(out, "not installed: ffmpeg") {
		t.Fatalf("configuration budget: exit %d calls %v elapsed %s\n%s", code, asked, time.Since(start), out)
	}
}

// Run the actual composite action's post-restore isolation step. The save
// glob is the original cache path, while restored files await verification in
// a subdirectory. This also models a job with every media tool preinstalled.
func isolateRestoredArchives(t *testing.T, cache string) {
	t.Helper()
	action := packagingRead(t, filepath.Join(packagingRoot(t), ".github", "actions", "apt-media-cache", "action.yml"))
	before, step, found := strings.Cut(action, "    - name: Isolate restored archives\n")
	if !found || !strings.Contains(before, "uses: actions/cache@v4") {
		t.Fatal("cache action must isolate candidate archives after restore")
	}
	_, run, found := strings.Cut(step, "      run: |\n")
	if !found {
		t.Fatal("missing cache isolation script")
	}
	var lines []string
	for _, line := range strings.Split(run, "\n") {
		if !strings.HasPrefix(line, "        ") {
			break
		}
		lines = append(lines, strings.TrimPrefix(line, "        "))
	}
	if len(lines) == 0 {
		t.Fatal("empty cache isolation script")
	}
	bin := packagingTools(t, "bash", "mkdir", "mv")
	result := runPackaging(t, cache, bin, []string{"APT_ARCHIVE_CACHE=" + cache}, true, "-euo", "pipefail", "-c", strings.Join(lines, "\n"))
	if result.code != 0 {
		t.Fatalf("isolate restored archives: %s", result.out)
	}
}

func TestCacheRestorePublishesNothingWhenInstallSkipped(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("apt is Linux's")
	}
	cache := t.TempDir()
	for _, name := range []string{"current_1_amd64.deb", "stale_2_amd64.deb"} {
		testFile(t, filepath.Join(cache, name), name, 0600)
	}
	isolateRestoredArchives(t, cache)
	if entries, err := filepath.Glob(filepath.Join(cache, "*.deb")); err != nil || len(entries) != 0 {
		t.Fatalf("unverified archives would be saved: %v %v", entries, err)
	}
	for _, name := range []string{"current_1_amd64.deb", "stale_2_amd64.deb"} {
		if got := packagingRead(t, filepath.Join(cache, "restored", name)); got != name {
			t.Error("restored candidate not retained")
		}
	}
}

func TestAptVerifiesCachedArchiveAgainstAuthenticatedPlan(t *testing.T) {
	for _, tc := range []struct {
		name              string
		corrupt, noSHA256 bool
	}{{"valid", false, false}, {"equal-size corrupt", true, false}, {"no SHA256", false, true}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newAptFixture(t)
			cache, archives := filepath.Join(f.root, "cache"), filepath.Join(f.root, "archives")
			packagingMkdir(t, cache)
			packagingMkdir(t, archives)
			const filename = "ffmpeg_1_amd64.deb"
			const good = "good fixture bytes"
			bad := "evil fixture bytes"
			if !tc.corrupt {
				bad = good
			}
			testFile(t, filepath.Join(cache, filename), bad, 0600)
			testFile(t, filepath.Join(cache, "stale_1_amd64.deb"), "unrelated package", 0600)
			isolateRestoredArchives(t, cache)
			digest := sha256.Sum256([]byte(good))
			hash := fmt.Sprintf("SHA256:%x", digest)
			if tc.noSHA256 {
				hash = "MD5Sum:0123456789abcdef0123456789abcdef"
			}
			f.stub("apt-get", fmt.Sprintf(`echo "$*" >> "$APT_TEST_LOG"
for arg; do case "$arg" in Dir::Cache::archives=*) archive=${arg#*=} ;; esac; done
case "$*" in
 *" --print-uris "*) printf "'https://example.invalid/ffmpeg.deb' %%s %%s %%s\n" %q %d %q ;;
 *" --download-only "*)
   [ -n "$archive" ] || exit 99
   if [ -f "$archive/%s" ]; then
     [ "$(cat "$archive/%s")" = %q ] || exit 99
     echo hit > "$APT_TEST_ROOT/cache-result"
   else
     echo fetched > "$APT_TEST_ROOT/cache-result"
     printf %%s %q > "$archive/%s"
   fi ;;
 *" --no-download "*) [ "$(cat "$archive/%s")" = %q ] && : > "$APT_TEST_ROOT/has-ffmpeg" ;;
 *" install "*) exit 99 ;;
esac`, filename, len(good), hash, filename, filename, good, good, filename, filename, good))
			code, out, _ := f.install("APT_ARCHIVE_CACHE="+cache, "APT_ARCHIVES_ROOT="+archives, "ffmpeg")
			if code != 0 {
				t.Fatal(out)
			}
			want := "hit\n"
			if tc.corrupt || tc.noSHA256 {
				want = "fetched\n"
			}
			if got := packagingRead(t, filepath.Join(f.root, "cache-result")); got != want {
				t.Errorf("cache handling %q, want %q", got, want)
			}
			entriesInPlan := "1"
			if tc.noSHA256 {
				entriesInPlan = "0"
			}
			if !strings.Contains(out, "APT archive plan has "+entriesInPlan+" SHA256 entries") {
				t.Fatal("unexpected package plan diagnostics")
			}
			if tc.noSHA256 {
				if _, err := os.Lstat(filepath.Join(cache, filename)); !os.IsNotExist(err) {
					t.Error("unverified archive would be published")
				}
			} else if got := packagingRead(t, filepath.Join(cache, filename)); got != good {
				t.Error("cache retained an invalid package")
			}
			if _, err := os.Lstat(filepath.Join(cache, "stale_1_amd64.deb")); !os.IsNotExist(err) {
				t.Error("unrelated restored archive would be published")
			}
			entries, err := os.ReadDir(archives)
			if err != nil || len(entries) != 0 {
				t.Fatal("temporary apt archives were not removed", err)
			}
		})
	}
}

func TestAptKeepsCompletedAndPartialDownloadsForRetry(t *testing.T) {
	f := newAptFixture(t)
	cache, archives := filepath.Join(f.root, "cache"), filepath.Join(f.root, "archives")
	packagingMkdir(t, cache)
	packagingMkdir(t, archives)
	const data = "fixture archive"
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
	f.stub("apt-get", fmt.Sprintf(`echo "$*" >> "$APT_TEST_LOG"
for arg; do case "$arg" in Dir::Cache::archives=*) archive=${arg#*=} ;; esac; done
case "$*" in
 *" --print-uris "*) printf "'https://example.invalid/one.deb' one_1_amd64.deb %d SHA256:%s\n'https://example.invalid/two.deb' two_1_amd64.deb %d SHA256:%s\n" ;;
 *" --download-only "*)
   [ -n "$archive" ] || exit 99
   if [ ! -e "$APT_TEST_ROOT/attempt" ]; then
     : > "$APT_TEST_ROOT/attempt"
     mkdir -p "$archive/partial"
     printf %%s %q > "$archive/one_1_amd64.deb"
     printf partial > "$archive/partial/two_1_amd64.deb"
     exit 100
   fi
   [ "$(cat "$archive/one_1_amd64.deb")" = %q ] || exit 99
   [ "$(cat "$archive/partial/two_1_amd64.deb")" = partial ] || exit 99
   printf %%s %q > "$archive/two_1_amd64.deb" ;;
 *" --no-download "*) : > "$APT_TEST_ROOT/has-ffmpeg" ;;
 *" install "*) exit 99 ;;
esac`, len(data), digest, len(data), digest, data, data, data))
	code, out, _ := f.install("APT_ARCHIVE_CACHE="+cache, "APT_ARCHIVES_ROOT="+archives, "ffmpeg")
	if code != 0 {
		t.Fatal(out)
	}
	for _, name := range []string{"one_1_amd64.deb", "two_1_amd64.deb"} {
		if got := packagingRead(t, filepath.Join(cache, name)); got != data {
			t.Errorf("archive %s wasn't saved", name)
		}
	}
	entries, err := os.ReadDir(cache)
	if err != nil || len(entries) != 2 {
		t.Fatal("partial or scratch file escaped into the persistent cache")
	}
}

func TestAptFailedCachePublicationCleansTemporaryFiles(t *testing.T) {
	f := newAptFixture(t)
	cache, archives := filepath.Join(f.root, "cache"), filepath.Join(f.root, "archives")
	packagingMkdir(t, cache)
	packagingMkdir(t, archives)
	const data = "fixture archive"
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
	f.stub("apt-get", fmt.Sprintf(`echo "$*" >> "$APT_TEST_LOG"
for arg; do case "$arg" in Dir::Cache::archives=*) archive=${arg#*=} ;; esac; done
case "$*" in
 *" --print-uris "*) printf "'https://example.invalid/ffmpeg.deb' ffmpeg_1_amd64.deb %d SHA256:%s\n" ;;
 *" --download-only "*) printf %%s %q > "$archive/ffmpeg_1_amd64.deb" ;;
 *" install "*) exit 99 ;;
esac`, len(data), digest, data))
	if err := os.Remove(filepath.Join(f.bin, "cp")); err != nil {
		t.Fatal(err)
	}
	f.stub("cp", `for destination; do :; done
printf partial > "$destination"
exit 1`)
	code, out, _ := f.install("APT_ARCHIVE_CACHE="+cache, "APT_ARCHIVES_ROOT="+archives, "ffmpeg")
	if code == 0 {
		t.Fatalf("failed publication succeeded: %s", out)
	}
	for _, dir := range []string{cache, archives} {
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
			t.Errorf("failed publication left temporary archives: %v %v", entries, err)
		}
	}
}

func TestCIMediaArchiveCachePrecedesBoundedProvisioning(t *testing.T) {
	root := packagingRoot(t)
	for _, tc := range []struct{ workflow, job, step string }{
		{"ci.yml", "contract-go", "FFmpeg, ffprobe and yt-dlp"},
		{"ci.yml", "contract-one-loopback", "FFmpeg, ffprobe and yt-dlp"},
		{"ci.yml", "go", "ffmpeg and yt-dlp"},
		{"ci.yml", "e2e", "ffmpeg, yt-dlp and user namespaces"},
		{"ci.yml", "release-arm64", "Prepare sealed native contract tools"},
		{"emulators.yml", "tvs", "ffmpeg (to make test videos, and for cast)"},
	} {
		workflow := packagingRead(t, filepath.Join(root, ".github", "workflows", tc.workflow))
		job := nativeJob(t, workflow, tc.job)
		before, after, found := strings.Cut(job, "      - name: "+tc.step+"\n")
		if !found || !strings.Contains(before, "uses: ./.github/actions/apt-media-cache") {
			t.Errorf("%s must restore media archives before provisioning", tc.job)
			continue
		}
		step, _, _ := strings.Cut(after, "\n      - ")
		if !strings.Contains(step, "timeout-minutes: 12") || !strings.Contains(step, "APT_ARCHIVE_CACHE: ${{ steps.media-archives.outputs.path }}") || strings.Count(step, ".github/apt-install.sh") != 1 {
			t.Errorf("%s missing bounded cache-backed provisioning", tc.job)
		}
	}
	action := packagingRead(t, filepath.Join(root, ".github", "actions", "apt-media-cache", "action.yml"))
	for _, want := range []string{"uses: actions/cache@v4", "path: ${{ steps.inventory.outputs.path }}/*.deb", "key: ${{ steps.inventory.outputs.key }}", "restore-keys: |\n          ${{ steps.inventory.outputs.prefix }}\n          ${{ steps.inventory.outputs.compatible }}", ".github/apt-media-cache-key.sh"} {
		if !strings.Contains(action, want) {
			t.Errorf("media cache is missing %s", want)
		}
	}
}

func TestMediaAptCacheKeySeparatesSourcesArchitectureAndVersions(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("apt is Linux's")
	}
	root := t.TempDir()
	bin := packagingTools(t, "bash", "mkdir", "sha256sum", "sort", "cat", "grep")
	for _, name := range []string{"apt-cache", "dpkg", "dpkg-query", "date"} {
		fixture := map[string]string{"apt-cache": "candidate", "dpkg": "arch", "dpkg-query": "installed", "date": "day"}[name]
		testFile(t, filepath.Join(bin, name), "#!/bin/sh\ncat \"$APT_KEY_TEST_ROOT/"+fixture+"\"\n", 0700)
	}
	for name, value := range map[string]string{"os-release": "ID=ubuntu\nVERSION_ID=24.04\n", "sources.list": "deb http://archive.ubuntu.com/ubuntu noble main\n", "candidate": "ffmpeg 1\n", "installed": "libfixture 1\n", "arch": "amd64\n", "day": "2026-12-22\n"} {
		testFile(t, filepath.Join(root, name), value, 0600)
	}
	script := filepath.Join(packagingRoot(t), ".github", "apt-media-cache-key.sh")
	output := filepath.Join(root, "output")
	job := "contract-go"
	key := func() (compatible, prefix, full string) {
		testFile(t, output, "", 0600)
		result := runPackaging(t, root, bin, []string{"APT_KEY_TEST_ROOT=" + root, "APT_CONFIG_ROOT=" + root, "APT_OS_RELEASE=" + filepath.Join(root, "os-release"), "RUNNER_TEMP=" + root, "GITHUB_OUTPUT=" + output, "GITHUB_JOB=" + job}, true, script)
		if result.code != 0 {
			t.Fatalf("cache key: %s", result.out)
		}
		for _, line := range strings.Split(packagingRead(t, output), "\n") {
			k, v, _ := strings.Cut(line, "=")
			switch k {
			case "compatible":
				compatible = v
			case "prefix":
				prefix = v
			case "key":
				full = v
			}
		}
		if compatible == "" || prefix == "" || full == "" || !strings.HasPrefix(full, prefix) || !strings.HasPrefix(prefix, compatible) {
			t.Fatal("missing cache key or restore prefix")
		}
		return compatible, prefix, full
	}
	compatible, prefix, first := key()
	if c, p, same := key(); c != compatible || p != prefix || same != first {
		t.Fatal("the same job, date and package inventory must reuse its exact cache key")
	}
	testFile(t, filepath.Join(root, "day"), "2026-12-23\n", 0600)
	if c, p, nextDay := key(); c != compatible || p != prefix || nextDay == first {
		t.Error("a new UTC day must allow refreshing the cache with the same runner inventory")
	}
	testFile(t, filepath.Join(root, "day"), "2026-12-22\n", 0600)
	job = "tvs"
	if c, p, otherJob := key(); c != compatible || p != prefix || otherJob == first {
		t.Error("another provisioning job must be able to save its own archive inventory")
	}
	job = "contract-go"
	testFile(t, filepath.Join(root, "candidate"), "ffmpeg 2\n", 0600)
	c, p, second := key()
	if c != compatible || p != prefix || second == first {
		t.Fatal("version changes must change the exact key but retain the verified-restore prefix")
	}
	testFile(t, filepath.Join(root, "installed"), "libfixture 2\n", 0600)
	c, p, third := key()
	if c != compatible || p != prefix || third == second {
		t.Fatal("installed inventory changes must change the exact key")
	}
	testFile(t, filepath.Join(root, "apt-mirrors.txt"), "https://mirror.example.invalid/ubuntu\n", 0600)
	c, p, _ = key()
	if c != compatible || p == prefix {
		t.Fatal("mirror changes must preserve the compatible prefix and change the source-specific prefix")
	}
	testFile(t, filepath.Join(root, "sources.list"), "deb http://archive.ubuntu.com/ubuntu noble universe\n", 0600)
	c, next, _ := key()
	if c != compatible || next == p {
		t.Fatal("repository changes must preserve the compatible prefix and change the source-specific prefix")
	}
	testFile(t, filepath.Join(root, "arch"), "arm64\n", 0600)
	archPrefix, _, _ := key()
	if archPrefix == compatible {
		t.Fatal("architectures shared a compatible restore prefix")
	}
	testFile(t, filepath.Join(root, "os-release"), "ID=ubuntu\nVERSION_ID=26.04\n", 0600)
	osPrefix, _, _ := key()
	if osPrefix == archPrefix {
		t.Fatal("different operating system versions shared a compatible restore prefix")
	}
	testFile(t, filepath.Join(root, "os-release"), "ID=other\nVERSION_ID=26.04\n", 0600)
	otherPrefix, _, _ := key()
	if otherPrefix == osPrefix {
		t.Fatal("different distributions shared a compatible restore prefix")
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
