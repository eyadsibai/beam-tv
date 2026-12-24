package ci

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
)

// The ports that no connection out may be given (Sunshine's, and an LG TV's 36866) are listed
// wherever tests get a network, or a runner, of their own. Each list is all of it: a reservation
// is one network's, and a port that's missing in one fails a test there now and then (#792).
func TestReservedPortsAreTheSameEverywhere(t *testing.T) {
	root := packagingRoot(t)
	workflows, err := filepath.Glob(filepath.Join(root, ".github/workflows/*.yml"))
	if err != nil {
		t.Fatal(err)
	}
	const want = "36866,47984,47989,47990,48010"
	setting := regexp.MustCompile(`ip_local_reserved_ports=(\S*)`)
	found := map[string]int{}
	for _, path := range workflows {
		for _, m := range setting.FindAllStringSubmatch(packagingRead(t, path), -1) {
			found[filepath.Base(path)]++
			if m[1] != want {
				t.Errorf("%s reserves %s, want %s", filepath.Base(path), m[1], want)
			}
		}
	}
	// So that a list written another way isn't passed over
	for name, n := range map[string]int{"ci.yml": 4, "release.yml": 2, "aur.yml": 1} {
		if found[name] != n {
			t.Errorf("%s has %d lists of reserved ports, want %d", name, found[name], n)
		}
	}
	for path, list := range map[string]*regexp.Regexp{
		"tests/own-network.sh":                      regexp.MustCompile(`(?m)^ports=(\S+)$`),
		"core/internal/contract/namespace_linux.go": regexp.MustCompile(`(?m)^\treservedPorts\s+= "([^"]*)"$`),
	} {
		b, err := os.ReadFile(filepath.Join(root, path))
		if err != nil {
			t.Fatal(err)
		}
		if m := list.FindAllStringSubmatch(string(b), -1); len(m) != 1 || !slices.Contains(m[0], want) {
			t.Errorf("%s reserves %q, want %s", path, m, want)
		}
	}
}
