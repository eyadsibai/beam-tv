package mqtt

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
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
		return Run(t.Context(), conn, dir, p, x.targets, "serve", nil)
	}
	if err := run(); err == nil || conn.dialed != 0 {
		t.Fatal("no owner approval")
	}
	if err := Run(t.Context(), conn, dir, p, x.targets, "review", nil); err != nil || conn.dialed != 0 {
		t.Fatal("review needs no broker", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	conn.cancel = cancel
	if err := Run(ctx, conn, dir, p, x.targets, "serve", nil); err != nil || conn.dialed != 1 || len(b.retained) == 0 {
		t.Fatal("missing discovery after one session", err)
	}
	conn.cancel = nil
	if err := Run(t.Context(), conn, dir, p, nil, "withdraw", nil); err != nil || conn.dialed != 2 || len(b.retained) > 0 {
		t.Fatal("failed to withdraw", err)
	}
	if err := run(); err == nil || conn.dialed != 2 {
		t.Fatal("service restarted after withdrawal")
	}
	next := p
	next.Broker = "mqtts://new.example:8883"
	if err := Run(t.Context(), conn, dir, next, x.targets, "review", nil); err != nil || conn.dialed != 2 {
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

func TestUpgradeOnlyExposesTheReviewedFields(t *testing.T) {
	b, bus, _, _, path := setup(t)
	p := Profile{Broker: b.manifest.Broker, Export: []Export{b.targets[0].Export}}
	add := Field{Key: "pause", Component: "button", Writable: true}
	targets := slices.Clone(b.targets)
	targets[0].Fields = append(slices.Clone(targets[0].Fields[1:]), add)
	fresh, err := Open(p, path, targets)
	if err != nil {
		t.Fatalf("upgrade shut down approved entities: %v", err)
	}
	if err = fresh.Start(t.Context(), bus); err != nil {
		t.Fatal(err)
	}
	if len(fresh.fields) != 2 {
		t.Errorf("expected two surviving fields: got %d", len(fresh.fields))
	}
	for _, f := range fresh.fields {
		if f.Key == "power" || f.Key == "pause" {
			t.Error("unavailable or unapproved field", f.Key)
		}
	}
	if _, err = Review(p, path, targets); err != nil {
		t.Fatal(err)
	}
	fresh, err = Open(p, path, targets)
	if err != nil || len(fresh.targets[0].Fields) != 3 {
		t.Fatal("review did not grant the new field", err)
	}
}

func TestReviewDoesNotExpandAfterAChangeOfRangeOrOptions(t *testing.T) {
	b, bus, d, _, path := setup(t)
	p := Profile{Broker: b.manifest.Broker, Export: []Export{b.targets[0].Export}}
	targets := slices.Clone(b.targets)
	fields := slices.Clone(targets[0].Fields)
	fields[1].Max = 90
	fields[2].Options = []string{"Launch something else"}
	targets[0].Fields = fields
	x, err := Open(p, path, targets)
	if err != nil {
		t.Fatal(err)
	}
	if err = x.Start(t.Context(), bus); err != nil {
		t.Fatal(err)
	}
	if len(x.commands) != 1 {
		t.Fatal("changed options or a higher maximum were approved")
	}
	d.version = "different"
	if _, err = Open(p, path, targets); err == nil {
		t.Fatal("comparing reviewed fields hid a different TV")
	}
}

type changingFailure struct {
	attempt int
}

func (c *changingFailure) Connect(context.Context, Profile, Will) (Session, error) {
	c.attempt++
	if c.attempt < 3 {
		return nil, errLogin
	}

	return nil, errors.New("broker leaked password in an error")
}

func TestBridgeReportsStateWithoutPayloads(t *testing.T) {
	x, b, d, _, _ := setup(t)
	p := Profile{Broker: x.manifest.Broker, Export: []Export{x.targets[0].Export}}
	var lines []string
	ctx, stop := context.WithCancel(t.Context())
	emit := func(line string) {
		lines = append(lines, line)
		if len(lines) == 2 {
			stop()
		}
	}
	defer stop()
	dir := t.TempDir()
	if err := Run(ctx, nil, dir, p, x.targets, "review", emit); err != nil {
		t.Fatal(err)
	}
	if err := Run(ctx, &changingFailure{}, dir, p, x.targets, "serve", emit); err != nil {
		t.Fatal(err)
	}
	if len(lines) != 2 || !strings.Contains(lines[0], "login") || strings.Contains(strings.Join(lines, " "), "password in an error") {
		t.Fatal("not one line per reason", len(lines))
	}
	lines = nil
	d.refuse = true
	loop := &loopBroker{localBus: b, d: d}
	session, err := loop.Connect(t.Context(), p, x.Will())
	if err != nil {
		t.Fatal(err)
	}
	x.notify = emit
	x.connected = func() { emit("session ready") }
	if err = x.Serve(t.Context(), &changingSession{session.(*loopSession), loop}, time.Minute); !errors.Is(err, ErrLink) {
		t.Fatal(err)
	}
	if len(lines) != 2 || lines[0] != "session ready" || !strings.Contains(lines[1], x.targets[0].Name) || !strings.Contains(lines[1], "power") || strings.Contains(lines[1], "do-not-print") {
		t.Fatal("connection and refused control need a safe explanation", len(lines))
	}
}

func TestServiceItselfNamesSurvivingAndPendingFields(t *testing.T) {
	x, b, d, exports, _ := setup(t)
	dir := t.TempDir()
	p := Profile{Broker: x.manifest.Broker, Export: exports}
	s := &loopDialer{b: &loopBroker{localBus: b, d: d}}
	if err := Run(t.Context(), s, dir, p, x.targets, "review", nil); err != nil {
		t.Fatal(err)
	}
	altered := slices.Clone(x.targets)
	altered[0].Fields = append(slices.Clone(altered[0].Fields), Field{Key: "pause", Component: "button", Writable: true})
	ctx, stop := context.WithTimeout(t.Context(), time.Second*5)
	defer stop()
	var out []string
	s.cancel = stop
	err := Run(ctx, s, dir, p, altered, "serve", func(text string) { out = append(out, text) })
	if err != nil || len(out) != 1 || !strings.Contains(out[0], "connected, sharing "+x.targets[0].Name) || !strings.Contains(out[0], "mqtt review") || !strings.Contains(out[0], "pause") {
		t.Errorf("missing approval hint from upgraded service: %v %v", out, err)
	}
}
