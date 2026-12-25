package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Exercise the public planner command, including the exact uncached Go test
// invocation. The non-caster runner must retain every other package, with
// no test-name filter, and must propagate a failing test exit.
func TestLinuxOtherContractShard(t *testing.T) {
	dir := t.TempDir()
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "invocations")
	script := "#!" + shell + "\n" +
		"case $1 in\n" +
		"list) printf '%s\\n' " + strings.Join([]string{rootPackage, rootPackage + "/apps", rootPackage + "/caster", rootPackage + "/castlauncher", rootPackage + "/new"}, " ") + " ;;\n" +
		"test) printf '%s\\n' \"$@\" > \"$RIMOKON_TEST_SHARD_LOG\"; exit \"$RIMOKON_TEST_SHARD_EXIT\" ;;\n" +
		"*) exit 9 ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(dir, "go"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("RIMOKON_TEST_SHARD_LOG", log)
	t.Setenv("RIMOKON_TEST_SHARD_EXIT", "0")
	t.Setenv("RIMOKON_BIN", filepath.Join(dir, "beam"))
	t.Setenv("RIMOKON_CONTRACT_STRICT", "1")
	t.Setenv("RIMOKON_TEST_OWN_NETWORK", "1")
	t.Setenv("RIMOKON_TEST_ONE_LOOPBACK", "")
	if err := run([]string{"linux", "run", "normal", "other"}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(log)
	want := append([]string{"test", "-count=1", "-v"}, rootPackage, rootPackage+"/apps", rootPackage+"/castlauncher", rootPackage+"/new")
	if err != nil || !slices.Equal(strings.Fields(string(got)), want) {
		t.Fatalf("other runner Go invocation = %q (%v), want %v", got, err, want)
	}

	t.Setenv("RIMOKON_TEST_SHARD_EXIT", "7")
	var failed *exec.ExitError
	if err := run([]string{"linux", "run", "normal", "other"}); !errors.As(err, &failed) || failed.ExitCode() != 7 {
		t.Fatalf("failed contract tests did not fail the shard: %v", err)
	}
}

func TestCasterPlanCoversActualNamesAndNewTests(t *testing.T) {
	tests := []string{"TestA", "TestB", "TestC", "TestD", "TestNew"}
	measured := []casterTiming{
		{"TestA", 43, 8}, {"TestB", 26, 32}, {"TestC", 12, 43}, {"TestD", 11, 10},
	}
	for _, mode := range []string{"normal", "loopback"} {
		t.Run(mode, func(t *testing.T) {
			first, err := casterPlan(tests, measured, mode)
			if err != nil {
				t.Fatal(err)
			}
			want := [][]string{{"TestNew", "TestC"}, {"TestA", "TestB", "TestD"}}
			if mode == "loopback" {
				want = [][]string{{"TestNew", "TestD", "TestA"}, {"TestC", "TestB"}}
			}
			if !reflect.DeepEqual(first, want) {
				t.Fatalf("assignment using measured and default weights = %v, want %v", first, want)
			}
			reversed := slices.Clone(tests)
			slices.Reverse(reversed)
			second, err := casterPlan(reversed, measured, mode)
			if err != nil || !reflect.DeepEqual(first, second) {
				t.Fatalf("non-deterministic assignment: %v vs %v (%v)", first, second, err)
			}
			seen := map[string]int{}
			var loads [casterShardCount]int
			for index, shard := range first {
				if len(shard) == 0 {
					t.Fatal("empty caster shard")
				}
				pattern := regexp.MustCompile(casterSelector(shard))
				for _, test := range tests {
					if pattern.MatchString(test) {
						seen[test]++
					}
					if pattern.MatchString(test+"Extended") || pattern.MatchString("Prefix"+test) {
						t.Fatalf("selector matches nonmember: %s", pattern)
					}
				}
				for _, name := range shard {
					load := 60
					for _, timing := range measured {
						if timing.name == name {
							load = timing.normal
							if mode == "loopback" {
								load = timing.loopback
							}
						}
					}
					loads[index] += load
				}
			}
			for _, test := range tests {
				if seen[test] != 1 {
					t.Errorf("%s assigned %d times", test, seen[test])
				}
			}
			if spread := slices.Max(loads[:]) - slices.Min(loads[:]); spread > 60 {
				t.Errorf("unbalanced measured loads %v", loads)
			}
		})
	}
}

func TestCasterPlanRejectsBadInventory(t *testing.T) {
	for _, tc := range []struct {
		tests    []string
		measured []casterTiming
		want     string
	}{
		{nil, nil, "at least"},
		{[]string{"TestA", "TestA"}, nil, "duplicate discovered"},
		{[]string{"TestA", "TestB/sub"}, nil, "unexpected"},
		{[]string{"TestA", "TestB"}, []casterTiming{{"TestA", 1, 1}, {"TestA", 1, 1}}, "duplicate measured"},
		{[]string{"TestA", "TestB"}, []casterTiming{{"TestA", 0, 1}}, "missing timing"},
	} {
		if _, err := casterPlan(tc.tests, tc.measured, "normal"); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("bad inventory %v/%v: %v, want %q", tc.tests, tc.measured, err, tc.want)
		}
	}
}

func TestLinuxOtherContractInventoryRejectsMissingCasterOrBadPackages(t *testing.T) {
	for _, tc := range []struct {
		packages []string
		want     string
	}{
		{[]string{rootPackage, rootPackage + "/castlauncher"}, "need caster"},
		{[]string{casterPackage}, "other Go contract"},
		{[]string{rootPackage, casterPackage, casterPackage}, "duplicate"},
		{[]string{rootPackage, casterPackage, "foreign/pkg"}, "unexpected"},
	} {
		if _, err := nonCasterPackages(tc.packages); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("bad packages %v: %v, want %q", tc.packages, err, tc.want)
		}
	}
}

func TestCasterCoverageRejectsAnOmittedOrRepeatedTest(t *testing.T) {
	tests := []string{"TestA", "TestB", "TestC"}
	if err := verifyCasterCoverage(tests, [][]string{{"TestA", "TestC"}, {"TestB"}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		shards [][]string
		want   string
	}{
		{[][]string{{"TestA"}, {"TestB"}}, "unassigned caster test \"TestC\""},
		{[][]string{{"TestA", "TestC"}, {"TestA", "TestB"}}, "assigned twice"},
		{[][]string{{"TestA", "TestC"}, {"TestB", "TestForeign"}}, "not discovered"},
		{[][]string{{"TestA", "TestB", "TestC"}, nil}, "empty caster shard"},
		{[][]string{{"TestA", "TestB", "TestC"}}, "need 2 caster shards"},
	} {
		if err := verifyCasterCoverage(tests, tc.shards); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("coverage %v: %v, want %q", tc.shards, err, tc.want)
		}
	}
}

// A fake Go executable reveals both the actual discovery command and exactly
// what the sharder would run. The new/unmeasured case is in the discovered list
// but absent from the historical timings.
func TestLinuxCasterShardRunsEachDiscoveredTestExactlyOnce(t *testing.T) {
	dir := t.TempDir()
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	discoverLog := filepath.Join(dir, "discovery")
	runLog := filepath.Join(dir, "execution")
	var names []string
	for _, timing := range casterTimings {
		names = append(names, timing.name)
	}
	names = append(names, "TestACompletelyNewContract", "FuzzNewContract", "ExampleNewContract")
	list := "contract: in a network of its own\n" + strings.Join(names, "\n") + "\nBenchmarkNotRunByGoTest\nok\t" + casterPackage + "\t0.01s\n"
	if err := os.WriteFile(filepath.Join(dir, "inventory"), []byte(list), 0600); err != nil {
		t.Fatal(err)
	}
	cat, err := exec.LookPath("cat")
	if err != nil {
		t.Fatal(err)
	}
	script := "#!" + shell + "\n" +
		"if [ \"$3\" = '-list' ]; then\n" +
		"  printf '%s\\n' \"$@\" > \"$RIMOKON_TEST_SHARD_DISCOVER_LOG\"\n" +
		"  [ \"$RIMOKON_TEST_SHARD_LIST_EXIT\" = 0 ] || exit \"$RIMOKON_TEST_SHARD_LIST_EXIT\"\n" +
		"  " + cat + " \"$RIMOKON_TEST_SHARD_INVENTORY\"\n" +
		"else\n" +
		"  printf '%s\\n' \"$@\" > \"$RIMOKON_TEST_SHARD_LOG\"\n" +
		"  exit \"$RIMOKON_TEST_SHARD_EXIT\"\nfi\n"
	if err := os.WriteFile(filepath.Join(dir, "go"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("RIMOKON_TEST_SHARD_DISCOVER_LOG", discoverLog)
	t.Setenv("RIMOKON_TEST_SHARD_INVENTORY", filepath.Join(dir, "inventory"))
	t.Setenv("RIMOKON_TEST_SHARD_LOG", runLog)
	t.Setenv("RIMOKON_TEST_SHARD_LIST_EXIT", "0")
	t.Setenv("RIMOKON_TEST_SHARD_EXIT", "0")
	t.Setenv("RIMOKON_CONTRACT_STRICT", "1")
	t.Setenv("RIMOKON_TEST_OWN_NETWORK", "1")
	for _, mode := range []string{"normal", "loopback"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("RIMOKON_BIN", filepath.Join(dir, "rimokon"))
			t.Setenv("RIMOKON_TEST_ONE_LOOPBACK", "")
			wantFlags := []string{"test", "-count=1", "-v"}
			if mode == "loopback" {
				t.Setenv("RIMOKON_BIN", "") // source-built mode remains available
				t.Setenv("RIMOKON_TEST_ONE_LOOPBACK", "1")
				wantFlags = append(wantFlags, "-timeout", "40m")
			}
			seen := make(map[string]int, len(names))
			for _, shard := range []string{"caster-1", "caster-2"} {
				if err := run([]string{"linux", "run", mode, shard}); err != nil {
					t.Fatal(err)
				}
				got, err := os.ReadFile(discoverLog)
				wantDiscovery := []string{"test", "-count=1", "-list", ".", casterPackage}
				if err != nil || !slices.Equal(strings.Fields(string(got)), wantDiscovery) {
					t.Fatalf("discovery = %q (%v), want %v", got, err, wantDiscovery)
				}
				got, err = os.ReadFile(runLog)
				if err != nil {
					t.Fatal(err)
				}
				flags := strings.Fields(string(got))
				if len(flags) != len(wantFlags)+3 || !slices.Equal(flags[:len(wantFlags)], wantFlags) ||
					flags[len(wantFlags)] != "-run" || flags[len(flags)-1] != casterPackage {
					t.Fatalf("caster %s invoked %v, want %v -run PATTERN %s", shard, flags, wantFlags, casterPackage)
				}
				pattern := regexp.MustCompile(flags[len(flags)-2])
				if pattern.MatchString("BenchmarkNotRunByGoTest") {
					t.Error("normal go test does not run benchmarks")
				}
				for _, name := range names {
					if pattern.MatchString(name) {
						seen[name]++
					}
					if pattern.MatchString(name + "Extended") {
						t.Errorf("unanchored top-level selector %s", pattern)
					}
				}
			}
			for _, name := range names {
				if seen[name] != 1 {
					t.Errorf("%s selected %d times in %s", name, seen[name], mode)
				}
			}
			if err := os.Remove(runLog); err != nil {
				t.Fatal(err)
			}
			t.Setenv("RIMOKON_TEST_SHARD_LIST_EXIT", "9")
			if err := run([]string{"linux", "run", mode, "caster-1"}); err == nil {
				t.Fatal("failed Go test listing reported success")
			}
			if _, err := os.Stat(runLog); !os.IsNotExist(err) {
				t.Error("failed discovery still executed tests")
			}
			t.Setenv("RIMOKON_TEST_SHARD_LIST_EXIT", "0")
			inventory := filepath.Join(dir, "inventory")
			if err := os.WriteFile(inventory, []byte(list+"TestMalformed name\n"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := run([]string{"linux", "run", mode, "caster-1"}); err == nil || !strings.Contains(err.Error(), "malformed discovered caster test") {
				t.Fatalf("malformed test listing accepted: %v", err)
			}
			if _, err := os.Stat(runLog); !os.IsNotExist(err) {
				t.Error("malformed discovery still executed tests")
			}
			if err := os.WriteFile(inventory, []byte(list), 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("RIMOKON_TEST_SHARD_EXIT", "7")
			var failed *exec.ExitError
			if err := run([]string{"linux", "run", mode, "caster-1"}); !errors.As(err, &failed) || failed.ExitCode() != 7 {
				t.Fatalf("failed Go test lost its exit: %v", err)
			}
		})
	}
}

func TestLinuxContractShardRequiresCorrectModeAndSeal(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("RIMOKON_CONTRACT_STRICT", "1")
	t.Setenv("RIMOKON_TEST_OWN_NETWORK", "1")
	t.Setenv("RIMOKON_TEST_ONE_LOOPBACK", "")
	t.Setenv("RIMOKON_BIN", "/fixture/rimokon")
	for _, tc := range []struct {
		mode, variable, value, want string
	}{
		{"normal", "RIMOKON_CONTRACT_STRICT", "0", "RIMOKON_CONTRACT_STRICT"},
		{"normal", "RIMOKON_TEST_OWN_NETWORK", "0", "RIMOKON_TEST_OWN_NETWORK"},
		{"normal", "RIMOKON_BIN", "", "absolute path"},
		{"normal", "RIMOKON_TEST_ONE_LOOPBACK", "1", "disagrees"},
		{"loopback", "RIMOKON_TEST_ONE_LOOPBACK", "", "disagrees"},
	} {
		t.Run(tc.mode+"/"+tc.variable, func(t *testing.T) {
			t.Setenv(tc.variable, tc.value)
			if err := run([]string{"linux", "run", tc.mode, "caster-1"}); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("unsafe execution: %v, want %q", err, tc.want)
			}
		})
	}
}
