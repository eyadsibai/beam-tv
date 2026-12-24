package installer

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const (
	ProtocolFlag     = "--checkout-installer-protocol"
	InstallFlag      = "--checkout-install"
	InstallBuiltFlag = "--checkout-install-built"
	Protocol         = "beam-checkout-installer-v1"
)

// Private reports whether args begin with a private installer entry point.
// The command dispatcher checks this before Beam's ordinary CLI can read or
// migrate device settings, log the command, or interpret it as a scene.
func Private(args []string) bool {
	return len(args) != 0 && (args[0] == ProtocolFlag || args[0] == InstallFlag || args[0] == InstallBuiltFlag)
}

// Dispatch handles only Beam's private checkout installer entry points. The
// bootstrap passes the physical checkout and its original invocation directory
// explicitly. There is no fallback to the process user's home or environment.
func Dispatch(ctx context.Context, args, environment []string, executable string, stdin io.Reader, stdout, diagnostic io.Writer) (handled bool, code int) {
	if !Private(args) {
		return false, 0
	}
	if stdout == nil {
		stdout = io.Discard
	}
	if diagnostic == nil {
		diagnostic = io.Discard
	}
	if args[0] == ProtocolFlag {
		if len(args) != 1 {
			fmt.Fprintln(diagnostic, "install.sh: the installer protocol probe takes no arguments")
			return true, 2
		}
		fmt.Fprintln(stdout, Protocol)
		return true, 0
	}
	if len(args) < 3 || !filepath.IsAbs(args[1]) || !filepath.IsAbs(args[2]) {
		fmt.Fprintln(diagnostic, "install.sh: the private installer requires an absolute checkout and invocation directory")
		return true, 2
	}
	var built string
	if args[0] == InstallBuiltFlag {
		// The bootstrap has just built and started this very executable. Use
		// it again instead of compiling/linking Beam a second time; do not
		// accept an arbitrary artifact path in the command's arguments.
		if !filepath.IsAbs(executable) {
			fmt.Fprintln(diagnostic, "install.sh: the bootstrap's executable is required")
			return true, 2
		}
		var err error
		built, err = filepath.EvalSymlinks(executable)
		if err != nil {
			fmt.Fprintf(diagnostic, "install.sh: %v\n", err)
			return true, 1
		}
		if info, err := os.Stat(built); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
			fmt.Fprintln(diagnostic, "install.sh: the bootstrap must be a regular executable")
			return true, 2
		}
	}
	// Only menu/widget commands of Beam are run by the installer. Explicitly
	// disable discovery in all its children as well as bypassing ordinary
	// CLI dispatch in this process.
	environment = append(append([]string{}, environment...), "BEAM_NO_DISCOVERY=1")
	commands, err := NewOSCommands(args[2], environment, stdin)
	if err != nil {
		fmt.Fprintf(diagnostic, "install.sh: %v\n", err)
		return true, 1
	}
	stateHome := envValue(environment, "XDG_STATE_HOME")
	if stateHome != "" && !filepath.IsAbs(stateHome) {
		stateHome = filepath.Join(args[2], stateHome)
	}
	return true, Run(ctx, Environment{
		Source: args[1], Home: envValue(environment, "HOME"), OmarchyPath: envValue(environment, "OMARCHY_PATH"), StateHome: stateHome,
		Out: stdout, Err: diagnostic, Commands: commands, BuiltExecutable: built,
	}, args[3:])
}
