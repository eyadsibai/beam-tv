package contract

import (
	"strings"
	"testing"
	"time"
)

// A wait that ends in vain says what the programs still running have written: that's often why.
func TestWithinSaysWhatStillRuns(t *testing.T) {
	t.Parallel()
	h := New(t)
	said := failures(t, h, func(h *Home) {
		h.Script("echo over").Wait()
		p := h.With("A=b").Script("echo loading; echo 'no answer yet' >&2; read x")
		h.Until("its words", func() bool { return p.Out() != "" && p.Err() != "" })
		h.Within(10*time.Millisecond, "the picture", func() bool { return false })
	})
	for _, want := range []string{"waited 10ms for the picture", `"loading\n"`, `"no answer yet\n"`} {
		if !strings.Contains(said, want) {
			t.Errorf("no %q in %q", want, said)
		}
	}
	if strings.Contains(said, "over") {
		t.Errorf("one that has ended is there too: %q", said)
	}
}
