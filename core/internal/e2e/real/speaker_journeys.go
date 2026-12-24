//go:build linux || darwin

package real

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	acceptance "github.com/eyadsibai/beam-tv/core/internal/e2e"
)

var directedSpeakerJourneys = []journey{
	{"vol_up_down_and_set_go_to_the_speaker", func(context.Context, *runner, io.Writer) error {
		return skipped{"not on a real speaker: vol up and down move a Sonos by 5, more than the 2 these tests may on a real one"}
	}},
	{"vol_set_goes_to_the_speaker", speakerVolumeSet},
	{"mute_and_unmute_go_to_the_speaker", speakerMuteUnmute},
	{"s_picks_the_speaker", speakerPick},
	{"beam_sonos_commands_of_its_own", speakerOwnCommands},
	{"beam_sonos_play_pause_stop_and_track", func(context.Context, *runner, io.Writer) error {
		return skipped{"not on a real speaker: play, pause and stop change what its group plays (the grouped simulators cover them)"}
	}},
	{"status_reports_the_speaker", speakerStatusJourney},
	{"the_bar_reads_the_speakers_volume", speakerBarJourney},
}

func (r *runner) speakerSound(ctx context.Context) (acceptance.SpeakerState, error) {
	volume, err := r.Speaker(ctx, "volume")
	if err != nil {
		return acceptance.SpeakerState{}, err
	}
	v, err := strconv.Atoi(volume)
	if err != nil || v < 0 || v > 100 {
		return acceptance.SpeakerState{}, errors.New("the selected Sonos did not report a valid volume")
	}
	m, err := r.Speaker(ctx, "mute")
	if err != nil {
		return acceptance.SpeakerState{}, err
	}
	if m != "on" && m != "off" {
		return acceptance.SpeakerState{}, errors.New("the selected Sonos did not report its mute state")
	}
	return acceptance.SpeakerState{Volume: v, Muted: m == "on"}, nil
}

func (r *runner) waitSpeaker(ctx context.Context, want acceptance.SpeakerState) error {
	return waitFor(ctx, 20*time.Second, "the selected Sonos's sound", func(ctx context.Context) (bool, error) {
		got, err := r.speakerSound(ctx)
		return got == want, err
	})
}

// A successful write reply does not prove that the saved sound came back.
func (r *runner) verifySavedSpeaker(ctx context.Context) error {
	if r.savedSpeaker == nil {
		return nil
	}
	if err := r.waitSpeaker(ctx, *r.savedSpeaker); err != nil {
		return fmt.Errorf("the selected Sonos's saved sound wasn't read back: %w", err)
	}
	return nil
}

func (r *runner) checkSpeakerCommand(ctx context.Context, want string, args ...string) error {
	result, err := r.ok(ctx, args...)
	if err != nil {
		return err
	}
	return expect(result.Out == want, "the selected Sonos command didn't return the expected output")
}

// Every journey begins from the saved sound and keeps LG audio unchanged.
// Refuse another move if the speaker drifted away from the state authorized
// by the run, rather than accumulating extra changes between journeys.
func withSpeakerSound(ctx context.Context, r *runner, run func(acceptance.SpeakerState, acceptance.TV) error) error {
	sp, err := r.speakerSound(ctx)
	if err != nil {
		return err
	}
	if r.savedSpeaker == nil || sp != *r.savedSpeaker {
		return errors.New("the selected Sonos's sound changed before the journey")
	}
	tv, err := r.Status(ctx)
	if err != nil {
		return err
	}
	if !tv.IsOn() || tv.Volume == nil || tv.Muted == nil {
		return errors.New("the selected LG did not report its sound while on")
	}
	if err = run(sp, tv); err != nil {
		return err
	}
	after, err := r.Status(ctx)
	if err != nil {
		return err
	}
	if after.Volume == nil || after.Muted == nil || *after.Volume != *tv.Volume || *after.Muted != *tv.Muted {
		return errors.New("the LG's own sound changed during the Sonos journey")
	}
	return nil
}

func speakerVolumeSet(ctx context.Context, r *runner, _ io.Writer) error {
	return withSpeakerSound(ctx, r, func(sp acceptance.SpeakerState, _ acceptance.TV) error {
		near := acceptance.SpeakerState{Volume: nearSpeaker(sp.Volume), Muted: sp.Muted}
		if err := r.Run(ctx, "vol", strconv.Itoa(near.Volume)); err != nil {
			return err
		}
		if err := r.waitSpeaker(ctx, near); err != nil {
			return err
		}
		if err := r.checkSpeakerCommand(ctx, strconv.Itoa(near.Volume)+"\n", "vol"); err != nil {
			return err
		}
		if err := r.Run(ctx, "vol", strconv.Itoa(sp.Volume)); err != nil {
			return err
		}
		return r.waitSpeaker(ctx, sp)
	})
}

func speakerMuteUnmute(ctx context.Context, r *runner, _ io.Writer) error {
	return withSpeakerSound(ctx, r, func(sp acceptance.SpeakerState, _ acceptance.TV) error {
		for _, step := range []struct {
			command, answer string
			muted           bool
		}{{"mute", "on\n", true}, {"unmute", "off\n", false}} {
			if err := r.Run(ctx, step.command); err != nil {
				return err
			}
			if err := r.waitSpeaker(ctx, acceptance.SpeakerState{Volume: sp.Volume, Muted: step.muted}); err != nil {
				return err
			}
			if err := r.checkSpeakerCommand(ctx, step.answer, "sonos", "mute"); err != nil {
				return err
			}
		}
		if sp.Muted {
			if err := r.Run(ctx, "mute"); err != nil {
				return err
			}
		}
		return r.waitSpeaker(ctx, sp)
	})
}

func speakerPick(ctx context.Context, r *runner, _ io.Writer) error {
	return withSpeakerSound(ctx, r, func(sp acceptance.SpeakerState, _ acceptance.TV) error {
		name := r.selection.Speaker.Name
		near := acceptance.SpeakerState{Volume: nearSpeaker(sp.Volume), Muted: sp.Muted}
		for _, step := range []struct {
			args      []string
			overrides map[string]string
			want      acceptance.SpeakerState
		}{
			{[]string{"-s", name, "vol", strconv.Itoa(near.Volume)}, nil, near},
			{[]string{"--speaker=" + name, "vol", strconv.Itoa(sp.Volume)}, nil, sp},
			{[]string{"vol", strconv.Itoa(near.Volume)}, map[string]string{"BEAM_SPEAKER": name}, near},
		} {
			result, err := r.beamResult(ctx, 30*time.Second, step.overrides, step.args...)
			if err != nil {
				return err
			}
			if result.Code != 0 {
				return errors.New("the selected Sonos volume command failed")
			}
			if err := r.waitSpeaker(ctx, step.want); err != nil {
				return err
			}
		}
		if err := r.UnlinkSpeaker(); err != nil {
			return err
		}
		if err := r.Run(ctx, "-s", name, "vol", strconv.Itoa(sp.Volume)); err != nil {
			return err
		}
		if err := r.waitSpeaker(ctx, sp); err != nil {
			return err
		}
		result, err := r.beamResult(ctx, 30*time.Second, nil, "-s", "no-such-speaker", "vol", strconv.Itoa(near.Volume))
		if err != nil {
			return err
		}
		return expect(result.Code == 2 && strings.Contains(result.Err, "no speaker called 'no-such-speaker'"),
			"the absent speaker selector was not refused")
	})
}

func speakerOwnCommands(ctx context.Context, r *runner, _ io.Writer) error {
	return withSpeakerSound(ctx, r, func(sp acceptance.SpeakerState, _ acceptance.TV) error {
		near := acceptance.SpeakerState{Volume: nearSpeaker(sp.Volume), Muted: sp.Muted}
		if err := r.checkSpeakerCommand(ctx, strconv.Itoa(sp.Volume)+"\n", "sonos", "volume"); err != nil {
			return err
		}
		for _, step := range []struct {
			args []string
			want acceptance.SpeakerState
		}{
			{[]string{"sonos", "relative_volume", strconv.Itoa(near.Volume - sp.Volume)}, near},
			{[]string{"sonos", "relative_volume", fmt.Sprintf("%+d", sp.Volume-near.Volume)}, sp},
			{[]string{"sonos", "volume", strconv.Itoa(near.Volume)}, near},
		} {
			if err := r.Run(ctx, step.args...); err != nil {
				return err
			}
			if err := r.waitSpeaker(ctx, step.want); err != nil {
				return err
			}
		}
		if err := r.checkSpeakerCommand(ctx, strconv.Itoa(near.Volume)+"\n", "sonos", "volume"); err != nil {
			return err
		}
		if err := r.Run(ctx, "sonos", "volume", strconv.Itoa(sp.Volume)); err != nil {
			return err
		}
		onOff := func(on bool) string {
			if on {
				return "on"
			}
			return "off"
		}
		if err := r.checkSpeakerCommand(ctx, onOff(sp.Muted)+"\n", "sonos", "mute"); err != nil {
			return err
		}
		for _, muted := range []bool{!sp.Muted, sp.Muted} {
			if err := r.Run(ctx, "sonos", "mute", onOff(muted)); err != nil {
				return err
			}
			if err := r.waitSpeaker(ctx, acceptance.SpeakerState{Volume: sp.Volume, Muted: muted}); err != nil {
				return err
			}
		}
		play, err := r.ok(ctx, "sonos", "playback")
		if err != nil {
			return err
		}
		switch strings.TrimSpace(play.Out) {
		case "PLAYING", "PAUSED_PLAYBACK", "STOPPED", "TRANSITIONING":
		default:
			return errors.New("the selected Sonos didn't report a known playback state")
		}
		for _, tc := range []struct {
			args []string
			want string
		}{
			{[]string{"sonos"}, "usage: rimokon sonos volume [N]"},
			{[]string{"sonos", "volume", "-5"}, "usage: volume [0-100]"},
			{[]string{"sonos", "relative_volume", "x"}, "usage: relative_volume <+/-N>"},
			{[]string{"sonos", "mute", "maybe"}, "usage: rimokon sonos mute [on|off]"},
		} {
			result, err := r.beamResult(ctx, 30*time.Second, nil, tc.args...)
			if err != nil {
				return err
			}
			if result.Code == 0 || !strings.Contains(result.Err, tc.want) {
				return errors.New("invalid Sonos usage was not refused")
			}
		}
		return r.waitSpeaker(ctx, sp)
	})
}

type speakerReport struct {
	Speaker map[string]any `json:"speaker"`
	Sonos   map[string]any `json:"sonos"`
	TV      struct {
		Volume *int  `json:"volume"`
		Muted  *bool `json:"muted"`
	} `json:"tv"`
	TVs []struct {
		Speaker string `json:"speaker"`
		Current bool   `json:"current"`
	} `json:"tvs"`
	Speakers []struct {
		ID      string `json:"id"`
		Current bool   `json:"current"`
	} `json:"speakers"`
}

func (r *runner) checkSpeakerReport(ctx context.Context, sp acceptance.SpeakerState, tv acceptance.TV) error {
	result, err := r.ok(ctx, "status", "--json")
	if err != nil {
		return err
	}
	if _, err := decodeStatus(result.Out, r.selection.TV.Name); err != nil {
		return err
	}
	var report speakerReport
	if err := json.Unmarshal([]byte(result.Out), &report); err != nil {
		return errors.New("beam status did not return the selected speaker")
	}
	name := r.selection.Speaker.Name
	for k, want := range map[string]any{
		"id": name, "kind": "sonos", "host": r.selection.Speaker.Host, "reachable": true,
		"volume": float64(sp.Volume), "muted": sp.Muted,
	} {
		if report.Speaker[k] != want {
			return fmt.Errorf("selected Sonos status has an unexpected %s", k)
		}
	}
	if !reflect.DeepEqual(report.Speaker, report.Sonos) || report.TV.Volume == nil || report.TV.Muted == nil ||
		*report.TV.Volume != *tv.Volume || *report.TV.Muted != *tv.Muted {
		return errors.New("speaker status alias or the LG's own sound changed")
	}
	var linked, current []string
	for _, row := range report.TVs {
		if row.Current {
			linked = append(linked, row.Speaker)
		}
	}
	for _, row := range report.Speakers {
		if row.Current {
			current = append(current, row.ID)
		}
	}
	return expect(reflect.DeepEqual(linked, []string{name}) && reflect.DeepEqual(current, []string{name}),
		"status did not identify the selected speaker and link")
}

func speakerStatusJourney(ctx context.Context, r *runner, diagnostic io.Writer) error {
	err := withSpeakerSound(ctx, r, func(sp acceptance.SpeakerState, tv acceptance.TV) error {
		result, err := r.ok(ctx, "status")
		if err != nil {
			return err
		}
		mute := ""
		if sp.Muted {
			mute = ", muted"
		}
		speaker := regexp.MustCompile(`(?m)^sonos: +volume ` + strconv.Itoa(sp.Volume) + mute + `, \S+$`)
		own := regexp.MustCompile(`(?m)^volume: +` + strconv.Itoa(*tv.Volume) + `\b`)
		if !speaker.MatchString(result.Out) || !own.MatchString(result.Out) {
			return errors.New("status text did not report the speaker and the LG's own volume")
		}
		return r.checkSpeakerReport(ctx, sp, tv)
	})
	if err == nil {
		fmt.Fprintln(diagnostic, "SKIP simulator-only part: a muted speaker, and one that doesn't answer, are set on the simulator")
	}
	return err
}

func speakerBarJourney(ctx context.Context, r *runner, diagnostic io.Writer) error {
	// The native simulator speaker journey checks the actual QML bindings.
	// Here the real status fields and the exact slider/button commands are
	// witnessed without launching or modifying the desktop.
	err := withSpeakerSound(ctx, r, func(sp acceptance.SpeakerState, tv acceptance.TV) error {
		if err := r.checkSpeakerReport(ctx, sp, tv); err != nil {
			return err
		}
		near := acceptance.SpeakerState{Volume: nearSpeaker(sp.Volume), Muted: sp.Muted}
		if err := r.Run(ctx, "vol", strconv.Itoa(near.Volume)); err != nil {
			return err
		}
		if err := r.checkSpeakerReport(ctx, near, tv); err != nil {
			return err
		}
		for _, muted := range []bool{!sp.Muted, sp.Muted} {
			cmd := "unmute"
			if muted {
				cmd = "mute"
			}
			if err := r.Run(ctx, cmd); err != nil {
				return err
			}
			near.Muted = muted
			if err := r.checkSpeakerReport(ctx, near, tv); err != nil {
				return err
			}
		}
		return r.Run(ctx, "vol", strconv.Itoa(sp.Volume))
	})
	if err == nil {
		fmt.Fprintln(diagnostic, "SKIP simulator-only part: no speaker linked, and one that doesn't answer, are the simulator's")
	}
	return err
}
