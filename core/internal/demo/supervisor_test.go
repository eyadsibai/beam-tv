//go:build linux || darwin

package demo

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/demomode"
)

const execTestRun = "-test.run=^TestDemoExecutorHelper$"

func TestDemoExecutorHelper(t *testing.T) {
	if !slices.Contains(os.Args, execTestRun) {
		t.Skip("private child helper")
	}
	code := RunChild(func(ctx context.Context, tool string, args []string, input string) int {
		if demomode.Active() == nil || os.Getenv("LGTV_HOST") != "" || os.Getenv("BEAM_NO_DISCOVERY") != "1" {
			return 23
		}
		if slices.Equal(args, []string{"type", "--stdin"}) {
			fmt.Println(input)
			fmt.Fprintln(os.Stderr, "informational warning")
			return 0
		}
		if slices.Equal(args, []string{"vol", "5"}) {
			fmt.Fprintln(os.Stdout, "not the error")
			fmt.Fprintln(os.Stderr, "first line\nvolume failed")
			return 4
		}
		if tool == "cast" && slices.Equal(args, []string{"daemon"}) {
			if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), "daemon-ready"), nil, 0600); err != nil {
				return 26
			}
			<-ctx.Done()
			return 0
		}
		if slices.Equal(args, []string{"status"}) {
			if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), "running"), nil, 0600); err != nil {
				return 25
			}
			<-ctx.Done()
			return 0
		}
		return 24
	})
	os.Exit(code)
}

func TestExecutorPinsProfileAndNeverDispatchesForbiddenActions(t *testing.T) {
	s, err := Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	t.Setenv("LGTV_HOST", "192.0.2.1")
	exec, err := newSupervisor(t.Context(), s, os.Args[0], []string{execTestRun})
	if err != nil {
		t.Fatal(err)
	}
	defer exec.Close()
	if ok, out := exec.Execute(t.Context(), []string{"rimokon", "type", "--stdin"}, "demo text"); !ok || out != "demo text" {
		t.Fatalf("isolated child did not execute: %v %q", ok, out)
	}
	if ok, out := exec.Execute(t.Context(), []string{"rimokon", "vol", "5"}, ""); ok || out != "volume failed" {
		t.Fatalf("wrong command error: %v %q", ok, out)
	}
	for _, args := range [][]string{{"rimokon", "-t", "real", "status"}, {"cast", "daemon"}, {"rimokon", "setup"}, {"cast", "play", "https://192.0.2.1/sample.mp4"}} {
		if ok, out := exec.Execute(t.Context(), args, ""); ok || !strings.Contains(out, "unavailable") {
			t.Errorf("unexpected dispatch: %v %q", ok, out)
		}
	}
	if ok, _ := exec.Execute(t.Context(), []string{"rimokon", "remote"}, ""); ok {
		t.Fatal("browser executor started an interactive child")
	}
}

func TestExecutorCancelsInFlightOnShutdown(t *testing.T) {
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
	done := make(chan struct{})
	go func() { exec.Execute(t.Context(), []string{"rimokon", "status"}, ""); close(done) }()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(s.profile.root, "home", "running")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("child did not reach its dispatcher")
		}
		time.Sleep(5 * time.Millisecond)
	}
	exec.Close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("command survived session shutdown")
	}
	if exec.hasChildren() {
		t.Fatal("session retained finished children")
	}
	if ok, _ := exec.Execute(t.Context(), []string{"rimokon", "type", "--stdin"}, "late"); ok {
		t.Fatal("ended session accepted action")
	}
}

func TestChildRequestCannotOpenUnstagedMediaOrOtherRoles(t *testing.T) {
	s, err := Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, r := range []childRequest{
		{Role: "command", Tool: "rimokon", Args: []string{"setup"}},
		{Role: "command", Tool: "cast", Args: []string{"daemon"}},
		{Role: "command", Tool: "cast", Args: []string{"play", "--stdin"}, Input: filepath.Join(t.TempDir(), "video.mp4")},
		{Role: "daemon", Tool: "rimokon", Args: []string{"status"}},
		{Role: "terminal", Tool: "rimokon", Args: []string{"status"}},
	} {
		if err := r.validate(s.policy); err == nil {
			t.Errorf("unsafe child request accepted: %+v", r)
		}
	}
	if err := (childRequest{Role: "command", Tool: "cast", Args: []string{"play", "--stdin"}, Input: filepath.Join(s.profile.mediaDir(), "sample.mp4")}).validate(s.policy); err != nil {
		t.Fatal(err)
	}
	if err := (childRequest{Role: "daemon", Tool: "cast", Args: []string{"daemon"}}).validate(s.policy); err != nil {
		t.Fatal(err)
	}
}
