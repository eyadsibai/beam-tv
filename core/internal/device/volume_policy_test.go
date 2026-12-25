package device

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

const caps = `
[tv.den]
kind = "lg"
host = "127.0.0.2"

[tv.other]
kind = "lg"
host = "127.0.0.3"

[speaker.arc]
kind = "sonos"
host = "127.0.0.4"

[speaker.alias]
kind = "sonos"
host = "127.0.0.4"

[volume_limits]
timezone = "UTC"
[volume_limits.tv.den]
quiet_hours = [{from="00:00", to="12:00", max=25}, {from="12:00", to="00:00", max=25}]
[volume_limits.speaker.arc]
quiet_hours = [{from="00:00", to="12:00", max=30}, {from="12:00", to="00:00", max=30}]
[volume_limits.speaker.alias]
quiet_hours = [{from="00:00", to="12:00", max=20}, {from="12:00", to="00:00", max=20}]
`

func volumePolicyHome(t *testing.T, text string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	if err := os.MkdirAll(config.ConfigDir(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.ConfigFile(), []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestVolumePolicyChecksResolvedOutputAndLowestAliasCap(t *testing.T) {
	volumePolicyHome(t, caps)
	ctx := context.Background()
	read := func(context.Context) (Volume, error) { return Volume{Level: 20, Known: true}, nil }
	for _, tc := range []struct {
		name    string
		target  AudioTarget
		to      int
		allowed bool
	}{
		{"named TV", AudioTarget{Output: "tv", Info: Info{Kind: "lg", Name: "den", Host: "127.0.0.2"}}, 26, false},
		{"direct target", AudioTarget{Output: "tv", Info: Info{Kind: "lg", Host: "127.0.0.2"}}, 25, true},
		{"direct target over limit", AudioTarget{Output: "tv", Info: Info{Kind: "lg", Host: "127.0.0.2"}}, 26, false},
		{"override uses actual output", AudioTarget{Output: "tv", Info: Info{Kind: "lg", Name: "den", Host: "127.0.0.3"}}, 26, true},
		{"linked speaker", AudioTarget{Output: "speaker", Info: Info{Kind: "sonos", Name: "arc", Host: "127.0.0.4"}}, 21, false},
		{"speaker alias at cap", AudioTarget{Output: "speaker", Info: Info{Kind: "sonos", Name: "alias", Host: "127.0.0.4"}}, 20, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sent := false
			err := tc.target.ChangeVolume(ctx, VolumeChange{To: tc.to}, 5, read, func(VolumeChange, int, bool) error {
				sent = true
				return nil
			})
			if sent != tc.allowed || (err == nil) != tc.allowed {
				t.Fatalf("sent=%t err=%v, allowed=%t", sent, err, tc.allowed)
			}
			if err != nil && !strings.Contains(err.Error(), "volume limit") {
				t.Fatalf("unclear refusal: %v", err)
			}
		})
	}
}

func TestVolumePolicyChecksRelativeAndUnmute(t *testing.T) {
	volumePolicyHome(t, caps)
	ctx := context.Background()
	target := AudioTarget{Output: "speaker", Info: Info{Kind: "sonos", Host: "127.0.0.4"}}
	for _, tc := range []struct {
		name    string
		before  Volume
		err     error
		change  VolumeChange
		points  int
		mute    *bool
		allowed bool
		want    VolumeChange
	}{
		{"up to cap", Volume{Level: 15, Known: true}, nil, VolumeChange{Step: 5}, 1, nil, true, VolumeChange{To: 20}},
		{"up crosses cap", Volume{Level: 16, Known: true}, nil, VolumeChange{Step: 5}, 1, nil, false, VolumeChange{}},
		{"down above cap", Volume{Level: 40, Known: true}, nil, VolumeChange{Step: -5}, 1, nil, true, VolumeChange{Step: -5}},
		{"unknown down", Volume{}, nil, VolumeChange{Step: -5}, 1, nil, true, VolumeChange{Step: -5}},
		{"unknown up", Volume{}, nil, VolumeChange{Step: 5}, 1, nil, false, VolumeChange{}},
		{"step cannot be bounded", Volume{Level: 10, Known: true}, nil, VolumeChange{Step: 1}, 0, nil, false, VolumeChange{}},
		{"step-only absolute increase", Volume{Level: 10, Known: true}, nil, VolumeChange{To: 12}, 0, nil, false, VolumeChange{}},
		{"step-only absolute decrease", Volume{Level: 25, Known: true}, nil, VolumeChange{To: 15}, 0, nil, true, VolumeChange{To: 15}},
		{"read failure", Volume{}, errors.New("read error"), VolumeChange{Step: 5}, 1, nil, false, VolumeChange{}},
		{"unmute safe", Volume{Level: 20, Known: true}, nil, VolumeChange{}, 1, boolPtr(false), true, VolumeChange{}},
		{"unmute unsafe", Volume{Level: 21, Known: true}, nil, VolumeChange{}, 1, boolPtr(false), false, VolumeChange{}},
		{"unmute unknown", Volume{}, nil, VolumeChange{}, 1, boolPtr(false), false, VolumeChange{}},
		{"mute unknown", Volume{}, nil, VolumeChange{}, 1, boolPtr(true), true, VolumeChange{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			read := func(context.Context) (Volume, error) { return tc.before, tc.err }
			sent := false
			var got VolumeChange
			var err error
			if tc.mute == nil {
				err = target.ChangeVolume(ctx, tc.change, tc.points, read, func(ch VolumeChange, _ int, _ bool) error {
					sent, got = true, ch
					return nil
				})
			} else {
				err = target.MuteVolume(ctx, *tc.mute, read, func(_ int, _ bool) error {
					sent = true
					return nil
				})
			}
			if sent != tc.allowed || (err == nil) != tc.allowed || got != tc.want {
				t.Fatalf("sent=%t got=%+v err=%v; want allowed=%t change=%+v", sent, got, err, tc.allowed, tc.want)
			}
		})
	}
}

func boolPtr(b bool) *bool { return &b }

// Only a TV that can't be reached says so itself; whatever else kept its level from being read is
// the limits' refusal. Nothing that could make it louder is sent in either case (#839).
func TestVolumePolicyWithoutALevel(t *testing.T) {
	volumePolicyHome(t, caps)
	ctx := context.Background()
	target := AudioTarget{Output: "tv", Info: Info{Kind: "lg", Name: "den", Host: "127.0.0.2"}}
	gone := Wrap(ErrUnreachable, "the TV is gone", errors.New("reset"))
	sent := 0
	change := func(VolumeChange, int, bool) error { sent++; return nil }
	set := func(int, bool) error { sent++; return nil }
	for _, op := range []struct {
		name  string
		reads bool
		do    func(volumeReader) error
	}{
		{"up", true, func(r volumeReader) error { return target.ChangeVolume(ctx, VolumeChange{Step: 1}, 1, r, change) }},
		{"up, stepped", true, func(r volumeReader) error { return target.ChangeVolume(ctx, VolumeChange{Step: 1}, 0, r, change) }},
		{"up, absolute", true, func(r volumeReader) error {
			return target.ChangeVolumeViaAbsolute(ctx, VolumeChange{Step: 1}, 1, r, change)
		}},
		{"set, stepped", true, func(r volumeReader) error { return target.ChangeVolume(ctx, VolumeChange{To: 10}, 0, r, change) }},
		{"unmute", true, func(r volumeReader) error { return target.MuteVolume(ctx, false, r, set) }},
		{"unmute again", true, func(r volumeReader) error { return target.CheckUnmuteRetry(ctx, r) }},
		{"toggle mute", true, func(r volumeReader) error {
			return target.ToggleMute(ctx, func(ctx context.Context) (Volume, bool, error) {
				vol, err := r(ctx)
				return vol, false, err
			}, func(_, _ bool) error { sent++; return nil })
		}},
		{"down", false, func(r volumeReader) error { return target.ChangeVolume(ctx, VolumeChange{Step: -1}, 1, r, change) }},
		{"mute", false, func(r volumeReader) error { return target.MuteVolume(ctx, true, r, set) }},
	} {
		for _, tc := range []struct {
			name string
			vol  Volume
			err  error
		}{
			{"unreachable", Volume{}, gone},
			{"unreachable, in a tool's words", Volume{}, &ToolError{Tool: "dlna", Err: gone}},
			{"refused", Volume{}, Errorf(ErrRefused, "no")},
			{"silent", Volume{}, Errorf(ErrNoAnswer, "no answer")},
			{"a bad reply", Volume{}, Errorf(ErrBadReply, "what?")},
			{"off", Volume{}, Errorf(ErrOff, "off")},
			{"any other failure", Volume{}, errors.New("no")},
			{"unknown", Volume{}, nil},
			{"out of range", Volume{Level: 101, Known: true}, nil},
		} {
			sent = 0
			err := op.do(func(context.Context) (Volume, error) { return tc.vol, tc.err })
			switch {
			case !op.reads:
				if err != nil || sent != 1 {
					t.Errorf("%s, %s: %v, sent %d", op.name, tc.name, err, sent)
				}
			case sent != 0:
				t.Errorf("%s, %s: sent", op.name, tc.name)
			case errors.Is(tc.err, ErrUnreachable):
				if err != tc.err {
					t.Errorf("%s, %s: %v, want the driver's own error", op.name, tc.name, err)
				}
			case !errors.Is(err, ErrVolumePolicy) || !strings.Contains(err.Error(), "without a known level"):
				t.Errorf("%s, %s: %v, want the limits' refusal", op.name, tc.name, err)
			}
		}
	}
}

func TestVolumePolicySerializesAliasIncreases(t *testing.T) {
	volumePolicyHome(t, caps)
	ctx := context.Background()
	level := 10
	read := func(context.Context) (Volume, error) {
		return Volume{Level: level, Known: true}, nil
	}
	send := func(ch VolumeChange, _ int, _ bool) error {
		level = ch.To
		return nil
	}
	first := AudioTarget{Output: "speaker", Info: Info{Kind: "sonos", Name: "arc", Host: "127.0.0.4"}}
	second := AudioTarget{Output: "speaker", Info: Info{Kind: "sonos", Name: "alias", Host: "127.0.0.4"}}
	err := first.ChangeVolume(ctx, VolumeChange{Step: 10}, 1, func(ctx context.Context) (Volume, error) {
		// While the first request is between reading and writing, another
		// addressed alias cannot acquire the same output's lock.
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		unlock, err := config.LockState(cancelled, second.PolicyLockNames(ctx)[0])
		if err == nil {
			unlock()
			t.Fatal("shared audio lock was free between read and write")
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("second request while locked: %v", err)
		}
		return read(ctx)
	}, send)
	if err != nil || level != 20 {
		t.Fatalf("first request: %v, level %d", err, level)
	}
	if err := second.ChangeVolume(ctx, VolumeChange{Step: 10}, 1, read, send); err == nil || level != 20 {
		t.Fatalf("second increase after the first: %v, level %d", err, level)
	}
}

func TestVolumePolicyNoRulesKeepsOriginalRequest(t *testing.T) {
	volumePolicyHome(t, "")
	target := AudioTarget{Output: "tv", Info: Info{Kind: "lg", Name: "den", Host: "127.0.0.2"}}
	sent := false
	err := target.ChangeVolume(context.Background(), VolumeChange{Step: 1}, 0, func(context.Context) (Volume, error) {
		t.Fatal("volume read without rules")
		return Volume{}, nil
	}, func(ch VolumeChange, _ int, _ bool) error {
		sent = true
		if ch.Step != 1 {
			t.Fatal("request changed without rules")
		}
		return nil
	})
	if err != nil || !sent {
		t.Fatalf("sent=%t err=%v", sent, err)
	}
}

func TestVolumePolicyFollowsHostAliasesAndConfirmedRelocation(t *testing.T) {
	volumePolicyHome(t, strings.Replace(caps, "127.0.0.2", "localhost", 1))
	read := func(context.Context) (Volume, error) { return Volume{Level: 25, Known: true}, nil }
	for _, target := range []AudioTarget{
		{Output: "tv", Info: Info{Kind: "lg", Host: "127.0.0.1"}},
		// A second protocol exposed by the same physical TV.
		{Output: "tv", Info: Info{Kind: "dlna", Host: "127.0.0.1"}},
		// The driver confirmed a rediscovered LG by its saved MAC.
		{Output: "tv", Info: Info{Kind: "lg", Name: "den", Host: "127.0.0.5"}, ConfirmedName: true},
	} {
		sent := false
		err := target.ChangeVolume(context.Background(), VolumeChange{To: 26}, 1, read, func(VolumeChange, int, bool) error { sent = true; return nil })
		if err == nil || sent {
			t.Errorf("hostname alias or alternate protocol bypassed cap: sent=%t, err=%v", sent, err)
		}
	}
}

func TestVolumePolicyDoesNotMutateAfterCancellation(t *testing.T) {
	volumePolicyHome(t, caps)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	target := AudioTarget{Output: "tv", Info: Info{Kind: "lg", Host: "127.0.0.2"}}
	sent := false
	err := target.ChangeVolume(ctx, VolumeChange{To: 15}, 1, nil, func(VolumeChange, int, bool) error { sent = true; return nil })
	if !errors.Is(err, context.Canceled) || sent {
		t.Fatalf("cancelled mutation: sent=%t err=%v", sent, err)
	}
}

func TestVolumePolicyHostOnlySonos(t *testing.T) {
	volumePolicyHome(t, strings.Replace(caps, "kind = \"sonos\"\nhost = \"127.0.0.4\"", "host = \"127.0.0.4\"", -1))
	target := AudioTarget{Output: "speaker", Info: Info{Kind: "sonos", Host: "127.0.0.4"}}
	err := target.ChangeVolume(context.Background(), VolumeChange{To: 21}, 1, nil, func(VolumeChange, int, bool) error {
		t.Error("host-only Sonos record did not enforce its cap")
		return nil
	})
	if !errors.Is(err, ErrVolumePolicy) {
		t.Fatalf("want policy refusal, got %v", err)
	}
}

func TestVolumePolicyRefreshesAfterBlockingRead(t *testing.T) {
	for _, op := range []string{"increase", "unmute", "toggle", "retry"} {
		t.Run(op, func(t *testing.T) {
			volumePolicyHome(t, caps)
			target := AudioTarget{Output: "speaker", Info: Info{Kind: "sonos", Host: "127.0.0.4"}}
			ctx := context.Background()
			read := func(context.Context) (Volume, error) {
				// A stricter rule can take effect during a slow device read.
				if err := os.WriteFile(config.ConfigFile(), []byte(strings.ReplaceAll(caps, "max=20", "max=10")), 0600); err != nil {
					t.Fatal(err)
				}
				return Volume{Level: 15, Known: true, Muted: true}, nil
			}
			sent := false
			switch op {
			case "increase":
				if err := target.ChangeVolume(ctx, VolumeChange{Step: 5}, 1, read, func(VolumeChange, int, bool) error { sent = true; return nil }); !errors.Is(err, ErrVolumePolicy) {
					t.Errorf("increase: %v", err)
				}
			case "unmute":
				if err := target.MuteVolume(ctx, false, read, func(int, bool) error { sent = true; return nil }); !errors.Is(err, ErrVolumePolicy) {
					t.Errorf("unmute: %v", err)
				}
			case "toggle":
				if err := target.ToggleMute(ctx, func(ctx context.Context) (Volume, bool, error) { v, err := read(ctx); return v, true, err }, func(bool, bool) error { sent = true; return nil }); !errors.Is(err, ErrVolumePolicy) {
					t.Errorf("toggle: %v", err)
				}
			case "retry":
				if err := target.CheckUnmuteRetry(ctx, read); !errors.Is(err, ErrVolumePolicy) {
					t.Errorf("retry: %v", err)
				}
			}
			if sent {
				t.Fatal("sent mutation using expired cap")
			}
		})
	}
}

func TestVolumePolicyCECAdapterSymlinkAlias(t *testing.T) {
	dir := t.TempDir()
	adapter := filepath.Join(dir, "cec0")
	alias := filepath.Join(dir, "alias")
	if err := os.WriteFile(adapter, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(adapter, alias); err != nil {
		t.Fatal(err)
	}
	volumePolicyHome(t, `[tv.den]
kind="cec"
host="`+adapter+`"
[volume_limits]
timezone="UTC"
[volume_limits.tv.den]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
`)
	target := AudioTarget{Output: "tv", Info: Info{Kind: "cec", Host: alias}}
	err := target.ChangeVolume(context.Background(), VolumeChange{To: 26}, 1, nil, func(VolumeChange, int, bool) error {
		t.Error("same adapter reached through symlink bypassed policy")
		return nil
	})
	if !errors.Is(err, ErrVolumePolicy) {
		t.Fatalf("alias cap: %v", err)
	}
}

func TestVolumePolicyHEOSPlayerIdentityAcrossControllers(t *testing.T) {
	for _, tc := range []struct {
		name, savedPID, targetPID, targetHost string
		allowed                               bool
	}{
		{"same PID another controller", "123", "123", "127.0.0.3", false},
		{"same numerical PID", "00123", "123", "127.0.0.3", false},
		{"same Unicode decimal PID", "١٢٣", "123", "127.0.0.3", false},
		{"separate PID same controller", "123", "124", "127.0.0.2", true},
		{"separate PID other controller", "123", "124", "127.0.0.3", true},
		{"implicit capped PID other controller", "", "123", "127.0.0.3", false},
		{"unknown destination PID", "123", "", "127.0.0.3", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			volumePolicyHome(t, `[speaker.den]
kind="heos"
host="127.0.0.2"
pid="`+tc.savedPID+`"
[volume_limits]
timezone="UTC"
[volume_limits.speaker.den]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
`)
			target := AudioTarget{Output: "speaker", Info: Info{Kind: "heos", Host: tc.targetHost}, Channel: tc.targetPID}
			sent := false
			err := target.ChangeVolume(context.Background(), VolumeChange{To: 80}, 1, nil, func(VolumeChange, int, bool) error { sent = true; return nil })
			if tc.allowed {
				if !sent || err != nil {
					t.Errorf("separate player must remain unrestricted: sent=%t err=%v", sent, err)
				}
			} else if sent || !errors.Is(err, ErrVolumePolicy) {
				t.Errorf("alias bypassed cap: sent=%t err=%v", sent, err)
			}
		})
	}
}

func TestVolumePolicyUnavailableLock(t *testing.T) {
	for _, unavailable := range []string{"held", "directory"} {
		t.Run(unavailable, func(t *testing.T) {
			for _, quiet := range []bool{true, false} {
				t.Run(fmt.Sprint("quiet=", quiet), func(t *testing.T) {
					settings := caps
					if !quiet {
						// A future window is guaranteed inactive for the run.
						from := time.Now().UTC().Add(12 * time.Hour)
						window := fmt.Sprintf(`{from=%q,to=%q,max=25}`, from.Format("15:04"), from.Add(time.Hour).Format("15:04"))
						settings = strings.ReplaceAll(settings, `{from="00:00", to="12:00", max=25}, {from="12:00", to="00:00", max=25}`, window)
					}
					volumePolicyHome(t, settings)
					target := AudioTarget{Output: "tv", Info: Info{Kind: "lg", Host: "127.0.0.2"}}
					lockName := target.PolicyLockNames(t.Context())[0]
					if unavailable == "held" {
						unlock, err := config.LockState(t.Context(), lockName)
						if err != nil {
							t.Fatal(err)
						}
						t.Cleanup(unlock)
					} else if err := os.MkdirAll(filepath.Join(config.StateDir(), lockName), 0700); err != nil {
						t.Fatal(err)
					}
					read := func(context.Context) (Volume, error) { return Volume{Level: 12, Known: true, Muted: true}, nil }
					for _, tc := range []struct {
						name string
						safe bool
						run  func(context.Context, func() error) error
					}{
						{"down", true, func(ctx context.Context, send func() error) error {
							return target.ChangeVolume(ctx, VolumeChange{Step: -1}, 1, read, func(VolumeChange, int, bool) error { return send() })
						}},
						{"mute", true, func(ctx context.Context, send func() error) error {
							return target.MuteVolume(ctx, true, read, func(int, bool) error { return send() })
						}},
						{"up", false, func(ctx context.Context, send func() error) error {
							return target.ChangeVolume(ctx, VolumeChange{Step: 1}, 1, read, func(VolumeChange, int, bool) error { return send() })
						}},
						{"unmute", false, func(ctx context.Context, send func() error) error {
							return target.MuteVolume(ctx, false, read, func(int, bool) error { return send() })
						}},
						{"toggle", false, func(ctx context.Context, send func() error) error {
							return target.ToggleMute(ctx, func(ctx context.Context) (Volume, bool, error) { v, e := read(ctx); return v, true, e }, func(bool, bool) error { return send() })
						}},
					} {
						t.Run(tc.name, func(t *testing.T) {
							ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
							defer cancel()
							sent := false
							err := tc.run(ctx, func() error { sent = true; return nil })
							if tc.safe {
								if !sent || err != nil {
									t.Errorf("safe command unavailable: sent=%t err=%v", sent, err)
								}
							} else if sent || !errors.Is(err, ErrVolumePolicy) || !strings.Contains(err.Error(), "volume policy lock") || ctx.Err() != nil {
								t.Errorf("unsafe command must promptly refuse: sent=%t err=%v context=%v", sent, err, ctx.Err())
							}
						})
					}
				})
			}
		})
	}
}

func TestVolumePolicyNoRulesIgnoresUnavailableLock(t *testing.T) {
	volumePolicyHome(t, "")
	target := AudioTarget{Output: "tv", Info: Info{Kind: "lg", Host: "127.0.0.2"}}
	if err := os.MkdirAll(filepath.Join(config.StateDir(), target.PolicyLockNames(t.Context())[0]), 0700); err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, step := range []int{-1, 1} {
		if err := target.ChangeVolume(t.Context(), VolumeChange{Step: step}, 1, nil, func(VolumeChange, int, bool) error { count++; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	for _, on := range []bool{true, false} {
		if err := target.MuteVolume(t.Context(), on, nil, func(int, bool) error { count++; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	if count != 4 {
		t.Errorf("no-policy commands sent %d times", count)
	}
}

func TestVolumePolicyDifferentPhysicalOutputsDoNotWait(t *testing.T) {
	volumePolicyHome(t, caps)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	first := AudioTarget{Output: "tv", Info: Info{Kind: "lg", Host: "127.0.0.2"}}
	other := AudioTarget{Output: "speaker", Info: Info{Kind: "sonos", Host: "127.0.0.4"}}
	holding := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- first.ChangeVolume(ctx, VolumeChange{To: 10}, 1, nil, func(VolumeChange, int, bool) error {
			close(holding)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	select {
	case <-holding:
	case err := <-done:
		t.Fatalf("first request did not hold lock: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	sent := false
	err := other.ChangeVolume(ctx, VolumeChange{To: 10}, 1, nil, func(VolumeChange, int, bool) error { sent = true; return nil })
	close(release)
	if firstErr := <-done; firstErr != nil {
		t.Errorf("first request: %v", firstErr)
	}
	if err != nil || !sent {
		t.Errorf("unrelated output waited for first: sent=%t err=%v", sent, err)
	}
}

func TestVolumeLimitsDaytimeWindowEnds(t *testing.T) {
	volumePolicyHome(t, `[tv.den]
kind="lg"
host="127.0.0.2"
[volume_limits]
timezone="UTC"
[volume_limits.tv.den]
quiet_hours=[{from="10:00",to="11:00",max=20}]
`)
	settings, err := config.Settings()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		clock  string
		active bool
	}{
		{"09:59", false}, {"10:00", true}, {"10:59", true}, {"11:00", false}, {"23:59", false},
	} {
		when, err := time.Parse("15:04", tc.clock)
		if err != nil {
			t.Fatal(err)
		}
		if cap, active := settings.VolumeLimits().Cap("tv", "den", when); active != tc.active || active && cap != 20 {
			t.Errorf("cap at %s: %d %t", tc.clock, cap, active)
		}
	}
}

func TestVolumePolicyLockIdentity(t *testing.T) {
	volumePolicyHome(t, caps)
	ctx := t.Context()
	cecPath := filepath.Join(t.TempDir(), "cec")
	if err := os.WriteFile(cecPath, nil, 0600); err != nil {
		t.Fatal(err)
	}
	alias := cecPath + "-alias"
	if err := os.Symlink(cecPath, alias); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		a, b AudioTarget
		same bool
	}{
		{"different TV", AudioTarget{Output: "tv", Info: Info{Kind: "lg", Host: "127.0.0.2"}}, AudioTarget{Output: "tv", Info: Info{Kind: "lg", Host: "127.0.0.3"}}, false},
		{"same TV protocols", AudioTarget{Output: "tv", Info: Info{Kind: "lg", Host: "127.0.0.2"}}, AudioTarget{Output: "tv", Info: Info{Kind: "dlna", Host: "::ffff:127.0.0.2"}}, true},
		{"resolved endpoint override", AudioTarget{Output: "tv", Info: Info{Kind: "lg", Host: "127.0.0.3"}, LockHost: "127.0.0.2"}, AudioTarget{Output: "tv", Info: Info{Kind: "androidtv", Host: "127.0.0.2"}}, true},
		{"hostname alias", AudioTarget{Output: "tv", Info: Info{Kind: "lg", Host: "localhost"}}, AudioTarget{Output: "tv", Info: Info{Kind: "dlna", Host: "127.0.0.1"}}, true},
		{"TV and linked speaker independently", AudioTarget{Output: "tv", Info: Info{Kind: "lg", Host: "127.0.0.2"}}, AudioTarget{Output: "speaker", Info: Info{Kind: "sonos", Host: "127.0.0.2"}}, false},
		{"same speaker aliases", AudioTarget{Output: "speaker", Info: Info{Kind: "sonos", Name: "room", Host: "127.0.0.4"}}, AudioTarget{Output: "speaker", Info: Info{Kind: "sonos", Name: "alias", Host: "::ffff:127.0.0.4"}}, true},
		{"HEOS same PID through another controller", AudioTarget{Output: "speaker", Info: Info{Kind: "heos", Host: "127.0.0.2"}, Channel: "00123"}, AudioTarget{Output: "speaker", Info: Info{Kind: "heos", Host: "127.0.0.3"}, Channel: "123"}, true},
		{"HEOS different PID", AudioTarget{Output: "speaker", Info: Info{Kind: "heos", Host: "127.0.0.2"}, Channel: "123"}, AudioTarget{Output: "speaker", Info: Info{Kind: "heos", Host: "127.0.0.2"}, Channel: "124"}, false},
		{"MusicCast zones", AudioTarget{Output: "speaker", Info: Info{Kind: "musiccast", Host: "127.0.0.2"}, Channel: "main"}, AudioTarget{Output: "speaker", Info: Info{Kind: "musiccast", Host: "127.0.0.2"}, Channel: "zone2"}, false},
		{"CEC same adapter alias", AudioTarget{Output: "tv", Info: Info{Kind: "cec", Host: cecPath}, Channel: "0"}, AudioTarget{Output: "tv", Info: Info{Kind: "cec", Host: alias}, Channel: "1"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			overlap := false
			for _, a := range tc.a.PolicyLockNames(ctx) {
				for _, b := range tc.b.PolicyLockNames(ctx) {
					if a == b {
						overlap = true
					}
				}
			}
			if overlap != tc.same {
				t.Errorf("locks overlap=%t, want %t", overlap, tc.same)
			}
		})
	}
}

func TestVolumePolicyNestedTargetNotGlobal(t *testing.T) {
	volumePolicyHome(t, caps)
	first := AudioTarget{Output: "tv", Info: Info{Kind: "lg", Host: "127.0.0.2"}}
	alias := AudioTarget{Output: "tv", Info: Info{Kind: "dlna", Host: "::ffff:127.0.0.2"}}
	other := AudioTarget{Output: "speaker", Info: Info{Kind: "sonos", Host: "127.0.0.4"}}
	unlock, err := config.LockState(t.Context(), other.PolicyLockNames(t.Context())[0])
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if err := first.WithVolumePolicy(t.Context(), func(ctx context.Context) error {
		if err := alias.ChangeVolume(ctx, VolumeChange{To: 10}, 1, nil, func(VolumeChange, int, bool) error { return nil }); err != nil {
			t.Errorf("same physical lock reacquired: %v", err)
		}
		short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
		defer cancel()
		sent := false
		err := other.ChangeVolume(short, VolumeChange{To: 10}, 1, nil, func(VolumeChange, int, bool) error { sent = true; return nil })
		if sent || err == nil {
			t.Errorf("nested lock skipped unrelated busy output: %t %v", sent, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestVolumePolicyConnectedPeerCapAndNumericIdentity(t *testing.T) {
	volumePolicyHome(t, caps)
	target := AudioTarget{Output: "tv", Info: Info{Kind: "lg", Host: "127.0.0.3"}, LockHost: "127.0.0.2"}
	sent := false
	err := target.ChangeVolume(t.Context(), VolumeChange{To: 80}, 1, nil, func(VolumeChange, int, bool) error { sent = true; return nil })
	if !errors.Is(err, ErrVolumePolicy) || sent {
		t.Errorf("connected endpoint bypassed its cap: %t %v", sent, err)
	}
	// Numeric directed host spellings and IPv4-mapped aliases identify
	// the same actual output as a dotted decimal literal.
	literal := AudioTarget{Output: "tv", Info: Info{Kind: "dlna", Host: "2130706434"}}
	if !slices.Equal(target.PolicyLockNames(t.Context()), literal.PolicyLockNames(t.Context())) {
		t.Errorf("numeric alias split lock")
	}
}

func TestVolumePolicySettingsWithoutValidSnapshotFailsSafely(t *testing.T) {
	volumePolicyHome(t, "[volume_limits")
	cache := &AudioPolicySettings{}
	target := AudioTarget{Output: "tv", Info: Info{Kind: "lg", Host: "127.0.0.2"}, Settings: cache}
	cache.Prime()
	sent := false
	send := func(VolumeChange, int, bool) error { sent = true; return nil }
	if err := target.ChangeVolume(t.Context(), VolumeChange{To: 80}, 1, nil, send); !errors.Is(err, ErrVolumePolicy) || sent {
		t.Errorf("invalid settings permitted a write: %t %v", sent, err)
	}
	if err := os.WriteFile(config.ConfigFile(), []byte(caps), 0600); err != nil {
		t.Fatal(err)
	}
	if err := target.ChangeVolume(t.Context(), VolumeChange{To: 25}, 1, nil, send); err != nil || !sent {
		t.Errorf("valid settings not applied: %t %v", sent, err)
	}
	sent = false
	if err := os.WriteFile(config.ConfigFile(), []byte("[volume_limits"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := target.ChangeVolume(t.Context(), VolumeChange{To: 26}, 1, nil, send); !errors.Is(err, ErrVolumePolicy) || sent {
		t.Errorf("failed refresh discarded cap: %t %v", sent, err)
	}
}

func TestVolumePolicyUnknownLockAllowsOnlyDirectReduction(t *testing.T) {
	volumePolicyHome(t, caps)
	target := AudioTarget{Output: "tv", Info: Info{Kind: "lg"}}
	sent := false
	send := func(VolumeChange, int, bool) error { sent = true; return nil }
	if err := target.ChangeVolume(t.Context(), VolumeChange{To: 20}, 1, nil, send); !errors.Is(err, ErrVolumePolicy) || sent {
		t.Errorf("unidentified output permitted a write: %t %v", sent, err)
	}
	if err := target.ChangeVolume(t.Context(), VolumeChange{Step: -1}, 1, nil, send); err != nil || !sent {
		t.Errorf("direct reduction refused: %t %v", sent, err)
	}
}

// The lower of a caller's ceiling and the settings' limit counts, and an inner ceiling can't lift an outer one.
func TestVolumeCeiling(t *testing.T) {
	den := AudioTarget{Output: "tv", Info: Info{Kind: "lg", Name: "den", Host: "127.0.0.2"}} // 25 in caps
	free := AudioTarget{Output: "tv", Info: Info{Kind: "lg", Host: "127.0.0.3"}}
	volumePolicyHome(t, caps)
	for _, tc := range []struct {
		name     string
		target   AudioTarget
		ceilings []int
		most     int
	}{
		{"the settings' is lower", den, []int{40}, 25},
		{"the ceiling is lower", den, []int{10}, 10},
		{"only a ceiling", free, []int{40}, 40},
		{"one within another", free, []int{40, 60}, 40},
		{"a lower one within another", free, []int{40, 30}, 30},
		{"silence", free, []int{0}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			for _, c := range tc.ceilings {
				ctx = WithVolumeCeiling(ctx, c)
			}
			for to, want := range map[int]bool{tc.most: true, tc.most + 1: false} {
				sent := false
				err := tc.target.ChangeVolume(ctx, VolumeChange{To: to}, 1, nil, func(VolumeChange, int, bool) error {
					sent = true
					return nil
				})
				if sent != want || errors.Is(err, ErrVolumePolicy) == want {
					t.Errorf("to %d: sent %t, %v", to, sent, err)
				}
			}
			if limited, err := tc.target.HasQuietHours(ctx); err != nil || !limited {
				t.Errorf("a held key isn't limited: %t, %v", limited, err)
			}
		})
	}
}
