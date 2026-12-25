//go:build linux || darwin

package rimokon

import (
	"context"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/message"
	"github.com/eyadsibai/rimokon/core/internal/py"
	castsim "github.com/eyadsibai/rimokon/core/internal/sim/cast"
	dlnasim "github.com/eyadsibai/rimokon/core/internal/sim/dlna"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
	"github.com/eyadsibai/rimokon/core/internal/sim/samsung"
)

func messageRenderer(t *testing.T, h *contract.Home) {
	t.Helper()
	ffmpeg, err := message.FFmpeg(context.Background())
	contract.Need(t, err == nil, "message playback needs FFmpeg")
	h.Stub("ffmpeg", `printf '%s\n' "$@" >> "$HOME/render-args"
exec `+py.ShellQuote(ffmpeg)+` "$@"`)
}

func TestMessageDurationAndClearUsage(t *testing.T) {
	h := contract.New(t)
	h.ConfigTOML("[broken")
	h.ForbidTools("ffmpeg")
	for _, args := range [][]string{{"--for", "4s", "text"}, {"--for", "601s", "text"}, {"--for", "0", "text"}, {"--for", "bad", "text"}, {"--clear", "text"}, {"--over", "--clear"}, {"--stdin", "--clear"}, {"--size", "large", "--clear"}, {"--stdin", "text"}, {}} {
		r := h.Beam(append([]string{"message"}, args...)...)
		if r.Code != 2 || strings.Contains(r.Err, "TOML") {
			t.Errorf("%v returned %+v", args, r)
		}
	}
	for _, args := range [][]string{{"message", "--help"}, {"help", "message"}} {
		r := h.Beam(args...)
		for _, part := range []string{"--save", "--clear", "--over", "--for", "15s", "5s", "10m", "--stdin", "exit 3"} {
			if r.Code != 0 || !strings.Contains(r.Out, part) {
				t.Errorf("missing %s in %v", part, args)
			}
		}
	}
}

func TestMessageLGShowsAndClearsOnlyItsOwnPicture(t *testing.T) {
	h, tv := screenHome(t)
	messageRenderer(t, h)
	h.Beam("message", "--clear").Want(0, "", "")
	if len(tv.State().DLNA.Actions) != 0 {
		t.Fatal("idle clear contacted the TV")
	}
	h.ConfigTOML("default = 'living'\n[cast]\ndlna_port = 0\n[tv.living]\nkind = 'lg'\nhost = " + contract.TOMLString(tv.Host()) + "\n[tv.other]\nkind = 'dlna'\nhost = '127.0.0.10'\n")
	p := h.Start("message", "--stdin", "--for", "10m")
	p.Write("Private dinner 123\n")
	p.CloseInput()
	waitScreen(t, h, p, "Showing message")
	st := tv.State().DLNA
	u, err := url.Parse(st.URI)
	if err != nil || !strings.HasSuffix(u.Path, ".mp4") || len(u.Path) < 24 || st.State != "PAUSED_PLAYBACK" || len(st.Fetches) == 0 {
		t.Fatalf("message film was not fetched and held: %s", st.State)
	}
	h.Beam("-t", "other", "message", "--clear").Want(0, "", "")
	if p.Ended() || tv.State().DLNA.State != "PAUSED_PLAYBACK" {
		t.Fatal("clear on a different TV ended this message")
	}
	if r := h.Beam("-t", "other", "message", "second"); r.Code != 1 || strings.Contains(r.Err, "--clear") || !strings.Contains(r.Err, "already") {
		t.Fatalf("replaced the first message: %+v", r)
	}
	h.Beam("message", "--clear").Want(0, "", "")
	r := p.Wait()
	if r.Code != 0 || r.Err != "" {
		t.Fatalf("show: %+v", r)
	}
	last := tv.State()
	if last.DLNA.State != "STOPPED" || last.App != "com.webos.app.hdmi1" || len(last.Launches) != 1 {
		t.Fatalf("stop and restore: %s, %s, %v", last.DLNA.State, last.App, last.Launches)
	}
	for _, file := range []string{"render-args", "state/beam/beam.log", "state/rimokon/beam.log"} {
		b, _ := os.ReadFile(h.Path(file))
		if strings.Contains(string(b)+r.Out+r.Err+st.URI, "Private dinner") {
			t.Fatal("exposed the message")
		}
	}
	if c, err := net.DialTimeout("tcp", u.Host, time.Second); err == nil {
		c.Close()
		t.Fatal("temporary server still listening")
	}
	if files, _ := filepath.Glob(h.Path("run/cast/message-*")); len(files) != 0 {
		t.Fatal("left message files behind")
	}
	h.Beam("message", "--clear").Want(0, "", "")
	if len(tv.State().Launches) != 1 {
		t.Fatal("second clear restored twice")
	}
}

func TestMessageDLNAExpires(t *testing.T) {
	h := contract.New(t)
	tv, err := dlnasim.Start(dlnasim.Options{Host: contract.Loopback(t, 1900), Name: "TV"})
	must(t, err)
	t.Cleanup(func() { must(t, tv.Close()) })
	h.ConfigTOML("default='den'\n[cast]\ndlna_port=0\n[tv.den]\nkind='dlna'\nhost=" + contract.TOMLString(tv.Host()) + "\n")
	messageRenderer(t, h)
	p := h.Start("message", "--for", "5s", "Dinner")
	waitScreen(t, h, p, "Showing message")
	start := time.Now()
	first := tv.State().URI
	if r := p.Wait(); r.Code != 0 || time.Since(start) < 4500*time.Millisecond || tv.State().State != "STOPPED" {
		t.Fatalf("expiry: %+v (%s)", r, tv.State().State)
	}
	p = h.Start("message", "Dinner")
	waitScreen(t, h, p, "Showing message")
	if tv.State().URI == first {
		t.Fatal("message URL reused")
	}
	p.Signal(syscall.SIGINT)
	if r := p.Wait(); r.Code != -int(syscall.SIGINT) || tv.State().State != "STOPPED" {
		t.Fatalf("interrupt: %+v", r)
	}
}

func TestMessageCastOwnership(t *testing.T) {
	for name, takeover := range map[string]bool{"ours": false, "taken over": true} {
		t.Run(name, func(t *testing.T) {
			h := contract.New(t)
			tv := contract.NewSim(t, func() (contract.Simulator, error) {
				return castsim.Start(castsim.Options{Host: contract.Loopback(t, castsim.CastPort, castsim.HTTPSPort, castsim.HTTPPort)})
			})
			h = h.With("NO_PROXY="+tv.Host(), "no_proxy="+tv.Host())
			h.ConfigTOML("default='den'\n[cast]\ndlna_port=0\n[tv.den]\nkind='chromecast'\nhost=" + contract.TOMLString(tv.Host()) + "\n")
			messageRenderer(t, h)
			p := h.Start("message", "Dinner")
			waitScreen(t, h, p, "Showing message")
			if takeover {
				tv.Set(map[string]any{"foreign": "load"})
			}
			h.Beam("message", "--clear").Want(0, "", "")
			if r := p.Wait(); r.Code != 0 {
				t.Fatalf("cast: %+v", r)
			}
			var st struct {
				Messages []struct{ NS, Type string }
				Media    struct{ State string }
			}
			tv.State(&st)
			var actions []string
			for _, m := range st.Messages {
				if m.NS == "media" && m.Type != "GET_STATUS" {
					actions = append(actions, m.Type)
				}
			}
			want := []string{"LOAD", "PAUSE"}
			if !takeover {
				want = append(want, "STOP")
			}
			if !slices.Equal(actions, want) || takeover && st.Media.State != "PLAYING" {
				t.Fatalf("Cast effects %v, state %s", actions, st.Media.State)
			}
		})
	}
}

func TestMessageLGInterruptAndTakeover(t *testing.T) {
	for _, phase := range []string{"during-load", "showing", "another-app"} {
		t.Run(phase, func(t *testing.T) {
			var load lg.Load
			if phase == "during-load" {
				load = lg.Load{Held: time.Minute, Unknown: time.Hour}
			}
			h, tv := screenHome(t, load)
			messageRenderer(t, h)
			p := h.Start("message", "Dinner")
			if phase == "during-load" {
				h.Within(30*time.Second, "message loading", func() bool { return p.Ended() || tv.State().DLNA.State == "PLAYING" })
				if p.Ended() {
					t.Fatalf("message never loaded: %v", p.Wait())
				}
			} else {
				waitScreen(t, h, p, "Showing message")
			}
			if phase == "another-app" {
				must(t, tv.Set(map[string]any{"app": "youtube.leanback.v4"}))
			}
			p.Signal(syscall.SIGINT)
			if r := p.Wait(); r.Code != -int(syscall.SIGINT) {
				t.Fatalf("interrupt: %+v", r)
			}
			st := tv.State()
			if phase == "another-app" {
				if len(st.Launches) != 0 || st.App != "youtube.leanback.v4" {
					t.Fatal("restored over a new app")
				}
			} else if st.DLNA.State != "STOPPED" || len(st.Launches) != 1 {
				t.Fatal("message not stopped and input restored")
			}
		})
	}
}

func TestMessageDoesNotWakeLG(t *testing.T) {
	for power, why := range map[string]string{
		"Active Standby": "is off, so the message wasn't shown. To turn it on: rimokon -t living on",
		"Screen Off":     "has its picture off, so the message wasn't shown. To turn it on: rimokon -t living tv screen on",
		"off":            "is off or can't be reached, so the message wasn't shown. To turn it on: rimokon -t living on",
	} {
		t.Run(power, func(t *testing.T) {
			h, tv := screenHome(t)
			must(t, tv.Set(map[string]any{"power": power}))
			h.ForbidTools("ffmpeg")
			h.Beam("message", "Dinner").Want(3, "", "lgtv: the living TV "+why+"\n")
			st := tv.State()
			if st.Power != power || len(st.Launches) != 0 || slices.Contains(st.DLNA.Actions, "SetAVTransportURI") {
				t.Fatalf("tried to show a message when power was %q", st.Power)
			}
		})
	}
}

func TestMessageSamsungStandby(t *testing.T) {
	h := contract.New(t)
	tv := contract.NewSim(t, func() (contract.Simulator, error) {
		return samsung.Start(samsung.Options{Host: contract.Loopback(t, samsung.Ports...)})
	})
	h.ConfigTOML("default='den'\n[tv.den]\nkind='samsung'\nhost=" + contract.TOMLString(tv.Host()) + "\n")
	tv.Set(map[string]any{"power": "standby"})
	h.ForbidTools("ffmpeg")
	h.Beam("message", "Dinner").Want(3, "", "samsungtv: the den TV is off, so the message wasn't shown. To turn it on: rimokon -t den on\n")
}

const nobody = "127.0.0.9" // a loopback address nothing answers on

func TestMessageCastHostWinsOverDriverAddress(t *testing.T) {
	h, tv := screenHome(t)
	must(t, tv.Set(map[string]any{"power": "Screen Off"}))
	h.ForbidTools("ffmpeg")
	h.With("CAST_HOST="+tv.Host(), "LGTV_HOST="+nobody).Beam("message", "Dinner").
		Want(3, "", "lgtv: the living TV has its picture off, so the message wasn't shown. To turn it on: rimokon -t living tv screen on\n")
}

func TestMessageDoesNotRetryARejectedKey(t *testing.T) {
	h, tv := screenHome(t)
	before := tv.State().Registrations
	must(t, tv.Set(map[string]any{"forget": true, "pairing": "deny"}))
	h.ForbidTools("ffmpeg")
	r := h.Beam("message", "Dinner")
	st := tv.State()
	if r.Code != 1 || !strings.Contains(r.Err, "pair") || st.Registrations != before+1 || st.Paired != 0 || len(st.DLNA.Actions) != 0 {
		t.Fatalf("forgotten key: %+v, registrations %d, paired %d", r, st.Registrations-before, st.Paired)
	}
}

func TestMessageRefusesAnotherLGAtTheSavedAddress(t *testing.T) {
	for _, via := range []string{"saved", "CAST_HOST", "LGTV_HOST", "both", "different LG override", "no key"} {
		t.Run(via, func(t *testing.T) {
			h, tv := screenHome(t)
			h.ConfigTOML("default='living'\n[tv.living]\nkind='lg'\nhost=" + contract.TOMLString(tv.Host()) + "\nmac='aa:bb:cc:dd:ee:ff'\n")
			h.Stub("ip", `echo "$3 dev lan0 lladdr `+lg.DefaultMAC+` REACHABLE"`)
			h.ForbidTools("ffmpeg")
			before := tv.State()
			switch via {
			case "CAST_HOST", "LGTV_HOST":
				h = h.With(via + "=" + tv.Host())
			case "both":
				h = h.With("CAST_HOST="+tv.Host(), "LGTV_HOST="+tv.Host())
			case "different LG override":
				h = h.With("CAST_HOST="+tv.Host(), "LGTV_HOST="+nobody)
			case "no key":
				must(t, os.Remove(h.Path("config/beam/keys/living.lg-client-key")))
				h = h.With("CAST_HOST=" + tv.Host())
			}
			r := h.Beam("message", "Dinner")
			st := tv.State()
			if r.Code != 1 || r.Err != "lgtv: message failed: another device answers at the TV's address. Run rimokon setup to confirm the TV\n" ||
				st.Registrations != before.Registrations || len(st.Launches) != 0 || len(st.DLNA.Actions) != 0 {
				t.Fatalf("wrong receiver: %d extra registrations, actions %v, %+v", st.Registrations-before.Registrations, st.DLNA.Actions, r)
			}
		})
	}
}

func TestMessageCastDeliveryBoundary(t *testing.T) {
	for _, phase := range []string{"unreachable", "unreachable DLNA", "refused after load"} {
		t.Run(phase, func(t *testing.T) {
			h := contract.New(t)
			kind, ports := "chromecast", []int{castsim.CastPort, castsim.HTTPSPort, castsim.HTTPPort}
			if phase == "unreachable DLNA" {
				kind, ports = "dlna", []int{1900}
			}
			host := contract.Loopback(t, ports...)
			h.ConfigTOML("default='den'\n[cast]\ndlna_port=0\n[tv.den]\nkind='" + kind + "'\nhost=" + contract.TOMLString(host) + "\n")
			messageRenderer(t, h)
			if phase != "refused after load" {
				r := h.Beam("message", "Dinner")
				if r.Code != 3 || !strings.HasSuffix(r.Err, "the den TV is off or can't be reached, so the message wasn't shown. Turn it on with its own remote.\n") {
					t.Fatalf("before sending: %+v", r)
				}
				return
			}
			tv := contract.NewSim(t, func() (contract.Simulator, error) {
				return castsim.Start(castsim.Options{Host: host})
			})
			// Only PAUSE loses the receiver. A failing cleanup STOP could
			// otherwise mask a wrong exit code from PAUSE.
			tv.Set(map[string]any{"foreign_control_reply": "PAUSE"})
			r := h.Beam("message", "Dinner")
			var st struct{ Messages []struct{ Type string } }
			tv.State(&st)
			if r.Code != 1 || !strings.Contains(r.Err, "couldn't hold the message") || !slices.ContainsFunc(st.Messages, func(m struct{ Type string }) bool { return m.Type == "PAUSE" }) {
				t.Fatalf("after sending: %+v, actions %v", r, st.Messages)
			}
		})
	}
}

func TestMessageInterruptWhileReading(t *testing.T) {
	h := contract.New(t)
	p := h.Start("message", "--stdin", "--save", h.Path("out.png"))
	// Send the signal after the child has installed its cancellation handler.
	p.Write("part")
	time.Sleep(200 * time.Millisecond)
	// The writer stays open just as it would for an interactive message.
	p.Signal(syscall.SIGINT)
	select {
	case <-time.After(2 * time.Second):
		if !p.Ended() {
			p.CloseInput()
			p.Wait()
			t.Fatal("Ctrl-C blocked on the input writer")
		}
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
	if r := p.Wait(); r.Code != -int(syscall.SIGINT) {
		t.Fatalf("interrupt: %+v", r)
	}
}

func TestMessageInterruptDuringRender(t *testing.T) {
	h, tv := screenHome(t)
	h.Stub("ffmpeg", `echo rendering > "$HOME/rendering"
exec sleep 45`)
	p := h.Start("message", "Dinner")
	h.Until("rendering", func() bool { _, err := os.Stat(h.Path("rendering")); return err == nil })
	p.Signal(syscall.SIGINT)
	if r := p.Wait(); r.Code != -int(syscall.SIGINT) || slices.Contains(tv.State().DLNA.Actions, "SetAVTransportURI") {
		t.Errorf("interrupted render: %+v", r)
	}
	if files, _ := filepath.Glob(h.Path("run/cast/message-*")); len(files) != 0 {
		t.Fatal("temporary message files left behind")
	}
}

func TestMessageLeavesAChangedAppDuringLoading(t *testing.T) {
	h, tv := screenHome(t, lg.Load{Held: time.Second, Unknown: time.Second})
	messageRenderer(t, h)
	p := h.Start("message", "--for", "5s", "Dinner")
	h.Within(15*time.Second, "receiver loading", func() bool { return p.Ended() || tv.State().DLNA.State == "PLAYING" })
	if p.Ended() {
		t.Fatalf("message never started %v", p.Wait())
	}
	must(t, tv.Set(map[string]any{"app": "youtube.leanback.v4"}))
	r := p.Wait()
	st := tv.State()
	if r.Code != 1 || !strings.Contains(r.Err, "another app") || !strings.Contains(r.Err, "before") || st.App != "youtube.leanback.v4" || len(st.Launches) != 0 {
		t.Fatalf("overrode the app opened during load: %s, %v, %+v", st.App, st.Launches, r)
	}
}

// While a message is on, the app in front is one of the LG's own players, and not someone's
// choice: which one depends on the model.
func TestMessageIsShownByAnyOfTheLGsPlayers(t *testing.T) {
	h, tv := screenHome(t, lg.Load{Held: time.Second, Unknown: time.Second})
	messageRenderer(t, h)
	for _, player := range []string{"com.webos.app.mediaplayer", "com.webos.app.mediadiscovery", "com.webos.app.photovideo"} {
		must(t, tv.Set(map[string]any{"app": "com.webos.app.hdmi1"}))
		before := len(tv.State().Launches)
		p := h.Start("message", "--for", "10m", "Dinner")
		h.Within(15*time.Second, "receiver loading", func() bool { return p.Ended() || tv.State().DLNA.State == "PLAYING" })
		must(t, tv.Set(map[string]any{"app": player}))
		waitScreen(t, h, p, "Showing message")
		h.Beam("message", "--clear").Want(0, "", "")
		r := p.Wait()
		if st := tv.State(); r.Code != 0 || r.Err != "" || st.App != "com.webos.app.hdmi1" || len(st.Launches) != before+1 {
			t.Fatalf("%s: %+v, then %s, %v", player, r, st.App, st.Launches)
		}
	}
}

func messageRendering(t *testing.T) (*contract.Home, *lg.Sim, *contract.Process) {
	t.Helper()
	h, tv := screenHome(t)
	ff, err := message.FFmpeg(context.Background())
	contract.Need(t, err == nil, "message needs FFmpeg")
	h.Stub("ffmpeg", `touch "$HOME/rendering"
while ! test -e "$HOME/go"; do sleep 0.05; done
exec `+py.ShellQuote(ff)+` "$@"`)
	p := h.Start("message", "--for", "5s", "Dinner")
	h.Within(10*time.Second, "render", func() bool { _, err := os.Stat(h.Path("rendering")); return err == nil })
	return h, tv, p
}

func TestMessageTVTurnedOffDuringRendering(t *testing.T) {
	h, tv, p := messageRendering(t)
	must(t, tv.Set(map[string]any{"power": "Active Standby"}))
	h.File("go", "", 0600)
	r := p.Wait()
	if r.Code != 3 || !strings.Contains(r.Err, "the living TV is off") || slices.Contains(tv.State().DLNA.Actions, "SetAVTransportURI") {
		t.Fatalf("TV went into standby before sending: %+v", r)
	}
}

func TestMessageRestoresAppOpenedDuringRendering(t *testing.T) {
	h, tv, p := messageRendering(t)
	must(t, tv.Set(map[string]any{"app": "youtube.leanback.v4"}))
	h.File("go", "", 0600)
	r := p.Wait()
	st := tv.State()
	if r.Code != 0 || !strings.Contains(r.Out, "Showing message") || !slices.Contains(st.DLNA.Actions, "SetAVTransportURI") || len(st.Launches) != 1 || st.App != "youtube.leanback.v4" {
		t.Fatalf("message missing or wrong app restored: code %d, loads %v, launches %v", r.Code, st.DLNA.Actions, st.Launches)
	}
}
