package lg

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// OpenSSH can complete first contact even when it cannot save the host key.
// Check the actual file before asking SSH to trust a new TV.
func prepareKnownHosts(path string) error {
	if !filepath.IsAbs(path) || strings.ContainsAny(path, "\r\n") || strings.Contains(path, "${") {
		return errors.New("cannot safely pass the known-hosts path to SSH")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return fmt.Errorf("cannot open the TV's SSH known-hosts file for writing: %w", err)
	}
	info, err := file.Stat()
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0600 != 0600 {
		return fmt.Errorf("the TV's SSH known-hosts file must be a readable, writable regular file: %s", path)
	}
	return closeErr
}

// The option itself is parsed as an ssh_config line, even without a shell.
// A percent sign starts a token expansion in UserKnownHostsFile.
func knownHostsOption(path string) string {
	escape := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%")
	return `UserKnownHostsFile="` + escape.Replace(path) + `"`
}

// Do not copy SSH output to diagnostics or logs. Keep just enough to
// recognize OpenSSH's messages and the location of our own recorded key.
type sshDiagnostic []byte

func (d *sshDiagnostic) Write(p []byte) (int, error) {
	*d = append(*d, p[:min(len(p), 16*1024-len(*d))]...)
	return len(p), nil
}

func (d sshDiagnostic) reason(path string) error {
	text := string(d)
	switch {
	case strings.Contains(text, "REMOTE HOST IDENTIFICATION HAS CHANGED!"):
		reason := "the TV's SSH host key differs from the recorded key. This can happen after a factory reset or if another device has the address."
		for line := range strings.Lines(text) {
			if !strings.HasPrefix(line, "Offending ") {
				continue
			}
			_, number, ok := strings.Cut(strings.TrimSpace(line), " key in "+path+":")
			if n, err := strconv.ParseUint(number, 10, 32); ok && err == nil && n > 0 {
				return fmt.Errorf("%s Verify the TV's new key before removing line %d from %s", reason, n, path)
			}
		}
		return fmt.Errorf("%s Verify the TV's new key before changing %s", reason, path)
	case strings.Contains(text, "Connection refused"):
		return errors.New("the TV refused the SSH connection. Check that Developer Mode is enabled")
	case strings.Contains(text, "Connection timed out"):
		return errors.New("the SSH connection timed out. Check that the TV is on and reachable")
	case strings.Contains(text, "Permission denied ("):
		return errors.New("the TV didn't accept the Developer Mode SSH key. Check which key is authorized")
	}
	return nil
}
