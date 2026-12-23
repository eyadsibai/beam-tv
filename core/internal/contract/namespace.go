//go:build linux || darwin

package contract

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
)

// The suites run the real beam, so they run only in a network of their own, where nothing of
// yours is (namespace_linux.go). Where there can't be one, on macOS or a Linux that refuses it:
//
//   - on GitHub's runners they run all the same, held by seal.go alone: no TV is near them;
//   - in `go test ./...`, which is everybody's way to test the Go core, they run no tests, and
//     go test says so ("no tests to run"); RIMOKON_TEST_OWN_NETWORK=0 does that however they're
//     run, for a packager's build;
//   - otherwise they fail, and say why. With RIMOKON_TEST_OWN_NETWORK=1 they always do, on CI too.
const needVar = "RIMOKON_TEST_OWN_NETWORK"

const howToRun = `contract: these tests run the real beam, so they only run in a network of their own, where no TV of yours is.
contract: run them on a Linux that allows user namespaces (a container or a virtual machine will do), or push a draft PR: GitHub runs them.`

// withoutNamespace is runInNamespace's answer where there can be none: whether this run ends
// here, and with which exit code.
func withoutNamespace() (code int, ran bool) {
	need := os.Getenv(needVar)
	switch {
	case need != "" && need != "0":
		fmt.Fprintln(os.Stderr, "contract: "+needVar+" is set, so a run without a network of its own fails")
		return 1, true
	case os.Getenv("GITHUB_ACTIONS") == "true":
		fmt.Fprintln(os.Stderr, "contract: on GitHub's runner, so on with the checks in seal.go alone")
		return 0, false
	}
	fmt.Fprintln(os.Stderr, howToRun)
	if need == "0" || isWholeTree(startedBy()) {
		// testing's own words, which go test looks for: it adds "[no tests to run]" to its ok. It
		// doesn't keep the result either, as m.Run hasn't written the list of files it would need
		fmt.Println("\ntesting: warning: no tests to run")
		return 0, true
	}
	return 1, true
}

// isWholeTree is whether a go test command was for every package, not for these by name.
func isWholeTree(command []string) bool {
	return slices.Contains(command, "./...") || slices.Contains(command, "all")
}

// startedBy is the command line of the process that started this one: go test's.
func startedBy() []string {
	pid := strconv.Itoa(os.Getppid())
	if line, err := os.ReadFile("/proc/" + pid + "/cmdline"); err == nil {
		return strings.Split(string(line), "\x00")
	}
	line, _ := exec.Command("/bin/ps", "-ww", "-o", "args=", "-p", pid).Output() // macOS, whose ps cuts it at 79 characters without -ww
	return strings.Fields(string(line))
}
