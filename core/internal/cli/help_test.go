package cli

import (
	"os"
	"slices"
	"strings"
	"testing"
)

// beam help is the bash beam's opening comment, while there's a bash beam: its second line to
// set -euo, without the comment marks (its usage(), a sed).
func TestHelpIsTheBashBeams(t *testing.T) {
	src, err := os.ReadFile("../../../.local/bin/beam")
	if err != nil {
		t.Skip("the bash beam isn't here:", err)
	}
	var want strings.Builder
	for _, l := range strings.Split(string(src), "\n")[1:] {
		if strings.HasPrefix(l, "set -euo") {
			break
		}
		if strings.HasPrefix(l, "#") {
			l = strings.TrimPrefix(strings.TrimPrefix(l, "#"), " ")
		}
		want.WriteString(l + "\n")
	}
	if helpText != want.String() {
		t.Errorf("help.txt isn't the bash beam's help; make it again:\n" +
			`  sed -n '2,/^set -euo/{/^set -euo/d;s/^# \{0,1\}//;p;}' .local/bin/beam >core/internal/cli/help.txt`)
	}
}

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
