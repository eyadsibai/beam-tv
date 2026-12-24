package main

import (
	"fmt"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
)

const casterPackage = rootPackage + "/caster"
const casterShardCount = 2
const newCasterTestSeconds = 60

type casterTiming struct {
	name             string
	normal, loopback int // measured elapsed seconds, rounded up
}

// casterPlan assigns the discovered Go tests, never using the historical
// timings as the inventory. New tests get a conservative weight until measured.
func casterPlan(tests []string, measured []casterTiming, mode string) ([][]string, error) {
	if mode != "normal" && mode != "loopback" {
		return nil, fmt.Errorf("unknown Linux contract mode %q", mode)
	}
	if len(tests) < casterShardCount {
		return nil, fmt.Errorf("need at least %d caster tests, found %d", casterShardCount, len(tests))
	}
	discovered := make(map[string]bool, len(tests))
	for _, name := range tests {
		if !casterTestPrefix(name) || !token.IsIdentifier(name) {
			return nil, fmt.Errorf("unexpected caster test %q", name)
		}
		if discovered[name] {
			return nil, fmt.Errorf("duplicate discovered caster test %q", name)
		}
		discovered[name] = true
	}
	weights := make(map[string]int, len(measured))
	for _, timing := range measured {
		if _, exists := weights[timing.name]; exists {
			return nil, fmt.Errorf("duplicate measured caster test %q", timing.name)
		}
		if timing.normal <= 0 || timing.loopback <= 0 {
			return nil, fmt.Errorf("missing timing for caster test %q", timing.name)
		}
		weight := timing.normal
		if mode == "loopback" {
			weight = timing.loopback
		}
		weights[timing.name] = weight
	}
	for _, name := range tests {
		if _, exists := weights[name]; !exists {
			weights[name] = newCasterTestSeconds
		}
	}
	ordered := slices.Clone(tests)
	slices.SortFunc(ordered, func(a, b string) int {
		if diff := weights[b] - weights[a]; diff != 0 {
			return diff
		}
		return strings.Compare(a, b)
	})
	shards := make([][]string, casterShardCount)
	load := [casterShardCount]int{}
	for _, name := range ordered {
		index := slices.Index(load[:], slices.Min(load[:]))
		shards[index] = append(shards[index], name)
		load[index] += weights[name]
	}
	if err := verifyCasterCoverage(tests, shards); err != nil {
		return nil, err
	}
	return shards, nil
}

func verifyCasterCoverage(tests []string, shards [][]string) error {
	if len(shards) != casterShardCount {
		return fmt.Errorf("need %d caster shards, found %d", casterShardCount, len(shards))
	}
	want := make(map[string]bool, len(tests))
	for _, name := range tests {
		want[name] = true
	}
	for _, shard := range shards {
		if len(shard) == 0 {
			return fmt.Errorf("empty caster shard")
		}
		for _, name := range shard {
			if !want[name] {
				return fmt.Errorf("caster test %q assigned twice or not discovered", name)
			}
			delete(want, name)
		}
	}
	if len(want) != 0 {
		for _, name := range tests {
			if want[name] {
				return fmt.Errorf("unassigned caster test %q", name)
			}
		}
	}
	return nil
}

func nonCasterPackages(packages []string) ([]string, error) {
	seen := make(map[string]bool, len(packages))
	var other []string
	for _, name := range packages {
		if name != rootPackage && !strings.HasPrefix(name, rootPackage+"/") {
			return nil, fmt.Errorf("unexpected Go contract package %q", name)
		}
		if seen[name] {
			return nil, fmt.Errorf("duplicate Go contract package %q", name)
		}
		seen[name] = true
		if name != casterPackage {
			other = append(other, name)
		}
	}
	if !seen[casterPackage] || len(other) == 0 {
		return nil, fmt.Errorf("need caster and other Go contract packages")
	}
	return other, nil
}

// Normal go test runs tests, examples with output, and fuzz seed corpora.
// The compiler's list also includes benchmarks, which aren't run without
// -bench. Keeping the other prefixes avoids dropping future executable cases.
func casterTestPrefix(name string) bool {
	return strings.HasPrefix(name, "Test") || strings.HasPrefix(name, "Fuzz") || strings.HasPrefix(name, "Example")
}

// Listing goes through the Go test binary in the same sealed environment
// and with the same platform/build selection as the shard. The contract
// harness may speak before the list, but only actual test identifiers count.
func discoverCasterTests() ([]string, error) {
	cmd := exec.Command("go", "test", "-count=1", "-list", ".", casterPackage)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("discover caster tests: %w", err)
	}
	var tests []string
	for _, line := range strings.Split(string(out), "\n") {
		if casterTestPrefix(line) {
			if !token.IsIdentifier(line) {
				return nil, fmt.Errorf("malformed discovered caster test %q", line)
			}
			tests = append(tests, line)
		}
	}
	return tests, nil
}

func casterSelector(names []string) string {
	quoted := make([]string, len(names))
	for i, name := range names {
		quoted[i] = regexp.QuoteMeta(name)
	}
	return "^(" + strings.Join(quoted, "|") + ")$"
}

func runLinux(args []string) error {
	if len(args) != 3 || args[0] != "list" && args[0] != "run" ||
		args[1] != "normal" && args[1] != "loopback" ||
		args[2] != "other" && args[2] != "caster-1" && args[2] != "caster-2" {
		return fmt.Errorf("usage: contract-shards linux list|run normal|loopback other|caster-1|caster-2")
	}
	action, mode, shard := args[0], args[1], args[2]
	if os.Getenv("RIMOKON_CONTRACT_STRICT") != "1" || os.Getenv("RIMOKON_TEST_OWN_NETWORK") != "1" {
		return fmt.Errorf("Linux contract shards need RIMOKON_CONTRACT_STRICT=1 and RIMOKON_TEST_OWN_NETWORK=1")
	}
	loopback := mode == "loopback"
	if loopback != (os.Getenv("RIMOKON_TEST_ONE_LOOPBACK") == "1") {
		return fmt.Errorf("Linux contract mode %s disagrees with RIMOKON_TEST_ONE_LOOPBACK", mode)
	}
	artifact := os.Getenv("RIMOKON_BIN")
	if (!loopback || artifact != "") && (!filepath.IsAbs(artifact) || !naming.IsCommand(filepath.Base(artifact))) {
		return fmt.Errorf("release-style contracts need RIMOKON_BIN set to the absolute path of the built beam")
	}
	flags := []string{"test", "-count=1", "-v"}
	if loopback {
		flags = append(flags, "-timeout", "40m")
	}
	var selected []string
	if shard == "other" {
		cmd := exec.Command("go", "list", "./internal/contract/...")
		cmd.Stderr = os.Stderr
		out, err := cmd.Output()
		if err != nil {
			return fmt.Errorf("discover Go contract packages: %w", err)
		}
		selected, err = nonCasterPackages(strings.Fields(string(out)))
		if err != nil {
			return err
		}
		flags = append(flags, selected...)
	} else {
		discovered, err := discoverCasterTests()
		if err != nil {
			return err
		}
		shards, err := casterPlan(discovered, casterTimings, mode)
		if err != nil {
			return err
		}
		index := 0
		if shard == "caster-2" {
			index = 1
		}
		selected = shards[index]
		flags = append(flags, "-run", casterSelector(selected), casterPackage)
	}
	if action == "list" {
		fmt.Println(strings.Join(selected, "\n"))
		return nil
	}
	cmd := exec.Command("go", flags...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("Linux %s contract shard %s: %w", mode, shard, err)
	}
	return nil
}
