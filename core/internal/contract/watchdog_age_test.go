//go:build linux || darwin

package contract

import (
	"testing"
	"time"
)

func TestAgeFromUptime(t *testing.T) {
	for _, tc := range []struct {
		name   string
		ticks  uint64
		uptime string
		want   time.Duration
	}{
		// Linux reports both values in centiseconds. A process that starts in
		// the uptime's current tick has age zero, never a fractional negative age.
		{"same tick near boot", 201, "2.01 0.00\n", 0},
		{"same tick after two minutes", 12801, "128.01 83.22\n", 0},
		{"same tick after seventeen minutes", 102407, "1024.07 791.20\n", 0},
		{"same tick after four hours", 1638401, "16384.01 11233.90\n", 0},
		{"one tick old", 102407, "1024.08 791.20\n", 10 * time.Millisecond},
		{"just below the exec threshold", 100, "2.99 0.00\n", execTime - 10*time.Millisecond},
		{"at the exec threshold", 100, "3.00 0.00\n", execTime},
		{"just above the exec threshold", 100, "3.01 0.00\n", execTime + 10*time.Millisecond},
		{"older process", 720000, "10800.25 3000.00\n", time.Hour + 250*time.Millisecond},
		{"long-running host", 9999999999, "100000000.00 0.00\n", 10 * time.Millisecond},
		{"empty uptime", 201, "", 0},
		{"malformed uptime", 201, "unknown 0.00\n", 0},
		{"duration units instead of seconds", 201, "1m2 0.00\n", 0},
		{"negative uptime", 201, "-1.00 0.00\n", 0},
		{"NaN uptime", 201, "NaN 0.00\n", 0},
		{"unrepresentable uptime", 201, "10000000000.00 0.00\n", 0},
		{"unrepresentable ticks", ^uint64(0), "2.01 0.00\n", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ageFromUptime(tc.ticks, []byte(tc.uptime)); got != tc.want {
				t.Errorf("%d ticks at uptime %q: age %v, want %v", tc.ticks, tc.uptime, got, tc.want)
			}
		})
	}
}
