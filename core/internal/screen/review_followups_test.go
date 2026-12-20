package screen

import (
	"bytes"
	"context"
	"io"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const testTVSink = "sink-sunshine-stereo"

func TestDirectAudioSwitchRollsBack(t *testing.T) {
	for _, c := range []struct{ target, step, how string }{
		{"tv", "move", "after"},
		{"tv", "default", "fails"},
		{"tv", "move", "fails"},
		{"local", "move", "after"},
		{"local", "default", "fails"},
		{"local", "move", "fails"},
	} {
		t.Run(c.target+"/"+c.step+"/"+c.how, func(t *testing.T) {
			w, s, out := newWorld(t)
			w.sinks = append(w.sinks, testTVSink)
			w.units[unit] = true
			if err := os.WriteFile(w.log, []byte("CLIENT CONNECTED\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			preference := "local"
			if c.target == "local" {
				preference = "tv"
				w.def, w.streams["41"] = testTVSink, testTVSink
				if err := note(s.sinkFile(), "speakers"); err != nil {
					t.Fatal(err)
				}
			}
			if err := note(s.audioFile(), preference); err != nil {
				t.Fatal(err)
			}
			before, streams := w.def, maps.Clone(w.streams)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			w.stopOn, w.how, w.stop = c.step, c.how, cancel
			if code := s.Run(ctx, []string{"audio", c.target}); code != 1 || strings.Contains(out.String(), "audio routed") {
				t.Errorf("failed routing: exit %d, output %q", code, out)
			}
			if w.def != before || !maps.Equal(w.streams, streams) || noted(s.audioFile()) != preference {
				t.Errorf("audio wasn't restored: sink %q, streams %v, preference %q; want %q, %v, %q", w.def, w.streams, noted(s.audioFile()), before, streams, preference)
			}
		})
	}
}

func TestAudioNoteFailurePreservesPreference(t *testing.T) {
	w, s, out := newWorld(t)
	w.sinks = append(w.sinks, testTVSink)
	if err := note(s.audioFile(), "local"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(s.sinkFile(), 0o700); err != nil {
		t.Fatal(err)
	}
	if code := s.Run(context.Background(), []string{"audio", "tv"}); code != 1 || noted(s.audioFile()) != "local" || w.def != "speakers" {
		t.Errorf("failed note: exit %d, preference %q, sink %q, output %q", code, noted(s.audioFile()), w.def, out)
	}
}

type changingServices struct {
	Services
	observations int
}

func (s *changingServices) Active(context.Context, string) bool {
	s.observations++
	return s.observations > 1
}

func TestScreenStatusUsesOneSunshineObservation(t *testing.T) {
	w, s, _ := newWorld(t)
	if err := os.WriteFile(w.log, []byte("CLIENT CONNECTED\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	units := &changingServices{Services: s.Units}
	s.Units = units
	status := s.Now(context.Background())
	if status.Active || status.Sunshine || status.Streaming || units.observations != 1 {
		t.Errorf("contradictory status: %+v from %d observations", status, units.observations)
	}
}

type brokenStatusWriter struct{}

func (brokenStatusWriter) Write([]byte) (int, error) { return 0, io.ErrShortWrite }

func TestScreenStatusWriteFailure(t *testing.T) {
	_, s, out := newWorld(t)
	s.Out = brokenStatusWriter{}
	if code := s.Run(context.Background(), []string{"status", "--json"}); code != 1 || !strings.Contains(out.String(), "short write") {
		t.Errorf("exit %d, stderr %q", code, out)
	}
}

func TestPairWebReportsMissingBrowser(t *testing.T) {
	_, s, out := newWorld(t)
	t.Setenv("PATH", t.TempDir()) // do not reach anything outside the sealed test
	s.Web = OpenPage
	if code := s.Run(context.Background(), []string{"pair", "--web"}); code != 1 || strings.Contains(out.String(), "opened https") || !strings.Contains(out.String(), "xdg-open") {
		t.Errorf("exit %d, output %q", code, out)
	}
}

func TestHeadlessHelpSaysOffEndsTheStream(t *testing.T) {
	var out bytes.Buffer
	s := &Screen{Out: &out}
	s.Help()
	if !strings.Contains(out.String(), "off also stops the stream") {
		t.Errorf("headless help doesn't describe the stream shutdown: %q", out.String())
	}
}

func TestMoonlightRestartDoesNotCloseWithoutRestoreNote(t *testing.T) {
	w, s, out := newWorld(t)
	w.app = "moonlight"
	if err := note(s.appFile(), "netflix"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(s.closedFile(), 0o700); err != nil {
		t.Fatal(err)
	}
	if code := s.Run(context.Background(), []string{"on"}); code != 1 || w.app != "moonlight" || slices.Contains(w.steps, "close moonlight") || noted(s.appFile()) != "netflix" {
		t.Errorf("restart without a restore note: exit %d, app %q, steps %v, output %q", code, w.app, w.steps, out)
	}
}

// First-use lookup started under a short monitor deadline has to stop with it. A later
// command can find the running session, even though the first search was interrupted.
func TestHyprlandDiscoveryHonorsDeadlineAndRetries(t *testing.T) {
	// Nix's TMPDIR (and the package's scratch home below it) can be too
	// long for Unix socket addresses. Only the fake runtime sockets need
	// a short path, in a new private directory owned by this test.
	dir, err := os.MkdirTemp("/tmp", "beam-hypr-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	t.Setenv("XDG_RUNTIME_DIR", dir)
	for _, name := range []string{"first", "second"} {
		path := filepath.Join(dir, "hypr", name, ".socket.sock")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		l, err := net.Listen("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
	}
	says(t, "hyprctl version=HANG")
	h := &Hyprctl{}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	started := time.Now()
	if h.Answers(ctx) || time.Since(started) > time.Second {
		t.Errorf("the cancelled lookup took %v", time.Since(started))
	}
	ran := says(t, "hyprctl version=available", "hyprctl monitors=available")
	if !h.Answers(context.Background()) || !slices.ContainsFunc(ran(), func(line string) bool { return strings.HasPrefix(line, "hyprctl version ") }) {
		t.Errorf("no retry of the interrupted search: %v", ran())
	}
}

func TestOffDoesNotCloseWithoutRestoreNote(t *testing.T) {
	w, s, out := newWorld(t)
	ctx := context.Background()
	if code := s.Run(ctx, []string{"on"}); code != 0 || w.app != "moonlight" {
		t.Fatalf("on: exit %d, app %q", code, w.app)
	}
	if err := os.Mkdir(s.closedFile(), 0o700); err != nil {
		t.Fatal(err)
	}
	w.steps = nil
	out.Reset()
	if code := again(s).Run(ctx, []string{"off"}); code != 0 || slices.Contains(w.steps, "close moonlight") || noted(s.appFile()) != "netflix" || !strings.Contains(out.String(), "couldn't put back what the TV showed") {
		t.Errorf("off without restore note: exit %d, app %q, steps %v, output %q", code, w.app, w.steps, out)
	}
	if err := os.Remove(s.closedFile()); err != nil {
		t.Fatal(err)
	}
	if code := again(s).Run(ctx, []string{"off"}); code != 0 || w.app != "netflix" || exists(s.appFile()) || exists(s.closedFile()) {
		t.Errorf("off after marker repair: exit %d, app %q, output %q", code, w.app, out)
	}
}

func TestAudioPreferenceWriteFailureLeavesNoSinkNote(t *testing.T) {
	w, s, out := newWorld(t)
	w.sinks = append(w.sinks, testTVSink)
	if err := os.Mkdir(s.audioFile(), 0o700); err != nil {
		t.Fatal(err)
	}
	if code := s.Run(context.Background(), []string{"audio", "tv"}); code != 1 || exists(s.sinkFile()) || w.def != "speakers" {
		t.Errorf("failed audio preference: exit %d, sink note %q, default %q, output %q", code, noted(s.sinkFile()), w.def, out)
	}
}

func TestOffReportsSoundRoutingFailureEvenWithoutNote(t *testing.T) {
	w, s, out := newWorld(t)
	w.sinks = append(w.sinks, testTVSink)
	w.def, w.streams["41"] = testTVSink, testTVSink
	w.mods["9"] = testTVSink
	w.stopOn, w.how = "default", "fails"
	if code := s.Run(context.Background(), []string{"off"}); code != 0 || !strings.Contains(out.String(), "couldn't put back the sound") || !slices.Contains(w.sinks, testTVSink) {
		t.Errorf("off with refused audio restoration: exit %d, sinks %v, output %q", code, w.sinks, out)
	}
	w.how = ""
	if code := again(s).Run(context.Background(), []string{"off"}); code != 0 || w.def != "speakers" || w.streams["41"] != "speakers" || slices.Contains(w.sinks, testTVSink) {
		t.Errorf("off retry: exit %d, default %q, streams %v, sinks %v, output %q", code, w.def, w.streams, w.sinks, out)
	}
}

func TestPactlRoutingRefusalIsNotSuccess(t *testing.T) {
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	_, s, out := newWorld(t)
	s.Sound = Pactl{}
	says(t, "pactl get-default-sink=speakers", "pactl list short sinks=1 speakers\\n2 "+testTVSink,
		"pactl list short sink-inputs=41 1", "pactl set-default-sink=FAIL")
	if err := note(s.audioFile(), "local"); err != nil {
		t.Fatal(err)
	}
	if code := s.Run(context.Background(), []string{"audio", "tv"}); code != 1 || strings.Contains(out.String(), "audio routed") || noted(s.audioFile()) != "local" {
		t.Errorf("pactl refusal: exit %d, preference %q, output %q", code, noted(s.audioFile()), out)
	}
}

func TestPactlMoveIgnoresOnlyAStreamThatEnded(t *testing.T) {
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	says(t, "pactl move-sink-input=FAIL", "pactl list short sink-inputs=42 1")
	p := Pactl{}
	ctx := context.Background()
	if err := p.Move(ctx, "41", "speakers"); err != nil {
		t.Errorf("a stream that ended: %v", err)
	}
	if err := p.Move(ctx, "42", "speakers"); err == nil {
		t.Error("a stream that still plays had its routing refusal ignored")
	}
	says(t, "pactl move-sink-input=FAIL", "pactl list short sink-inputs=FAIL")
	if err := p.Move(ctx, "41", "speakers"); err == nil {
		t.Error("a failed stream query was taken for proof the stream ended")
	}
}

type cancelledSinkLookup struct {
	Sound
	cancel context.CancelFunc
}

func (s cancelledSinkLookup) Sinks(ctx context.Context) ([]Sink, error) {
	s.cancel()
	return nil, ctx.Err()
}

func TestAudioTVSignalBeforeRoutingPreservesNotes(t *testing.T) {
	_, s, out := newWorld(t)
	if err := note(s.audioFile(), "local"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Sound = cancelledSinkLookup{s.Sound, cancel}
	if code := s.Run(ctx, []string{"audio", "tv"}); code != 1 || noted(s.audioFile()) != "local" || exists(s.sinkFile()) {
		t.Errorf("cancelled sink lookup: exit %d, preference %q, sink note %q, output %q", code, noted(s.audioFile()), noted(s.sinkFile()), out)
	}
}
