//go:build linux || darwin

package contract

import (
	"math"
	"testing"
	"time"
)

// However long RIMOKON_CONTRACT_QUESTION_WAIT says, the questions' time is long, not negative: a
// product past the largest duration would give a run no time at all.
func TestQuestionsTime(t *testing.T) {
	for _, c := range []struct {
		n    int
		each time.Duration
		want time.Duration
	}{
		{0, time.Minute, 0},
		{3, time.Minute, 3 * time.Minute},
		{3, math.MaxInt64 / 2, questionsMax},
		{2, math.MaxInt64, questionsMax},
		{1 << 40, time.Hour, questionsMax},
	} {
		if got := questionsTime(c.n, c.each); got != c.want {
			t.Errorf("%d questions of %v: %v, want %v", c.n, c.each, got, c.want)
		}
	}
	if limit+questionsMax <= 0 {
		t.Error("a run's limit with the most the questions may take is past the largest duration")
	}
}
