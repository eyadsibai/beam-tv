// contract-shards splits the native Go contracts across independent CI runners.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const rootPackage = "github.com/eyadsibai/beam-tv/core/internal/contract"
const shardCount = 3
const newPackageSeconds = 30

// Rounded-up package durations from GitHub Actions job 154985317323 (release artifact), on macOS.
// Chromecast's historical time includes the fixture startup delay (#467).
// Refresh with new native measurements after the simulator changes.
var seconds = map[string]int{
	".":            13,
	"androidtv":    42,
	"appbuttons":   12,
	"apps":         105,
	"beam":         23,
	"castlauncher": 1,
	"cec":          1,
	"chromecast":   1565,
	"config":       9,
	"desktop":      2,
	"discover":     1,
	"dlna":         17,
	"eureka":       1,
	"infokey":      3,
	"lastact":      2,
	"lg":           293,
	"library":      1,
	"logs":         2,
	"mcp":          9,
	"mpris":        1,
	"refusals":     2,
	"samsung":      337,
	"scenes":       5,
	"screen":       1,
	"screensetup":  1,
	"screentv":     1,
	"settings":     5,
	"setup":        44,
	"speakers":     115,
	"status":       62,
	"web":          27,
}

func weight(pkg string) int {
	name := "."
	if pkg != rootPackage {
		name = strings.TrimPrefix(pkg, rootPackage+"/")
	}
	if elapsed, ok := seconds[name]; ok {
		return elapsed
	}
	return newPackageSeconds
}

func shardIndex(raw string) (int, error) {
	value, job := strings.CutPrefix(raw, "job:")
	first, last, split := strings.Cut(value, "/")
	index, indexErr := strconv.Atoi(first)
	total, totalErr := strconv.Atoi(last)
	if !job || !split || indexErr != nil || totalErr != nil ||
		total != shardCount || index < 0 || index >= total {
		return 0, fmt.Errorf("expected job:J/%d, where J is the zero-based job index; got %q", shardCount, raw)
	}
	return index, nil
}

// plan places each package on exactly one shard. A new package gets a
// conservative weight until a native runner measures it.
func plan(packages []string) ([][]string, error) {
	if len(packages) < shardCount {
		return nil, fmt.Errorf("need at least %d Go contract packages, found %d", shardCount, len(packages))
	}
	seen := map[string]bool{}
	for _, pkg := range packages {
		if pkg != rootPackage && !strings.HasPrefix(pkg, rootPackage+"/") {
			return nil, fmt.Errorf("unexpected Go contract package %q", pkg)
		}
		if seen[pkg] {
			return nil, fmt.Errorf("duplicate Go contract package %q", pkg)
		}
		seen[pkg] = true
	}

	ordered := slices.Clone(packages)
	slices.SortFunc(ordered, func(a, b string) int {
		if diff := weight(b) - weight(a); diff != 0 {
			return diff
		}
		return strings.Compare(a, b)
	})
	result := make([][]string, shardCount)
	loads := make([]int, shardCount)
	for _, pkg := range ordered {
		lightest := slices.Index(loads, slices.Min(loads))
		result[lightest] = append(result[lightest], pkg)
		loads[lightest] += weight(pkg)
	}
	return result, nil
}

func run(args []string) error {
	if len(args) != 2 || args[0] != "list" && args[0] != "run" {
		return fmt.Errorf("usage: contract-shards list|run job:J/%d", shardCount)
	}
	index, err := shardIndex(args[1])
	if err != nil {
		return err
	}
	cmd := exec.Command("go", "list", "./internal/contract/...")
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("discover Go contract packages: %w", err)
	}
	shards, err := plan(strings.Fields(string(out)))
	if err != nil {
		return err
	}
	packages := shards[index]
	if args[0] == "list" {
		fmt.Println(strings.Join(packages, "\n"))
		return nil
	}

	// A missing BEAM_BIN must not silently exercise another source build.
	artifact := os.Getenv("BEAM_BIN")
	if !filepath.IsAbs(artifact) || filepath.Base(artifact) != "beam" || os.Getenv("BEAM_CONTRACT_STRICT") != "1" {
		return fmt.Errorf("run needs BEAM_CONTRACT_STRICT=1 and BEAM_BIN set to the absolute path of the built beam")
	}
	cmd = exec.Command("go", append([]string{"test", "-count=1", "-p", "1", "-timeout", "30m", "-v"}, packages...)...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("Go contract shard %d/%d: %w", index+1, shardCount, err)
	}
	return nil
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
