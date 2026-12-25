//go:build linux || darwin

package demo

import (
	"bufio"
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// Unix control sockets have a short pathname limit. These test profiles use
// the same short temporary base as the eventual foreground command.
func shortSession(t *testing.T) *Session {
	t.Helper()
	s, err := Start("/tmp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

func TestCasterReadinessRequiresAValidStatusFromPrivateSocket(t *testing.T) {
	s := shortSession(t)
	dir := filepath.Join(s.profile.root, "runtime", "cast")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", filepath.Join(dir, "control.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := os.Chmod(l.Addr().String(), 0600); err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			conn.SetDeadline(time.Now().Add(time.Second))
			line, err := bufio.NewReader(conn).ReadString('\n')
			if err == nil && line == "{\"cmd\":\"status\"}\n" {
				if requests.Add(1) == 1 {
					io.WriteString(conn, "{}\n")
				} else {
					io.WriteString(conn, "{\"ok\":true,\"state\":{\"state\":\"idle\"}}\n")
				}
			}
			conn.Close()
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := s.waitCasterReady(ctx); err != nil {
		t.Fatal(err)
	}
	if requests.Load() < 2 {
		t.Fatal("accepted malformed status as readiness")
	}
	l.Close()
	<-done
}

func TestCasterReadinessRefusesLinkedControlDirectory(t *testing.T) {
	s := shortSession(t)
	other := t.TempDir()
	if err := os.Symlink(other, filepath.Join(s.profile.root, "runtime", "cast")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := s.waitCasterReady(ctx); err == nil || ctx.Err() != nil {
		t.Fatal("linked control directory not refused before waiting")
	}
}
