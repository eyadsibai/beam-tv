package dlna

import (
	"context"
	"encoding/json"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// mimeOracle records Python 3.14's guess_type answers for the default table and
// for two known overlay files. The actual host's mime.types files can vary with
// its distribution; the frozen capture covers only the recorded databases.
type mimeOracle struct {
	Python      string   `json:"python"`
	KnownFiles  []string `json:"known_files"`
	LegacyCount int      `json:"legacy_count"`
	Files       []struct {
		Name string `json:"name"`
		Text string `json:"text"`
	} `json:"files"`
	Cases []struct {
		Path    string `json:"path"`
		Default string `json:"default"`
		Overlay string `json:"overlay"`
	} `json:"cases"`
}

func readMIMEOracle(t *testing.T) mimeOracle {
	t.Helper()
	data, err := os.ReadFile("testdata/mime-python314.json")
	if err != nil {
		t.Fatal(err)
	}
	var oracle mimeOracle
	if err := json.Unmarshal(data, &oracle); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(oracle.Python, "3.14.") || oracle.LegacyCount != 23 || len(oracle.Cases) < oracle.LegacyCount ||
		len(oracle.Files) != 2 || oracle.Files[0].Name != "early.types" || oracle.Files[1].Name != "late.types" {
		t.Fatal("incomplete CPython 3.14 MIME oracle")
	}
	return oracle
}

const mimeTestScenario = "RIMOKON_DLNA_MIME_TEST_SCENARIO"
const mimeFixtureRun = "^TestMIMEOracleFixtureProcess$"

// Each child starts with an unused typesOnce and its own knownFiles list. This
// exercises the real loadTypes and guessType functions without resetting shared
// package state in the process running the other DLNA tests.
func TestGuessTypeMatchesPython(t *testing.T) {
	oracle := readMIMEOracle(t)
	if !slices.Equal(knownFiles, oracle.KnownFiles) {
		t.Fatalf("MIME file list differs from CPython %s: %v, want %v", oracle.Python, knownFiles, oracle.KnownFiles)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"default", "overrides"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, self, "-test.run="+mimeFixtureRun, "-test.count=1")
			// An empty PATH enforces that the replay cannot depend on python3.
			cmd.Env = append(os.Environ(), mimeTestScenario+"="+name, "PATH="+t.TempDir())
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("isolated MIME oracle: %v\n%s", err, out)
			}
		})
	}
}

// TestMIMEOracleFixtureProcess only changes the package's MIME file list in a
// process running this helper alone. The environment flag by itself cannot
// affect any other DLNA test.
func TestMIMEOracleFixtureProcess(t *testing.T) {
	scenario := os.Getenv(mimeTestScenario)
	if flag.Lookup("test.run").Value.String() != mimeFixtureRun {
		if scenario != "" {
			t.Fatal("the MIME fixture needs its own test process")
		}
		return
	}
	if _, err := exec.LookPath("python3"); err == nil {
		t.Fatal("the isolated MIME fixture must work without python3 on PATH")
	}
	oracle := readMIMEOracle(t)
	switch scenario {
	case "default":
		knownFiles = nil
		for _, c := range oracle.Cases {
			if got := guessType(c.Path); got != c.Default {
				t.Errorf("guessType(%q) = %q, CPython default says %q", c.Path, got, c.Default)
			}
		}
	case "overrides":
		dir := t.TempDir()
		for _, f := range oracle.Files {
			if err := os.WriteFile(filepath.Join(dir, f.Name), []byte(f.Text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Mkdir(filepath.Join(dir, "directory.types"), 0o700); err != nil {
			t.Fatal(err)
		}
		// The file in between is missing; the directory must also be skipped.
		knownFiles = []string{filepath.Join(dir, oracle.Files[0].Name), filepath.Join(dir, "missing.types"),
			filepath.Join(dir, "directory.types"), filepath.Join(dir, oracle.Files[1].Name)}
		for _, c := range oracle.Cases {
			if got := guessType(c.Path); got != c.Overlay {
				t.Errorf("guessType(%q) = %q, CPython with overrides says %q", c.Path, got, c.Overlay)
			}
		}
	default:
		t.Fatalf("unknown MIME test scenario %q", scenario)
	}
}
