package device

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// keyed is an output with only volume keys: each press goes the next of steps further (the last one
// again after that), and says so unless it's press number silent.
type keyed struct {
	level   int
	unknown bool
	steps   []int
	silent  int
	pressed func(n int)
	levels  []int // after each press
}

func (k *keyed) Volume(context.Context) (Volume, error) {
	return Volume{Level: k.level, Known: !k.unknown}, nil
}

func (k *keyed) VolumeUp(context.Context, int) (Volume, error) {
	n := len(k.levels)
	k.level += k.steps[min(n, len(k.steps)-1)]
	k.levels = append(k.levels, k.level)
	if k.pressed != nil {
		k.pressed(n + 1)
	}
	return Volume{Level: k.level, Known: n+1 != k.silent}, nil
}

const keyCaps = `
[tv.den]
kind = "androidtv"
host = "127.0.0.2"
[volume_limits]
timezone = "UTC"
[volume_limits.tv.den]
quiet_hours = [{from="00:00", to="12:00", max=MAX}, {from="12:00", to="00:00", max=MAX}]
`

// Within a limit, volume keys are pressed one at a time and the level is read after each: never
// past the limit, for a moment either, whatever one press does (#789).
func TestVolumeKeysWithinALimit(t *testing.T) {
	limit := func(t *testing.T, max string) { volumePolicyHome(t, strings.ReplaceAll(keyCaps, "MAX", max)) }
	up, to := VolumeChange{Step: 1}, func(n int) VolumeChange { return VolumeChange{To: n} }
	for _, tc := range []struct {
		name   string
		change VolumeChange
		tv     keyed
		levels []int
		err    string // "" for none
	}{
		{"up", up, keyed{level: 5, steps: []int{1}}, []int{6}, ""},
		{"three up", VolumeChange{Step: 3}, keyed{level: 5, steps: []int{2}}, []int{7, 9, 11}, ""},
		{"up, just enough room", up, keyed{level: 40, steps: []int{10}}, []int{50}, ""},
		{"up, too near", up, keyed{level: 41, steps: []int{1}}, nil, "volume limit is 50 right now, and the volume is 41"},
		{"up, at the limit", up, keyed{level: 50, steps: []int{1}}, nil, "volume limit is 50 right now"},
		{"up, no level", up, keyed{unknown: true, steps: []int{1}}, nil, "without a known level"},
		{"to a level", to(10), keyed{level: 5, steps: []int{1}}, []int{6, 7, 8, 9, 10}, ""},
		{"to a level that steps of 2 miss", to(10), keyed{level: 5, steps: []int{2}}, []int{7, 9}, ""},
		{"to the limit, steps of 1", to(50), keyed{level: 40, steps: []int{1}}, []int{41, 42, 43, 44, 45, 46, 47, 48, 49}, ""},
		{"to the limit, steps of 2", to(50), keyed{level: 40, steps: []int{2}}, []int{42, 44, 46, 48}, ""},
		{"to the limit, steps of 7", to(50), keyed{level: 5, steps: []int{7}}, []int{12, 19, 26, 33, 40}, ""},
		{"the largest step counts", to(50), keyed{level: 30, steps: []int{1, 2, 4, 1}}, []int{31, 33, 37, 38, 39, 40, 41, 42, 43}, ""},
		{"past the limit", to(51), keyed{level: 5, steps: []int{1}}, nil, "volume limit is 50 right now"},
		{"the first press goes too far", to(50), keyed{level: 5, steps: []int{11}}, []int{16}, "from 5 to 16, further than the 10 allowed for"},
		{"one step goes too far", up, keyed{level: 40, steps: []int{25}}, []int{65}, "from 40 to 65, further than the 10 allowed for"},
		{"a later press goes too far", to(50), keyed{level: 5, steps: []int{2, 5}}, []int{7, 12}, "from 7 to 12, further than the 4 allowed for"},
		{"no report after the first", to(50), keyed{level: 5, steps: []int{1}, silent: 1}, []int{6}, "no louder level was reported in time"},
		{"no report after the third", to(50), keyed{level: 5, steps: []int{1}, silent: 3}, []int{6, 7, 8}, "no louder level was reported in time"},
		{"as loud as it goes", to(20), keyed{level: 5, steps: []int{2, 2, 0}}, []int{7, 9, 9}, ""},
		{"it got quieter", to(20), keyed{level: 5, steps: []int{2, -4}}, []int{7, 3}, "no louder level was reported in time"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			limit(t, "50")
			reached, err := raiseWith(t, t.Context(), tc.change, &tc.tv)
			wantKeyed(t, &tc.tv, tc.levels, err, tc.err)
			if err == nil && reached != tc.tv.level {
				t.Errorf("it says %d, and the TV is at %d", reached, tc.tv.level)
			}
		})
	}
	t.Run("the limit goes down meanwhile", func(t *testing.T) {
		limit(t, "50")
		tv := keyed{level: 5, steps: []int{1}, pressed: func(n int) {
			if n == 3 {
				limit(t, "12")
			}
		}}
		_, err := raiseWith(t, t.Context(), to(40), &tv)
		wantKeyed(t, &tv, []int{6, 7, 8}, err, "volume limit is 12 right now")
	})
	t.Run("the limit ends meanwhile", func(t *testing.T) {
		limit(t, "50")
		tv := keyed{level: 38, steps: []int{4}, silent: 2, pressed: func(n int) {
			if n == 1 {
				volumePolicyHome(t, "[tv.den]\nkind = 'androidtv'\nhost = '127.0.0.2'\n[volume_limits]\ntimezone = 'UTC'\n")
			}
		}}
		_, err := raiseWith(t, t.Context(), to(50), &tv)
		wantKeyed(t, &tv, []int{42, 46}, err, "no louder level was reported in time")
		if err != nil && strings.Contains(err.Error(), "limit") {
			t.Errorf("%v: there's no limit any more", err)
		}
	})
	t.Run("louder than it looked", func(t *testing.T) {
		limit(t, "50")
		tv := keyed{level: 20, steps: []int{1}}
		reached, err := raiseFrom(t, t.Context(), 5, to(10), &tv)
		wantKeyed(t, &tv, nil, err, "")
		if reached != 20 {
			t.Errorf("it says %d, want the TV's 20", reached)
		}
	})
	t.Run("stopped", func(t *testing.T) {
		limit(t, "50")
		ctx, stop := context.WithCancel(t.Context())
		tv := keyed{level: 5, steps: []int{1}, pressed: func(n int) {
			if n == 2 {
				stop()
			}
		}}
		if _, err := raiseWith(t, ctx, to(40), &tv); !errors.Is(err, context.Canceled) || len(tv.levels) != 2 {
			t.Errorf("%v after %v; want it stopped after two", err, tv.levels)
		}
	})
	t.Run("an exact volume", func(t *testing.T) {
		limit(t, "50")
		tv := keyed{level: 5, steps: []int{1}}
		_, err := raiseWith(t, ExactVolume(t.Context()), to(20), &tv)
		wantKeyed(t, &tv, nil, err, "volume limit is 50 right now")
	})
}

func raiseWith(t *testing.T, ctx context.Context, change VolumeChange, tv *keyed) (int, error) {
	return raiseFrom(t, ctx, tv.level, change, tv)
}

// raiseFrom is raiseWith where the level looked like seen before the TV was asked again.
func raiseFrom(t *testing.T, ctx context.Context, seen int, change VolumeChange, tv *keyed) (int, error) {
	target := AudioTarget{Output: "tv", Info: Info{Kind: "androidtv", Name: "den", Host: "127.0.0.2"}}
	return target.ChangeVolumeByKeys(ctx, change, func(context.Context) (Volume, error) {
		return Volume{Level: seen, Known: !tv.unknown}, nil
	}, func(ctx context.Context, use func(context.Context, VolumeKeys) error) error {
		return use(ctx, tv)
	}, func(VolumeChange, int, bool) error {
		t.Error("sent without looking at the level")
		return nil
	})
}

func wantKeyed(t *testing.T, tv *keyed, levels []int, err error, want string) {
	t.Helper()
	if !slices.Equal(tv.levels, levels) {
		t.Errorf("pressed to %v, want %v", tv.levels, levels)
	}
	if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want) || !errors.Is(err, ErrVolumePolicy)) {
		t.Errorf("error %v, want %q", err, want)
	}
}
