//go:build linux || darwin

package cast_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The captured transcript is an independent oracle. Even the old opt-in
// environment cannot authorize regenerating it using a live interpreter.
func TestCastTranscriptCannotBeUpdated(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "python3"), []byte("#!"+bash+"\necho interpreter-was-run >&2\nexit 99\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, self, "-test.run=^TestParity_Cast$", "-test.count=1", "-test.timeout=30s", "-update")
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = append(os.Environ(), "BEAM_NO_DISCOVERY=1", "RIMOKON_PYTHON_CAST_SIM="+filepath.Join(dir, "old.py"),
		"PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "-update cannot regenerate a retired simulator's transcript") ||
		strings.Contains(string(out), "interpreter-was-run") {
		t.Fatalf("updating the frozen Cast transcript: %v\n%s", err, out)
	}
}
