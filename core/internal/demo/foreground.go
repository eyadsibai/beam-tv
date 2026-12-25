//go:build linux || darwin

package demo

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
)

const help = `Usage: rimokon demo
Try Rimokon with a simulated TV and speaker. It never uses real devices
or your settings. Use the prompt or the private browser link it prints.
Only the bundled sample.mp4 can play. Type exit or press Ctrl+C to stop.
`

type foregroundOptions struct {
	base, executable string
	entry            []string
	stdin            io.Reader
	stdout, stderr   io.Writer
}

// runForeground is a process entry: it replaces the process environment and
// working directory before any normal Rimokon settings, logging or tools are used.
// Its caller exits the process with the returned status. There is no ambient
// fallback after a setup failure, or after the session has ended.
func runForeground(ctx context.Context, args []string, options foregroundOptions) (code int) {
	if slices.Equal(args, []string{"--help"}) || slices.Equal(args, []string{"-h"}) {
		fmt.Fprint(options.stdout, help)
		return 0
	}
	if len(args) != 0 {
		fmt.Fprint(options.stderr, help)
		return 2
	}
	session, err := Start(options.base)
	if err != nil {
		fmt.Fprintln(options.stderr, "demo:", err)
		return 1
	}
	defer func() {
		if err := session.Close(); err != nil {
			fmt.Fprintln(options.stderr, "demo cleanup:", err)
			code = 1
		}
	}()
	env := session.profile.environment(os.Environ())
	if err := os.Chdir(session.profile.root); err != nil {
		fmt.Fprintln(options.stderr, "demo:", err)
		return 1
	}
	os.Clearenv()
	for _, kv := range env {
		key, value, _ := strings.Cut(kv, "=")
		if err := os.Setenv(key, value); err != nil {
			fmt.Fprintln(options.stderr, "cannot prepare demo environment")
			return 1
		}
	}
	supervisor, err := newSupervisor(ctx, session, options.executable, options.entry)
	if err != nil {
		fmt.Fprintln(options.stderr, "demo:", err)
		return 1
	}
	defer func() {
		if err := supervisor.Close(); err != nil {
			fmt.Fprintln(options.stderr, "demo cleanup:", err)
			code = 1
		}
	}()
	if err := supervisor.startCaster(session.waitCasterReady); err != nil {
		if ctx.Err() != nil {
			return 0
		}
		fmt.Fprintln(options.stderr, "demo:", err)
		return 1
	}
	link, err := supervisor.startBrowser()
	if err != nil {
		if ctx.Err() != nil {
			return 0
		}
		fmt.Fprintln(options.stderr, "demo:", err)
		return 1
	}
	fmt.Fprintln(options.stdout, "Rimokon demo · simulated TV and speaker")
	fmt.Fprintln(options.stdout, "This session is local to this computer. Ctrl+C stops it.")
	fmt.Fprintln(options.stdout)
	fmt.Fprint(options.stdout, tour)
	fmt.Fprintln(options.stdout, "\nOpen the local demo remote:", link)
	if err := supervisor.prompt(options.stdin, options.stdout, options.stderr); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(options.stderr, "demo:", err)
		return 1
	}
	return 0
}
