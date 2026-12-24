package contract

import (
	"fmt"
	"os"
	"path/filepath"
)

// macOS has no network namespaces. The dedicated Darwin Nix DLNA check
// uses an actual restricted Seatbelt profile instead, verified before any
// test creates a home or starts the packaged executable.
func runInNamespace() (code int, ran bool) {
	if witness := os.Getenv(nixDarwinWitnessVar); witness != "" {
		os.Unsetenv(nixDarwinWitnessVar)
		if filepath.Base(os.Args[0]) != "dlna.test" || os.Getenv(needVar) != "" {
			fmt.Fprintln(os.Stderr, "contract: the Darwin Nix sandbox is only for its DLNA artifact check")
			return 1, true
		}
		if err := verifyDarwinNixSandbox(witness, os.Getenv("RIMOKON_BIN")); err != nil {
			fmt.Fprintln(os.Stderr, "contract: Darwin Nix sandbox:", err)
			return 1, true
		}
		if _, err := ProcessStartTime(os.Getpid()); err != nil {
			fmt.Fprintln(os.Stderr, "contract: Darwin Nix sandbox: watchdog cannot identify its process:", err)
			return 1, true
		}
		run.nixDarwin = true // use the sandbox's own TMPDIR, even if it is long
		fmt.Fprintln(os.Stderr, "contract: verified the Darwin Nix loopback-only sandbox")
		return 0, false
	}
	return withoutNamespace()
}

func resolverNetwork() error { return noResolverNetwork }
