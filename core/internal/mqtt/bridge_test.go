package mqtt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func sandbox(t *testing.T) {
	t.Helper()
	for _, k := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_RUNTIME_DIR"} {
		t.Setenv(k, t.TempDir())
	}
	t.Setenv("BEAM_NO_DISCOVERY", "1")
}

func TestBrokerNeedsPrivateFileAndVerifiedTLS(t *testing.T) {
	sandbox(t)
	path := filepath.Join(t.TempDir(), "broker.json")
	for _, tc := range []struct {
		broker    string
		local, ok bool
	}{
		{"mqtts://broker.example:8883", false, true},
		{"mqtt://localhost:1883", true, false},
		{"mqtt://127.0.0.1:1883", false, false},
		{"mqtt://127.0.0.1:1883", true, true},
		{"mqtt://[::1]:1883", true, true},
		{"mqtt://192.0.2.5:1883", true, false},
		{"mqtts://abc:do-not-print@broker.example:8883", false, false},
		{"mqtts://broker.example:8883/?password=do-not-print", false, false},
		{"https://broker.example:8883", false, false},
	} {
		body := fmt.Sprintf(`{"broker":%q,"local_plaintext":%t,"username":"mqtt-login","password":"do-not-print","export":[{"kind":"tv","name":"den"}]}`, tc.broker, tc.local)
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		p, err := Read(path)
		if (err == nil) != tc.ok || err != nil && strings.Contains(err.Error(), "do-not-print") {
			t.Errorf("accept=%t err=%v", tc.ok, err)
		}
		if tc.ok && (!tc.local && (p.TLS == nil || p.TLS.InsecureSkipVerify || p.TLS.ServerName != "broker.example") || tc.local && p.TLS != nil) {
			t.Fatal("broker transport policy lost")
		}
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(path); err == nil {
		t.Fatal("read publicly visible credentials")
	}
}

type fixture struct {
	version            string
	values             map[string]string
	observed, executed int
	refuse             bool
}

func (d *fixture) Revision() string { return d.version }
func (d *fixture) Observe(ctx context.Context) map[string]string {
	d.observed++
	return maps.Clone(d.values)
}
func (d *fixture) Set(ctx context.Context, k, v string) error {
	d.executed++
	if d.refuse {
		return errors.New("auth failed do-not-print")
	}
	d.values[k] = v
	return nil
}

type localBus struct {
	retained  map[string]string
	watched   []string
	failAfter int
	sent      int
}

func (b *localBus) Publish(ctx context.Context, topic, payload string, retain bool) error {
	b.sent++
	if b.sent == b.failAfter {
		return errors.New("connection lost")
	}
	if retain {
		if payload == "" {
			delete(b.retained, topic)
		} else {
			b.retained[topic] = payload
		}
	}
	return nil
}
func (b *localBus) Subscribe(_ context.Context, topics []string) error {
	b.watched = slices.Clone(topics)
	return nil
}

func setup(t *testing.T) (*Bridge, *localBus, *fixture, []Export, string) {
	t.Helper()
	sandbox(t)
	d := &fixture{version: "one", values: map[string]string{"power": "OFF", "volume": "25", "app": "unknown", "title": "do-not-print"}}
	list := []Export{{Kind: "tv", Name: "den"}}
	p := Profile{Broker: "mqtts://broker.example:8883", Username: "login", Password: "do-not-print", Export: list}
	b := &localBus{retained: map[string]string{}}
	path := filepath.Join(t.TempDir(), "manifest.json")
	x, err := Review(p, path, []Target{{Export: list[0], Device: d, Fields: []Field{{Key: "power", Component: "switch", Writable: true}, {Key: "volume", Component: "number", Writable: true, Max: 40}, {Key: "app", Component: "select", Writable: true, Options: []string{"Movies", "Music"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	return x, b, d, list, path
}
func topic(t *testing.T, b *localBus, ending string) string {
	t.Helper()
	for _, v := range b.watched {
		if strings.HasSuffix(v, ending) {
			return v
		}
	}
	t.Fatalf("no subscription for %s in %v", ending, b.watched)
	return ""
}
func stateTopic(t *testing.T, b *localBus, command string) string {
	t.Helper()
	for key, v := range b.retained {
		if !strings.HasSuffix(key, "/config") {
			continue
		}
		var desc map[string]any
		if err := json.Unmarshal([]byte(v), &desc); err != nil {
			t.Fatal(err)
		}
		if desc["command_topic"] == command {
			return desc["state_topic"].(string)
		}
	}
	t.Fatal("missing discovery command mapping")
	return ""
}
func TestDiscoveryPollAndWithdraw(t *testing.T) {
	x, b, d, _, path := setup(t)
	ctx := context.Background()
	if err := x.Start(ctx, b); err != nil {
		t.Fatal(err)
	}
	keys := maps.Clone(b.retained)
	var ids []string
	for k, v := range keys {
		if strings.Contains(k+v, "do-not-print") || strings.Contains(k, "den") || strings.Contains(k, "#") {
			t.Fatal("private data in topics or state")
		}
		if !strings.HasSuffix(k, "/config") {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(v), &m); err != nil {
			t.Fatal(err)
		}
		if m["unique_id"] == nil || m["device"] == nil || m["availability"] == nil || m["optimistic"] == true {
			t.Fatal(v)
		}
		ids = append(ids, m["unique_id"].(string))
	}
	if len(ids) != 3 || d.observed != 1 {
		t.Fatal("discovery needs one shared read", len(ids), d.observed)
	}
	before := b.sent
	if err := x.Poll(ctx, b); err != nil || b.sent != before || d.observed != 2 {
		t.Fatal("unchanged poll republished state", err)
	}
	if err := x.Receive(ctx, b, Message{Topic: "homeassistant/status", Payload: "online", At: time.Now()}); err != nil || b.sent == before {
		t.Fatal("lost HA birth", err)
	}
	d.values = nil
	if err := x.Poll(ctx, b); err != nil {
		t.Fatal(err)
	}
	if b.retained[strings.TrimSuffix(stateTopic(t, b, topic(t, b, "/power/set")), "state")+"available"] != "offline" {
		t.Fatal("unknown power looked like off")
	}
	if err := x.Shutdown(ctx, b); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("unsafe state file")
	}
	if err := Withdraw(ctx, b, path, "mqtts://broker.example:8883"); err != nil {
		t.Fatal(err)
	}
	if len(b.retained) != 0 {
		t.Fatalf("orphaned topics %v", slices.Collect(maps.Keys(b.retained)))
	}
}

func TestNoReplayAndNoRetargeting(t *testing.T) {
	x, b, d, _, _ := setup(t)
	ctx := context.Background()
	if err := x.Start(ctx, b); err != nil {
		t.Fatal(err)
	}
	power, level, app := topic(t, b, "/power/set"), topic(t, b, "/volume/set"), topic(t, b, "/app/set")
	for _, bad := range []Message{
		{Topic: power, Payload: "ON", Retained: true}, {Topic: power, Payload: "ON", Duplicate: true}, {Topic: power, Payload: "ON", QoS: 1},
		{Topic: power, Payload: "on; setup"}, {Topic: power + "/suffix", Payload: "ON"}, {Topic: strings.Replace(power, "power", "+", 1), Payload: "ON"},
		{Topic: level, Payload: "+1"}, {Topic: level, Payload: "41"}, {Topic: level, Payload: "1.5"}, {Topic: app, Payload: "Movies --args"},
		{Topic: power, Payload: "ON", At: time.Now().Add(-time.Minute)},
	} {
		if err := x.Receive(ctx, b, bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	if d.executed != 0 {
		t.Fatal("ran a refused action")
	}
	d.refuse = true
	if err := x.Receive(ctx, b, Message{Topic: power, Payload: "ON", At: time.Now()}); err == nil || strings.Contains(err.Error(), "do-not-print") {
		t.Fatal("bad refusal", err)
	}
	if b.retained[stateTopic(t, b, power)] != "OFF" {
		t.Fatal("optimistic power")
	}
	d.refuse = false
	if err := x.Receive(ctx, b, Message{Topic: level, Payload: "32", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if b.retained[stateTopic(t, b, level)] != "32" {
		t.Fatal("not observed")
	}
	d.version = "changed"
	if err := x.Receive(ctx, b, Message{Topic: power, Payload: "ON", At: time.Now()}); err == nil || d.executed != 2 {
		t.Fatal("an unreviewed replacement got a command")
	}
	if err := x.Shutdown(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := x.Receive(ctx, b, Message{Topic: power, Payload: "ON", At: time.Now()}); err == nil {
		t.Fatal("accepted offline action")
	}
}

func TestReconnectDropsPastControlAndReconcilesPartialDiscovery(t *testing.T) {
	x, b, d, list, path := setup(t)
	ctx := t.Context()
	profile := Profile{Broker: "mqtts://broker.example:8883", Export: list}
	ts := x.targets
	if err := x.Start(ctx, b); err != nil {
		t.Fatal(err)
	}
	old := topic(t, b, "/power/set")
	keys := maps.Clone(b.retained)
	retry, err := Open(profile, path, ts)
	if err != nil {
		t.Fatal(err)
	}
	if err := retry.Start(ctx, b); err != nil {
		t.Fatal(err)
	}
	if topic(t, b, "/power/set") == old {
		t.Fatal("reused an old subscription")
	}
	if err := retry.Receive(ctx, b, Message{Topic: old, Payload: "ON", At: time.Now()}); err == nil || d.executed != 0 {
		t.Fatal("old session acted")
	}
	for k := range keys {
		if _, ok := b.retained[k]; !ok {
			t.Fatal("device identity was lost on restart")
		}
	}
	d.version = "changed"
	if _, err := Open(profile, path, ts); err == nil {
		t.Fatal("rebound a different TV")
	}
	fresh, err := Review(profile, path, ts)
	if err != nil {
		t.Fatal(err)
	}
	b.failAfter = b.sent + 2
	if err := fresh.Start(ctx, b); err == nil {
		t.Fatal("missed disconnect during replacement")
	}
	if err := Withdraw(ctx, b, path, profile.Broker); err != nil || len(b.retained) != 0 {
		t.Fatalf("abandoned retained topics after failure: %d %v", len(b.retained), err)
	}
}

func TestNoLeaseForUnknownBrokerWrite(t *testing.T) {
	x, b, d, _, _ := setup(t)
	if err := x.Start(t.Context(), b); err != nil {
		t.Fatal(err)
	}
	power := topic(t, b, "/power/set")
	d.values["power"] = "ON"
	b.failAfter = b.sent + 1
	if x.Poll(t.Context(), b) == nil {
		t.Fatal("ignored publish failure")
	}
	if x.Receive(t.Context(), b, Message{Topic: power, Payload: "OFF", At: time.Now()}) == nil || d.executed != 0 {
		t.Fatal("used broken session")
	}
}

func TestChangedDeviceNeedsFreshTopicsAfterRemoval(t *testing.T) {
	x, b, d, list, path := setup(t)
	ctx := t.Context()
	if err := x.Start(ctx, b); err != nil {
		t.Fatal(err)
	}
	d.version = "two"
	reset, err := Review(Profile{Broker: "mqtts://broker.example:8883", Export: list}, path, x.targets)
	if err != nil {
		t.Fatal(err)
	}
	prev := stateTopic(t, b, topic(t, b, "/power/set"))
	if err := reset.Start(ctx, b); err != nil {
		t.Fatal(err)
	}
	if _, ok := b.retained[prev]; ok {
		t.Fatal("previous state was retained for another endpoint")
	}
}

// Single-step helpers for packet tests. Use the same dispatcher as Serve,
// draining observations before inspecting the retained topics.
func (x *Bridge) Start(ctx context.Context, b Bus) error {
	if err := x.start(ctx, b); err != nil {
		return err
	}
	return x.Poll(ctx, b)
}

func (x *Bridge) Poll(ctx context.Context, b Bus) error {
	c := x.cycle(ctx, b)
	c.refreshAll()
	return c.drain()
}

func (x *Bridge) Receive(ctx context.Context, b Bus, m Message) error {
	c := x.cycle(ctx, b)
	err := c.receive(m)
	if e := c.drain(); e != nil {
		return e
	}
	return err
}

func (c *cycle) drain() error {
	defer c.finish()
	for len(c.active) > 0 {
		select {
		case <-c.wake:
			if err := c.publishReady(); err != nil {
				return err
			}
		case <-c.ctx.Done():
			return c.ctx.Err()
		}
	}
	return nil
}

func TestAppOutsideTheListDoesNotDisableTheSelector(t *testing.T) {
	x, b, d, _, _ := setup(t)
	d.values["app"] = "None"
	if err := x.Start(t.Context(), b); err != nil {
		t.Fatal(err)
	}
	k := topic(t, b, "/app/set")
	state := stateTopic(t, b, k)
	if b.retained[state] != "None" || b.retained[strings.TrimSuffix(state, "state")+"available"] != "online" {
		t.Fatal("Home Assistant can't launch an app from another input")
	}
	if x.Receive(t.Context(), b, Message{Topic: k, Payload: "None", At: time.Now()}) == nil || d.executed != 0 {
		t.Fatal("allowed HA's unknown-state marker as an app")
	}
}

type quietScene struct {
	*fixture
	linked *fixture
}

func (s *quietScene) Set(ctx context.Context, field, v string) error {
	s.linked.values["mute"] = "ON"
	return nil
}

func TestSceneUpdatesItsOtherDeviceBeforeTheNextTick(t *testing.T) {
	sandbox(t)
	s := &fixture{version: "bar", values: map[string]string{"mute": "OFF"}}
	v := &fixture{version: "den", values: map[string]string{"power": "ON"}}
	e := []Export{{Kind: "tv", Name: "den"}, {Kind: "speaker", Name: "bar"}, {Kind: "scene", Name: "peace", TV: "den"}}
	targets := []Target{
		{Export: e[0], Device: v, Fields: []Field{{Key: "power", Component: "switch", Writable: true}}},
		{Export: e[1], Device: s, Fields: []Field{{Key: "mute", Component: "switch", Writable: true}}},
		{Export: e[2], Device: &quietScene{&fixture{version: "quiet"}, s}, Fields: []Field{{Key: "activate", Component: "scene", Writable: true}}},
	}
	b := &localBus{retained: map[string]string{}}
	x, err := Review(Profile{Broker: "mqtts://broker.example:8883", Export: e}, t.TempDir()+"/owners", targets)
	if err != nil {
		t.Fatal(err)
	}
	if err := x.Start(t.Context(), b); err != nil {
		t.Fatal(err)
	}
	state := stateTopic(t, b, topic(t, b, "/mute/set"))
	if b.retained[state] != "OFF" {
		t.Fatal("unknown initial state")
	}
	action := Message{Topic: topic(t, b, "/activate/set"), Payload: "PRESS", At: time.Now()}
	if err := x.Receive(t.Context(), b, action); err != nil {
		t.Fatal(err)
	}
	if b.retained[state] != "ON" {
		t.Fatal("scene left the speaker stale")
	}
}
