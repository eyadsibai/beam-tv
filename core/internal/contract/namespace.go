//go:build linux || darwin

package contract

import (
	"fmt"
	"os"
)

// needVar, when it's set, fails a run that can't have a network of its own: on macOS, any.
const needVar = "BEAM_TEST_OWN_NETWORK"

// withoutNamespace is runInNamespace's answer where there can be none: the tests run in this
// process, or fail where they must have one.
func withoutNamespace() (code int, ran bool) {
	if !needNamespace() {
		return 0, false
	}
	fmt.Fprintln(os.Stderr, "contract: "+needVar+" is set, so a run without a network of its own fails")
	return 1, true
}

func needNamespace() bool { return os.Getenv(needVar) != "" }
