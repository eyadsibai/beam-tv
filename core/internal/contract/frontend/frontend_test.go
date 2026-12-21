//go:build linux || darwin

// Package frontend checks the shipped JavaScript and extension assets without
// opening a browser or contacting a service.
package frontend

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

const noFetch = `globalThis.fetch = () => { throw new Error("network disabled in frontend tests"); };`

func TestMain(m *testing.M) { contract.Main(m, nil) }

func read(t *testing.T, parts ...string) string {
	t.Helper()
	p := contract.Repo(parts...)
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// node runs the actual frontend scripts with no desktop/config environment.
// The scripts in these tests only parse links or use mocked browser globals.
func node(t *testing.T, input string, args ...string) []byte {
	t.Helper()
	exe, err := exec.LookPath("node")
	contract.Need(t, err == nil, "needs node")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	home := t.TempDir()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "TMPDIR=" + home, "PATH=" + filepath.Dir(exe), "BEAM_NO_DISCOVERY=1"}
	cmd.Stdin = bytes.NewBufferString(input)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, stderr.String())
	}
	return out
}

func decode(t *testing.T, data []byte, out any) {
	t.Helper()
	if err := json.Unmarshal(data, out); err != nil {
		t.Fatalf("JSON %q: %v", data, err)
	}
}

func quote(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
