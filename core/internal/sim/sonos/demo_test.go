//go:build linux || darwin

package sonos

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestDemoSonosRoutes(t *testing.T) {
	s := sonosOn(t, Options{Host: "127.0.0.1", Port: FreePort, Demo: true})
	if status, _, _ := ask(t, s, "GET", "/_sim/state", "", ""); status != 404 {
		t.Fatal("demo exposes test state")
	}
	if status, _, _ := ask(t, s, "POST", "/_sim/set", "", `{"volume":99}`); status != 404 {
		t.Fatal("demo exposes test mutation")
	}
	if status, _, _ := ask(t, s, "POST", "//_sim/set", "", `{"volume":99}`); status != 404 {
		t.Fatal("normalized test mutation route is accessible")
	}
	if s.State().Volume != 25 {
		t.Fatal("test endpoint changed demo speaker")
	}
	if status, out := soapCall(t, s, "RenderingControl", "SetRelativeVolume", master+"<Adjustment>5</Adjustment>"); status != 200 || out["NewVolume"] != "30" {
		t.Fatal("normal speaker action failed")
	}
	// Event subscriptions can cause outbound callbacks; the first demo only polls.
	req, _ := http.NewRequest("SUBSCRIBE", "http://"+s.Host()+":"+strconv.Itoa(s.Port())+"/MediaRenderer/AVTransport/Event", nil)
	req.Header.Set("CALLBACK", "<http://127.0.0.1:9/event>")
	req.Header.Set("NT", "upnp:event")
	req.Header.Set("TIMEOUT", "Second-30")
	resp, err := (&http.Client{Timeout: time.Second, Transport: &http.Transport{}}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 404 || strings.TrimSpace(resp.Header.Get("SID")) != "" {
		t.Fatal("demo accepted event subscription")
	}
}

func TestDemoSonosRejectsNonCanonicalHost(t *testing.T) {
	for _, host := range []string{"192.0.2.1", "localhost", "::ffff:127.0.0.1"} {
		s, err := Start(Options{Host: host, Demo: true})
		if err == nil {
			s.Close()
			t.Fatalf("unsafe demo host accepted: %s", host)
		}
	}
}
