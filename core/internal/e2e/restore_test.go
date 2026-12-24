//go:build linux || darwin

package e2e

import (
	"context"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

type settlingAudio struct {
	tv              TV
	commands        []string
	switchPending   bool
	failVolume      int
	permanent       bool
	failApp         int
	refuseApp       bool
	allowOtherAudio bool
	home            bool // tv key HOME brings the Home screen, and nothing else does
}

func (f *settlingAudio) Status(context.Context) (TV, error) {
	tv := f.tv
	if f.switchPending {
		f.switchPending = false
		f.tv.App = "youtube.leanback.v4"
		f.tv.Volume = intPtr(78)
	}
	return tv, nil
}

func (f *settlingAudio) Run(_ context.Context, args ...string) error {
	f.commands = append(f.commands, strings.Join(args, " "))
	switch args[0] {
	case "tv":
		if f.home {
			if args[1] == "key" {
				f.tv.App = "com.webos.app.home"
			}
			return nil
		}
		if f.refuseApp || f.failApp > 0 {
			f.failApp--
			return errors.New("app launch refused")
		}
		f.switchPending = true
	case "vol":
		if f.permanent || f.switchPending || (!f.allowOtherAudio && f.tv.App != "youtube.leanback.v4") || f.failVolume > 0 {
			f.failVolume--
			return errors.New("19 Invalid setVolume Parameters requested")
		}
		volume, _ := strconv.Atoi(args[1])
		f.tv.Volume = &volume
	case "mute", "unmute":
		if f.switchPending || (!f.allowOtherAudio && f.tv.App != "youtube.leanback.v4") {
			return errors.New("19 Invalid muteVolume Parameters requested")
		}
		muted := args[0] == "mute"
		f.tv.Muted = &muted
	}
	return nil
}

func (*settlingAudio) Speaker(context.Context, ...string) (string, error) {
	return "", errors.New("no speaker")
}
func (*settlingAudio) UnlinkSpeaker() error { return nil }
func (*settlingAudio) StopRuns() error      { return nil }
func intPtr(v int) *int                     { return &v }

func TestRestoreAudioAfterInputSettles(t *testing.T) {
	muted := false
	f := &settlingAudio{tv: TV{Reachable: true, Power: "Active", App: "youtube.leanback.v4", Volume: intPtr(78), Muted: &muted}}
	r := NewRestorer(f, RestoreOptions{Wait: time.Second, Poll: time.Millisecond})
	ctx := context.Background()
	if err := r.Save(ctx); err != nil {
		t.Fatal(err)
	}
	f.tv.App = "com.webos.app.hdmi1"
	f.tv.Volume = intPtr(10)
	if err := r.RestoreSome(ctx); err != nil {
		t.Fatal(err)
	}
	if want := []string{"tv app youtube.leanback.v4"}; !reflect.DeepEqual(f.commands, want) {
		t.Fatalf("wrote audio before it settled or when already restored: %v", f.commands)
	}
}

// Not every LG lists its Home screen, and `beam tv app` then opens another app: its key does it.
func TestRestoreHomeWithItsKey(t *testing.T) {
	muted := false
	f := &settlingAudio{tv: TV{Reachable: true, Power: "Active", App: "com.webos.app.home", Volume: intPtr(20), Muted: &muted}, home: true}
	r := NewRestorer(f, RestoreOptions{Wait: time.Second, Poll: time.Millisecond})
	ctx := context.Background()
	if err := r.Save(ctx); err != nil {
		t.Fatal(err)
	}
	f.tv.App = "com.webos.app.browser"
	if err := r.RestoreSome(ctx); err != nil {
		t.Fatal(err)
	}
	if want := []string{"tv key HOME"}; !reflect.DeepEqual(f.commands, want) {
		t.Fatalf("put the Home screen back with %v", f.commands)
	}
}

func TestRestoreRetriesTransientAudioFailure(t *testing.T) {
	muted, changed := false, true
	for _, permanent := range []bool{false, true} {
		f := &settlingAudio{tv: TV{Reachable: true, Power: "Active", App: "youtube.leanback.v4", Volume: intPtr(78), Muted: &muted}, failVolume: 1, permanent: permanent}
		r := NewRestorer(f, RestoreOptions{Wait: 250 * time.Millisecond, Poll: time.Millisecond})
		ctx := context.Background()
		if err := r.Save(ctx); err != nil {
			t.Fatal(err)
		}
		f.tv.Volume, f.tv.Muted = intPtr(10), &changed
		err := r.RestoreSome(ctx)
		if (err != nil) != permanent {
			t.Fatalf("permanent=%v: %v", permanent, err)
		}
		if *f.tv.Muted || (!permanent && *f.tv.Volume != 78) {
			t.Fatalf("audio state not restored: %+v", f.tv)
		}
	}
}

func TestRestoreAudioEvenWhenAppCannotReturn(t *testing.T) {
	muted, changed := false, true
	for _, refuse := range []bool{false, true} {
		f := &settlingAudio{tv: TV{Reachable: true, Power: "Active", App: "youtube.leanback.v4", Volume: intPtr(78), Muted: &muted}, failApp: 1, refuseApp: refuse, allowOtherAudio: true}
		r := NewRestorer(f, RestoreOptions{Wait: 250 * time.Millisecond, Poll: time.Millisecond})
		ctx := context.Background()
		if err := r.Save(ctx); err != nil {
			t.Fatal(err)
		}
		f.tv.App = "com.webos.app.hdmi1"
		f.tv.Volume, f.tv.Muted = intPtr(10), &changed
		err := r.RestoreSome(ctx)
		if (err != nil) != refuse {
			t.Fatalf("app refusal permanent=%v: %v", refuse, err)
		}
		if *f.tv.Volume != 78 || *f.tv.Muted {
			t.Fatalf("audio remained changed after app restore: %+v", f.tv)
		}
	}
}

type restorePowerFixture struct {
	tv       TV
	status   func(context.Context) (TV, error)
	commands []string
	stopErr  error
}

func (f *restorePowerFixture) Status(ctx context.Context) (TV, error) {
	if f.status != nil {
		return f.status(ctx)
	}
	return f.tv, nil
}

func (f *restorePowerFixture) Run(_ context.Context, args ...string) error {
	f.commands = append(f.commands, strings.Join(args, " "))
	if reflect.DeepEqual(args, []string{"off"}) {
		f.tv = TV{Power: "off"}
		f.status = nil
	}
	return nil
}

func (f *restorePowerFixture) Speaker(_ context.Context, args ...string) (string, error) {
	f.commands = append(f.commands, "speaker "+strings.Join(args, " "))
	return "", nil
}

func (f *restorePowerFixture) UnlinkSpeaker() error {
	f.commands = append(f.commands, "unlink")
	return nil
}

func (f *restorePowerFixture) StopRuns() error {
	f.commands = append(f.commands, "stop runs")
	return f.stopErr
}

func savedPower(on bool) *SavedTV {
	muted := false
	return &SavedTV{On: on, App: "youtube.leanback.v4", Volume: intPtr(12), Muted: &muted}
}

// A status error is not proof of power off. At the end of the late-boot
// window, the runner must read back off or turn off a TV that has just woken.
func TestRestoreInitiallyOffConfirmsPowerAfterLateBoot(t *testing.T) {
	for _, mode := range []string{"errors", "off", "woke"} {
		t.Run(mode, func(t *testing.T) {
			f := &restorePowerFixture{}
			r := NewRestorer(f, RestoreOptions{Poll: time.Millisecond, Wait: time.Second, LateBoot: 5 * time.Millisecond})
			r.saved = savedPower(false)
			muted := false
			f.tv = TV{Reachable: true, Power: "Active", App: r.saved.App, Volume: intPtr(12), Muted: &muted}
			first := true
			f.status = func(ctx context.Context) (TV, error) {
				if first {
					first = false
					return TV{Power: "off"}, nil
				}
				if _, bounded := ctx.Deadline(); bounded {
					<-ctx.Done()
					return TV{}, errors.New("late boot status unavailable")
				}
				switch mode {
				case "errors":
					return TV{}, errors.New("status unavailable")
				case "off":
					return TV{Power: "off"}, nil
				default:
					f.status = nil
					return f.tv, nil
				}
			}
			err := r.Restore(context.Background())
			if (err != nil) != (mode == "errors") {
				t.Fatalf("restoration result for %s: %v", mode, err)
			}
			want := []string{"stop runs", "tv off --cancel", "cast quit"}
			if mode == "woke" {
				want = append(want, "unlink", "off")
			}
			if !reflect.DeepEqual(f.commands, want) {
				t.Fatalf("restoration commands: %v, want %v", f.commands, want)
			}
		})
	}
}

func TestRestoreStopsBeforeAnyMutationWhenGroupStopFails(t *testing.T) {
	for _, name := range []string{"some", "final"} {
		t.Run(name, func(t *testing.T) {
			failure := errors.New("a journey group is still running")
			muted := false
			f := &restorePowerFixture{
				stopErr: failure,
				tv:      TV{Reachable: true, Power: "Active", App: "youtube.leanback.v4", Volume: intPtr(12), Muted: &muted},
			}
			r := NewRestorer(f, RestoreOptions{Poll: time.Millisecond, Wait: time.Second})
			r.saved = savedPower(true)
			r.speaker = &SpeakerState{Volume: 25}
			var err error
			if name == "final" {
				err = r.Restore(context.Background())
			} else {
				err = r.RestoreSome(context.Background())
			}
			if !errors.Is(err, failure) {
				t.Fatalf("stop failure lost: %v", err)
			}
			if !reflect.DeepEqual(f.commands, []string{"stop runs"}) {
				t.Fatalf("mutated after stop failed: %v", f.commands)
			}
		})
	}
}
