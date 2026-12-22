package ci

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The native Swift executable supplies the real watchdog witness on macOS.
// Here a fixture compiler proves that the wrapper requires it, checks the
// failure and its active-case diagnostic, and still propagates suite failures.
func TestMacShellWrapperRequiresWatchdogWitness(t *testing.T) {
	script := filepath.Join(packagingRoot(t), "macos", "test-shell.sh")
	for _, tc := range []struct {
		name, witnessCode, started, diagnostic, suiteCode string
		wantCode                                          int
		wantSuite                                         bool
	}{
		{"passing suite", "124", "yes", "yes", "0", 0, true},
		{"failing suite", "124", "yes", "yes", "7", 7, true},
		{"watchdog did not fail", "0", "yes", "yes", "0", 1, false},
		{"wrong watchdog status", "1", "yes", "yes", "0", 1, false},
		{"missing active case", "124", "yes", "no", "0", 1, false},
		{"missing flushed start", "124", "no", "yes", "0", 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			bin := packagingTools(t, "bash", "cat", "chmod", "dirname", "grep", "mktemp", "rm")
			testFile(t, filepath.Join(bin, "swiftc"), `#!/bin/sh
[ "$1" = -o ] || exit 99
cat > "$2" <<'CHILD'
#!/bin/sh
if [ "${1-}" = --watchdog-witness ]; then
  if [ "$STARTED" = yes ]; then echo 'START diagnostic stall witness'; fi
  if [ "$DIAGNOSTIC" = yes ]; then
    echo 'FAIL ShellTests watchdog timed out while running: diagnostic stall witness' >&2
  fi
  exit "$WITNESS_CODE"
fi
echo 'normal suite started'
exit "$SUITE_CODE"
CHILD
chmod +x "$2"
`, 0700)
			result := runPackaging(t, root, bin, []string{"TMPDIR=" + root, "WITNESS_CODE=" + tc.witnessCode, "STARTED=" + tc.started, "DIAGNOSTIC=" + tc.diagnostic, "SUITE_CODE=" + tc.suiteCode}, true, script)
			if result.code != tc.wantCode || strings.Contains(result.out, "normal suite started") != tc.wantSuite || strings.Contains(result.out, "START diagnostic stall witness") != (tc.started == "yes") {
				t.Errorf("exit %d, output %q; want exit %d, suite started=%t and witness", result.code, result.out, tc.wantCode, tc.wantSuite)
			}
			entries, err := os.ReadDir(root)
			if err != nil || len(entries) != 0 {
				t.Errorf("wrapper left its temporary executable: %v, %v", entries, err)
			}
		})
	}
}
