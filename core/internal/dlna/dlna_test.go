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

func TestSecsAndHMS(t *testing.T) {
	for in, want := range map[string]int64{"62": 62, "12.7": 12, "1:02:03": 3723, " 0:00:05 ": 5, "0:00:05.250": 5,
		"١٢": 12, "100:00:00": 360000} {
		if got, ok := secs(in); !ok || got != want {
			t.Errorf("secs(%q) = %d %v, want %d", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "NOT_IMPLEMENTED", "1:2:3", "-5", " 62", "1:00", "1.", ".5"} {
		if got, ok := secs(in); ok {
			t.Errorf("secs(%q) = %d, want none", in, got)
		}
	}
	if got := hms(3725); got != "1:02:05" {
		t.Errorf("hms(3725) = %s", got)
	}
}

func TestLocation(t *testing.T) {
	for in, want := range map[string]string{
		"HTTP/1.1 200 OK\r\nLOCATION: http://a/d.xml\r\n\r\n": "http://a/d.xml",
		"HTTP/1.1 200 OK\r\nlocation:http://b/\r\n":           "http://b/",
		"HTTP/1.1 200 OK\r\nLocatİon: http://c/\r\n":          "http://c/",
		"HTTP/1.1 200 OK\r\nX-Location: http://no/\r\n":       "",
		"HTTP/1.1 200 OK\r\nlocation\x1a http://no/\r\n":      "",
		"HTTP/1.1 200 OK\r\nLocation:\r\n  http://next/\r\n":  "http://next/",
	} {
		got, _ := location(in)
		if got != want {
			t.Errorf("location(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBetween(t *testing.T) {
	s := "<c>a\nb</c><c>ok</c>"
	if got := between(s, "<c>", "</c>", true, false); len(got) != 1 || got[0] != "ok" {
		t.Errorf("between same line = %q", got)
	}
	if got := between(s, "<c>", "</c>", false, true); strings.Join(got, "|") != "a\nb|ok" {
		t.Errorf("between all = %q", got)
	}
}

// mimeOracle records Python 3.14's guess_type answers for the default table and
// for two known overlay files. The actual host's mime.types files can vary with
// its distribution; the opt-in live comparison below witnesses that separately.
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

const mimeTestScenario = "BEAM_DLNA_MIME_TEST_SCENARIO"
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

// The MIME files on a real host differ across distributions and can be edited
// independently of Beam. A capture from one machine cannot prove agreement with
// Python on another. Keep the original live check available for an oracle refresh:
// BEAM_TEST_MIME_ORACLE=1 go test -count=1 ./internal/dlna -run '^TestGuessTypeMatchesHostPython$'.
func TestGuessTypeMatchesHostPython(t *testing.T) {
	if os.Getenv("BEAM_TEST_MIME_ORACLE") != "1" {
		t.Skip("set BEAM_TEST_MIME_ORACLE=1 to compare with this host's Python MIME database")
	}
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3 to compare with")
	}
	oracle := readMIMEOracle(t)
	var names []string
	for _, c := range oracle.Cases[:oracle.LegacyCount] {
		names = append(names, c.Path)
	}
	in, err := json.Marshal(names)
	if err != nil {
		t.Fatal(err)
	}
	// Older Pythons' tables differ a little, and some builds (Nix's) read other files.
	known, err := json.Marshal(knownFiles)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, py, "-I", "-c", `import json, sys, mimetypes
if sys.version_info < (3, 14) or mimetypes.knownfiles != json.loads(sys.argv[1]):
    print("null")
    sys.exit()
print(json.dumps([mimetypes.guess_type(n)[0] or "" for n in json.load(sys.stdin)]))`, string(known))
	cmd.Stdin = strings.NewReader(string(in))
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	if err := json.Unmarshal(out, &want); err != nil {
		t.Fatal(err)
	}
	if want == nil {
		t.Skip("this python3 isn't 3.14 with its usual mime.types files, which beam-core follows")
	}
	if len(want) != len(names) {
		t.Fatalf("Python returned %d MIME types for %d paths", len(want), len(names))
	}
	for i, n := range names {
		if got := guessType(n); got != want[i] {
			t.Errorf("guessType(%q) = %q, python says %q", n, got, want[i])
		}
	}
}

func TestDIDLTruncatesLongTitles(t *testing.T) {
	title := strings.Repeat("é", 60) + ".mp4"
	got := truncateUTF8(title, 110)
	if want := strings.Repeat("é", 53) + "…"; got != want {
		t.Errorf("truncateUTF8 = %q, want %q", got, want)
	}
	if got := truncateUTF8("short", 110); got != "short" {
		t.Errorf("short title changed: %q", got)
	}
}

// An hour count too big for int64 seconds never wraps into a negative seek target.
func TestSecsNeverWraps(t *testing.T) {
	for _, in := range []string{"2562047788015216:00:00", "99999999999999999999:59:59"} {
		got, ok := secs(in)
		if !ok || got < 0 || strings.HasPrefix(hms(got), "-") {
			t.Errorf("secs(%q) = %d %v (%s)", in, got, ok, hms(got))
		}
	}
	if got, _ := secs("2562047788015214:59:59"); got != 2562047788015214*3600+59*60+59 {
		t.Errorf("hours that fit are read as they are: %d", got)
	}
}
