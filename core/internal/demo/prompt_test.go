//go:build linux || darwin

package demo

import (
	"bytes"
	"context"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func TestPromptDispatchesLiteralCommandsAndRefusesOverlongLines(t *testing.T) {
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
	var out, diagnostic bytes.Buffer
	input := strings.NewReader("rimokon type 'demo text'\nrimokon cast --window\nrimokon -t other status\n" + strings.Repeat("x", maxPrompt+1) + " rimokon type 'tail'\nrimokon type 'last'\nexit\nrimokon type 'after exit'\n")
	err = exec.prompt(input, &out, &diagnostic)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "demo text") || !strings.Contains(out.String(), "last") || strings.Contains(out.String(), "after exit") || strings.Contains(out.String(), "tail") {
		t.Fatalf("wrong prompt output: %q", out.String())
	}
	if strings.Count(diagnostic.String(), "command is unavailable in the demo. Type help to see what works.") != 2 || strings.Count(diagnostic.String(), errDemoMedia.Error()) != 1 {
		t.Fatalf("unexpected refusals: %q", diagnostic.String())
	}
}

func TestPromptLineNeverReadsPastTheCurrentLine(t *testing.T) {
	r := strings.NewReader("rimokon remote\nq\n")
	line, err := readPromptLine(r)
	if err != nil || line != "rimokon remote" {
		t.Fatalf("line %q %v", line, err)
	}
	rest, err := io.ReadAll(r)
	if err != nil || string(rest) != "q\n" {
		t.Fatal("prompt swallowed terminal remote input")
	}
}

func TestPromptCancellationEndsAnIdleRead(t *testing.T) {
	s, err := Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	exec, err := newSupervisor(ctx, s, os.Args[0], []string{execTestRun})
	if err != nil {
		t.Fatal(err)
	}
	defer exec.Close()
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer write.Close()
	defer read.Close()
	done := make(chan error, 1)
	go func() { done <- exec.prompt(read, io.Discard, io.Discard) }()
	time.Sleep(30 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("idle prompt did not observe cancellation")
	}
}
