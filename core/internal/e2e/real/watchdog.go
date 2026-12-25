//go:build linux || darwin

package real

import (
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

const (
	scratchPrefix = "beam-real-e2e-"
	watchdogName  = "rimokon-e2e-real-watchdog"
	watchdogToken = "RIMOKON_E2E_WATCHDOG_TOKEN"
	ownerMarker   = ".e2e-cleanup"
)

// newScratch registers cleanup before any copy of a real profile. The
// watchdog is the current test-only executable, not a command from PATH.
func newScratch(parent string) (string, *contract.ScratchWatchdog, error) {
	root, err := os.MkdirTemp(parent, scratchPrefix)
	if err != nil {
		return "", nil, err
	}
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		os.RemoveAll(root)
		return "", nil, err
	}
	root = canonical
	complete := false
	defer func() {
		if !complete {
			os.RemoveAll(root)
		}
	}()
	token := rand.Text()
	marker := filepath.Join(root, ownerMarker)
	if err = os.WriteFile(marker, []byte(token), 0o600); err != nil {
		return "", nil, err
	}
	self, err := os.Executable()
	if err != nil {
		return "", nil, err
	}
	watcher, err := contract.StartScratchWatchdog(self, watchdogName, root, []string{
		watchdogToken + "=" + token, "PATH=/usr/bin:/bin", "HOME=/nonexistent", "GORACE=atexit_sleep_ms=0",
	})
	if err != nil {
		return "", nil, err
	}
	complete = true
	return root, watcher, nil
}

func IsWatchdog(args []string) bool { return len(args) > 0 && filepath.Base(args[0]) == watchdogName }

// WatchdogMain is reached only by the cleanup child. A private directory,
// exact random marker, and matching owner bind deletion to this run's own
// scratch root. It does not read a user profile or run a device command.
func WatchdogMain(args []string, get Lookup, in io.Reader, out io.Writer) error {
	if !IsWatchdog(args) || len(args) != 2 {
		return errors.New("invalid scratch watchdog invocation")
	}
	root := args[1]
	if err := validateScratchIdentity(root, get(watchdogToken)); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(out, "ready"); err != nil {
		return err
	}
	return contract.WatchScratch(root, in)
}

// validateScratchIdentity binds both the watchdog and the config-only
// dry-run child to the private directory made by this executable.
func validateScratchIdentity(root, token string) error {
	if !filepath.IsAbs(root) || !strings.HasPrefix(filepath.Base(root), scratchPrefix) {
		return errors.New("invalid scratch watchdog directory")
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil || resolved != root {
		return errors.New("scratch watchdog directory isn't canonical")
	}
	stat, err := os.Lstat(root)
	if err != nil || !stat.IsDir() || stat.Mode().Perm() != 0o700 || !owned(stat) {
		return errors.New("scratch watchdog directory isn't private and owned")
	}
	path := filepath.Join(root, ownerMarker)
	marker, err := os.Lstat(path)
	if err != nil || !marker.Mode().IsRegular() || marker.Mode().Perm() != 0o600 || !owned(marker) || marker.Size() > 128 {
		return errors.New("scratch watchdog marker isn't private")
	}
	data, err := os.ReadFile(path)
	if err != nil || token == "" || subtle.ConstantTimeCompare(data, []byte(token)) != 1 {
		return errors.New("scratch watchdog marker does not match")
	}
	return nil
}

func owned(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Getuid()
}
