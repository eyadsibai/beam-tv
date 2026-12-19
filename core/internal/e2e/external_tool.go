//go:build linux || darwin

package e2e

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

var ErrYTDLPInterpreterUnavailable = errors.New("the installed yt-dlp needs a resolved regular executable python3 interpreter")

// YTDLPInterpreter finds the actual interpreter only if the explicitly
// installed yt-dlp uses an env python3 shebang. Native yt-dlp or one with
// an absolute interpreter needs no added program in the scratch PATH.
func YTDLPInterpreter(tool, searchPath string) (string, error) {
	f, err := os.OpenFile(tool, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	stat, err := f.Stat()
	if err != nil || !stat.Mode().IsRegular() || stat.Mode().Perm()&0o111 == 0 {
		return "", errors.Join(errors.New("the installed yt-dlp must be a regular executable"), err, f.Close())
	}
	var header [256]byte
	n, err := f.Read(header[:])
	closeErr := f.Close()
	if errors.Is(err, io.EOF) {
		err = nil
	}
	if err = errors.Join(err, closeErr); err != nil {
		return "", err
	}
	line, _, _ := strings.Cut(string(header[:n]), "\n")
	if !strings.HasPrefix(line, "#!") {
		return "", nil
	}
	words := strings.Fields(strings.TrimPrefix(line, "#!"))
	if len(words) == 0 {
		return "", nil
	}
	if filepath.Base(words[0]) != "env" {
		// A direct absolute interpreter cannot use the scratch PATH
		// wrapper. Refuse uncommon flags that defeat the bytecode
		// environment guard without their own explicit -B.
		if filepath.IsAbs(words[0]) && strings.HasPrefix(filepath.Base(words[0]), "python") &&
			absolutePythonIgnoresBytecodeGuard(words[1:]) {
			return "", errors.New("the installed yt-dlp uses an absolute Python shebang that ignores the bytecode environment guard without -B")
		}
		return "", nil
	}
	words = words[1:]
	if len(words) > 0 && words[0] == "-S" {
		words = words[1:]
	}
	if len(words) == 0 || words[0] != "python3" {
		return "", nil
	}
	// A version-manager shim may be first on PATH. Resolve an actual
	// regular executable in an absolute directory instead.
	for _, dir := range filepath.SplitList(searchPath) {
		if !filepath.IsAbs(dir) {
			continue
		}
		resolved, err := filepath.EvalSymlinks(filepath.Join(dir, "python3"))
		if err != nil || !strings.HasPrefix(filepath.Base(resolved), "python3") {
			continue
		}
		stat, err := os.Stat(resolved)
		if err != nil || !stat.Mode().IsRegular() {
			continue
		}
		if _, err := exec.LookPath(resolved); err == nil {
			return resolved, nil
		}
	}
	return "", ErrYTDLPInterpreterUnavailable
}

// Python short flags may be grouped. Options with arguments consume the
// remainder of their own word (or the next one); their values aren't flags.
func absolutePythonIgnoresBytecodeGuard(args []string) bool {
	ignores, protected, consume := false, false, false
	for _, arg := range args {
		if consume {
			consume = false
			continue
		}
		if arg == "--" {
			break
		}
		if len(arg) < 2 || arg[0] != '-' || arg[1] == '-' {
			continue
		}
		options := arg[1:]
	flags:
		for i, option := range options {
			switch option {
			case 'I', 'E':
				ignores = true
			case 'B':
				protected = true
			case 'X', 'W':
				consume = i == len(options)-1
				break flags
			case 'c', 'm':
				// Program/module selection ends interpreter option parsing.
				return ignores && !protected
			}
		}
	}
	return ignores && !protected
}

// PythonInterpreterCommand is the private interpreter wrapper's body.
// -B is explicit because Python's -E and -I disregard environment vars.
func PythonInterpreterCommand(interpreter string) string {
	return "export PYTHONDONTWRITEBYTECODE=1\nexec " + py.ShellQuote(interpreter) + ` -B "$@"`
}
