//go:build linux || darwin

package emulatorscript

import (
	"crypto/sha1"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const catalogue = `<sdk:sdk-repository xmlns:sdk="http://schemas.android.com/sdk/android/repo/repository2/03">
<remotePackage path="emulator"><revision><major>1</major></revision><archives><archive><complete>
<size>4</size><checksum>{sha}</checksum><url>emulator.zip</url></complete></archive></archives></remotePackage>
<remotePackage path="platform-tools"><revision><major>1</major></revision><archives><archive><complete>
<size>4</size><checksum>{sha}</checksum><url>platform-tools.zip</url></complete></archive></archives></remotePackage>
</sdk:sdk-repository>`
const fakeADB = `
[ "$1" = -s ] && echo "$2 ${*:3}" >>"$0.calls" && shift 2
case "$*" in
  get-state)  # no device on the first ask, so start looks at the emulator's pid at least once
    [ -n "$NO_DEVICE" ] && exit 1
    [ -f "$0.asked" ] && echo device && exit 0
    touch "$0.asked"; exit 1 ;;
  "shell getprop sys.boot_completed") echo 1 ;;
  "shell dumpsys package "*) echo "    versionName=1.0" ;;
  "shell pm path android") echo "package:/system/framework/framework-res.apk" ;;
  "shell pm path com.google.android.tv.remote.service")  # REMOTE_LATE: still being scanned at first
    [ -n "$REMOTE_LATE" ] && [ ! -f "$0.scanned" ] && touch "$0.scanned" && exit 0
    echo "package:/product/priv-app/AtvRemoteService/AtvRemoteService.apk" ;;
  "shell pm path com.android.vending")  # VENDING_STALE: its self-update never comes
    if [ -n "$VENDING_STALE" ]; then echo "package:/product/priv-app/Phonesky/Phonesky.apk"
    else echo "package:/data/app/~~x==/com.android.vending-y==/base.apk"; fi ;;
  *"resolve-activity --brief -a android.intent.action.MAIN -c android.intent.category.HOME")
    printf 'priority=2 preferredOrder=0\ncom.google.android.apps.tv.launcherx/.home.HomeActivity\n' ;;
  "shell dumpsys activity activities")  # SETTINGS_IN_FRONT: an app left open, not the home screen
    [ -n "$SETTINGS_IN_FRONT" ] && echo "  ResumedActivity: ActivityRecord{1 u0 com.android.tv.settings/.MainSettings t9}" && exit 0
    echo "  ResumedActivity: ActivityRecord{1 u0 com.google.android.apps.tv.launcherx/.home.HomeActivity t11}" ;;
  *"resolve-activity --brief -a android.intent.action.VIEW -d 'market://details"*)
    echo "com.android.vending/com.google.android.finsky.Deep" ;;
  "shell cat /proc/net/tcp /proc/net/tcp6") printf '  0: 00000000:1942 00000000:0000 0A\n  1: 00000000:1943 00000000:0000 0A\n' ;;
  "emu redir add"*) echo OK ;;
  "exec-out cat "*) echo '<node text="AB12CD" />' ;;
esac
exit 0
`

func checksumFixture(t *testing.T) *shellFixture {
	t.Helper()
	f := fixture(t, "android-tv-emulator")
	for _, tool := range []string{"uname", "dirname", "cut"} {
		linkTool(t, f.bin, tool)
	}
	f.env["PATH"] = f.bin
	f.write(filepath.Join(f.dir, "f"), "beam\n", 0o600)
	return f
}

func TestAndroidSHA1Sum(t *testing.T) {
	f := checksumFixture(t)
	linkTool(t, f.bin, "sha1sum")
	r := f.run("_sha1", f.dir+"/f")
	r.success(t)
	exact(t, strings.TrimSpace(r.out), fmt.Sprintf("%x", sha1.Sum([]byte("beam\n"))))
}
func TestAndroidSHA1Shasum(t *testing.T) {
	f := checksumFixture(t)
	f.fake(f.bin+"/shasum", `[ "$1 $2" = "-a 1" ] && echo "abc123  $3"`)
	r := f.run("_sha1", f.dir+"/f")
	r.success(t)
	exact(t, strings.TrimSpace(r.out), "abc123")
}
func TestAndroidSHA1Neither(t *testing.T) {
	f := checksumFixture(t)
	r := f.run("_sha1", f.dir+"/f")
	r.failure(t)
	contains(t, r.err, "no sha1sum or shasum")
}

func TestAndroidHelp(t *testing.T) {
	f := fixture(t, "android-tv-emulator")
	r := f.run("--help")
	r.success(t)
	contains(t, r.out, "android-tv-emulator pair-code")
	n := 0
	for line := range strings.Lines(f.read(f.script)) {
		if strings.HasPrefix(line, "#   RIMOKON_ATV_") {
			name, _, _ := strings.Cut(line, "=")
			contains(t, r.out, strings.Trim(name, "# "))
			n++
		}
	}
	if n <= 5 {
		t.Fatalf("only %d settings found", n)
	}
	excludes(t, r.out, "set -euo")
}

func TestAndroidPortsOutOfRange(t *testing.T) {
	f := fixture(t, "android-tv-emulator")
	for _, bad := range []string{"0", "65536", "99999999999999999999", "x"} {
		f.env["RIMOKON_ATV_API_PORT"] = bad
		r := f.run("config")
		r.failure(t)
		exact(t, r.out, "")
	}
	f.env["RIMOKON_ATV_API_PORT"] = "09000"
	f.env["RIMOKON_ATV_PAIR_PORT"] = "6467"
	r := f.run("config")
	r.success(t)
	exact(t, strings.TrimSpace(r.out), `[tv.emulator]
kind = "androidtv"
host = "127.0.0.1"
api_port = 9000`)
}

func TestAndroidPortsMustDiffer(t *testing.T) {
	f := fixture(t, "android-tv-emulator")
	f.env["RIMOKON_ATV_API_PORT"] = "9000"
	f.env["RIMOKON_ATV_PAIR_PORT"] = "09000"
	r := f.run("config")
	r.failure(t)
	contains(t, r.err, "must differ")
	f.env["RIMOKON_ATV_PAIR_PORT"] = "9001"
	r = f.run("config")
	r.success(t)
	contains(t, r.out, "api_port = 9000\npair_port = 9001")
}

func TestAndroidUnzipFailureLeavesNoToolBehind(t *testing.T) {
	f := fixture(t, "android-tv-emulator")
	parserEnvironment(f)
	cache := pathIn(f.dir, "cache")
	f.env["RIMOKON_ATV_CACHE"] = cache
	f.env["RIMOKON_ATV_NO_NIX"] = "1"
	f.write(f.dir+"/catalogue.xml", strings.ReplaceAll(catalogue, "{sha}", fmt.Sprintf("%x", sha1.Sum([]byte("zip\n")))), 0o600)
	f.fake(f.bin+"/curl", `for a; do [ "$prev" = -o ] && { echo zip >"$a"; exit 0; }; prev=$a; done; cat "$HOME/catalogue.xml"`)
	f.fake(f.bin+"/unzip", `case "$3" in *platform-tools*) mkdir -p "$5/platform-tools"; echo trunc >"$5/platform-tools/adb";
 chmod +x "$5/platform-tools/adb"; exit 50 ;;
 *) mkdir -p "$5/emulator"; printf '#!/bin/sh\n' >"$5/emulator/emulator"; chmod +x "$5/emulator/emulator" ;; esac`)
	r := f.run("setup")
	r.failure(t)
	if _, err := os.Stat(cache + "/sdk/emulator/emulator"); err != nil {
		t.Fatalf("emulator missing: %v, %s", err, r.err)
	}
	f.absent(cache + "/sdk/platform-tools/adb")
	parserCleanup(t, f)
}

type androidFixture struct {
	*shellFixture
	cache string
}

func android(t *testing.T, emulator, sleep string, env map[string]string) *androidFixture {
	t.Helper()
	if _, err := exec.LookPath("ps"); err != nil {
		t.Skip("needs ps")
	}
	f := fixture(t, "android-tv-emulator")
	cache := pathIn(f.dir, "cache")
	for k, v := range map[string]string{"RIMOKON_ATV_CACHE": cache, "RIMOKON_ATV_MEMORY": "1", "RIMOKON_ATV_ABI": "x86", "RIMOKON_ATV_API_LEVEL": "36", "RIMOKON_ATV_TAG": "google-tv"} {
		f.env[k] = v
	}
	for k, v := range env {
		f.env[k] = v
	}
	standIn := cache + "/sdk/emulator/emulator-stand-in"
	if err := os.MkdirAll(filepath.Dir(standIn), 0o700); err != nil {
		t.Fatal(err)
	}
	if sleep == "" {
		sleep, _ = exec.LookPath("sleep")
	}
	// A multicall sleep may reject its different executable name. The native
	// test binary can play the same part without bringing a Python interpreter.
	linked := false
	if sleep != "" {
		if err := os.Symlink(sleep, standIn); err != nil {
			t.Fatal(err)
		}
		if err := exec.Command(standIn, "0").Run(); err == nil {
			linked = true
		} else if err := os.Remove(standIn); err != nil {
			t.Fatal(err)
		}
	}
	if !linked {
		self, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(self)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(standIn, b, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	f.fake(cache+"/sdk/emulator/emulator", strings.ReplaceAll(emulator, "STAND_IN", `"${0%/*}/emulator-stand-in" 600`))
	f.fake(cache+"/sdk/platform-tools/adb", fakeADB)
	f.write(cache+"/sdk/system-images/android-36/google-tv/x86/system.img", "", 0o600)
	f.fake(f.bin+"/uname", `[ "$1" = -m ] && echo x86_64 || echo Darwin`)
	return &androidFixture{f, cache}
}

func (a *androidFixture) start(args ...string) shellResult {
	a.t.Helper()
	if len(args) == 0 {
		args = []string{"start", "--headless"}
	}
	r := a.run(args...)
	a.stopRecorded(a.cache + "/emulator.pid")
	return r
}

func (a *androidFixture) calls() []string {
	a.t.Helper()
	b, err := os.ReadFile(a.cache + "/sdk/platform-tools/adb.calls")
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		a.t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func TestAndroidStartingProcessCountsWhateverPSCallsIt(t *testing.T) {
	a := android(t, "exec sleep 60", "", nil)
	a.fake(a.bin+"/go", `echo called > "$HOME/go-called"; exit 99`)
	r := a.start()
	r.success(t)
	contains(t, r.err, "ready")
	a.absent(a.dir + "/go-called")
}

func TestAndroidBootTimeoutLeadingZero(t *testing.T) {
	android(t, "exec sleep 60", "", map[string]string{"RIMOKON_ATV_BOOT_TIMEOUT": "0900"}).start().success(t)
}

func TestAndroidWaitsForRemoteServicePackage(t *testing.T) {
	a := android(t, "exec sleep 60", "", map[string]string{"REMOTE_LATE": "1"})
	a.start().success(t)
	n := 0
	for _, call := range a.calls() {
		if strings.HasSuffix(call, "pm path com.google.android.tv.remote.service") {
			n++
		}
	}
	if n < 2 {
		t.Fatalf("remote service queried %d times: %v", n, a.calls())
	}
}

func TestAndroidWaitsForHomeScreenAndPlayStore(t *testing.T) {
	a := android(t, "exec sleep 60", "", nil)
	r := a.start()
	r.success(t)
	calls := strings.Join(a.calls(), " | ")
	contains(t, calls, "dumpsys activity activities")
	contains(t, calls, "pm path com.android.vending")
	excludes(t, r.err, "didn't update itself")
}

func TestAndroidPlayStoreNeverUpdates(t *testing.T) {
	r := android(t, "exec sleep 60", "", map[string]string{"VENDING_STALE": "1", "RIMOKON_ATV_SETTLE_TIMEOUT": "0"}).start()
	r.success(t)
	contains(t, r.err, "the Play Store didn't update itself within 0s")
	contains(t, r.err, "ready")
}

func TestAndroidStartingAgainDoesNotWaitForHomeScreen(t *testing.T) {
	a := android(t, "exec STAND_IN", "", nil)
	a.start().success(t)
	before := len(a.calls())
	a.env["SETTINGS_IN_FRONT"] = "1"
	a.env["VENDING_STALE"] = "1"
	r := a.run("start", "--headless")
	r.success(t)
	contains(t, r.err, "ready")
	again := strings.Join(a.calls()[before:], " | ")
	excludes(t, again, "dumpsys activity activities")
	excludes(t, again, "pm path com.android.vending")
	contains(t, again, "pm path com.google.android.tv.remote.service")
}

func TestAndroidPairCodeSecondsLeadingZero(t *testing.T) {
	a := android(t, "exec sleep 60", "", nil)
	parserEnvironment(a.shellFixture)
	r := a.start("pair-code", "08")
	r.success(t)
	exact(t, strings.TrimSpace(r.out), "AB12CD")
	parserCleanup(t, a.shellFixture)
}

func TestAndroidLaterCommandsUseRecordedSerial(t *testing.T) {
	a := android(t, "exec STAND_IN", "", map[string]string{"RIMOKON_ATV_CONSOLE_PORT": "5586"})
	a.start().success(t)
	calls := a.calls()
	if len(calls) == 0 {
		t.Fatal("no adb calls")
	}
	for _, call := range calls {
		if !strings.HasPrefix(call, "emulator-5586 ") {
			t.Fatalf("unexpected serial in %q", call)
		}
	}
	a.env["RIMOKON_ATV_CONSOLE_PORT"] = "5554"
	a.run("adb", "get-state").success(t)
	calls = a.calls()
	exact(t, calls[len(calls)-1], "emulator-5586 get-state")
}

func TestAndroidMultiCallSleepFallback(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("multicall sleep is Linux's")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("needs bash")
	}
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("needs sleep")
	}
	path := filepath.Join(t.TempDir(), "sleep")
	if err := os.WriteFile(path, []byte("#!"+bash+"\n"+`case "${0##*/}" in sleep) exec "`+sleep+`" "$@" ;; *) echo "coreutils: unknown program" >&2; exit 1 ;; esac`+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	a := android(t, "exec STAND_IN", path, map[string]string{"RIMOKON_ATV_CONSOLE_PORT": "5586"})
	a.start().success(t)
	a.run("adb", "get-state").success(t)
	calls := a.calls()
	exact(t, calls[len(calls)-1], "emulator-5586 get-state")
}

func TestAndroidEmulatorExitIsNoticed(t *testing.T) {
	r := android(t, "exit 1", "", map[string]string{"NO_DEVICE": "1"}).start()
	r.failure(t)
	contains(t, r.err, "the emulator exited while waiting for device")
}
