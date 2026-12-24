package device

import (
	"errors"
	"fmt"
	"slices"
	"syscall"
	"testing"
)

// madeUp registers a kind of TV that no other code knows, with these words, for this test.
func madeUp(t *testing.T, words PairWords) string {
	t.Helper()
	Register("madeup", Kind{PairWords: words})
	t.Cleanup(func() { tvs.forget("madeup") })
	return "madeup"
}

func TestPairCauseOf(t *testing.T) {
	refused := fmt.Errorf("dial: %w", syscall.ECONNREFUSED)
	for name, tc := range map[string]struct {
		err  error
		want PairCause
	}{
		"nothing":                   {nil, PairUnknown},
		"something else":            {errors.New("a page of HTML"), PairUnknown},
		"not paired, and no reason": {Errorf(ErrNotPaired, "not paired"), PairUnknown},
		"refused, and no reason":    {Errorf(ErrRefused, "500 internal error"), PairUnknown},
		"no answer":                 {Errorf(ErrNoAnswer, "timed out"), PairUnknown},
		"No on the TV":              {Wrap(ErrRefused, "pairing refused", ErrPairDenied), PairDenied},
		"nobody answered":           {Wrap(ErrNotPaired, "timed out", ErrPairPromptTimeout), PairUnanswered},
		"the wrong code":            {Wrap(ErrRefused, "", ErrPairCode), PairWrongCode},
		"closed":                    {Wrap(ErrRefused, "", ErrPairClosed), PairClosed},
		"in standby":                {Wrap(ErrUnreachable, "not on", ErrOff), PairStandby},
		"its port refuses":          {Wrap(ErrUnreachable, "not reachable", refused), PairPortShut},
		"standby, its port refuses": {Wrap(ErrUnreachable, "", errors.Join(refused, ErrOff)), PairStandby},
	} {
		if got := PairCauseOf(tc.err); got != tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}

func TestPairFailed(t *testing.T) {
	kind := madeUp(t, PairWords{
		PairDenied:   {Seen: "The TV refused.", Try: "say Yes."},
		PairPortShut: {Seen: "The port refuses.", Likely: "it's asleep.", Try: "turn it on."},
	})
	denied, shut, unknown := Wrap(ErrRefused, "", ErrPairDenied), Wrap(ErrUnreachable, "", syscall.ECONNREFUSED), Errorf(ErrNoAnswer, "")
	vpn := Way{Silent: true, Through: "wg0", Home: "wlan0"}
	deniedSays := []string{"The TV refused.", "Try: say Yes."}
	shutSays := []string{"The port refuses.", "Likely: it's asleep.", "Try: turn it on."}
	for name, tc := range map[string]struct {
		kind string
		err  error
		way  Way
		want []string
	}{
		"a fact has no Likely":    {kind, denied, Way{}, deniedSays},
		"a guess says it's one":   {kind, shut, Way{}, shutSays},
		"a cause without words":   {kind, Wrap(ErrRefused, "", ErrPairClosed), Way{}, nil},
		"no cause":                {kind, unknown, Way{}, nil},
		"a kind without words":    {"nobody", denied, Way{}, nil},
		"silent, by the home way": {kind, unknown, Way{Silent: true, Through: "wlan0", Home: "wlan0"}, nil},
		// Some reach their TV through a VPN on purpose: the way alone says nothing
		"a VPN, and it said No":           {kind, denied, vpn, deniedSays},
		"a VPN, and its port refuses":     {kind, shut, vpn, shutSays},
		"a VPN, and it answers":           {kind, unknown, Way{Through: "wg0", Home: "wlan0"}, nil},
		"a VPN, away from the TV's home":  {kind, unknown, Way{Silent: true, Through: "wg0"}, nil},
		"silent, and the way isn't known": {kind, unknown, Way{Silent: true}, nil},
		"a VPN, and nothing answers at all": {kind, unknown, vpn, []string{"Traffic to this TV goes through wg0, not wlan0.",
			"Likely: the VPN is in the way.", "Try: turn off the VPN on wg0 and run it again."}},
	} {
		if got := PairFailed(tc.kind, tc.err, func() Way { return tc.way }); !slices.Equal(got, tc.want) {
			t.Errorf("%s:\ngot  %q\nwant %q", name, got, tc.want)
		}
	}
}

// The way is looked up only when nothing else says why, and may be left out.
func TestPairFailed_AsksTheWayOnlyWhenItMust(t *testing.T) {
	kind := madeUp(t, PairWords{PairDenied: {Seen: "The TV refused.", Try: "say Yes."}})
	asked := 0
	way := func() Way { asked++; return Way{} }
	PairFailed(kind, Wrap(ErrRefused, "", ErrPairDenied), way)
	if asked != 0 {
		t.Error("asked, though the TV had said No")
	}
	PairFailed(kind, errors.New("?"), way)
	if asked != 1 {
		t.Errorf("asked %d times", asked)
	}
	if got := PairFailed(kind, errors.New("?"), nil); got != nil {
		t.Errorf("without a way: %q", got)
	}
}

func TestNothingAnswered(t *testing.T) {

	want := []string{"Nothing answered on this network.",
		"Likely: the TV is off, or this is a guest network or a router that keeps devices apart.",
		"Try: turn the TV on and use the same Wi-Fi as the TV."}
	if got := NothingAnswered(); !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}
