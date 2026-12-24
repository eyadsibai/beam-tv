//go:build darwin

package contract

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDarwinNixWitnessRejectsUnverifiedFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "witness")
	if err := os.WriteFile(path, []byte("readable"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := verifyNixWitnessFile(path); err == nil || !strings.Contains(err.Error(), "witness is readable") {
		t.Fatalf("a readable witness must not permit contracts: %v", err)
	}
	symlink := filepath.Join(filepath.Dir(path), "link")
	if err := os.Symlink(path, symlink); err != nil {
		t.Fatal(err)
	}
	if err := verifyNixWitnessFile(symlink); err == nil || !strings.Contains(err.Error(), "regular, world-readable") {
		t.Fatalf("a symlink must not prove sandboxing: %v", err)
	}
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if err := verifyNixWitnessFile(path); err == nil || !strings.Contains(err.Error(), "regular, world-readable") {
		t.Fatalf("filesystem permission denial must not prove sandboxing: %v", err)
	}
}

func TestDarwinNixWitnessRequiresStorePaths(t *testing.T) {
	hash := strings.Repeat("0", 32)
	witness := "/nix/store/" + hash + nixDarwinWitnessName
	beam := "/nix/store/" + hash + "-beam/bin/beam"
	for _, c := range []struct{ witness, beam, message string }{
		{"/tmp/witness", beam, "invalid Nix sandbox witness path"},
		{witness, "/tmp/beam", "actual Nix-built RIMOKON_BIN"},
		{witness, beam, "stat the Nix sandbox witness"},
	} {
		if err := verifyDarwinNixSandbox(c.witness, c.beam); err == nil || !strings.Contains(err.Error(), c.message) {
			t.Errorf("unverified Nix sandbox: got %v, want %q", err, c.message)
		}
	}
}
