package main

import (
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestPlanKeepsEveryGoContractPackage(t *testing.T) {
	packages := []string{rootPackage, rootPackage + "/new-fixture"}
	for name := range seconds {
		if name != "." {
			packages = append(packages, rootPackage+"/"+name)
		}
	}
	first, err := plan(packages)
	if err != nil {
		t.Fatal(err)
	}
	slices.Reverse(packages)
	second, err := plan(packages)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("the same packages gave different assignments:\n%v\n%v", first, second)
	}
	expected := make(map[string]int)
	for _, pkg := range packages {
		expected[pkg] = 1
	}
	seen := make(map[string]int)
	maxLoad, total, heaviest := 0, 0, 0
	for _, shard := range first {
		if len(shard) == 0 {
			t.Fatal("empty native shard")
		}
		load := 0
		for _, pkg := range shard {
			seen[pkg]++
			elapsed := weight(pkg)
			load += elapsed
			total += elapsed
			heaviest = max(heaviest, elapsed)
		}
		maxLoad = max(maxLoad, load)
	}
	if !maps.Equal(seen, expected) {
		t.Fatalf("native package coverage: %v, want %v", seen, expected)
	}
	// Adding a package to the lightest shard bounds the largest load by the
	// mean plus the heaviest package. Keep the test valid after refreshing weights.
	if maxLoad > total/shardCount+heaviest || maxLoad >= total {
		t.Errorf("estimated maximum %ds; largest package %ds; full suite %ds", maxLoad, heaviest, total)
	}
}

func TestPlanRejectsMissingOrDuplicateDiscovery(t *testing.T) {
	for _, tc := range []struct {
		packages []string
		want     string
	}{
		{nil, "at least"},
		{[]string{rootPackage, rootPackage + "/a", rootPackage + "/a"}, "duplicate"},
		{[]string{rootPackage, rootPackage + "/a", "foreign/pkg"}, "unexpected"},
	} {
		_, err := plan(tc.packages)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("plan(%v): %v; want %q", tc.packages, err, tc.want)
		}
	}
}

func TestShardIndexMatchesNativeMatrix(t *testing.T) {
	for _, tc := range []struct {
		arg   string
		index int
		valid bool
	}{
		{"job:0/3", 0, true},
		{"job:1/3", 1, true},
		{"job:2/3", 2, true},
		{"job:3/3", 0, false},
		{"job:-1/3", 0, false},
		{"job:0/2", 0, false},
		{"1/3", 0, false},
		{"job:0/3junk", 0, false},
	} {
		got, err := shardIndex(tc.arg)
		if (err == nil) != tc.valid || tc.valid && got != tc.index {
			t.Errorf("shardIndex(%q) = %d, %v; want %d, valid=%v", tc.arg, got, err, tc.index, tc.valid)
		}
	}
}

func TestRunPassesExactlyItsPackagesToUncachedStrictGoTest(t *testing.T) {
	dir := t.TempDir()
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "test-arguments")
	packages := []string{rootPackage, rootPackage + "/apps", rootPackage + "/new"}
	script := "#!" + shell + "\n" +
		"case $1 in\n" +
		"list) printf '%s\\n' " + strings.Join(packages, " ") + " ;;\n" +
		"test) printf '%s\\n' \"$@\" > \"$RIMOKON_TEST_SHARD_LOG\"; exit \"${RIMOKON_TEST_SHARD_EXIT:-0}\" ;;\n" +
		"*) exit 9 ;;\n" +
		"esac\n"
	if err := os.WriteFile(filepath.Join(dir, "go"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("RIMOKON_TEST_SHARD_LOG", log)
	t.Setenv("RIMOKON_TEST_SHARD_EXIT", "0")
	t.Setenv("RIMOKON_BIN", filepath.Join(dir, "beam"))
	t.Setenv("RIMOKON_CONTRACT_STRICT", "1")
	shards, err := plan(packages)
	if err != nil {
		t.Fatal(err)
	}
	for _, shard := range shards {
		if len(shard) == 0 {
			t.Fatal("small workload has an empty job")
		}
	}
	if err := run([]string{"run", "job:1/3"}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(log)
	want := strings.Join(append([]string{"test", "-count=1", "-p", "1", "-timeout", "30m", "-v"}, shards[1]...), "\n") + "\n"
	if err != nil || string(got) != want {
		t.Fatalf("go test arguments: %q (%v), want %q", got, err, want)
	}

	t.Setenv("RIMOKON_TEST_SHARD_EXIT", "7")
	var failed *exec.ExitError
	if err := run([]string{"run", "job:1/3"}); !errors.As(err, &failed) || failed.ExitCode() != 7 {
		t.Fatalf("test failure was lost: %v", err)
	}

	if err := os.Remove(log); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RIMOKON_BIN", "")
	if err := run([]string{"run", "job:1/3"}); err == nil || !strings.Contains(err.Error(), "RIMOKON_BIN") {
		t.Fatalf("missing artifact defaulted to source build: %v", err)
	}
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Fatalf("missing artifact ran tests: %v", err)
	}
}

// Native #640 run 50873060794 (three macOS contract shards). Use the
// measured workload, including the extra job-specific steps, to catch
// nominally balanced contract assignments that leave a real job much longer.
func TestPlanBalancesMeasuredMacJobs(t *testing.T) {
	packages := darwinPackages(t)
	shards, err := plan(packages)
	if err != nil {
		t.Fatal(err)
	}
	var loads [shardCount]int
	for _, cost := range extraSteps {
		loads[cost.index] += cost.seconds
	}
	for i, shard := range shards {
		for _, pkg := range shard {
			name := strings.TrimPrefix(pkg, rootPackage+"/")
			if pkg == rootPackage {
				name = "."
			}
			elapsed, measured := seconds[name]
			if !measured {
				elapsed = newPackageSeconds
			}
			loads[i] += elapsed
		}
	}
	if spread := slices.Max(loads[:]) - slices.Min(loads[:]); spread > 60 {
		t.Errorf("measured Mac job loads %v differ by %ds; want within one minute", loads, spread)
	}
}

// Discover the real Mac package set with the same target as the packaged
// contract runners. The map of historical timings is not the test inventory.
func TestPlanKeepsActualDarwinContractPackages(t *testing.T) {
	packages := darwinPackages(t)
	shards, err := plan(packages)
	if err != nil {
		t.Fatal(err)
	}
	var assigned []string
	for _, shard := range shards {
		assigned = append(assigned, shard...)
	}
	slices.Sort(packages)
	slices.Sort(assigned)
	if !slices.Equal(packages, assigned) {
		t.Fatalf("native assignment %v, want exactly %v", assigned, packages)
	}
}

func darwinPackages(t *testing.T) []string {
	t.Helper()
	cmd := exec.Command("go", "list", "./internal/contract/...")
	cmd.Dir = filepath.Join("..", "..")
	cmd.Env = append(os.Environ(), "GOOS=darwin", "GOARCH=arm64", "CGO_ENABLED=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list on Darwin: %v: %s", err, out)
	}
	return strings.Fields(string(out))
}
