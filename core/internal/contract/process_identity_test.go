//go:build linux || darwin

package contract

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func psFixture(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ps")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPSStartTimeChecksRequestedProcess(t *testing.T) {
	const stamp = "Sat Dec 19 21:56:48 2026"
	// Stand in for the system/package ps. Its identity must be independent
	// of the caller's PATH, locale and timezone, and include the requested PID.
	path := psFixture(t, `if [ "$*" != '-o pid= -o lstart= -p 123' ] || [ "$LC_ALL" != C ] || [ "$TZ" != UTC ]; then
  printf 'wrong inspection arguments or locale\n' >&2
  exit 2
fi
printf '  123 Sat Dec 19 21:56:48 2026\n'
`)
	got, err := psStartTime(path, 123)
	if err != nil || got != "2026-12-19T21:56:48Z" {
		t.Fatalf("start time %q, error %v", got, err)
	}
	for _, tc := range []struct{ name, output string }{
		{"empty", ""}, {"wrong pid", "124 " + stamp}, {"no pid", stamp},
		{"bad date", "123 unavailable"}, {"split row", "123\\n" + stamp}, {"two rows", "123 " + stamp + "\\n123 " + stamp},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := psFixture(t, fmt.Sprintf("printf '%%b\\n' '%s'\n", tc.output))
			if got, err := psStartTime(path, 123); err == nil || got != "" {
				t.Fatalf("accepted unusable process identity %q, error %v", got, err)
			}
		})
	}
	path = psFixture(t, "printf 'inspection denied\\n' >&2; exit 1\n")
	if got, err := psStartTime(path, 123); got != "" || err == nil || !strings.Contains(err.Error(), "inspection denied") {
		t.Fatalf("inspection failure lost its diagnostic: %q, %v", got, err)
	}
}

func TestConfiguredPSUsesOnlyAnImmutableStoreExecutable(t *testing.T) {
	store, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	makePS := func(packageName string, mode os.FileMode) string {
		t.Helper()
		bin := filepath.Join(store, packageName, "bin")
		if err := os.MkdirAll(bin, 0o700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(bin, "ps")
		if err := os.WriteFile(path, []byte("fixture"), mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	provider := makePS("adv_cmds-ps", 0o555)
	wrapper := filepath.Join(store, "procps", "bin", "ps")
	if err := os.MkdirAll(filepath.Dir(wrapper), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(provider, wrapper); err != nil {
		t.Fatal(err)
	}
	// Nix's individual tools and the procps symlink farm are read-only.
	for _, path := range []string{provider, wrapper} {
		for _, dir := range []string{filepath.Dir(path), filepath.Dir(filepath.Dir(path))} {
			if err := os.Chmod(dir, 0o555); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Chmod(dir, 0o700) })
		}
	}
	got, err := configuredPS(wrapper, store)
	if err != nil || got != provider {
		t.Fatalf("package ps selection = %q, %v; want %q", got, err, provider)
	}
	got, err = configuredPS("", store)
	if err != nil || got != "/bin/ps" {
		t.Fatalf("normal system ps = %q, %v", got, err)
	}
	outside := psFixture(t, "exit 0\n")
	escape := filepath.Join(store, "escape", "bin", "ps")
	if err := os.MkdirAll(filepath.Dir(escape), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, escape); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"ps", outside, escape, makePS("writable", 0o755), makePS("writable-parent", 0o555), makePS("not-executable", 0o444), filepath.Join(store, "absent", "bin", "ps")} {
		if got, err := configuredPS(path, store); got != "" || err == nil {
			t.Errorf("accepted untrusted ps %q: %q, %v", path, got, err)
		}
	}
}

const inspectorEnvProbe = "watchdog-inspector-env"

func init() {
	contractTestPrograms[inspectorEnvProbe] = func(args []string) int {
		if len(args) != 1 {
			return 1
		}
		if err := os.WriteFile(filepath.Join(args[0], "inspector"), []byte(os.Getenv(psOverride)), 0o600); err != nil {
			return 1
		}
		fmt.Println("ready")
		_, err := io.Copy(io.Discard, os.Stdin)
		if err != nil {
			return 1
		}
		return 0
	}
}

func TestScratchWatchdogInheritsOnlySelectedInspector(t *testing.T) {
	// This is an environment witness, not an executable: the probe only
	// records the value in its private scratch directory before readiness.
	const expected = "/nix/store/selected-procps/bin/ps"
	t.Setenv(psOverride, expected)
	root := t.TempDir()
	watcher, err := StartScratchWatchdog(run.self, inspectorEnvProbe, root, []string{"PATH=/nonexistent", psOverride + "=/untrusted"})
	if err != nil {
		t.Fatal(err)
	}
	if err := watcher.Finish(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(root, "inspector"))
	if err != nil || string(got) != expected {
		t.Fatalf("scratch watchdog inspector %q, error %v; want %q", got, err, expected)
	}
}
