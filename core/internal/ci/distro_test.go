package ci

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDistroAptUpdateRetries(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	fake := `#!/bin/sh
printf '%s\n' "$*" >>"$CALLS"
[ "$(wc -l <"$CALLS")" -ge 3 ] || { echo 'Mirror sync in progress?' >&2; exit 100; }
`
	if err := os.WriteFile(filepath.Join(dir, "apt-get"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "-e", "-c", `source "$1"; update_apt`, "apt-test", "../../../scripts/distro-check")
	cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"), "CALLS="+calls, "APT_PAUSES=0 0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("apt update should recover after two mirror failures: %v\n%s", err, out)
	}
	p, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	tries := strings.Split(strings.TrimSpace(string(p)), "\n")
	if len(tries) != 3 {
		t.Fatalf("apt-get calls = %q, want three attempts", tries)
	}
	for _, try := range tries {
		if !strings.HasPrefix(try, "update ") {
			t.Errorf("apt-get call = %q, want update", try)
		}
	}
}
