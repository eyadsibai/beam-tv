//go:build linux || darwin

package rimokon

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/shared/dlna"
	castsim "github.com/eyadsibai/rimokon/core/internal/sim/cast"
	dlnasim "github.com/eyadsibai/rimokon/core/internal/sim/dlna"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

func screenHome(t *testing.T, load ...lg.Load) (*contract.Home, *lg.Sim) {
	t.Helper()
	h := contract.New(t)
	options := lg.Options{Host: contract.Loopback(t, lg.Ports...), DLNA: true}
	for _, l := range load {
		options.LoadTransition = l
	}
	tv, err := lg.Start(options)
	must(t, err)
	t.Cleanup(func() { must(t, tv.Close()) })
	h.ConfigTOML("default = 'living'\n[cast]\ndlna_port = 0\n[tv.living]\nkind = 'lg'\nhost = " + contract.TOMLString(tv.Host()) + "\n")
	// Pattern generation is checked independently with real FFmpeg. Here every
	// requested pattern has a distinct file, which the receiver actually fetches.
	h.Stub("ffmpeg", `printf '%s\n' "$*" >> "$HOME/patterns"
for path do :; done
printf 'simulated pattern' > "$path"`)
	must(t, tv.Set(map[string]any{"app": "com.webos.app.hdmi1"}))
	// Preserve an actual pairing, so the screen check can read the foreground without a prompt.
	if r := h.Beam("tv", "vol"); r.Code != 0 {
		t.Fatalf("pair simulator: %+v", r)
	}
	return h, tv
}

func waitScreen(t *testing.T, h *contract.Home, p *contract.Process, want string) {
	t.Helper()
	h.Within(30*time.Second, want, func() bool {
		return p.Ended() || strings.Contains(p.Out(), want)
	})
	if p.Ended() || !strings.Contains(p.Out(), want) {
		t.Fatalf("screen session ended or didn't show %q: %s / %s", want, p.Out(), p.Err())
	}
}

func noScreenResidue(t *testing.T, h *contract.Home) {
	t.Helper()
	matches, err := filepath.Glob(h.Path("run/cast/screencheck-*"))
	must(t, err)
	if len(matches) != 0 {
		t.Errorf("generated patterns left after exit: %v", matches)
	}
	if c, err := net.DialTimeout("unix", h.Path("run/cast/control.sock"), time.Second); err == nil {
		c.Close()
		t.Error("screen check left a caster service running")
	}
}

func TestScreenCheckLetsUserStepAndRestores(t *testing.T) {
	h, tv := screenHome(t)
	must(t, os.MkdirAll(h.Path("state/cast"), 0o700))
	h.File("state/cast/queue.json", "saved queue", 0o600)
	h.File("state/cast/positions.json", "saved positions", 0o600)
	p := h.Start("test-screen")
	waitScreen(t, h, p, "White")
	if !strings.Contains(p.Out(), "doesn't diagnose") {
		t.Errorf("diagnostic limitation not explained: %q", p.Out())
	}
	h.Within(15*time.Second, "static pattern fetched and paused", func() bool {
		st := tv.State().DLNA
		return st.State == "PAUSED_PLAYBACK" && len(st.Fetches) > 0
	})
	first := tv.State().DLNA.URI
	lock, err := os.OpenFile(h.Path("run/cast/service.lock"), os.O_RDWR, 0o600)
	must(t, err)
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != syscall.EWOULDBLOCK {
		t.Fatalf("screen check didn't reserve caster lock: %v", err)
	}
	p.Write("next\n")
	waitScreen(t, h, p, "Grey 50%")
	h.Within(15*time.Second, "new grey pattern fetched", func() bool {
		st := tv.State().DLNA
		return st.URI != first && st.State == "PAUSED_PLAYBACK" && len(st.Fetches) >= 2
	})
	p.Write("prev\n")
	h.Within(15*time.Second, "white shown again", func() bool {
		st := tv.State().DLNA
		return st.State == "PAUSED_PLAYBACK" && strings.Contains(st.URI, "white.mp4") && len(st.Fetches) >= 3
	})
	p.Write("stop\n")
	p.CloseInput()
	r := p.Wait()
	if r.Code != 0 || r.Err != "" {
		t.Fatalf("stop failed: %+v", r)
	}
	st := tv.State()
	if st.DLNA.State != "STOPPED" || len(st.Launches) == 0 || st.Launches[len(st.Launches)-1].ID != "com.webos.app.hdmi1" {
		t.Errorf("pattern not stopped and prior input not restored: %s, launches %v", st.DLNA.State, st.Launches)
	}
	for file, want := range map[string]string{"queue.json": "saved queue", "positions.json": "saved positions"} {
		data, err := os.ReadFile(h.Path("state/cast", file))
		must(t, err)
		if string(data) != want {
			t.Errorf("%s was modified: %q", file, data)
		}
	}
	must(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
	noScreenResidue(t, h)
}

func TestScreenCheckInterruptRestores(t *testing.T) {
	h, tv := screenHome(t)
	p := h.Start("test-screen")
	waitScreen(t, h, p, "White")
	p.Signal(syscall.SIGINT)
	if r := p.Wait(); r.Code != -int(syscall.SIGINT) {
		t.Fatalf("interrupt: %+v", r)
	}
	st := tv.State()
	if st.DLNA.State != "STOPPED" || len(st.Launches) == 0 || st.Launches[len(st.Launches)-1].ID != "com.webos.app.hdmi1" {
		t.Errorf("interrupt didn't stop and restore: %s, launches %v", st.DLNA.State, st.Launches)
	}
	noScreenResidue(t, h)
}

// So does a Ctrl-C while the TV still loads the pattern; but not over an app opened meanwhile. (#769)
func TestScreenCheckInterruptDuringLoad(t *testing.T) {
	for _, opened := range []string{"", "youtube.leanback.v4"} {
		t.Run("opened="+opened, func(t *testing.T) {
			h, tv := screenHome(t, lg.Load{Held: time.Minute, Unknown: time.Hour})
			p := h.Start("test-screen")
			h.Within(15*time.Second, "the pattern loading", func() bool { return tv.State().DLNA.State == "PLAYING" })
			if opened != "" {
				must(t, tv.Set(map[string]any{"app": opened}))
			}
			p.Signal(syscall.SIGINT)
			if r := p.Wait(); r.Code != -int(syscall.SIGINT) || r.Err != "" || strings.Contains(r.Out, "The TV shows another app now") != (opened != "") {
				t.Errorf("interrupt: %+v", r)
			}
			st := tv.State()
			var launched []string
			for _, l := range st.Launches {
				launched = append(launched, l.ID)
			}
			want := []string{"com.webos.app.hdmi1"}
			if opened != "" {
				want = nil
			}
			if st.DLNA.State != "STOPPED" || !slices.Equal(launched, want) {
				t.Errorf("the pattern is %s, and the TV was sent to %v, want %v", st.DLNA.State, launched, want)
			}
			noScreenResidue(t, h)
		})
	}
}

func TestScreenCheckRefusesExistingCast(t *testing.T) {
	h, tv := screenHome(t)
	must(t, os.MkdirAll(h.Path("run/cast"), 0o700))
	f, err := os.OpenFile(h.Path("run/cast/service.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	must(t, err)
	defer f.Close()
	must(t, syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
	for _, args := range [][]string{{"test-screen"}, {"test-screen", "--panel-care"}} {
		r := h.Beam(args...)
		if r.Code != 1 || !strings.Contains(r.Err, "rimokon cast quit") {
			t.Fatalf("should refuse existing caster: %+v", r)
		}
	}
	if len(tv.State().Keys) != 0 {
		t.Error("opened settings while another caster held the lock")
	}
	if slices.Contains(tv.State().DLNA.Actions, "SetAVTransportURI") {
		t.Error("changed the TV while another cast held the service lock")
	}
	if _, err := os.Stat(h.Path("patterns")); !os.IsNotExist(err) {
		t.Errorf("generated patterns despite active caster: %v", err)
	}
}

func TestScreenCheckHelpAndPanelCare(t *testing.T) {
	h, tv := screenHome(t)
	for _, args := range [][]string{{"test-screen", "--help"}, {"help", "test-screen"}} {
		r := h.Beam(args...)
		if r.Code != 0 || !strings.Contains(r.Out, "test-screen") || !strings.Contains(r.Out, "--panel-care") || r.Err != "" {
			t.Fatalf("help %v: %+v", args, r)
		}
	}
	if len(tv.State().Keys) != 0 {
		t.Fatal("help changed TV state")
	}
	r := h.Beam("test-screen", "--panel-care")
	if r.Code != 0 || !strings.Contains(r.Out, "panel care") || !slices.Contains(tv.State().Keys, "MENU") {
		t.Fatalf("panel care did not open settings: %+v, keys %v", r, tv.State().Keys)
	}
	if slices.Contains(tv.State().DLNA.Actions, "SetAVTransportURI") {
		t.Error("panel care shouldn't cast anything")
	}
}

func TestScreenCheckCastReceiverAndMovingPattern(t *testing.T) {
	h := contract.New(t)
	device := contract.NewSim(t, func() (contract.Simulator, error) {
		return castsim.Start(castsim.Options{Host: contract.Loopback(t, castsim.CastPort, castsim.HTTPSPort, castsim.HTTPPort)})
	})
	h = h.With("NO_PROXY="+device.Host(), "no_proxy="+device.Host())
	h.ConfigTOML("default = 'casttv'\n[cast]\ndlna_port = 0\n[tv.casttv]\nkind = 'chromecast'\nhost = " + contract.TOMLString(device.Host()) + "\n")
	h.Stub("ffmpeg", `printf '%s\n' "$*" >> "$HOME/patterns"
for path do :; done
printf 'simulated pattern' > "$path"`)
	p := h.Start("test-screen")
	waitScreen(t, h, p, "White")
	if !strings.Contains(p.Out(), "previous app or input isn't known") {
		t.Errorf("unsupported restore wasn't explained: %s", p.Out())
	}
	// Prev wraps to the last, moving pattern. It should keep playing, not
	// receive a pause. EOF ends the foreground session as well as stop.
	p.Write("prev\n")
	waitScreen(t, h, p, "Moving gradient")
	p.CloseInput()
	if r := p.Wait(); r.Code != 0 || r.Err != "" {
		t.Fatalf("cast screen check failed: %+v", r)
	}
	var state struct {
		Messages []struct {
			NS, Type string
		}
		Loads []struct {
			Media struct{ ContentID string }
		}
	}
	device.State(&state)
	var media []string
	for _, m := range state.Messages {
		if m.NS == "media" && m.Type != "GET_STATUS" {
			media = append(media, m.Type)
		}
	}
	if !slices.Equal(media, []string{"LOAD", "PAUSE", "LOAD", "STOP"}) {
		t.Errorf("cast effects: %v", media)
	}
	if len(state.Loads) != 2 || !strings.HasSuffix(state.Loads[0].Media.ContentID, "white.mp4") ||
		!strings.HasSuffix(state.Loads[1].Media.ContentID, "gradient.mp4") {
		t.Errorf("wrong cast patterns: %v", state.Loads)
	}
	noScreenResidue(t, h)
}

func TestScreenCheckRefusesCECAndBadArguments(t *testing.T) {
	h := contract.New(t)
	h.ConfigTOML("default = 'desk'\n[tv.desk]\nkind = 'cec'\nhost = 'auto'\n")
	h.ForbidTools("ffmpeg")
	r := h.Beam("test-screen")
	if r.Code != 2 || !strings.Contains(r.Err, "can't receive screen test patterns") {
		t.Fatalf("CEC screen check: %+v", r)
	}
	r = h.Beam("test-screen", "--no-such-option")
	if r.Code != 2 || !strings.Contains(r.Err, "usage: rimokon test-screen") {
		t.Fatalf("invalid screen check arguments: %+v", r)
	}
}

func TestScreenCheckFailedGenerationLeavesTVUntouched(t *testing.T) {
	h, tv := screenHome(t)
	h.Stub("ffmpeg", `for path do :; done
printf 'partial' > "$path"; exit 1`)
	r := h.Beam("test-screen")
	if r.Code != 1 || !strings.Contains(r.Err, "couldn't generate the screen pattern") {
		t.Fatalf("failed generation: %+v", r)
	}
	if len(tv.State().Launches) != 0 || slices.Contains(tv.State().DLNA.Actions, "SetAVTransportURI") {
		t.Errorf("generation failure modified TV state: %+v", tv.State().DLNA.Actions)
	}
	noScreenResidue(t, h)
}

func TestScreenCheckOverrideDoesNotRestoreAnotherTV(t *testing.T) {
	if contract.OneLoopback() {
		t.Skip(contract.TwoSimulators)
	}
	h, configured := screenHome(t)
	other, err := dlnasim.Start(dlnasim.Options{Host: contract.Loopback(t, 1900), Name: "other"})
	must(t, err)
	t.Cleanup(func() { must(t, other.Close()) })
	h = h.With("CAST_HOST=" + other.Host())
	p := h.Start("test-screen")
	waitScreen(t, h, p, "White")
	if !strings.Contains(p.Out(), "previous app or input isn't known") {
		t.Error("didn't explain the unknown app on the overridden target")
	}
	p.Write("stop\n")
	p.CloseInput()
	if r := p.Wait(); r.Code != 0 {
		t.Fatalf("overridden screen check: %+v", r)
	}
	if !slices.Contains(other.State().Actions, "SetAVTransportURI") || other.State().State != "STOPPED" {
		t.Error("pattern didn't reach the overridden target or wasn't stopped")
	}
	if len(configured.State().Launches) != 0 || slices.Contains(configured.State().DLNA.Actions, "SetAVTransportURI") {
		t.Error("changed the configured TV instead of the overridden target")
	}
	noScreenResidue(t, h)
}

func TestScreenCheckDoesNotStopReplacementCast(t *testing.T) {
	h := contract.New(t)
	device := contract.NewSim(t, func() (contract.Simulator, error) {
		return castsim.Start(castsim.Options{Host: contract.Loopback(t, castsim.CastPort, castsim.HTTPSPort, castsim.HTTPPort)})
	})
	h = h.With("NO_PROXY="+device.Host(), "no_proxy="+device.Host())
	h.ConfigTOML("default = 'casttv'\n[cast]\ndlna_port = 0\n[tv.casttv]\nkind = 'chromecast'\nhost = " + contract.TOMLString(device.Host()) + "\n")
	h.Stub("ffmpeg", `for path do :; done; printf 'simulated pattern' > "$path"`)
	p := h.Start("test-screen")
	waitScreen(t, h, p, "White")
	device.Set(map[string]any{"foreign": "load"})
	p.Write("stop\n")
	p.CloseInput()
	if r := p.Wait(); r.Code != 0 {
		t.Fatalf("screen check stop: %+v", r)
	}
	var state struct {
		Media struct{ State string }
	}
	device.State(&state)
	if state.Media.State != "PLAYING" {
		t.Errorf("the other sender's video was stopped: %s", state.Media.State)
	}
	noScreenResidue(t, h)
}

func TestScreenCheckDoesNotStopReplacementDLNA(t *testing.T) {
	h, tv := screenHome(t)
	p := h.Start("test-screen")
	waitScreen(t, h, p, "White")

	// A different sender starts a new movie on the same simulator and the
	// user moves to another foreground app. The check no longer owns either.
	file := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("another sender's video"))
	}))
	defer file.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	player, err := dlna.FindPlayer(ctx, tv.Host(), 0)
	must(t, err)
	must(t, player.Load(ctx, dlna.Video{Title: "other", URL: file.URL + "/other.mp4", MIME: "video/mp4", Seekable: true}))
	must(t, player.Play(ctx, time.Second))
	must(t, tv.Set(map[string]any{"app": "youtube.leanback.v4"}))
	p.Write("stop\n")
	p.CloseInput()
	if r := p.Wait(); r.Code != 0 || r.Err != "" {
		t.Fatalf("screen check stop: %+v", r)
	}
	st := tv.State()
	if st.DLNA.State != "PLAYING" || st.App != "youtube.leanback.v4" || len(st.Launches) != 0 {
		t.Errorf("screen check overrode replacement playback: state %s, app %s, launches %v", st.DLNA.State, st.App, st.Launches)
	}
	noScreenResidue(t, h)
}

func TestScreenCheckDoesNotReopenOverNewForeground(t *testing.T) {
	h, tv := screenHome(t)
	p := h.Start("test-screen")
	waitScreen(t, h, p, "White")
	// Some TVs keep the old URI after switching apps. Do not infer ownership
	// of the physical screen just from that URI.
	must(t, tv.Set(map[string]any{"app": "youtube.leanback.v4"}))
	p.Write("next\n")
	p.CloseInput()
	if r := p.Wait(); r.Code != 0 || r.Err != "" {
		t.Fatalf("screen check exit after replacement app: %+v", r)
	}
	st := tv.State()
	if st.App != "youtube.leanback.v4" || len(st.Launches) != 0 || strings.Contains(st.DLNA.URI, "grey50.mp4") {
		t.Errorf("screen check changed the replacement app or advanced the pattern: %s, launches %v", st.App, st.Launches)
	}
	noScreenResidue(t, h)
}

func TestScreenCheckUncertainDLNAIdentity(t *testing.T) {
	h, tv := screenHome(t)
	p := h.Start("test-screen")
	waitScreen(t, h, p, "White")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	player, err := dlna.FindPlayer(ctx, tv.Host(), 0)
	must(t, err)
	must(t, player.Load(ctx, dlna.Video{Title: "cleared", URL: "", MIME: "video/mp4", Seekable: true}))
	p.Write("stop\n")
	p.CloseInput()
	r := p.Wait()
	if r.Code != 1 || !strings.Contains(r.Err, "couldn't confirm") {
		t.Fatalf("uncertain receiver identity: %+v", r)
	}
	if len(tv.State().Launches) != 0 {
		t.Error("reopened an app without knowing which video the TV now has")
	}
	noScreenResidue(t, h)
}
