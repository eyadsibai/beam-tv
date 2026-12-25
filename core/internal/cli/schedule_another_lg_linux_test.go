package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/schedule"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
	simlg "github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

// Another LG at the saved address gets no scheduled command, and isn't shown the saved key (#187):
// a schedule names the address, but the key is the saved TV's.
func TestScheduleGivesAnotherLGNothing(t *testing.T) {
	for name, words := range map[string]string{"mute": "mute", "volume": "vol 30", "off": "off", "app": "app netflix", "play": "play"} {
		t.Run(name, func(t *testing.T) {
			sleepHome(t, strings.Replace(scheduleConfig, "host = '127.0.0.80'\n", "host = '127.0.0.80'\nmac = '02:00:00:00:00:0a'\n", 1))
			tv, err := simlg.Start(simlg.Options{Host: "127.0.0.80"})
			if err != nil {
				t.Fatal(err)
			}
			defer tv.Close()
			key := pair.Path("lg", "living", "client-key")
			if err := config.WritePrivate(key, []byte("saved-key")); err != nil {
				t.Fatal(err)
			}
			// The neighbour table has the other TV's MAC address
			ip := "#!/bin/sh\necho \"$3 dev lan0 lladdr " + simlg.DefaultMAC + " REACHABLE\"\n"
			if err := os.WriteFile(filepath.Join(os.Getenv("PATH"), "ip"), []byte(ip), 0o700); err != nil {
				t.Fatal(err)
			}
			s, err := config.Settings()
			if err != nil {
				t.Fatal(err)
			}
			plan, err := compileSchedule(s, schedule.Selection{}, append([]string{"-t", "=living"}, strings.Fields(words)...))
			if err != nil {
				t.Fatal(err)
			}
			before := tv.State()
			if err := runSchedulePlan(t.Context(), plan); err == nil {
				t.Error("the action succeeded")
			}
			if after := tv.State(); after.Registrations != before.Registrations || after.Prompts != before.Prompts ||
				after.Muted != before.Muted || after.Volume != before.Volume || after.Power != before.Power {
				t.Errorf("the other TV was %+v, and is %+v", before, after)
			}
			if got, _ := pair.Load(key); got != "saved-key" {
				t.Errorf("the saved key is now %q", got)
			}
		})
	}
}
