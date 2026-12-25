//go:build linux || darwin

package demo

import (
	"context"
	"net"
	"net/url"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/demomode"
)

func TestCasterMediaListenerRegistrationAndCleanup(t *testing.T) {
	s, err := Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	bridge, fd, err := newMediaBridge(s.policy)
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()
	registrar, err := newMediaRegistrar(fd)
	if err != nil {
		t.Fatal(err)
	}
	defer registrar.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- bridge.Serve(ctx) }()
	child, err := demomode.NewPolicy(s.policy.Endpoints())
	if err != nil {
		t.Fatal(err)
	}
	if err := child.AttachMediaRegistration(registrar); err != nil {
		t.Fatal(err)
	}
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	u, _ := url.Parse("http://" + l.Addr().String() + "/clip.mp4")
	if s.policy.AllowsMedia(u) {
		t.Fatal("unregistered listener accepted")
	}
	if err := child.RegisterMedia(l); err != nil {
		t.Fatal(err)
	}
	if !s.policy.AllowsMedia(u) || !child.AllowsMedia(u) {
		t.Fatal("actual caster listener not registered in both processes")
	}
	if err := child.ClearMedia(l); err != nil {
		t.Fatal(err)
	}
	if s.policy.AllowsMedia(u) || child.AllowsMedia(u) {
		t.Fatal("cleared listener still authorized")
	}
	if err := child.RegisterMedia(l); err != nil {
		t.Fatal(err)
	}
	if err := registrar.Close(); err != nil {
		t.Fatal(err)
	} // caster lost without clearing explicitly
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("parent retained lost caster registration")
	}
	if s.policy.AllowsMedia(u) {
		t.Fatal("lost caster listener still accepted")
	}
	l.Close()
	free, err := net.Listen("tcp4", u.Host)
	if err != nil {
		t.Fatalf("duplicate descriptor leaked: %v", err)
	}
	free.Close()
}

func TestParentMediaBridgeRejectsWildcardListener(t *testing.T) {
	s, err := Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	bridge, fd, err := newMediaBridge(s.policy)
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()
	registrar, err := newMediaRegistrar(fd)
	if err != nil {
		t.Fatal(err)
	}
	defer registrar.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- bridge.Serve(ctx) }()
	wild, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4zero})
	if err != nil {
		t.Fatal(err)
	}
	defer wild.Close()
	if err := registrar.Register(wild); err == nil {
		t.Fatal("parent accepted wildcard descriptor")
	}
	registrar.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("bridge did not stop")
	}
}
