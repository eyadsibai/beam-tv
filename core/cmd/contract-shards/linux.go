package main

import (
	"errors"
	"fmt"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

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

// linuxShards are the parts of each mode. caster is caster-1 and caster-2 at once: they mostly wait,
// and each has a network of its own. contracts and rest are the race detector's run of every package.
var linuxShards = map[string][]string{
	"normal":   {"other", "caster", "caster-1", "caster-2"},
	"loopback": {"other", "caster", "caster-1", "caster-2"},
	"race":     {"contracts", "rest"},
}

func goList(pattern string) ([]string, error) {
	cmd := exec.Command("go", "list", pattern)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("discover Go packages: %w", err)
	}
	return strings.Fields(string(out)), nil
}

// otherContracts are the contract packages but the caster's.
func otherContracts() ([]string, error) {
	packages, err := goList("./internal/contract/...")
	if err != nil {
		return nil, err
	}
	return nonCasterPackages(packages)
}

const modulePath = "github.com/eyadsibai/rimokon/core/"

// slowest are the packages of rest that take longest there, the longest first (284 s to 79 s in CI). go
// starts them in the order it's given them: internal/message, well down the alphabet, was started
// almost five minutes in, and ended last.
var slowest = []string{"internal/message", "internal/caster", "internal/drivers/lg", "internal/cli", "internal/ci",
	"internal/shared/discover", "internal/drivers/androidtv", "internal/drivers/lostnet", "internal/sim/lg"}

// outsideContracts are the module's packages that otherContracts and the caster's halves leave, the
// slowest first.
func outsideContracts() ([]string, error) {
	packages, err := goList("./...")
	if err != nil {
		return nil, err
	}
	rest := slices.DeleteFunc(packages, func(name string) bool {
		return name == rootPackage || strings.HasPrefix(name, rootPackage+"/")
	})
	if len(rest) == 0 {
		return nil, fmt.Errorf("found no Go package outside the contracts")
	}
	place := func(name string) int {
		if i := slices.Index(slowest, strings.TrimPrefix(name, modulePath)); i >= 0 {
			return i
		}
		return len(slowest)
	}
	slices.SortStableFunc(rest, func(a, b string) int { return place(a) - place(b) })
	return rest, nil
}

func casterHalves(mode string) ([][]string, error) {
	tests, err := discoverCasterTests()
	if err != nil {
		return nil, err
	}
	return casterPlan(tests, casterTimings, mode)
}

func runLinux(args []string) error {
	if len(args) != 3 || args[0] != "list" && args[0] != "run" || !slices.Contains(linuxShards[args[1]], args[2]) {
		return fmt.Errorf("usage: contract-shards linux list|run normal|loopback other|caster|caster-1|caster-2, or linux list|run race contracts|rest")
	}
	action, mode, shard := args[0], args[1], args[2]
	if os.Getenv("RIMOKON_CONTRACT_STRICT") != "1" || os.Getenv("RIMOKON_TEST_OWN_NETWORK") != "1" {
		return fmt.Errorf("Linux contract shards need RIMOKON_CONTRACT_STRICT=1 and RIMOKON_TEST_OWN_NETWORK=1")
	}
	if (mode == "loopback") != (os.Getenv("RIMOKON_TEST_ONE_LOOPBACK") == "1") {
		return fmt.Errorf("Linux contract mode %s disagrees with RIMOKON_TEST_ONE_LOOPBACK", mode)
	}
	artifact := os.Getenv("RIMOKON_BIN")
	if (mode == "normal" || artifact != "") && (!filepath.IsAbs(artifact) || !naming.IsCommand(filepath.Base(artifact))) {
		return fmt.Errorf("release-style contracts need RIMOKON_BIN set to the absolute path of the built beam")
	}
	flags := map[string][]string{
		"normal":   {"test", "-count=1", "-v"},
		"loopback": {"test", "-count=1", "-v", "-timeout", "40m"},
		"race":     {"test", "-timeout", "25m", "-race", "-count=1"},
	}[mode]

	var selected []string
	var commands [][]string
	add := func(names []string, args ...string) {
		selected = append(selected, names...)
		commands = append(commands, slices.Concat(flags, args))
	}
	switch shard {
	case "other", "contracts":
		packages, err := otherContracts()
		if err != nil {
			return err
		}
		args := packages
		if shard == "contracts" {
			args = append([]string{"-p", "3"}, packages...) // beside the caster's halves
		}
		add(packages, args...)
	case "rest":
		packages, err := outsideContracts()
		if err != nil {
			return err
		}
		add(packages, packages...)
	}
	if strings.HasPrefix(shard, "caster") || shard == "contracts" {
		planned := mode
		if mode == "race" {
			planned = "normal"
		}
		halves, err := casterHalves(planned)
		if err != nil {
			return err
		}
		for i, half := range halves {
			if name := fmt.Sprintf("caster-%d", i+1); shard == name || shard == "caster" || shard == "contracts" {
				add(half, "-run", casterSelector(half), casterPackage)
			}
		}
	}
	if action == "list" {
		fmt.Println(strings.Join(selected, "\n"))
		return nil
	}
	if err := sideBySide(commands); err != nil {
		return fmt.Errorf("Linux %s contract shard %s: %w", mode, shard, err)
	}
	return nil
}

// sideBySide runs go with each of these at once, to the end of all. One alone shows what it says as it
// goes; of several, each is shown whole as it ends.
func sideBySide(commands [][]string) error {
	if len(commands) == 1 {
		cmd := exec.Command("go", commands[0]...)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		return cmd.Run()
	}
	var ending sync.WaitGroup
	var showing sync.Mutex
	failed := make([]error, len(commands))
	for i, args := range commands {
		ending.Add(1)
		go func() {
			defer ending.Done()
			said, err := exec.Command("go", args...).CombinedOutput()
			failed[i] = err
			showing.Lock()
			defer showing.Unlock()
			os.Stdout.Write(said)
		}()
	}
	ending.Wait()
	return errors.Join(failed...)
}
