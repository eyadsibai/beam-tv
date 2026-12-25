//go:build linux || darwin

package demo

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/netdial"
)

// casterSocket returns only the socket beneath the session's own private
// runtime tree. During startup the directory, socket or its permissions may
// not be ready yet. A substituted path is an immediate refusal.
func (s *Session) casterSocket() (string, error) {
	root, err := os.Lstat(s.profile.root)
	if err != nil || !root.IsDir() || !os.SameFile(root, s.profile.identity) {
		return "", errors.New("demo profile changed")
	}
	for _, dir := range []string{"runtime", "runtime/cast"} {
		info, err := os.Lstat(filepath.Join(s.profile.root, dir))
		if os.IsNotExist(err) {
			return "", nil
		}
		if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
			return "", errors.New("invalid demo caster directory")
		}
		if _, _, owned := identity(info); !owned {
			return "", errors.New("invalid demo caster directory")
		}
	}
	path := filepath.Join(s.profile.root, "runtime", "cast", "control.sock")
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil || info.Mode()&os.ModeSocket == 0 {
		return "", errors.New("invalid demo caster socket")
	}
	if _, _, owned := identity(info); !owned {
		return "", errors.New("invalid demo caster socket")
	}
	if info.Mode().Perm() != 0600 {
		return "", nil
	}
	return path, nil
}

// casterAnswers performs the normal status exchange without invoking a
// command or letting the caster client lazily start a service.
func casterAnswers(ctx context.Context, path string) bool {
	deadline := time.Now().Add(200 * time.Millisecond)
	if end, ok := ctx.Deadline(); ok && end.Before(deadline) {
		deadline = end
	}
	dial := netdial.Dialer{Timeout: time.Until(deadline)}
	conn, err := dial.DialContext(ctx, "unix", path)
	if err != nil {
		return false
	}
	defer conn.Close()
	if err := conn.SetDeadline(deadline); err != nil {
		return false
	}
	if _, err := io.WriteString(conn, "{\"cmd\":\"status\"}\n"); err != nil {
		return false
	}
	var answer map[string]json.RawMessage
	if err := frame(bufio.NewReaderSize(conn, maxChildFrame+1), &answer); err != nil {
		return false
	}
	var ok bool
	var state struct {
		State string `json:"state"`
	}
	return json.Unmarshal(answer["ok"], &ok) == nil && ok && json.Unmarshal(answer["state"], &state) == nil && state.State != ""
}

func (s *Session) waitCasterReady(ctx context.Context) error {
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for ctx.Err() == nil {
		path, err := s.casterSocket()
		if err != nil {
			return err
		}
		if path != "" && casterAnswers(ctx, path) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
	return ctx.Err()
}
