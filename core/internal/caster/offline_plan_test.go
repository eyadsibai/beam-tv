package caster

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestOfflineProbeOutputIsBounded(t *testing.T) {
	var p probeOutput
	if n, err := p.Write(make([]byte, 1024*1024)); n != 1024*1024 || err != nil {
		t.Fatalf("exact limit: wrote %d, err %v", n, err)
	}
	if n, err := p.Write([]byte("x")); n != 0 || err == nil || p.buf.Len() != 1024*1024 {
		t.Fatalf("over limit: wrote %d, err %v, retained %d", n, err, p.buf.Len())
	}
}

// The path can change between the planner's stat and the probe open. Exercise
// that boundary independently of the initial stat, in a bounded process so
// a regression to a blocking FIFO open cannot hang the rest of the tests.
func TestOfflineProbeRejectsReplacedFIFO(t *testing.T) {
	const childMode = "RIMOKON_TEST_PROBE_FIFO"
	if path := os.Getenv(childMode); path != "" {
		st, err := os.Stat(path)
		if err != nil || st.Mode()&os.ModeNamedPipe == 0 {
			t.Fatal("probe test child did not receive a scratch FIFO")
		}
		// The child cannot find a real ffprobe if the descriptor-mode check
		// is accidentally removed.
		t.Setenv("PATH", filepath.Dir(path))
		if _, err := probeLocal(context.Background(), path); err == nil || err.Error() != "not a regular media file" {
			t.Fatalf("probe did not refuse an opened nonregular file: %v", err)
		}
		return
	}
	path := filepath.Join(t.TempDir(), "replaced.mp4")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestOfflineProbeRejectsReplacedFIFO$")
	cmd.Env = append(os.Environ(), childMode+"="+path)
	out, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		t.Fatal("probe blocked opening a FIFO")
	}
	if err != nil {
		t.Fatalf("probe test child: %v\n%s", err, out)
	}
}
