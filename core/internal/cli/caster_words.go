package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/eyadsibai/rimokon/core/internal/caster"
	"github.com/eyadsibai/rimokon/core/internal/device"
	proc "github.com/eyadsibai/rimokon/core/internal/shared/command"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
	"github.com/eyadsibai/rimokon/core/internal/shared/route"
	"github.com/eyadsibai/rimokon/core/internal/shared/textfmt"
)

// casterWords runs the desktop caster or the separate cast command with the selected TV's
// settings already exported. Only casting media needs a target that can receive it.
func (b *beam) casterWords(ctx context.Context, words []string) int {
	args := words[1:]
	switch words[0] {
	case "gui":
		if len(args) != 0 {
			return b.die("usage: rimokon gui   (the caster window, as rimokon cast --window)")
		}
		return b.openWindow(ctx, "cast", nil)
	case "seek":
		if len(args) != 1 {
			return b.die("usage: rimokon seek <secs|M:SS|H:MM:SS>")
		}
		return b.foregroundCommand(ctx, "cast", "seek", args[0])
	}
	if len(args) == 0 {
		return b.die("usage: rimokon cast <file|dir|url>... | --library <id>...  or  rimokon cast pause|next|status|...  (rimokon cast --help)")
	}
	switch args[0] {
	case "pause", "resume", "toggle", "seek", "sub-offset", "recent", "history", "next", "prev", "jump", "restart",
		"remove", "move", "clear", "stop", "status", "quit", "resync", "-h", "--help", "help":
		return b.foregroundCommand(ctx, "cast", args...)
	}
	if device.About(os.Getenv("BEAM_TV_KIND")).NoNetwork && os.Getenv(config.CastAddressVariable) == "" &&
		!slices.ContainsFunc(args, func(arg string) bool {
			return arg == "--to" || strings.HasPrefix(arg, "--to=") || arg == "--all"
		}) {
		return b.die(os.Getenv("BEAM_TV") + " is controlled over HDMI-CEC, which can't cast; cast to another TV: rimokon -t <tv> cast ...")
	}
	if !slices.ContainsFunc(args, func(arg string) bool { return arg == "--to" || strings.HasPrefix(arg, "--to=") || arg == "--all" }) && route.Remote(os.Getenv("BEAM_TV_HOST")) && !caster.AppOnly(args) {
		return b.failed(route.ErrMedia)
	}
	if code := b.controlOnlyTargets(args); code != 0 {
		return code
	}
	if args[0] != "play" && args[0] != "add" {
		args = append([]string{"play"}, args...)
	}
	if ofScene {
		rest, input, err := caster.LinksOnStdin(args[1:])
		if err != nil {
			return b.die(err.Error())
		}
		if input != "" && slices.Contains(args, "--stdin") { // the scene's own has more
			more, err := io.ReadAll(io.LimitReader(os.Stdin, textfmt.StdinMax+1)) // cast says when that's too much
			if err != nil {
				return b.die("can't read stdin: " + err.Error())
			}
			input += string(more)
		}
		return b.foregroundInput(ctx, input, "cast", append(args[:1:1], rest...)...)
	}
	return b.foregroundCommand(ctx, "cast", args...)
}

// Bash waited for these foreground children before acting on its own signals. Keep the
// terminal attached to the child, so a terminal Ctrl-C reaches both processes by itself.
func (b *beam) foregroundCommand(ctx context.Context, name string, args ...string) int {
	return b.foregroundInput(ctx, "", name, args...)
}

// foregroundInput is foregroundCommand with input on the command's stdin; none: beam's own.
func (b *beam) foregroundInput(ctx context.Context, input, name string, args ...string) int {
	ctx, catching := untilSignalThen(ctx, func(func()) {}, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer catching.stop()
	cmd := exec.Command(name, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, b.stdout, b.stderr
	if input != "" {
		cmd.Stdin = strings.NewReader(input)
	}
	if last, ok := b.stderr.(*rimokonlog.LastLine); ok {
		cmd.Stderr = last.W
	}
	var report string
	if name == "cast" {
		if file, err := os.CreateTemp("", "beam-cast-*.err"); err == nil {
			report = file.Name()
			file.Close()
			defer os.Remove(report)
			cmd.Env = append(os.Environ(), "BEAM_ERRFILE="+report)
		}
	}
	err := cmd.Run()
	if errors.Is(err, syscall.ENOEXEC) && ctx.Err() == nil {
		// Shells also run executable text files without a shebang. Pass the resolved
		// file and the original arguments directly, never as shell command text.
		fallback := exec.Command("bash", append([]string{"--", cmd.Path}, args...)...)
		fallback.Stdin, fallback.Stdout, fallback.Stderr, fallback.Env = cmd.Stdin, cmd.Stdout, cmd.Stderr, cmd.Env
		cmd = fallback
		err = cmd.Run()
	}
	catching.last()
	if ctx.Err() != nil {
		return b.stopped(ctx)
	}
	if cmd.Process == nil {
		return b.foregroundStartFailure(name, err)
	}
	if err != nil && report != "" {
		if detail, readErr := os.ReadFile(report); readErr == nil {
			b.logErr, _, _ = strings.Cut(string(detail), "\n")
		}
	}
	return codeOf(err)
}

func (b *beam) foregroundStartFailure(name string, err error) int {
	if errors.Is(err, exec.ErrNotFound) {
		// LookPath skips unusable files, whereas Bash distinguishes those from a missing tool.
		for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
			path := filepath.Join(dir, name)
			if info, statErr := os.Stat(path); statErr == nil && !info.IsDir() {
				b.die(name + ": Permission denied")
				return 126
			}
		}
		b.die(name + ": command not found")
		return 127
	}
	b.die(name + ": " + proc.Why(err))
	return 126
}
