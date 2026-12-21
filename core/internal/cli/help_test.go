package cli

import (
	"os"
	"slices"
	"testing"
)

func TestSleepFiring(t *testing.T) {
	for _, c := range []struct {
		firing     string
		args, want []string
	}{
		{"1", []string{"-t", "living", "tv", "off"}, []string{"--sleep-timer", "off", "living"}},
		{"", []string{"-t", "living", "tv", "off"}, []string{"-t", "living", "tv", "off"}}, // not a timer's
		{"1", []string{"-t", "living", "tv", "on"}, []string{"-t", "living", "tv", "on"}},  // nor anything else
		{"1", []string{"--tv", "living", "tv", "off"}, []string{"--tv", "living", "tv", "off"}},
		{"1", []string{"-t", "living", "tv", "off", "x"}, []string{"-t", "living", "tv", "off", "x"}},
	} {
		t.Setenv("BEAM_SLEEP_FIRING", c.firing)
		if got := sleepFiring(c.args); !slices.Equal(got, c.want) {
			t.Errorf("BEAM_SLEEP_FIRING=%q %q: %q, want %q", c.firing, c.args, got, c.want)
		}
		if _, set := os.LookupEnv("BEAM_SLEEP_FIRING"); set {
			t.Errorf("BEAM_SLEEP_FIRING=%q is still set", c.firing)
		}
	}
}
