package cli

import (
	"testing"
	"time"
)

func TestVideoTimestamp(t *testing.T) {
	for _, test := range []struct {
		when time.Time
		want float64
	}{
		{time.Unix(-1, 250_000_000), -0.75},
		{time.Unix(5, 125_000_000), 5.125},
		{time.Date(2300, 1, 1, 0, 0, 0, 250_000_000, time.UTC), 10_413_792_000.25},
	} {
		if got := videoTimestamp(test.when); got != test.want {
			t.Errorf("mtime at %s = %.9f, want %.9f", test.when, got, test.want)
		}
	}
}
