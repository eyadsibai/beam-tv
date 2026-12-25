//go:build linux || darwin

package simtest

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const checkFixture = "RIMOKON_SIMTEST_CHECK_FIXTURE"

type checkProbe struct{}

func (checkProbe) Host() string { return "127.0.0.1" }
func (checkProbe) Close() error { return nil }

// The child lets the test examine Check's fatal errors without changing its
// callers or collecting them in a different path from the real parity suites.
func TestCheckRetiredSimulator(t *testing.T) {
	if os.Getenv(checkFixture) == "1" {
		tv := TV{
			Start: func() (Sim, error) {
				fmt.Println("Go simulator started")
				return checkProbe{}, nil
			},
			Names: func(string) [][2]string { return nil },
		}
		tv.Check(t, "scenario", nil)
		return
	}

	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, golden, failure          string
		missing, update, withoutPython bool
	}{
		{name: "go only"},
		{name: "missing golden", missing: true, failure: "testdata/scenario.txt"},
		{name: "changed transcript", golden: "previous transcript\n", failure: "the Go simulator isn't as"},
		{name: "update with launcher", update: true, golden: "keep me\n", failure: "-update cannot regenerate a retired simulator's transcript"},
		{name: "update without launcher", update: true, withoutPython: true, golden: "keep me\n", failure: "-update cannot regenerate a retired simulator's transcript"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "testdata"), 0o700); err != nil {
				t.Fatal(err)
			}
			golden := filepath.Join(dir, "testdata", "scenario.txt")
			if !tc.missing {
				if err := os.WriteFile(golden, []byte(tc.golden), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			args := []string{"-test.run=^TestCheckRetiredSimulator$"}
			if tc.update {
				args = append(args, "-update")
			}
			cmd := exec.Command(executable, args...)
			cmd.Dir = dir
			launcher := filepath.Join(dir, "missing-launcher")
			if tc.withoutPython {
				launcher = ""
			}
			cmd.Env = append(os.Environ(), checkFixture+"=1", "RIMOKON_PYTHON_SIM="+launcher)
			out, err := cmd.CombinedOutput()
			if tc.failure == "" {
				if err != nil || !strings.Contains(string(out), "Go simulator started") {
					t.Fatalf("Go-only check: %v\n%s", err, out)
				}
			} else if err == nil || !strings.Contains(string(out), tc.failure) {
				t.Fatalf("check should fail with %q: %v\n%s", tc.failure, err, out)
			}
			if tc.update && strings.Contains(string(out), "Go simulator started") {
				t.Fatalf("refused update started a simulator:\n%s", out)
			}
			if !tc.missing {
				got, err := os.ReadFile(golden)
				if err != nil || string(got) != tc.golden {
					t.Fatalf("golden changed: %q (%v)", got, err)
				}
			}
		})
	}
}
