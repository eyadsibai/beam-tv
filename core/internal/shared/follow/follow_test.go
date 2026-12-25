package follow

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/shared/route"
)

func TestUse(t *testing.T) {
	failed := errors.New("failed after something was sent")
	for name, tc := range map[string]struct {
		answers bool
		found   string
		saysAt  map[string]error // what use says, by address
		off     bool
		used    []string
		looked  int
		want    error
	}{
		"it answers":                       {answers: true, found: "new", used: []string{"saved"}},
		"it answers and fails":             {answers: true, found: "new", saysAt: map[string]error{"saved": failed}, used: []string{"saved"}, want: failed},
		"another there, found":             {answers: true, found: "new", saysAt: map[string]error{"saved": ErrAnother}, used: []string{"saved", "new"}, looked: 1},
		"another there, found, fails":      {answers: true, found: "new", saysAt: map[string]error{"saved": ErrAnother, "new": failed}, used: []string{"saved", "new"}, looked: 1, want: failed},
		"another there, not found":         {answers: true, saysAt: map[string]error{"saved": ErrAnother}, used: []string{"saved"}, looked: 1, want: ErrAnother},
		"another there, found there again": {answers: true, found: "saved", saysAt: map[string]error{"saved": ErrAnother}, used: []string{"saved"}, looked: 1, want: ErrAnother},
		"another there, the search off":    {answers: true, found: "new", saysAt: map[string]error{"saved": ErrAnother}, off: true, used: []string{"saved"}, want: ErrAnother},
		"silent, found":                    {found: "new", used: []string{"new"}, looked: 1},
		"silent, found, another after all": {found: "new", saysAt: map[string]error{"new": ErrAnother}, used: []string{"new"}, looked: 1, want: ErrAnother},
		"silent, not found":                {used: []string{"saved"}, looked: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("BEAM_NO_DISCOVERY", "0")
			if tc.off {
				t.Setenv("BEAM_NO_DISCOVERY", "1")
			}
			var used []string
			looked := 0
			w := Way{Saved: "saved", Answers: func() bool { return tc.answers },
				Find: func(context.Context) string { looked++; return tc.found }}
			err := w.Use(context.Background(), func(host string) error { used = append(used, host); return tc.saysAt[host] })
			if err != tc.want || !slices.Equal(used, tc.used) || looked != tc.looked {
				t.Errorf("used %q, looked %d times, %v", used, looked, err)
			}
		})
	}
}

// Without a way to look, only the saved address is used.
func TestUseWithoutFind(t *testing.T) {
	t.Setenv("BEAM_NO_DISCOVERY", "0")
	for _, says := range []error{nil, ErrAnother} {
		for _, answers := range []bool{true, false} {
			n := 0
			err := Way{Saved: "saved", Answers: func() bool { return answers }}.Use(context.Background(), func(host string) error {
				n++
				return says
			})
			if n != 1 || err != says {
				t.Errorf("answers %v: used %d times, %v", answers, n, err)
			}
		}
	}
}

// A command that was stopped goes nowhere else.
func TestUseStopped(t *testing.T) {
	t.Setenv("BEAM_NO_DISCOVERY", "0")
	ctx, stop := context.WithCancel(context.Background())
	var used []string
	use := func(host string) error { used = append(used, host); return ErrAnother }
	w := Way{Saved: "saved", Answers: func() bool { return true }, Find: func(context.Context) string { stop(); return "new" }}
	if err := w.Use(ctx, use); !errors.Is(err, context.Canceled) || !slices.Equal(used, []string{"saved"}) {
		t.Errorf("used %q, %v", used, err)
	}
	w.Find = func(context.Context) string { t.Error("looked after it was stopped"); return "" }
	if err := w.Use(ctx, use); !errors.Is(err, ErrAnother) {
		t.Errorf("%v", err)
	}
}

func TestRemoteStaysPut(t *testing.T) {
	t.Setenv(route.Selected, "den.tail.example")
	w := Way{Saved: "den.tail.example", Answers: func() bool { t.Fatal("extra probe"); return false }, Find: func(context.Context) string { t.Fatal("tried to relocate"); return "" }}
	calls := 0
	err := w.Use(context.Background(), func(host string) error {
		calls++
		if host != w.Saved {
			t.Fatal(host)
		}
		return ErrAnother
	})
	if calls != 1 || err != ErrAnother {
		t.Fatalf("%d %v", calls, err)
	}
}
