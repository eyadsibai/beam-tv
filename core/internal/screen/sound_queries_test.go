package screen

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func soundQueries(t *testing.T, first ...string) func() []string {
	t.Helper()
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	return says(t, append(first,
		"pactl info=Server Name: stand-in",
		"pactl get-default-sink=speakers",
		"pactl list short sinks=1 speakers\\n2 sink-sunshine-stereo",
		"pactl list short sink-inputs=41 1\\n42 1",
		"pactl list short modules=9 module-null-sink sink_name=sink-sunshine-stereo")...)
}

func soundMutations(commands []string) []string {
	return slices.DeleteFunc(slices.Clone(commands), func(line string) bool {
		return !strings.HasPrefix(line, "pactl set-default-sink ") && !strings.HasPrefix(line, "pactl move-sink-input ") && !strings.HasPrefix(line, "pactl unload-module ")
	})
}

func TestScreenAudioQueriesFailBeforeMutation(t *testing.T) {
	for _, args := range [][]string{{"audio", "tv"}, {"audio", "local"}, {"audio", "toggle"}, {"on", "--no-audio"}} {
		for _, query := range []string{"info", "get-default-sink", "list short sinks", "list short sink-inputs"} {
			t.Run(strings.Join(args, " ")+"/"+query, func(t *testing.T) {
				w, s, out := newWorld(t)
				s.Sound = Pactl{}
				if err := note(s.audioFile(), "local"); err != nil {
					t.Fatal(err)
				}
				if err := note(s.sinkFile(), "old-local"); err != nil {
					t.Fatal(err)
				}
				ran := soundQueries(t, "pactl "+query+"=FAIL")
				if code := s.Run(context.Background(), args); code != 1 || strings.Contains(out.String(), "audio routed") {
					t.Errorf("failed %s: exit %d, output %q", query, code, out)
				}
				if mutated := soundMutations(ran()); len(mutated) != 0 || len(w.steps) != 0 || noted(s.audioFile()) != "local" || noted(s.sinkFile()) != "old-local" {
					t.Errorf("changed without sound snapshot: pactl %q, desktop %v, audio %q, previous sink %q", mutated, w.steps, noted(s.audioFile()), noted(s.sinkFile()))
				}
			})
		}
	}
}

func TestScreenOffQueryFailureKeepsRecoveryNote(t *testing.T) {
	for _, query := range []string{"info", "get-default-sink", "list short sinks", "list short sink-inputs", "list short modules"} {
		t.Run(query, func(t *testing.T) {
			_, s, out := newWorld(t)
			s.Sound = Pactl{}
			if err := note(s.sinkFile(), "speakers"); err != nil {
				t.Fatal(err)
			}
			ran := soundQueries(t, "pactl "+query+"=FAIL", "pactl get-default-sink=sink-sunshine-stereo")
			if code := s.Run(context.Background(), []string{"off"}); code != 0 || !strings.Contains(out.String(), "couldn't put back the sound") || noted(s.sinkFile()) != "speakers" {
				t.Errorf("off failed %s: exit %d, previous sink %q, output %q", query, code, noted(s.sinkFile()), out)
			}
			if mutated := soundMutations(ran()); len(mutated) != 0 {
				t.Errorf("attempted changes with failed inventory: %q", mutated)
			}
			ran = soundQueries(t, "pactl get-default-sink=sink-sunshine-stereo")
			if code := again(s).Run(context.Background(), []string{"off"}); code != 0 || exists(s.sinkFile()) {
				t.Errorf("off retry: exit %d, note %q, output %q", code, noted(s.sinkFile()), out)
			}
			if got := soundMutations(ran()); len(got) != 4 {
				t.Errorf("off retry writes %q", got)
			}
		})
	}
}

func TestScreenAudioMovesOnlyAfterCompleteSnapshot(t *testing.T) {
	_, s, out := newWorld(t)
	s.Sound = Pactl{}
	ran := soundQueries(t)
	if code := s.Run(context.Background(), []string{"audio", "tv"}); code != 0 || !strings.Contains(out.String(), "audio routed to TV") {
		t.Fatalf("audio: exit %d, output %q", code, out)
	}
	commands := ran()
	firstChange := slices.IndexFunc(commands, func(line string) bool { return strings.HasPrefix(line, "pactl set-default-sink ") })
	if firstChange < 0 {
		t.Fatal("no sound move")
	}
	for _, query := range []string{"get-default-sink", "list short sinks", "list short sink-inputs"} {
		if !slices.ContainsFunc(commands[:firstChange], func(line string) bool { return strings.HasPrefix(line, "pactl "+query+" ") }) ||
			slices.ContainsFunc(commands[firstChange:], func(line string) bool { return strings.HasPrefix(line, "pactl "+query+" ") }) {
			t.Errorf("%s was not read solely before mutation: %q", query, commands)
		}
	}
	if got := soundMutations(commands); len(got) != 3 {
		t.Errorf("wanted default and two stream moves, got %q", got)
	}
}

func TestScreenAudioSuccessfulEmptyInventory(t *testing.T) {
	_, s, out := newWorld(t)
	s.Sound = Pactl{}
	ran := soundQueries(t, "pactl get-default-sink=", "pactl list short sinks=", "pactl list short sink-inputs=", "pactl list short modules=")
	if code := s.Run(context.Background(), []string{"audio", "tv"}); code != 0 || !strings.Contains(out.String(), "audio default set to TV") || noted(s.audioFile()) != "tv" || exists(s.sinkFile()) || len(soundMutations(ran())) != 0 {
		t.Errorf("empty inventory: exit %d, output %q, preference %q, sink note %q", code, out, noted(s.audioFile()), noted(s.sinkFile()))
	}
}
