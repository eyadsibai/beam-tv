package heos

import (
	"context"
	"strconv"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

// The id is the player's at the address, whichever one the settings have commands go to.
func TestID(t *testing.T) {
	for name, tc := range map[string]struct {
		reply string
		id    string
		said  bool
	}{
		"its own":         {players(`[{"name": "Attic", "pid": 7, "ip": "192.0.2.9"}, {"name": "Den", "pid": -1234, "ip": "127.0.0.1"}]`), "-1234", true},
		"the only one":    {players(`[{"name": "Den", "pid": "5"}]`), "5", true},
		"none is there":   {players(`[{"name": "Attic", "pid": 7, "ip": "192.0.2.9"}, {"name": "Den", "pid": 8, "ip": "192.0.2.8"}]`), "", true},
		"no players":      {players(`[]`), "", false},
		"it refuses":      {refusal("get_players", "eid=13&text=busy"), "", false},
		"it isn't a HEOS": {"HTTP/1.1 400\r\n", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			s := serve(t, map[string]string{"get_players": tc.reply})
			c := device.SpeakerConfig{Host: "127.0.0.1", Fields: map[string]string{"port": strconv.Itoa(s.port), "pid": "99"}}
			if id, said := ID(context.Background(), c); id != tc.id || said != tc.said {
				t.Errorf("%q, %v", id, said)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if len(s.calls) != 1 {
				t.Errorf("it was sent %q", s.calls)
			}
		})
	}
	if id, said := ID(context.Background(), device.SpeakerConfig{Host: "127.0.0.1", Fields: map[string]string{"port": "none"}}); id != "" || said {
		t.Errorf("a port that isn't one: %q, %v", id, said)
	}
}
