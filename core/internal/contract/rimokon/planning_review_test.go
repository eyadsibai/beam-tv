//go:build linux || darwin

package rimokon

import (
	"fmt"
	"os"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

// ffprobe has HOME=/dev/null, so the usual forbidden tool's HOME-relative
// witness would be lost. Record next to the fixture executable instead.
func forbidOfflineProbe(h *contract.Home) {
	h.Stub("ffprobe", `printf 'ffprobe\n' >> "${0%/*}/../forbidden-runs"; exit 99`)
}

func TestCastPlanMisplacedFlagNeverDispatches(t *testing.T) {
	h := newCastPlan(t)
	forbidOfflineProbe(h)
	before := explainFiles(t, h)
	for _, command := range []string{"stop", "next", "resume", "pause", "toggle", "prev", "restart", "clear", "status", "quit", "resync", "jump", "seek", "remove", "move", "play", "add"} {
		t.Run(command, func(t *testing.T) {
			r := h.Beam("cast", command, "--plan")
			if r.Code != 2 || !strings.Contains(r.Err, "--plan") {
				t.Errorf("misplaced plan flag: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
			}
		})
	}
	for _, args := range [][]string{
		{"-t", "=den", "cast", "stop", "--plan"},
		{"den", "cast", "next", "--plan"},
		{"-t", "box", "tv", "cast", "resume", "--plan"},
		{"box", "tv", "cast", "--plan", "movie.mp4"},
		{"cast", h.Path("movie.mp4"), "--plan"},
		{"cast", "stop", "--plan=true"},
		{"seek", "--plan"},
	} {
		r := h.Beam(args...)
		if r.Code != 2 || !strings.Contains(r.Err, "--plan") {
			t.Errorf("misplaced plan flag: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
		}
	}
	if !reflect.DeepEqual(before, explainFiles(t, h)) {
		t.Error("misplaced plan flag wrote state")
	}
}

// A scene behind a TV's name isn't a cast to plan: it's refused, and nothing of it runs (#749).
func TestCastPlanNeverRunsASceneBehindATVsName(t *testing.T) {
	h := newCastPlan(t)
	forbidOfflineProbe(h)
	must(t, os.MkdirAll(h.Path("config/beam/scenes"), 0o700))
	h.File("config/beam/scenes/movie-night", "use other\n", 0o600)
	before := explainFiles(t, h)
	for _, args := range [][]string{{"box", "movie-night", "--plan"}, {"-t", "box", "movie-night", "--plan"}, {"movie-night", "--plan"}} {
		if r := h.Beam(args...); r.Code != 2 || r.Out != "" || !strings.Contains(r.Err, "--plan is only accepted") {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", args, r.Code, r.Out, r.Err)
		}
	}
	if !reflect.DeepEqual(before, explainFiles(t, h)) {
		t.Error("the scene ran: the current TV changed")
	}
	h.Beam("box", "movie-night")
	if reflect.DeepEqual(before, explainFiles(t, h)) {
		t.Error("the scene does nothing without --plan either, so this test would miss it")
	}
}

func TestCastPlanRefusesSceneCollision(t *testing.T) {
	h := newCastPlan(t)
	forbidOfflineProbe(h)
	// A scene takes precedence over the TV of the same name in execution.
	// An apparently read-only cast request must run neither.
	must(t, os.MkdirAll(h.Path("config/beam/scenes"), 0700))
	h.File("config/beam/scenes/den", "use box\n", 0o600)
	before := explainFiles(t, h)
	for _, args := range [][]string{
		{"den", "cast", "--plan", "movie.mp4"},
		{"den", "cast", "stop", "--plan"},
		{"--plan", "cast", "movie.mp4"},
		{"den", "--plan", "cast", "movie.mp4"},
		{"--plan", "den", "cast", "movie.mp4"},
		{"den", "tv", "--plan", "cast", "movie.mp4"},
		{"den", "--plan"},
		{"den", "unknown", "cast", "--plan"},
	} {
		r := h.Beam(args...)
		if r.Code != 2 || !strings.Contains(r.Out+r.Err, "--plan") {
			t.Errorf("ambiguous plan %q was not refused: exit %d", args, r.Code)
		}
	}
	if !reflect.DeepEqual(before, explainFiles(t, h)) {
		t.Fatal("ambiguous plan wrote state")
	}
}

func TestExplainRefusesSceneCollision(t *testing.T) {
	h := newCastPlan(t)
	forbidOfflineProbe(h)
	must(t, os.MkdirAll(h.Path("config/beam/scenes"), 0700))
	h.File("config/beam/scenes/den", "use box\n", 0600)
	before := explainFiles(t, h)
	r := h.Beam("den", "explain", "--json", "vol", "20")
	plan := readExplain(t, r, 2)
	if plan.Complete || !strings.Contains(plan.Error, "scene") {
		t.Error("ambiguous explain did not return a safe refusal")
	}
	if !reflect.DeepEqual(before, explainFiles(t, h)) {
		t.Fatal("ambiguous explain ran a scene and changed settings")
	}
}

func TestCastPlanSceneCollisionReturnsJSON(t *testing.T) {
	h := newCastPlan(t)
	forbidOfflineProbe(h)
	must(t, os.MkdirAll(h.Path("config/beam/scenes"), 0700))
	h.File("config/beam/scenes/den", "use box\n", 0600)
	before := explainFiles(t, h)
	r := h.Beam("den", "cast", "--plan", "--json", h.Path("movie.mp4"))
	plan := readCastPlan(t, r, 2)
	if plan.Complete || !strings.Contains(plan.Error, "scene") {
		t.Error("ambiguous cast plan did not return a safe refusal")
	}
	if !reflect.DeepEqual(before, explainFiles(t, h)) {
		t.Fatal("ambiguous cast plan ran a scene and changed settings")
	}
}

func TestPlannersRedactRawSettingsErrors(t *testing.T) {
	h := newCastPlan(t)
	forbidOfflineProbe(h)
	const sentinel = "fixture_private_secret_in_setting_name"
	// The configuration diagnostic names the offending path, which can
	// contain arbitrary user data. A parser syntax error alone wouldn't
	// test the disclosure boundary.
	h.ConfigTOML("[tv.den]\nkind='lg'\n" + sentinel + "='fixture-value'\n")
	raw := h.Beam("status", "--json")
	if raw.Code != 2 || !strings.Contains(raw.Err, sentinel) {
		t.Fatal("fixture did not produce a raw diagnostic containing the sentinel")
	}
	before := explainFiles(t, h)
	for _, jsonFlag := range [][]string{nil, {"--json"}} {
		for _, command := range [][]string{
			append(append([]string{"explain"}, jsonFlag...), "vol", "20"),
			append(append([]string{"cast", "--plan"}, jsonFlag...), h.Path("movie.mp4")),
		} {
			r := h.Beam(command...)
			if r.Code != 2 || !strings.Contains(r.Out, "settings cannot be read or validated") || strings.Contains(r.Out+r.Err, sentinel) || strings.Contains(r.Out+r.Err, h.Dir) {
				t.Error("planning did not safely redact the settings error")
			}
		}
	}
	if !reflect.DeepEqual(before, explainFiles(t, h)) {
		t.Fatal("a rejected planning request wrote state")
	}
}

func TestCastPlanNoProbeOfNonregularFile(t *testing.T) {
	h := newCastPlan(t)
	forbidOfflineProbe(h)
	must(t, syscall.Mkfifo(h.Path("pipe.mp4"), 0600))
	must(t, os.Symlink("pipe.mp4", h.Path("link.mp4")))
	// In particular, don't wait for a FIFO's writer: no writer is ever
	// started. Contract cleanup stops the process even if the plant hangs.
	for _, name := range []string{"pipe.mp4", "link.mp4"} {
		p := h.Start("cast", "--plan", "--json", h.Path(name))
		p.CloseInput()
		h.Within(15*time.Second, "plan to refuse probing a FIFO without opening it in blocking mode", p.Ended)
		plan := readCastPlan(t, p.Wait(), 0)
		if plan.Complete || len(plan.Targets) != 1 || plan.Targets[0].Mode != "unknown" {
			t.Fatalf("invalid nonregular file plan: %+v", plan)
		}
	}
}

func TestCastPlanProbeEnvironment(t *testing.T) {
	h := newCastPlan(t).With("FIXTURE_PRIVATE=fixture-value")
	// A shell adds PWD, SHLVL and _ on some platforms; everything else in
	// the child must come from the planner's explicit environment.
	h.Stub("ffprobe", `[ "$HOME" = /dev/null ] && [ "$XDG_CONFIG_HOME" = /dev/null ] && [ "$LANG" = C ] || exit 98
for name in $(env | cut -d= -f1); do
    case "$name" in PATH|HOME|XDG_CONFIG_HOME|LANG|PWD|SHLVL|_) ;; *) exit 99;; esac
done
printf '%s\n' '{"format":{"format_name":"mov,mp4"},"streams":[{"codec_type":"video","codec_name":"h264","pix_fmt":"yuv420p"}]}'`)
	p := readCastPlan(t, h.Beam("cast", "--plan", "--json", h.Path("movie.mp4")), 0)
	if !p.Complete || len(p.Targets) != 1 || p.Targets[0].Mode != "direct" {
		t.Fatal("ffprobe did not receive the restricted environment")
	}
}

func TestCastPlanLocalPaths(t *testing.T) {
	h := newCastPlan(t)
	forbidOfflineProbe(h)
	for _, name := range []string{"missing.mp4", "missing", "missing.mpd"} {
		t.Run(name, func(t *testing.T) {
			r := h.Beam("cast", "--plan", "--json", h.Path(name))
			p := readCastPlan(t, r, 1)
			if p.Complete || !strings.Contains(p.Error, "missing") || strings.Contains(r.Out+r.Err, h.Dir) {
				t.Fatal("missing local source did not produce a redacted refusal")
			}
		})
	}
	h.File("manifest.mpd", "fixture manifest", 0600)
	manifest := readCastPlan(t, h.Beam("cast", "--plan", "--json", h.Path("manifest.mpd")), 0)
	if manifest.Complete || !manifest.DASH {
		t.Fatalf("local manifest should be incomplete: %+v", manifest)
	}
	for _, name := range []string{"folder", "folder.mp4"} {
		must(t, os.Mkdir(h.Path(name), 0700))
		p := readCastPlan(t, h.Beam("cast", "--plan", "--json", h.Path(name)), 0)
		if p.Complete || len(p.Targets) != 1 || !strings.Contains(p.Targets[0].Reason, "folder") {
			t.Fatalf("folder plan did not identify unresolved folder media: %+v", p)
		}
	}
}

func TestExplainUnpairedAndroidTV(t *testing.T) {
	h := newCastPlan(t)
	forbidOfflineProbe(h)
	before := explainFiles(t, h)
	for _, args := range [][]string{{"vol", "20"}, {"tv", "mute"}, {"on"}, {"off"}, {"status", "--json"}} {
		r := h.Beam(append([]string{"-t", "other", "explain", "--json"}, args...)...)
		p := readExplain(t, r, 0)
		if p.Complete || !strings.Contains(r.Out, "pair") || len(p.Targets) != 1 || p.Targets[0].Kind != "androidtv" {
			t.Errorf("unpaired Android TV reported a complete decision: %+v", p)
		}
	}
	if !reflect.DeepEqual(before, explainFiles(t, h)) {
		t.Fatal("explaining an unpaired TV wrote state")
	}
	// This machine's identity files are shared by all Android TVs. Even
	// when present, they cannot establish the selected TV still trusts it.
	must(t, os.MkdirAll(h.Path("config/beam/keys"), 0700))
	h.File("config/beam/keys/androidtv-cert.pem", "fixture certificate", 0600)
	h.File("config/beam/keys/androidtv-key.pem", "fixture key", 0600)
	before = explainFiles(t, h)
	r := h.Beam("-t", "other", "explain", "--json", "vol", "20")
	p := readExplain(t, r, 0)
	if p.Complete || !strings.Contains(r.Out, "pairing must be verified") {
		t.Errorf("local files cannot establish a TV's pairing: %+v", p)
	}
	if !reflect.DeepEqual(before, explainFiles(t, h)) {
		t.Fatal("explaining with identity files changed state")
	}
}

func TestPlanWordRemainsLiteralText(t *testing.T) {
	h := contract.New(t)
	host := contract.Loopback(t, lg.Ports...)
	tv := contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: host})
	})
	h.ConfigTOML(fmt.Sprintf("default='den'\n[tv.den]\nkind='lg'\nhost=%q\n", host))
	h.ForbidTools("cast", "ffprobe")
	if r := h.Beam("pair"); r.Code != 0 {
		t.Fatalf("pair fixture: exit %d, stderr %q", r.Code, r.Err)
	}
	for _, args := range [][]string{
		{"type", "--plan", "cast", "explain"},
		{"den", "type", "--plan", "cast", "explain"},
		{"tv", "type", "--plan", "cast", "explain"},
	} {
		tv.Set(map[string]any{"text": "", "clear": true})
		r := h.Beam(args...)
		if r.Code != 0 {
			t.Fatalf("literal text refused: exit %d, stderr %q", r.Code, r.Err)
		}
		var state lg.State
		tv.State(&state)
		if state.Text != "--plan cast explain" {
			t.Fatalf("literal command did not reach the TV: %q", state.Text)
		}
	}
}
