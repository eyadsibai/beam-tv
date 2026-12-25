package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/mqtt"
	rundir "github.com/eyadsibai/rimokon/core/internal/shared/runtime"
)

// caster is a stand-in for the service that casts: what it plays, and what it was told.
type fakeCaster struct {
	sync.Mutex
	handle string
	told   []string
	slow   chan struct{} // while it's open, a watcher waits
	asked  chan struct{}
}

func casting(t *testing.T, at string) *fakeCaster {
	t.Helper()
	l, err := net.Listen("unix", at)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	f := &fakeCaster{asked: make(chan struct{}, 20)}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				line, _ := bufio.NewReader(c).ReadBytes('\n')
				var req struct {
					Cmd  string
					Opts map[string]any
				}
				if json.Unmarshal(line, &req) != nil {
					return
				}
				f.Lock()
				handle, slow := f.handle, f.slow
				if req.Cmd != "watch-cast" {
					f.told = append(f.told, fmt.Sprint(req.Opts["verb"], " ", req.Opts["handle"]))
				}
				f.Unlock()
				if req.Cmd == "watch-cast" {
					f.asked <- struct{}{}
					if slow != nil {
						<-slow
					}
				}
				fmt.Fprintf(c, `{"ok":true,"handle":%q,"playing":"playing","position":5,"duration":60,"title":"private title","src":"/home/private/film"}`+"\n", handle)
			}()
		}
	}()
	return f
}

func (f *fakeCaster) set(handle string, slow chan struct{}) {
	f.Lock()
	defer f.Unlock()
	f.handle, f.slow = handle, slow
}

func (f *fakeCaster) all() []string {
	f.Lock()
	defer f.Unlock()
	return slices.Clone(f.told)
}

// bridgeBus is a broker connection within the test.
type bridgeBus struct {
	sync.Mutex
	topics   []string
	values   map[string]string
	messages chan mqtt.Message
	lost     chan struct{}
}

func (b *bridgeBus) Publish(_ context.Context, topic, value string, _ bool) error {
	b.Lock()
	defer b.Unlock()
	b.values[topic] = value
	return nil
}

func (b *bridgeBus) Subscribe(_ context.Context, topics []string) error {
	b.Lock()
	defer b.Unlock()
	b.topics = topics
	return nil
}

func (b *bridgeBus) Messages() <-chan mqtt.Message { return b.messages }

func (b *bridgeBus) Lost() <-chan struct{} { return b.lost }

func (b *bridgeBus) Close() {}

func (b *bridgeBus) has(end, value string) bool {
	b.Lock()
	defer b.Unlock()
	for topic, v := range b.values {
		if strings.HasSuffix(topic, end) && v == value {
			return true
		}
	}
	return false
}

func (b *bridgeBus) press(t *testing.T, end string) {
	t.Helper()
	b.Lock()
	i := slices.IndexFunc(b.topics, func(topic string) bool { return strings.HasSuffix(topic, end) })
	if i < 0 {
		b.Unlock()
		t.Fatal("no topic for", end)
	}
	topic := b.topics[i]
	b.Unlock()
	b.messages <- mqtt.Message{Topic: topic, Payload: "PRESS", At: time.Now()}
	b.messages <- mqtt.Message{} // taken when the first one is done
}

func eventually(t *testing.T, what string, is func() bool) {
	t.Helper()
	for end := time.Now().Add(8 * time.Second); !is(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("never:", what)
		}
	}
}

// "Stop" is for the film that Home Assistant shows. A look at the TV that's still under way
// changes neither what the button is for, nor whether it works.
func TestMQTTStopIsForTheFilmThatWasShown(t *testing.T) {
	sandbox(t, "[tv.den]\nkind='lg'\nhost='127.0.0.1'\n")
	run, err := os.MkdirTemp("", "") // short enough for a socket
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	t.Setenv("XDG_RUNTIME_DIR", run)
	dir, err := rundir.Dir("cast")
	if err != nil {
		t.Fatal(err)
	}
	caster := casting(t, filepath.Join(dir, "control.sock"))
	caster.set("film-a", nil)
	export := mqtt.Export{Kind: "tv", Name: "den"}
	p := mqtt.Profile{Broker: "mqtts://broker.example:8883", Export: []mqtt.Export{export}}
	bridge, err := mqtt.Review(p, filepath.Join(t.TempDir(), "discovery.json"), exported(t, export))
	if err != nil {
		t.Fatal(err)
	}
	bus := &bridgeBus{values: map[string]string{}, messages: make(chan mqtt.Message), lost: make(chan struct{})}
	ctx, stop := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- bridge.Serve(ctx, bus, time.Minute) }()
	defer func() { stop(); <-served }()
	eventually(t, "the cast shown", func() bool { return bus.has("/cast/state", "playing") })
	<-caster.asked
	bus.Lock()
	for topic, value := range bus.values {
		for _, private := range []string{"film-a", "private", "127.0.0.1"} {
			if strings.Contains(topic+value, private) {
				t.Errorf("%s went to the broker: %s %s", private, topic, value)
			}
		}
	}
	bus.Unlock()

	// Another film starts, and the bridge has begun to look when "Stop" comes
	slow := make(chan struct{})
	defer close(slow)
	caster.set("film-b", slow)
	bus.messages <- mqtt.Message{Topic: "homeassistant/status", Payload: "online", At: time.Now()}
	<-caster.asked
	bus.press(t, "/stop_cast/set")
	if got := caster.all(); !slices.Equal(got, []string{"stop film-a"}) {
		t.Errorf("told the caster %q, not to stop the film shown", got)
	}
}

// With no runtime folder there's no caster, whatever is called control.sock in the folder that
// this runs from.
func TestMQTTNeverTalksToASocketInTheCurrentFolder(t *testing.T) {
	sandbox(t, "[tv.den]\nkind='lg'\nhost='127.0.0.1'\n")
	t.Chdir(t.TempDir())
	casting(t, "control.sock").set("not-ours", nil)
	d := exported(t, mqtt.Export{Kind: "tv", Name: "den"})[0].Device
	if got := d.Observe(t.Context()); got["cast"] != "" {
		t.Error("a stranger's socket was asked:", got)
	}
}
