package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
)

// A receiver gives no id, so setup goes by the neighbour table: only the same MAC address is the same receiver.
func TestSetupKnowsAReceiverByItsMACAddress(t *testing.T) {
	const was, is, its, other = "192.0.2.21", "192.0.2.22", "02:00:00:00:00:51", "02:00:00:00:00:52"
	den := func(host string) string { return "[speaker.den]\nkind = 'denon-avr'\nhost = '" + host + "'\n" }
	den2 := "[speaker.den2]\nkind = 'denon-avr'\nhost = '" + is + "'\n"
	const moved = "'den' has another address now: " + is + " (it was " + was + ")\n"
	for name, c := range map[string]struct {
		at, mac, conf, says string
	}{
		"moved":                              {is, its, den(is), moved},
		"another elsewhere":                  {is, other, den(was) + den2, "saved speaker 'den' wasn't found; keeping it\n"},
		"one elsewhere that can't be told":   {is, "", den(was) + den2, "saved speaker 'den' wasn't found; keeping it\n"},
		"there":                              {was, its, den(was), ""},
		"another at its address, and no yes": {was, other, den(was), ""},
	} {
		t.Run(name, func(t *testing.T) {
			setupBox(t, den(was), discover.Device{IP: c.at, Kind: "denon-avr", Name: "Den"})
			neighbour := "exit 1"
			if c.mac != "" {
				neighbour = fmt.Sprintf("[ \"$3\" = %s ] && echo \"$3 dev lan0 lladdr %s REACHABLE\"", c.at, c.mac)
			}
			if err := os.WriteFile(filepath.Join(os.Getenv("PATH"), "ip"), []byte("#!/bin/sh\n"+neighbour+"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			known := filepath.Join(config.StateDir(), "known", "denon-avr.den.json")
			who := `{"host":"` + was + `","mac":"` + its + `","id":""}`
			if err := config.WritePrivate(known, []byte(who)); err != nil {
				t.Fatal(err)
			}
			_, out, errs, _ := runBeam(t, "setup")
			if configNow(t) != c.conf || !strings.Contains(out+errs, c.says) || c.says != moved && strings.Contains(out, "has another address now") {
				t.Errorf("the config:\n%s\n%s%s", configNow(t), out, errs)
			}
			if now, err := os.ReadFile(known); c.at == was && (err != nil || string(now) != who) {
				t.Errorf("known as %s, %v", now, err)
			}
		})
	}
}
