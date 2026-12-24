//go:build linux || darwin

package contract

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// psOverride names the explicit Nix build-time Darwin process inspector. The
// normal macOS test runner uses the system tool, regardless of PATH.
const psOverride = "RIMOKON_TEST_PS"

// ProcessStartTime identifies a leader by when it started, so a later
// process with the same PID cannot pass the watchdog or journey checks.
func ProcessStartTime(pid int) (string, error) {
	if pid <= 0 {
		return "", errors.New("invalid process ID")
	}
	if runtime.GOOS == "linux" {
		if ticks, ok := startTicks(pid); ok {
			return strconv.FormatUint(ticks, 10), nil
		}
		return "", errors.New("process start tick is unavailable")
	}
	path, err := configuredPS(os.Getenv(psOverride), "/nix/store")
	if err != nil {
		return "", err
	}
	return psStartTime(path, pid)
}

func psStartTime(path string, pid int) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "-o", "pid=", "-o", "lstart=", "-p", strconv.Itoa(pid))
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C", "TZ=UTC", "HOME=/nonexistent"}
	out, err := cmd.Output()
	if err != nil {
		var failed *exec.ExitError
		if errors.As(err, &failed) && len(failed.Stderr) > 0 {
			return "", fmt.Errorf("ps inspecting process start time: %w: %s", err, strings.TrimSpace(string(failed.Stderr)))
		}
		return "", fmt.Errorf("ps inspecting process start time: %w", err)
	}
	text := strings.TrimSpace(string(out))
	fields := strings.Fields(text)
	if strings.ContainsAny(text, "\r\n") || len(fields) != 6 || fields[0] != strconv.Itoa(pid) {
		return "", errors.New("ps did not report the requested process and its start time")
	}
	started, err := time.Parse("Mon Jan 2 15:04:05 2006", strings.Join(fields[1:], " "))
	if err != nil {
		return "", fmt.Errorf("ps reported an invalid process start time: %w", err)
	}
	return started.Format(time.RFC3339), nil
}

// configuredPS accepts only an explicit immutable Nix store executable. The
// procps package is a symlink farm, so validate both the supplied path and
// the resolved tool; a path in a scratch home or ambient PATH is not trusted.
func configuredPS(path, store string) (string, error) {
	if path == "" {
		return "/bin/ps", nil
	}
	invalid := errors.New("RIMOKON_TEST_PS must name a read-only Nix store bin/ps executable")
	inStore := func(candidate string) bool {
		return filepath.IsAbs(candidate) && filepath.Clean(candidate) == candidate &&
			filepath.Base(candidate) == "ps" && filepath.Base(filepath.Dir(candidate)) == "bin" &&
			filepath.Dir(filepath.Dir(filepath.Dir(candidate))) == store
	}
	if !inStore(path) {
		return "", invalid
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || !inStore(resolved) {
		return "", invalid
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o222 != 0 || info.Mode().Perm()&0o111 == 0 {
		return "", invalid
	}
	for _, candidate := range []string{path, resolved} {
		for _, dir := range []string{filepath.Dir(candidate), filepath.Dir(filepath.Dir(candidate))} {
			info, err := os.Stat(dir)
			if err != nil || !info.IsDir() || info.Mode().Perm()&0o222 != 0 {
				return "", invalid
			}
		}
	}
	return resolved, nil
}
