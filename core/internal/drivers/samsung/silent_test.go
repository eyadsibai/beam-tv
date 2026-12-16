package samsung

import (
	"context"
	"net"
	"sync"
	"testing"
)

// A launch that found nothing answering is for that launch only: once the TV answers, the
// next launch on the same driver goes ahead (#425).
func TestSilentIsForOneLaunch(t *testing.T) {
	fresh(t, living)
	tv := newFakeTV(t)
	ctx := context.Background()
	d := tv.driver()
	d.mac = "" // no way to wake it: the launch says it's unreachable
	answers := d.infoPort
	d.infoPort = closedPort(t)
	if err := d.PrepareAppLaunch(ctx, func(string) {}); err != nil {
		t.Fatal(err)
	}
	s := connect(t, d)
	a, _ := s.Resolve(ctx, []string{"netflix"})
	if err := s.Launch(ctx, a, nil); err == nil {
		t.Fatal("a TV that didn't answer: launched")
	}

	d.infoPort = answers // it's back
	if err := d.PrepareAppLaunch(ctx, func(string) {}); err != nil {
		t.Fatal(err)
	}
	a, err := s.Resolve(ctx, []string{"netflix"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Launch(ctx, a, nil); err != nil {
		t.Errorf("the TV answers again: %v", err)
	}
	if _, _, launches, _, _ := tv.state(); len(launches) != 1 {
		t.Errorf("launches %v", launches)
	}
}

// Launches sharing a driver, each on a session of its own, may run at once: its silent flag
// is written by each and read by the others (go test -race).
func TestSilentIsSafeToShare(t *testing.T) {
	fresh(t, living)
	tv := newFakeTV(t)
	ctx := context.Background()
	d := tv.driver()
	d.mac = ""
	var sessions []*session
	for range 4 {
		sessions = append(sessions, connect(t, d))
	}
	d.infoPort = closedPort(t) // each launch finds it silent
	var wg sync.WaitGroup
	for _, s := range sessions {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = d.PrepareAppLaunch(ctx, func(string) {})
			a, _ := s.Resolve(ctx, []string{"netflix"})
			if err := s.Launch(ctx, a, nil); err == nil {
				t.Error("a TV that didn't answer: launched")
			}
		}()
	}
	wg.Wait()
}

// closedPort is a port on 127.0.0.1 nothing listens on.
func closedPort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, p, _ := net.SplitHostPort(l.Addr().String())
	l.Close()
	return p
}
