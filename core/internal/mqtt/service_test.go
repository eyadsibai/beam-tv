package mqtt

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type loopDialer struct {
	b      *loopBroker
	dialed int
	cancel context.CancelFunc
}

func (s *loopDialer) Connect(ctx context.Context, p Profile, w Will) (Session, error) {
	s.dialed++
	session, err := s.b.Connect(ctx, p, w)
	if s.cancel != nil {
		return &cancelWhenOnline{session, s.cancel}, err
	}
	return session, err
}

func TestRunWithNoReviewCannotContactTheBroker(t *testing.T) {
	x, b, _, exports, _ := setup(t)
	p := Profile{Broker: x.manifest.Broker, Export: exports}
	conn := &loopDialer{b: &loopBroker{localBus: b}}
	dir := t.TempDir()
	run := func() error {
		return Run(t.Context(), conn, dir, p, x.targets, "serve")
	}
	if err := run(); err == nil || conn.dialed != 0 {
		t.Fatal("no owner approval")
	}
	if err := Run(t.Context(), conn, dir, p, x.targets, "review"); err != nil || conn.dialed != 0 {
		t.Fatal("review needs no broker", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	conn.cancel = cancel
	if err := Run(ctx, conn, dir, p, x.targets, "serve"); err != nil || conn.dialed != 1 || len(b.retained) == 0 {
		t.Fatal("missing discovery after one session", err)
	}
	conn.cancel = nil
	if err := Run(t.Context(), conn, dir, p, nil, "withdraw"); err != nil || conn.dialed != 2 || len(b.retained) > 0 {
		t.Fatal("failed to withdraw", err)
	}
	if err := run(); err == nil || conn.dialed != 2 {
		t.Fatal("service restarted after withdrawal")
	}
	next := p
	next.Broker = "mqtts://new.example:8883"
	if err := Run(t.Context(), conn, dir, next, x.targets, "review"); err != nil || conn.dialed != 2 {
		t.Fatal("withdrawal did not release the old broker", err)
	}
}

func TestBrokerSelectionPortableManifest(t *testing.T) {
	sandbox(t)
	dir := t.TempDir()
	m, err := readManifest(filepath.Join(dir, "missing"), "mqtts://broker.example:8883")
	if err != nil {
		t.Fatal(err)
	}
	for _, topic := range []string{root + "/" + m.Installation + "/#", "homeassistant/light/foreign/config", root + "/" + m.Installation + "/+/available", root + "/" + m.Installation + "/bad/unknown/state"} {
		if ownedTopic(m.Installation, topic) {
			t.Fatal(topic)
		}
	}
}

func TestLinuxUnitDoesNotIncludeBrokerOrSecrets(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux user unit")
	}
	sandbox(t)
	dir := t.TempDir()
	exe := filepath.Join(dir, "Rimokon %d $secret", "rimokon")
	if err := Install(dir, exe); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "systemd/user/rimokon-mqtt.service")
	u, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(u), "password") || !strings.Contains(string(u), "%%d $$secret") || !strings.Contains(string(u), "mqtt") {
		t.Fatal("unsafe unit")
	}
	if err := os.WriteFile(path, []byte("owner edits"), 0600); err != nil {
		t.Fatal(err)
	}
	if Install(dir, exe) == nil || Remove(dir, exe) == nil {
		t.Fatal("overwrote a changed unit")
	}
	if e := Install(dir, "/path/with\nline"); e == nil {
		t.Fatal("allowed directive injection")
	}
}

type cancelWhenOnline struct {
	Session
	stop context.CancelFunc
}

func (s *cancelWhenOnline) Publish(ctx context.Context, k, v string, retain bool) error {
	err := s.Session.Publish(ctx, k, v, retain)
	if err == nil && v == "online" && strings.Count(k, "/") == 2 {
		s.stop()
	}
	return err
}
