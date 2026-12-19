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
	if len(words) < 2 || filepath.Base(words[0]) != "env" {
		return "", nil
	}
	words = words[1:]
	if words[0] == "-S" {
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
