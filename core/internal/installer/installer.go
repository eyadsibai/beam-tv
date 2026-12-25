// Package installer contains the checkout installer's file and option logic.
// Its caller supplies the checkout, home and process runner explicitly.
package installer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/schedule"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
)

// Command is one external operation the checkout installer needs.
type Command struct {
	Path, Dir      string
	Args           []string
	Stdout, Stderr io.Writer
}

// Commands discovers and runs tools without an implicit shell. The adapter
// must use the caller's chosen home and environment for the child processes.
type Commands interface {
	LookPath(name string) (string, error)
	Run(ctx context.Context, command Command) error
}

// Environment describes the checkout and the destination home. The caller
// supplies the streams and process adapter (tests use no external commands).
type Environment struct {
	Source, Home, OmarchyPath string
	StateHome                 string // XDG_STATE_HOME from the supplied environment
	Out, Err                  io.Writer
	Commands                  Commands
	// BuiltExecutable is the verified executable of a current-source
	// bootstrap. An empty value means build Beam with Go as usual.
	BuiltExecutable string
}

type action int

const (
	install action = iota
	uninstall
	buildOnly
)

type options struct {
	mode       action
	force, dev bool
}

const help = "Symlink this repo's commands into $HOME and copy in its Omarchy bar plugin.\n\n" +
	"  ./install.sh              install / update; run it again after `git pull`\n" +
	"  ./install.sh --force      also replace files that aren't ours (the old one is kept as <file>.bak)\n" +
	"  ./install.sh --dev        link the plugin's files too, so edits show up live (`omarchy\n" +
	"                            plugin validate` refuses linked plugins; the bar loads them)\n" +
	"  ./install.sh --uninstall  remove what it installed (your TV settings are kept)\n" +
	"  ./install.sh --build-only build the Go program in this checkout, and nothing else: nothing in\n" +
	"                            $HOME is linked, copied or restarted (for a home-manager setup\n" +
	"                            that links the checkout's files itself, after a git pull)\n\n" +
	"The plugin is copied because Omarchy won't validate or update a plugin folder that\n" +
	"holds symlinks. A copy carries a .installed-from file naming this checkout.\n"

// Run executes one checkout installation action and returns its exit status.
// No command or filesystem action is taken for help or an unknown option.
func Run(ctx context.Context, env Environment, args []string) int {
	if env.Out == nil {
		env.Out = io.Discard
	}
	if env.Err == nil {
		env.Err = io.Discard
	}
	var opts options
	for _, arg := range args {
		switch arg {
		case "--uninstall":
			opts.mode = uninstall
		case "--build-only":
			opts.mode = buildOnly
		case "--force":
			opts.force = true
		case "--dev":
			opts.dev = true
		case "-h", "--help":
			fmt.Fprint(env.Out, help)
			return 0
		default:
			fmt.Fprintf(env.Err, "install.sh: unknown option '%s' (see --help)\n", arg)
			return 2
		}
	}
	if env.Source == "" || env.Commands == nil {
		fmt.Fprintln(env.Err, "install.sh: the source checkout and command runner are required")
		return 1
	}
	if opts.mode != buildOnly && !filepath.IsAbs(env.Home) {
		fmt.Fprintln(env.Err, "install.sh: an absolute home folder is required")
		return 1
	}
	source, err := filepath.Abs(env.Source)
	if err == nil {
		source, err = filepath.EvalSymlinks(source)
	}
	if err != nil {
		fmt.Fprintf(env.Err, "install.sh: %v\n", err)
		return 1
	}
	if info, err := os.Stat(source); err != nil || !info.IsDir() {
		fmt.Fprintln(env.Err, "install.sh: the source checkout must be a directory")
		return 1
	}
	displayHome := env.Home
	if opts.mode != buildOnly {
		home, err := resolvePath(env.Home, true)
		if err != nil {
			fmt.Fprintf(env.Err, "install.sh: %v\n", err)
			return 1
		}
		if home == source || home == string(os.PathSeparator) {
			fmt.Fprintln(env.Err, "install.sh: the checkout and the destination home must be distinct folders")
			return 1
		}
		env.Home = home
		// The actual adapter also supplies HOME to Beam's menu and widget
		// commands. Use the same physical destination, without mutating the
		// caller's runner or the shell-facing display path.
		if commands, ok := env.Commands.(*OSCommands); ok {
			resolved := *commands
			resolved.environment = append(append([]string{}, commands.environment...), "HOME="+home)
			env.Commands = &resolved
		}
	}
	env.Source = source
	s := session{Environment: env, options: opts, displayHome: displayHome}
	code, err := s.run(ctx)
	if err != nil {
		fmt.Fprintf(s.Err, "install.sh: %v\n", err)
		return 1
	}
	return code
}

type session struct {
	Environment
	options
	skipped     bool
	displayHome string
}

func (s *session) source(rel string) string { return filepath.Join(s.Source, filepath.FromSlash(rel)) }
func (s *session) home(rel string) string   { return filepath.Join(s.Home, filepath.FromSlash(rel)) }

func (s *session) run(ctx context.Context) (int, error) {
	if err := ctx.Err(); err != nil {
		return 1, err
	}
	if s.mode != uninstall {
		if !s.build(ctx) {
			return 1, nil
		}
		if s.mode == buildOnly {
			return 0, nil
		}
	}
	files, err := s.inventory(ctx)
	if err != nil {
		return 1, err
	}
	if err := ctx.Err(); err != nil {
		return 1, err
	}
	if s.mode == uninstall {
		if err := s.stopSchedules(ctx); err != nil {
			return 1, err
		}
		if err := s.removeMPRISUnit(); err != nil {
			return 1, err
		}
		if err := s.prune(files, true); err != nil {
			return 1, err
		}
		if err := ctx.Err(); err != nil {
			return 1, err
		}
		if err := s.removeCopies(true); err != nil {
			return 1, err
		}
		if err := ctx.Err(); err != nil {
			return 1, err
		}
		s.menu(ctx, "remove")
		if err := ctx.Err(); err != nil {
			return 1, err
		}
		fmt.Fprintf(s.Out, "Uninstalled Rimokon from %s (your settings are kept, in ~/.config/rimokon or ~/.config/beam)\n", s.displayHome)
		return 0, nil
	}
	if s.dev {
		for _, rel := range files.plugins {
			if err := ctx.Err(); err != nil {
				return 1, err
			}
			if s.markedPlugin(s.home(rel)) {
				if err := s.checkDestinationParent(s.home(rel)); err != nil {
					return 1, err
				}
				if err := os.RemoveAll(s.home(rel)); err != nil {
					return 1, err
				}
			}
		}
	}
	for _, rel := range files.links(s.dev) {
		if err := ctx.Err(); err != nil {
			return 1, err
		}
		if err := s.installLink(rel); err != nil {
			return 1, err
		}
	}
	if err := s.migrateMPRISUnit(); err != nil {
		return 1, err
	}
	if !s.dev {
		for _, rel := range files.plugins {
			if err := ctx.Err(); err != nil {
				return 1, err
			}
			if err := s.installPlugin(ctx, rel, files.paths); err != nil {
				return 1, err
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return 1, err
	}
	if err := s.prune(files, false); err != nil {
		return 1, err
	}
	if err := ctx.Err(); err != nil {
		return 1, err
	}
	if err := s.removeCopies(false); err != nil {
		return 1, err
	}
	if err := ctx.Err(); err != nil {
		return 1, err
	}
	if err := s.migratePlugin(ctx); err != nil {
		fmt.Fprintf(s.Err, "couldn't migrate the Omarchy widget: %v\n", err)
		s.skipped = true
	}
	s.menu(ctx, "install")
	if err := ctx.Err(); err != nil {
		return 1, err
	}
	if path, err := s.Commands.LookPath("omarchy-restart-shell"); err == nil {
		err := s.exec(ctx, path, "", nil, s.Out, s.Err)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return 1, ctxErr
		}
		if err != nil {
			return exitCode(err), nil
		}
	}
	showHint := false
	if _, err := s.Commands.LookPath("omarchy"); err == nil {
		err := s.exec(ctx, s.source(beamRel), "", []string{"--widget-status"}, io.Discard, io.Discard)
		showHint = commandStatus(err) == 1
	}
	if err := ctx.Err(); err != nil {
		return 1, err
	}
	fmt.Fprintf(s.Out, "Installed Rimokon into %s\n", s.displayHome)
	if showHint {
		fmt.Fprintln(s.Out, "Put the remote on the bar: omarchy plugin enable eyad.rimokon")
	}
	if !s.dev {
		fmt.Fprintln(s.Out, "After a git pull, run ./install.sh again to update the bar plugin.")
	}
	if s.skipped {
		return 1, nil
	}
	return 0, nil
}

const beamRel = ".local/bin/beam"

func (s *session) exec(ctx context.Context, path, dir string, args []string, out, diagnostic io.Writer) error {
	return s.Commands.Run(ctx, Command{Path: path, Dir: dir, Args: args, Stdout: out, Stderr: diagnostic})
}

// commandStatus distinguishes a command's reported exit status from a failure
// to start the command: widget status 1 is a known-disabled widget, while an
// absent or unlaunchable checker cannot tell us that.
func commandStatus(err error) int {
	if err == nil {
		return 0
	}
	var status interface{ ExitCode() int }
	if errors.As(err, &status) {
		return status.ExitCode()
	}
	return -1
}

func exitCode(err error) int {
	if code := commandStatus(err); code > 0 {
		return code
	}
	return 1
}

func (s *session) build(ctx context.Context) bool {
	var goPath string
	var err error
	if s.BuiltExecutable == "" {
		goPath, err = s.Commands.LookPath("go")
		if err != nil {
			fmt.Fprintln(s.Err, "install.sh: Rimokon needs Go 1.24 or newer to build Rimokon.")
			fmt.Fprintln(s.Err, "Install Go (https://go.dev/dl/, or your distribution's golang package), then run ./install.sh again. Nothing was installed.")
			return false
		}
	}
	beam := s.source(beamRel)
	lock, err := s.lockBuild(ctx)
	if err != nil {
		fmt.Fprintln(s.Err, err)
		s.reportBuildFailure(beam)
		return false
	}
	defer lock.Close()
	stage := beam + ".new"
	// A leftover stage is generated output. In particular do not let a stale
	// symlink redirect the builder's output into another file.
	if info, statErr := os.Lstat(stage); statErr == nil {
		if info.IsDir() {
			err = fmt.Errorf("%s is a directory", stage)
		} else if sourceInfo, sourceErr := os.Stat(s.BuiltExecutable); sourceErr == nil && os.SameFile(info, sourceInfo) {
			fmt.Fprintln(s.Err, "install.sh: the bootstrap cannot be the generated beam.new path")
			return false
		} else {
			err = os.Remove(stage)
		}
	} else if !os.IsNotExist(statErr) {
		err = statErr
	}
	if err == nil {
		if s.BuiltExecutable != "" {
			err = copyFile(s.BuiltExecutable, stage)
			if err != nil {
				fmt.Fprintln(s.Err, err)
			}
		} else {
			err = s.exec(ctx, goPath, s.source("core"), []string{"build", "-trimpath", "-o", stage, "./cmd/rimokon"}, s.Out, s.Err)
		}
		if err == nil {
			if err = ctx.Err(); err != nil {
				fmt.Fprintln(s.Err, err)
			}
		}
		if err == nil {
			var capability *capabilityUpdate
			capability, err = s.publishCapability(stage)
			if err == nil {
				err = ctx.Err()
				if err == nil {
					err = os.Rename(stage, beam)
				}
				if finishErr := capability.finish(err == nil); finishErr != nil {
					fmt.Fprintf(s.Err, "install.sh: %v\n", finishErr)
				}
			}
			if err != nil {
				fmt.Fprintln(s.Err, err)
			}
		}
	} else {
		fmt.Fprintln(s.Err, err)
	}
	if err == nil {
		fmt.Fprintln(s.Out, "built rimokon")
		return true
	}
	if info, statErr := os.Lstat(stage); statErr == nil && !info.IsDir() {
		if cleanupErr := os.Remove(stage); cleanupErr != nil {
			fmt.Fprintln(s.Err, cleanupErr)
		}
	}
	s.reportBuildFailure(beam)
	return false
}

func (s *session) reportBuildFailure(beam string) {
	if info, statErr := os.Stat(beam); statErr == nil && info.Mode().Perm()&0o111 != 0 {
		fmt.Fprintln(s.Err, "install.sh: couldn't build Rimokon (go's errors are above), so this update wasn't applied: the binary and the install from before stay; Rimokon needs Go 1.24 or newer")
	} else {
		fmt.Fprintln(s.Err, "install.sh: couldn't build Rimokon (go's errors are above), so nothing was installed; Rimokon needs Go 1.24 or newer")
	}
}

func (s *session) isOmarchy() bool {
	if s.OmarchyPath != "" {
		return true
	}
	if _, err := s.Commands.LookPath("omarchy"); err == nil {
		return true
	}
	dir := s.home(".config/omarchy")
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") || e.Name() == "plugins" || e.Name() == "extensions" {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, e.Name())); err == nil {
			return true
		}
	}
	return false
}

// stopSchedules disarms the saved schedules before deleting their launcher.
// The ownership check uses the installer's explicit command runner;
// neither an ambient config nor another user's timer is selected.
func (s *session) stopSchedules(ctx context.Context) error {
	return s.stopSchedulesOn(ctx, runtime.GOOS)
}

func (s *session) stopSchedulesOn(ctx context.Context, goos string) error {
	if goos != "linux" && goos != "darwin" {
		return nil
	}
	base := s.StateHome
	if base == "" {
		base = s.home(".local/state")
	}
	base, err := filepath.Abs(base)
	if err != nil {
		return err
	}
	store := schedule.Store{Dir: filepath.Join(naming.Path(base), "schedule")}
	manager := func(name string) func(context.Context, ...string) ([]byte, error) {
		return func(ctx context.Context, args ...string) ([]byte, error) {
			path, err := s.Commands.LookPath(name)
			if err != nil {
				return nil, err
			}
			var out bytes.Buffer
			err = s.exec(ctx, path, "", args, &out, io.Discard)
			return out.Bytes(), err
		}
	}
	err = store.DisableAll(ctx, func() error {
		if goos == "darwin" {
			return schedule.Launchd{Dir: store.Dir, Home: s.Home, Run: manager("launchctl")}.Stop(ctx)
		}
		return schedule.Systemd{Dir: store.Dir}.StopUsing(ctx, manager("systemctl"))
	})
	if errors.Is(err, schedule.ErrForeignTimer) {
		return fmt.Errorf("%w; use that store's XDG_STATE_HOME and stop its timer before uninstalling", err)
	}
	if err != nil && goos == "darwin" {
		fmt.Fprintf(s.Err, "Warning: couldn't fully stop the recurring schedules (%v). Stop them by hand if needed: launchctl bootout gui/$(id -u)/%s. Review saved schedules before reinstalling.\n", err, schedule.LaunchdLabel)
	} else if err != nil {
		fmt.Fprintf(s.Err, "Warning: couldn't fully disarm rimokon-schedule.timer (%v). Stop it by hand if needed: systemctl --user stop rimokon-schedule.timer && systemctl --user disable rimokon-schedule.timer. Review saved schedules before reinstalling.\n", err)
	}
	return nil
}

func (s *session) menu(ctx context.Context, verb string) {
	if verb == "install" {
		if !s.isOmarchy() {
			return
		}
	} else if _, err := os.Stat(s.home(".config/omarchy/extensions/omarchy-menu.jsonc")); err != nil {
		return
	}
	if err := s.exec(ctx, s.source(beamRel), "", []string{"menu", verb}, s.Out, s.Err); err != nil {
		fmt.Fprintf(s.Err, "couldn't update the Omarchy menu (rimokon menu %s)\n", verb)
	}
}
