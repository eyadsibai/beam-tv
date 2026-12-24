//go:build linux || darwin

package demo

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func awaitMarker(ctx context.Context, path string) error {
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		if _, err := os.Stat(path); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}

func TestSupervisorStartsOneCasterAndWaitsForReadiness(t *testing.T) {
	s, err := Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	exec, err := newSupervisor(t.Context(), s, os.Args[0], []string{execTestRun})
	if err != nil {
		t.Fatal(err)
	}
	defer exec.Close()
	ready := func(ctx context.Context) error {
		return awaitMarker(ctx, filepath.Join(s.profile.root, "home", "daemon-ready"))
	}
	if err := exec.startCaster(ready); err != nil {
		t.Fatal(err)
	}
	if !exec.hasChildren() {
		t.Fatal("caster exited after readiness")
	}
	if err := exec.startCaster(ready); err == nil {
		t.Fatal("second caster was started")
	}
	if err := exec.Close(); err != nil {
		t.Fatal(err)
	}
	if exec.hasChildren() {
		t.Fatal("caster survived supervisor Close")
	}
}

func TestSupervisorRollsBackFailedCasterStartup(t *testing.T) {
	s, err := Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	exec, err := newSupervisor(t.Context(), s, os.Args[0], []string{execTestRun})
	if err != nil {
		t.Fatal(err)
	}
	defer exec.Close()
	cause := errors.New("readiness failed")
	if err := exec.startCaster(func(context.Context) error { return cause }); !errors.Is(err, cause) {
		t.Fatalf("wrong startup result: %v", err)
	}
	if exec.hasChildren() {
		t.Fatal("failed startup left caster")
	}
	if _, err := exec.startBrowser(); err == nil {
		t.Fatal("failed startup published a browser endpoint")
	}
}
