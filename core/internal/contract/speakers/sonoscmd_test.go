//go:build linux || darwin

package speakers

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// beam sonos: Beam's own volume, relative_volume, mute and playback, and soco-cli for the rest.

// socoSays is what the stand-in for soco-cli (Programs' "sonos") does in a home: its
// soco.json there.
type socoSays struct {
	Do      string   // echo, stdin, stream, ran or signals
	Handled []string // signals: the ones it notes, and then ends at
	Seconds float64  // signals: how long it waits for one, or go-on
}

// soco stands in for soco-cli's `sonos HOST ...`, as its soco.json says.
func soco(args []string) int {
	home := os.Getenv("HOME")
	b, err := os.ReadFile(filepath.Join(home, "soco.json"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "sonos stand-in:", err)
		return 2
	}
	var says socoSays
	if err := json.Unmarshal(b, &says); err != nil {
		fmt.Fprintln(os.Stderr, "sonos stand-in:", err)
		return 2
	}
	exists := func(name string) bool { _, err := os.Stat(filepath.Join(home, name)); return err == nil }
	switch says.Do {
	case "echo": // its arguments, and output with control characters in it
		fmt.Println(strings.Join(args, " "), "unbuffered="+os.Getenv("PYTHONUNBUFFERED"))
		os.Stdout.WriteString("PLAY\x1b]0;owned\x07ING\ttab\n")
		os.Stderr.WriteString("oops\x1b[2J\x7f\n")
		return 3
	case "stdin":
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		fmt.Println("got", strings.TrimSpace(line))
	case "stream": // a line, and the next once go-on is there
		fmt.Println("first")
		for end := time.Now().Add(20 * time.Second); !exists("go-on") && time.Now().Before(end); {
			time.Sleep(50 * time.Millisecond)
		}
		fmt.Println("second")
	case "ran":
		fmt.Println("ran")
	case "signals": // ends 0 half a second after the first signal it notes, or at go-on
		names := map[string]syscall.Signal{"SIGINT": syscall.SIGINT, "SIGTERM": syscall.SIGTERM, "SIGHUP": syscall.SIGHUP}
		told := make(chan struct{}, 1)
		got := make(chan os.Signal, 3)
		for _, n := range says.Handled {
			signal.Notify(got, names[n])
		}
		go func() {
			for s := range got {
				f, _ := os.OpenFile(filepath.Join(home, "told"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
				for n, sig := range names {
					if sig == s {
						fmt.Fprintln(f, n)
					}
				}
				f.Close()
				select {
				case told <- struct{}{}:
				default:
				}
			}
		}()
		fmt.Println("started")
		os.WriteFile(filepath.Join(home, "ready"), nil, 0o600)
		end := time.After(time.Duration(says.Seconds * float64(time.Second)))
		for wait := true; wait; {
			select {
			case <-told:
				time.Sleep(500 * time.Millisecond)
				wait = false
			case <-end:
				wait = false
			case <-time.After(20 * time.Millisecond):
				wait = !exists("go-on")
			}
		}
	default:
		fmt.Fprintln(os.Stderr, "sonos stand-in: what's", says.Do)
		return 2
	}
	return 0
}

// installSoco puts soco-cli's stand-in on the PATH, doing this.
func (h *home) installSoco(says socoSays) {
	h.t.Helper()
	b, err := json.Marshal(says)
	must(h.t, err)
	h.File("soco.json", string(b), 0o600)
	h.Install("sonos")
}

func TestSonosCommand_Volume(t *testing.T) {
	h := newHome(t)
	h.ok("25\n", "sonos", "volume")
	h.ok("", "sonos", "volume", "40")
	h.ok("", "sonos", "volume", "150")
	want(t, "actions", actions(h.sonos), []string{"GetVolume", "SetVolume DesiredVolume=40", "SetVolume DesiredVolume=100"})
}

func TestSonosCommand_RelativeVolume(t *testing.T) {
	h := newHome(t)
	h.ok("", "sonos", "relative_volume", "-3")
	h.ok("", "sonos", "relative_volume", "+10")
	want(t, "actions", actions(h.sonos), []string{"SetRelativeVolume Adjustment=-3", "SetRelativeVolume Adjustment=10"})
	want(t, "the volume", h.sonosVolume(), 32)
}

func TestSonosCommand_AHugeStep(t *testing.T) {
	// sent as it is: the speaker holds it to 0-100 (or refuses it)
	h := newHome(t)
	h.ok("", "sonos", "relative_volume", "99999999999")
	want(t, "actions", actions(h.sonos), []string{"SetRelativeVolume Adjustment=99999999999"})
	want(t, "the volume", h.sonosVolume(), 100)
}

func TestSonosCommand_Mute(t *testing.T) {
	h := newHome(t)
	h.ok("off\n", "sonos", "mute")
	h.ok("", "sonos", "mute", "on")
	h.ok("on\n", "sonos", "mute")
	h.ok("", "sonos", "mute", "off")
	want(t, "muted", h.sonos.State().Muted, false)
}

func TestSonosCommand_Playback(t *testing.T) {
	h := newHome(t)
	for _, state := range []string{"PLAYING", "PAUSED_PLAYBACK", "STOPPED", "TRANSITIONING"} {
		set(t, h.sonos, to{"playback": state})
		h.ok(state+"\n", "sonos", "playback")
	}
}

func TestSonosCommand_Usage(t *testing.T) {
	h := newHome(t)
	h.fails(sonosUsage, "sonos")
	for _, c := range []struct {
		args []string
		err  string
	}{{[]string{"volume", "abc"}, "sonos: usage: volume [0-100]\n"},
		{[]string{"volume", "-5"}, "sonos: usage: volume [0-100]\n"},
		{[]string{"relative_volume", "x"}, "sonos: usage: relative_volume <+/-N>\n"},
		{[]string{"relative_volume"}, "sonos: usage: beam sonos relative_volume N\n"},
		{[]string{"mute", "maybe"}, "sonos: usage: beam sonos mute [on|off]\n"},
		{[]string{"playback", "now"}, "sonos: usage: beam sonos playback\n"},
		{[]string{"volume", "1", "2"}, "sonos: usage: beam sonos volume [N]\n"}} {
		h.fails(c.err, append([]string{"sonos"}, c.args...)...)
	}
	want(t, "actions", actions(h.sonos), []string{})
}

func TestSonosCommand_Refused(t *testing.T) {
	h := newHome(t)
	set(t, h.sonos, to{"errors": to{"GetTransportInfo": 501}})
	h.fails("sonos: the speaker refused GetTransportInfo (UPnP error 501)\n", "sonos", "playback")
}

func TestSonosCommand_WithoutSocoCLI(t *testing.T) {
	h := newHome(t)
	for _, cmd := range []string{"play", "list_queue"} {
		h.fails("beam: beam sonos knows volume, relative_volume, mute and playback; for '"+cmd+"', install soco-cli\n",
			"sonos", cmd, "x")
	}
}

func TestSonosCommand_NotASonos(t *testing.T) {
	h := newHome(t)
	h.configured("den", "speaker", h.speakerLines())
	for _, args := range [][]string{{"volume"}, {"playback"}, {"play"}, {}} {
		h.fails(notSonos, append([]string{"sonos"}, args...)...)
	}
	want(t, "the HEOS calls", calls(h.heos), []string{})
}

func TestSonosCommand_TheOnlySpeakerSetUp(t *testing.T) {
	h := newHome(t)
	h.configured("", "", []string{"BEAM_SONOS_arc=127.0.0.1"})
	h.ok("25\n", "sonos", "volume")
}

func TestSonosCommand_OneWithNoAddress(t *testing.T) {
	h := newHome(t)
	h.Config(`BEAM_SPEAKER_den="sonos"`)
	h.installSoco(socoSays{Do: "ran"})
	for _, args := range [][]string{{"pause"}, {"volume"}, {}} {
		h.fails("beam: the Sonos has no address; give its BEAM_SPEAKER_ line one (\"sonos <address>\")\n",
			append([]string{"sonos"}, args...)...)
	}
}

func TestSonosCommand_NoneSetUp(t *testing.T) {
	h := newHome(t)
	h.configured("", "", nil)
	h.fails("beam: no speaker set up (beam setup finds them)\n", "sonos", "volume")
	h.fails("beam: no speaker set up (beam setup finds them)\n", "sonos")
}

func TestSonosCommand_WhichSpeaker(t *testing.T) {
	h := newHome(t)
	h.configured("", "", h.speakerLines())
	h.fails("beam: which speaker? beam -s <name> ... (arc, den, study, upstairs)\n", "sonos", "volume")
	h.ok("25\n", "-s", "arc", "sonos", "volume")
}

// beam sonos <anything else> runs soco-cli's `sonos HOST ...`: here a stand-in.

func TestSonosPassthrough_ItsOutputWithoutControlCharactersAndItsExitStatus(t *testing.T) {
	h := newHome(t)
	h.installSoco(socoSays{Do: "echo"})
	h.Beam("sonos", "list_queue", "--x").Want(3, "127.0.0.1 list_queue --x unbuffered=1\nPLAY]0;ownedING\ttab\n", "oops[2J\n")
	want(t, "actions", actions(h.sonos), []string{})
}

func TestSonosPassthrough_StdinGoesThrough(t *testing.T) {
	h := newHome(t)
	h.installSoco(socoSays{Do: "stdin"})
	h.input("cats\n").ok("got cats\n", "sonos", "queue_search")
}

func TestSonosPassthrough_ItStreams(t *testing.T) {
	// A command that keeps printing (track_follow) shows each line as it comes. Through a
	// terminal, as it's used: the bash beam's filter (tr) holds back what goes into a pipe.
	h := newHome(t)
	h.installSoco(socoSays{Do: "stream"})
	before := len(h.coreRuns())
	h.freshBash()
	tm := h.Terminal("sonos", "track_follow")
	tm.WaitFor("first")
	if strings.Contains(tm.Screen(), "second") {
		t.Fatalf("second came before go-on: %q", tm.Screen())
	}
	h.File("go-on", "", 0o600)
	tm.WaitFor("second\r\n")
	tm.WantEnd(0)
	if got := tm.Screen(); got != "first\r\nsecond\r\n" {
		t.Errorf("the terminal shows %q", got)
	}
	h.whoDid("beam sonos track_follow")
	if ran := h.coreRuns()[before:]; contract.InGo() && (len(ran) != 1 || !strings.HasPrefix(ran[0], "beam ")) {
		t.Errorf("beam sonos track_follow: beam-core ran as %q, want once, as beam", ran)
	}
}

// beam sonos <a soco-cli command>, stopped: soco-cli exits 0 at a Ctrl-C (its own handler),
// and beam ends by the signal all the same, so whatever runs beam stops too.

func (h *home) untilReady() {
	h.t.Helper()
	h.Within(30*time.Second, "soco-cli's stand-in to start", func() bool {
		_, err := os.Stat(h.Path("ready"))
		return err == nil
	})
}

func (h *home) told() string {
	b, _ := os.ReadFile(h.Path("told"))
	return string(b)
}

// fresh takes away the files a stand-in's run leaves.
func (h *home) fresh(names ...string) {
	for _, n := range append(names, "told", "ready", "go-on") {
		os.Remove(h.Path(n))
	}
}

func TestSonosPassthroughSignals_CtrlCStopsWhatRunsBeam(t *testing.T) {
	h := newHome(t)
	log := filepath.Join("state", "beam", "beam.log")
	for _, c := range []struct{ what, script string }{
		{"&&", `beam sonos play_file x && echo went on`},
		{";", `beam sonos play_file x; echo went on`},
		{"a loop", `for i in 1 2 3; do beam sonos play_file x; done; echo went on`}} {
		h.installSoco(socoSays{Do: "signals", Handled: []string{"SIGINT"}, Seconds: 20})
		h.fresh(log)
		tm := h.ScriptInTerminal(c.script)
		h.untilReady()
		tm.WaitFor("started")
		tm.Type("\x03")
		tm.WantEnd(0)
		screen := tm.Screen()
		if !strings.Contains(screen, "ended -2\r\n") || strings.Contains(screen, "went on") || strings.Count(screen, "started") != 1 {
			t.Errorf("%s: the terminal shows %q", c.what, screen) // bash itself: beam died of the signal
		}
		// once: the terminal told it, so beam mustn't tell it again
		if told := h.told(); told != "SIGINT\n" {
			t.Errorf("%s: soco-cli was told %q", c.what, told)
		}
		b, _ := os.ReadFile(h.Path(log))
		if !regexp.MustCompile(` ERROR \[\d+\] sonos: exit 130 in `).Match(b) {
			t.Errorf("%s: the log has %q", c.what, b)
		}
	}
}

func TestSonosPassthroughSignals_ASignalForBeamAlone(t *testing.T) {
	h := newHome(t)
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		h.installSoco(socoSays{Do: "signals", Handled: []string{"SIGINT", "SIGTERM", "SIGHUP"}, Seconds: 2})
		h.fresh()
		p := h.Start("sonos", "track_follow")
		p.CloseInput()
		h.untilReady()
		p.Signal(sig)
		if r := p.Wait(); r.Code != -int(sig) {
			t.Errorf("after %v: exit %d, want %d", sig, r.Code, -int(sig))
		}
	}
}

func TestSonosPassthroughSignals_OneInTheBackgroundIsTold(t *testing.T) {
	// A job of its own in the terminal: a SIGINT for it isn't the terminal's Ctrl-C
	h := newHome(t)
	if !contract.InGo() {
		t.Skip("the bash beam doesn't tell soco-cli: it waits for its end")
	}
	h.installSoco(socoSays{Do: "signals", Handled: []string{"SIGINT"}, Seconds: 20})
	tm := h.ScriptInTerminal(`set -m; beam sonos track_follow & until [ -e "` + h.Path("ready") + `" ]; do sleep 0.05; done; ` +
		`kill -INT $!; wait $!; echo "beam: $?"`)
	tm.WantEnd(0)
	if !strings.Contains(tm.Screen(), "beam: 130\r\n") {
		t.Errorf("the terminal shows %q", tm.Screen())
	}
	if told := h.told(); told != "SIGINT\n" {
		t.Errorf("soco-cli was told %q", told)
	}
}

func TestSonosPassthroughSignals_IgnoredSignalsStayIgnored(t *testing.T) {
	// as nohup ignores SIGHUP, and a script SIGINT for what it runs in the background
	h := newHome(t)
	h.installSoco(socoSays{Do: "signals", Seconds: 20})
	p := h.Script(`trap '' HUP INT; exec beam sonos track_follow`)
	p.CloseInput()
	h.untilReady()
	for _, sig := range []syscall.Signal{syscall.SIGHUP, syscall.SIGINT} {
		must(t, syscall.Kill(-p.PID(), sig))
	}
	time.Sleep(500 * time.Millisecond)
	if p.Ended() {
		t.Fatal("it ended by a signal that was ignored")
	}
	h.File("go-on", "", 0o600)
	p.Wait().Want(0, "started\n", "")
}
