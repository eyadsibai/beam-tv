//go:build linux || darwin

package emulatorscript

import (
	"crypto/sha1"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The Python sentinel makes the old implementation fail without invoking an
// interpreter. All catalogue, Nix and screen inputs are local fixtures.
func parserFixture(t *testing.T) *shellFixture {
	t.Helper()
	f := fixture(t, "android-tv-emulator")
	parserEnvironment(f)
	f.env["RIMOKON_ATV_CACHE"] = f.dir + "/cache"
	return f
}

func parserEnvironment(f *shellFixture) {
	f.t.Helper()
	cache := os.Getenv("GOCACHE")
	if cache == "" {
		// TestMain's TMPDIR is private to this run. Share compilation artifacts
		// across these fixtures without inheriting a user's settings.
		cache = filepath.Join(os.TempDir(), "atv-parser-go-cache")
	}
	f.env["GOCACHE"] = cache
	if modules := os.Getenv("GOMODCACHE"); modules != "" {
		f.env["GOMODCACHE"] = modules
	}
	f.fake(f.bin+"/python3", `echo called > "$HOME/python-called"; exit 99`)
}

func parserCleanup(t *testing.T, f *shellFixture) {
	t.Helper()
	f.absent(f.dir + "/python-called")
	cache := f.env["RIMOKON_ATV_CACHE"]
	if !filepath.IsAbs(cache) {
		cache = filepath.Join(f.root, cache)
	}
	paths, err := filepath.Glob(cache + "/.atv-helper.*")
	if err != nil || len(paths) != 0 {
		t.Fatalf("left helper build directories %v: %v", paths, err)
	}
}

const fixtureSHA = "0123456789abcdef0123456789abcdef01234567"

func sdkArchive(url, sha, size, host, arch string) string {
	x := "<archive><complete><url>" + url + "</url><checksum>" + sha + "</checksum><size>" + size + "</size></complete>"
	if host != "" {
		x += "<host-os>" + host + "</host-os>"
	}
	if arch != "" {
		x += "<host-arch>" + arch + "</host-arch>"
	}
	return x + "</archive>"
}

func sdkPackage(path, version, channel string, archives ...string) string {
	x := fmt.Sprintf(`<remotePackage path="%s"><revision>%s</revision>`, path, version)
	if channel != "" {
		x += fmt.Sprintf(`<channelRef ref="%s"/>`, channel)
	}
	return x + "<archives>" + strings.Join(archives, "") + "</archives></remotePackage>"
}

func TestAndroidCatalogueSelectsNewestStableCompatibleArchive(t *testing.T) {
	f := parserFixture(t)
	host := map[string]string{"linux": "linux", "darwin": "macosx"}[runtime.GOOS]
	arch := map[string]string{"amd64": "x64", "arm64": "aarch64"}[runtime.GOARCH]
	v9 := "<major>1</major><minor>9</minor>"
	v10 := "<major>1</major><minor>10</minor>"
	v11 := "<major>1</major><minor>11</minor>"
	valid := func(url string) string { return sdkArchive(url, fixtureSHA, "123", host, arch) }
	xml := `<sdk:repository xmlns:sdk="urn:sdk" xmlns:r="urn:r">` +
		sdkPackage("emulator", v9, "channel-0", valid("older.zip")) +
		sdkPackage("emulator", v10, "",
			sdkArchive("wrong-os.zip", fixtureSHA, "1", "unknown", arch),
			sdkArchive("wrong-arch.zip", fixtureSHA, "1", host, "unknown"),
			valid("../escape.zip"), valid("https://example.invalid/escape.zip"),
			sdkArchive("bad-sha.zip", strings.ToUpper(fixtureSHA), "1", host, arch),
			sdkArchive("bad-size.zip", fixtureSHA, "1;2", host, arch),
			valid("chosen.zip"), valid("tie.zip")) +
		sdkPackage("emulator", v11, "channel-1", valid("preview.zip")) +
		sdkPackage("platform-tools", v11, "channel-0", valid("other.zip")) +
		sdkPackage("emulator", v10, "channel-0", valid("same-version-later.zip")) +
		"</sdk:repository>"
	f.write(f.dir+"/catalogue.xml", xml, 0o600)
	f.fake(f.bin+"/curl", `cat "$HOME/catalogue.xml"`)
	r := f.source(`catalogue_pick https://example.invalid/catalogue.xml emulator`)
	r.success(t)
	exact(t, r.out, "chosen.zip "+fixtureSHA+" 123\n")
	exact(t, r.err, "")
	parserCleanup(t, f)
}

func TestAndroidCatalogueNoMatchAndMalformedRefuse(t *testing.T) {
	f := parserFixture(t)
	f.fake(f.bin+"/curl", `cat "$HOME/catalogue.xml"`)
	f.write(f.dir+"/catalogue.xml", "<repository/>", 0o600)
	r := f.source(`catalogue_pick https://example.invalid/catalogue.xml emulator`)
	number(t, r.code, 1)
	exact(t, r.out, "")
	exact(t, r.err, "no emulator for this machine in the catalogue\n")
	parserCleanup(t, f)
	// A malformed document must never produce a download candidate, even
	// when a valid matching archive appears before the broken ending.
	f.write(f.dir+"/catalogue.xml", "<repository>"+sdkPackage("emulator", "<major>1</major>", "", sdkArchive("candidate.zip", fixtureSHA, "1", "", "")), 0o600)
	r = f.source(`catalogue_pick https://example.invalid/catalogue.xml emulator`)
	number(t, r.code, 1)
	exact(t, r.out, "")
	parserCleanup(t, f)
}

func TestAndroidNixToolsReadsPinnedFlakeWithoutPython(t *testing.T) {
	f := parserFixture(t)
	var lock struct {
		Nodes struct {
			Nixpkgs struct {
				Locked struct {
					Rev     string `json:"rev"`
					NarHash string `json:"narHash"`
				} `json:"locked"`
			} `json:"nixpkgs"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal([]byte(f.read(f.root+"/flake.lock")), &lock); err != nil {
		t.Fatal(err)
	}
	locked := lock.Nodes.Nixpkgs.Locked
	if locked.Rev == "" || locked.NarHash == "" {
		t.Fatal("fixture checkout has no pinned nixpkgs")
	}
	for _, file := range []string{"emulator/emulator", "platform-tools/adb"} {
		f.fake(f.dir+"/nix-result/libexec/android-sdk/"+file, "exit 91")
	}
	f.fake(f.bin+"/nix", `printf '%s\n' "$@" > "$HOME/nix-args"; echo "$HOME/nix-result"`)
	r := f.source(`mkdir -p "$SDK"; nix_tools`)
	r.success(t)
	exact(t, r.out, "")
	contains(t, r.err, "building the emulator and adb with Nix (nixpkgs "+locked.Rev+")")
	args := f.read(f.dir + "/nix-args")
	contains(t, args, "https://github.com/NixOS/nixpkgs/archive/"+locked.Rev+".tar.gz")
	contains(t, args, `sha256 = "`+locked.NarHash+`"`)
	for _, kind := range []string{"emulator", "platform-tools"} {
		got, err := os.Readlink(f.env["RIMOKON_ATV_CACHE"] + "/sdk/" + kind)
		if err != nil {
			t.Fatal(err)
		}
		exact(t, got, f.dir+"/nix-result/libexec/android-sdk/"+kind)
	}
	parserCleanup(t, f)
}

func TestAndroidPairDumpPreservesOneViewPriorityAndCharacterRuns(t *testing.T) {
	for _, tc := range []struct{ name, dump, want string }{
		{"one view and entities", `<node text="  &#65; B 1 2 C D  "/>`, "AB12CD\n"},
		{"later complete view before first run", `<node text="A"/><node text="B"/><node text="1"/><node text="2"/><node text="C"/><node text="D"/><node text="F A 0 1 B C"/>`, "FA01BC\n"},
		{"run ignores blanks, resets on text", `<node text="F"/><node text="label"/><node text="A"/><node text=" "/><node text="B"/><node text="1"/><node text="2"/><node text="C"/><node text="D"/>`, "AB12CD\n"},
		{"raw multiple windows", `not XML <node text="AB12CD"/> another window`, "AB12CD\n"},
		{"no lowercase or extra digit", `<node text="ab12cd"/><node text="ABC1234"/><node text="X"/>`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := parserFixture(t)
			f.write(f.dir+"/dump", tc.dump, 0o600)
			r := f.source(`code_in_dump < "$HOME/dump"`)
			if tc.want == "" {
				number(t, r.code, 1)
			} else {
				r.success(t)
			}
			exact(t, r.out, tc.want)
			exact(t, r.err, "")
			parserCleanup(t, f)
		})
	}
}

func TestAndroidHelperBuildFailureDoesNotDownloadOrLeavePartialBinary(t *testing.T) {
	f := parserFixture(t)
	f.env["RIMOKON_ATV_NO_NIX"] = "1"
	f.fake(f.bin+"/go", `while [ "$#" -gt 0 ]; do if [ "$1" = -o ]; then shift; echo partial > "$1"; exit 2; fi; shift; done; exit 2`)
	f.fake(f.bin+"/curl", `echo called > "$HOME/curl-called"; exit 99`)
	r := f.run("setup")
	number(t, r.code, 1)
	contains(t, r.err, "couldn't build the Android TV emulator helper")
	f.absent(f.dir + "/curl-called")
	parserCleanup(t, f)
}

func TestAndroidInvalidNixPinFallsBackToMockGooglePackages(t *testing.T) {
	for _, tc := range []struct{ name, lock string }{
		{"malformed JSON", "{"},
		{"newline in pin", `{"nodes":{"nixpkgs":{"locked":{"rev":"0123456789abcdef0123456789abcdef01234567\nsha256-x","narHash":"sha256-x"}}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := parserFixture(t)
			f.write(f.dir+"/invalid-root/flake.lock", tc.lock, 0o600)
			f.fake(f.bin+"/nix", `echo called > "$HOME/nix-called"; exit 99`)
			sha := fmt.Sprintf("%x", sha1.Sum([]byte("zip\n")))
			archive := sdkArchive("fixture.zip", sha, "4", "", "")
			f.write(f.dir+"/catalogue.xml", "<repository>"+sdkPackage("emulator", "<major>1</major>", "", archive)+sdkPackage("platform-tools", "<major>1</major>", "", archive)+"</repository>", 0o600)
			f.fake(f.bin+"/curl", `for a; do [ "$prev" = -o ] && { echo zip >"$a"; exit 0; }; prev=$a; done; cat "$HOME/catalogue.xml"`)
			f.fake(f.bin+"/unzip", `if [ -x "$RIMOKON_ATV_CACHE/sdk/emulator/emulator" ]; then
			 mkdir -p "$5/platform-tools"; printf '#!/bin/sh\nexit 91\n' > "$5/platform-tools/adb"; chmod +x "$5/platform-tools/adb"
			else
			 mkdir -p "$5/emulator"; printf '#!/bin/sh\nexit 91\n' > "$5/emulator/emulator"; chmod +x "$5/emulator/emulator"
			fi`)
			// Build the dev helper from this checkout, then use a private invalid
			// flake file. ensure_tools must take its existing Google fallback.
			r := f.source(`ensure_helper; ROOT="$HOME/invalid-root"; ensure_tools`)
			r.success(t)
			contains(t, r.err, "odd nixpkgs entry in flake.lock")
			f.absent(f.dir + "/nix-called")
			parserCleanup(t, f)
		})
	}
}

func TestAndroidHelperReusesBuildWithinRunAndCleansRelativeCache(t *testing.T) {
	f := parserFixture(t)
	goPath, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	f.env["REAL_GO"] = goPath
	f.fake(f.bin+"/go", `printf '%s|%s|%s\n' "$GOPROXY" "$GOTOOLCHAIN" "$GOWORK" >> "$HOME/go-calls"; exec "$REAL_GO" "$@"`)
	relative, err := filepath.Rel(f.root, f.env["RIMOKON_ATV_CACHE"])
	if err != nil {
		t.Fatal(err)
	}
	f.env["RIMOKON_ATV_CACHE"] = relative
	f.write(f.dir+"/dump", `<node text="AB12CD"/>`, 0o600)
	r := f.source(`ensure_helper; code_in_dump < "$HOME/dump"; code_in_dump < "$HOME/dump"`)
	r.success(t)
	exact(t, r.out, "AB12CD\nAB12CD\n")
	exact(t, f.read(f.dir+"/go-calls"), "off|local|off\n")
	parserCleanup(t, f)
}

func TestAndroidHelpConfigAndZeroWaitDoNotBuildHelper(t *testing.T) {
	f := parserFixture(t)
	f.fake(f.bin+"/go", `echo called > "$HOME/go-called"; exit 99`)
	f.run("--help").success(t)
	f.run("config").success(t)
	r := f.run("pair-code", "0")
	number(t, r.code, 1)
	contains(t, r.err, "no pairing code on the screen")
	f.absent(f.dir + "/go-called")
}

func TestAndroidHelperWithoutBashPID(t *testing.T) {
	f := parserFixture(t)
	f.write(f.dir+"/dump", `<node text="AB12CD"/>`, 0o600)
	// macOS's system Bash 3.2 has no BASHPID. Exercise the missing special
	// variable and reuse of the parent's helper through command substitution.
	r := f.source(`unset BASHPID; ensure_helper
code="$(code_in_dump < "$HOME/dump")"
[[ -x $ATV_HELPER ]]
printf '%s\n' "$code"
code="$(code_in_dump < "$HOME/dump")"
[[ -x $ATV_HELPER ]]
printf '%s\n' "$code"`)
	r.success(t)
	exact(t, r.out, "AB12CD\nAB12CD\n")
	parserCleanup(t, f)
}

func TestAndroidHelperIgnoresPersistentCrossTarget(t *testing.T) {
	f := parserFixture(t)
	goPath, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	// Go falls back to persisted GOOS/GOARCH when env overrides are empty.
	// Probe the real toolchain's effective target before allowing a build.
	f.env["REAL_GO"] = goPath
	f.env["HOST_GOOS"] = runtime.GOOS
	f.env["HOST_GOARCH"] = runtime.GOARCH
	f.env["GOENV"] = f.dir + "/go-env"
	f.write(f.env["GOENV"], "GOOS=windows\nGOARCH=amd64\n", 0o600)
	f.fake(f.bin+"/go", `target=$("$REAL_GO" env GOOS GOARCH)
if [[ "$target" != "$HOST_GOOS"$'\n'"$HOST_GOARCH" ]]; then
  printf 'unexpected Go target: %s\n' "$target" >&2; exit 71
fi
exec "$REAL_GO" "$@"`)
	f.write(f.dir+"/dump", `<node text="AB12CD"/>`, 0o600)
	r := f.source(`code_in_dump < "$HOME/dump"`)
	r.success(t)
	exact(t, r.out, "AB12CD\n")
	parserCleanup(t, f)
}
