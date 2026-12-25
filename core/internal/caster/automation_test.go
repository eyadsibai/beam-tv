package caster

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

func TestAutomationCommandsBelongToTheOneObservedCast(t *testing.T) {
	h := newHome(t)
	ctx := t.Context()
	for _, line := range h.env {
		k, v, _ := strings.Cut(line, "=")
		t.Setenv(k, v)
	}
	if _, ok := WatchCast(ctx, "den", "127.0.0.1"); ok {
		t.Fatal("offered control on a stopped daemon")
	}
	if _, err := os.Stat(socketIn(h.run)); !os.IsNotExist(err) {
		t.Fatal("poll started a service")
	}
	opts := py.NewObject().Set("tv", "den").Set("host", "127.0.0.1")
	s := newService(h.run, 0, &serviceLog{w: os.Stderr})
	p := &pretend{state: "idle", index: -1}
	if err := p.Do("play", []any{"private-movie-name"}, opts); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(h.run, 0700); err != nil {
		t.Fatal(err)
	}
	quit, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- s.RunContext(quit, func(*Service) player { return p }) }()
	defer func() {
		stop()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}()
	h.until("background ready", func() bool { return s.last.Load() != nil })
	for _, q := range [][2]string{{"other", "127.0.0.1"}, {"den", "127.0.0.2"}, {"", ""}} {
		if _, ok := WatchCast(ctx, q[0], q[1]); ok {
			t.Fatal("offered another device's cast")
		}
	}
	snap, ok := WatchCast(ctx, "den", "127.0.0.1")
	if !ok || snap.State != "playing" || snap.Position != 200 || snap.Duration != 600 {
		t.Fatal("incomplete cast report", ok)
	}
	for _, verb := range []string{"play", "quit", "seek", "play other", "add", "next", "--help"} {
		if snap.Control(ctx, verb) == nil {
			t.Fatal("accepted", verb)
		}
	}
	if err := snap.Control(ctx, "pause"); err != nil {
		t.Fatal(err)
	}
	paused, ok := WatchCast(ctx, "den", "127.0.0.1")
	if !ok || paused.State != "paused" {
		t.Fatal("not paused")
	}
	if err := paused.Control(ctx, "resume"); err != nil {
		t.Fatal(err)
	}
	h.tell(`{"cmd":"play","args":["new"],"opts":{"tv":"den","host":"127.0.0.1"}}`)
	if err := snap.Control(ctx, "stop"); err == nil {
		t.Fatal("old command stopped the replacement")
	}
	next, ok := WatchCast(ctx, "den", "127.0.0.1")
	if !ok || next.State != "playing" {
		t.Fatal("replacement changed")
	}
	if err := next.Control(ctx, "stop"); err != nil {
		t.Fatal(err)
	}
	if _, ok := WatchCast(ctx, "den", "127.0.0.1"); ok {
		t.Fatal("stopped playback still actionable")
	}
}
