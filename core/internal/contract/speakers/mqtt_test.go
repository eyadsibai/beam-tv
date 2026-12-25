//go:build linux || darwin

package speakers

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
	"github.com/eyadsibai/rimokon/core/internal/sim/mqtt"
)

func TestMQTTOnlyAdvertisesTheSelectedSimulator(t *testing.T) {
	h := newSpeakers(t)
	h.ConfigTOML(strings.Join(h.speakerLines(), "\n"))
	broker, err := mqtt.Start()
	must(t, err)
	defer broker.Close()
	// Review is offline. Only start listening for a connection after it returns.
	path := naming.Path(h.Path("config"))
	h.File(filepath.Join("config", filepath.Base(path), "mqtt.json"), fmt.Sprintf(`{"broker":"mqtt://%s","local_plaintext":true,"username":"owner","password":"do-not-print","export":[{"kind":"speaker","name":"arc"}]}`, broker.Addr()), 0600)
	h.Beam("mqtt", "review").DidMatch("(?s).*approved speaker arc.*", "")
	go broker.Serve()
	child := h.Start("mqtt")
	timeout := time.NewTimer(15 * time.Second)
	defer timeout.Stop()
	configSeen, levelSeen := false, false
	for {
		select {
		case err := <-broker.Done:
			t.Fatal("broker stopped before discovery", err)
		case <-timeout.C:
			t.Fatal("bridge did not complete discovery")
		case p := <-broker.In:
			if strings.Contains(string(p.Payload), "do-not-print") || strings.Contains(string(p.Payload), loopback) {
				t.Fatal("profile leaked into discovery")
			}
			if strings.HasSuffix(p.TopicName, "/config") {
				var d struct {
					Device  struct{ Name string }
					Command string `json:"command_topic"`
				}
				must(t, json.Unmarshal(p.Payload, &d))
				if d.Device.Name != "arc" {
					t.Fatal("advertised a different speaker")
				}
				if strings.HasSuffix(p.TopicName, "_volume/config") && d.Command != "" {
					configSeen = true
				}
			}
			if strings.HasSuffix(p.TopicName, "/volume/state") && string(p.Payload) == "25" {
				levelSeen = true
			}
			if strings.HasSuffix(p.TopicName, "/available") && strings.Count(p.TopicName, "/") == 2 && string(p.Payload) == "online" {
				if !configSeen || !levelSeen {
					t.Fatal("online without discovery and observed speaker level")
				}
				child.Signal(syscall.SIGTERM)
				child.Wait().WantMatch(0, "", "(rimokon|beam) mqtt: connected, sharing arc\n")
				must(t, <-broker.Done)
				if h.sonos.State().Volume != 25 {
					t.Fatal("poll changed volume")
				}
				return
			}
		}
	}
}
