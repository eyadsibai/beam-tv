//go:build linux || darwin

package androidtv

// Network debugging (ADB), and what it adds: screenshots, peek, what's playing, seeking,
// closing an app, and Moonlight.

import (
	"bufio"
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/installhint"
)

const adbHelp = "beam tv adb [status|setup|pair|connect|off]   network debugging (ADB) on the TV\n" +
	"\n" +
	"  beam tv adb [status]            whether it's set up and the TV answers\n" +
	"  beam tv adb setup               walk through turning it on and connecting (asks questions)\n" +
	"  beam tv adb pair [<ip>:]<port> <code>\n" +
	"                                  Android 11+ Wireless debugging: pair with the port and the\n" +
	"                                  6-digit code \"Pair device with pairing code\" shows, then connect\n" +
	"                                  (on the connection port, found by itself or asked for; without\n" +
	"                                  a terminal to ask, run beam tv adb connect <port> next)\n" +
	"  beam tv adb connect [port]      connect (5555 for Network debugging; Wireless debugging shows\n" +
	"                                  its own port under \"IP address & Port\") and save adb=1\n" +
	"  beam tv adb off                 stop using it for this TV (turn it off on the TV too)\n" +
	"\n" +
	"Optional. It adds screenshots (shot, peek), the installed apps, what's playing and where,\n" +
	"seeking, typing into any field, and Moonlight opening straight into beam screen.\n" +
	"It needs adb, from Android's platform-tools; adb keeps its key in ~/.android.\n"

// pngOf is a small PNG of one colour, as screencap writes.
func pngOf(width, height int, c color.NRGBA) string {
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			img.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		panic(err)
	}
	return b.String()
}

var (
	picture = pngOf(4, 3, color.NRGBA{200, 100, 50, 255})
	black   = pngOf(4, 3, color.NRGBA{0, 0, 0, 255})
)

func (h *home) adbStatus(rest string) string { return "adb:      " + h.Path("bin/adb") + "\n" + rest }

// ---------- beam tv adb ----------

func TestADB_StatusNotSetUp(t *testing.T) {
	h := newTV(t)
	for _, args := range [][]string{{"tv", "adb"}, {"tv", "adb", "status"}} {
		h.Beam(args...).Want(1, h.adbStatus("set up:   no (beam -t living tv adb setup)\n"), "")
	}
}

func TestADB_Status(t *testing.T) {
	h := newTV(t)
	h.withADB(nil)
	h.Beam("tv", "adb", "status").Want(0, h.adbStatus("set up:   yes, "+h.serial()+"\nTV:       answers\n"), "")
	h.wantADB(h.connectCalls()...)
}

func TestADB_StatusAlreadyConnected(t *testing.T) {
	h := newTV(t)
	h.withADB(map[string]string{"devstate": "device", "serial": h.serial()})
	h.Beam("tv", "adb", "status").Want(0, h.adbStatus("set up:   yes, "+h.serial()+"\nTV:       answers\n"), "")
	h.wantADB([]string{"devices"})
}

func TestADB_StatusUnauthorized(t *testing.T) {
	h := newTV(t)
	h.withADB(map[string]string{"devstate": "unauthorized", "serial": h.serial()})
	h.Beam("tv", "adb", "status").Want(1, h.adbStatus("set up:   yes, "+h.serial()+"\n"), errf("the TV hasn't "+
		"allowed this computer yet: accept \"Allow USB debugging?\" on the TV (tick \"Always allow\"), then try again. "+
		"If no prompt shows: beam -t living tv adb setup"))
}

func TestADB_StatusWithoutADBInstalled(t *testing.T) {
	h := newTV(t)
	h.withADB(nil)
	must(t, os.Remove(h.Path("bin/adb")))
	noADB := "It comes with Android's platform-tools: " + installhint.ADB.Hint()
	h.Beam("tv", "adb", "status").Want(1, "adb:      not installed: "+noADB+"\nset up:   yes, "+h.serial()+"\n", "")
	h.Beam("tv", "shot").Want(1, "", errf("adb isn't installed. %s", noADB))
}

func TestADB_Connect(t *testing.T) {
	h := newTV(t)
	h.Beam("tv", "adb", "connect").Want(0, "network debugging is set up ("+h.serial()+"). Now: beam -t living tv "+
		"shot, peek, apps, playing, seek\n", "")
	h.wantFile(config, "BEAM_TV=living\nBEAM_TV_living='"+h.line(line{adb: true})+"'\n")
	h.wantADB([]string{"devices"}, []string{"connect", h.serial()}, []string{"devices"})
}

func TestADB_ConnectOnAPort(t *testing.T) {
	h := newTV(t)
	h.Beam("tv", "adb", "connect", "37123").Want(0, "network debugging is set up ("+h.host+":37123). Now: beam -t "+
		"living tv shot, peek, apps, playing, seek\n", "")
	h.wantFile(config, "BEAM_TV=living\nBEAM_TV_living='"+h.line(line{adb: true})+" adbport=37123'\n")
}

func TestADB_ConnectRefused(t *testing.T) {
	h := newTV(t)
	h.adb(map[string]string{"connect": "failed to connect to '" + h.serial() + "': Connection refused"})
	h.Beam("tv", "adb", "connect").Want(1, "", errf("couldn't connect to adb at %s: failed to connect to '%s': "+
		"Connection refused. Is network debugging on? (beam -t living tv adb setup)", h.serial(), h.serial()))
	if strings.Contains(h.read(config), "adb=1") {
		t.Errorf("the config is %q", h.read(config))
	}
}

func TestADB_ConnectRefusedWithEscapes(t *testing.T) {
	// A deliberate difference: androidtv printed the control characters
	h := newTV(t)
	h.adb(map[string]string{"connect": "failed: \x1b[2J\x1b]0;x\x07no"})
	h.Beam("tv", "adb", "connect").Want(1, "", errf("couldn't connect to adb at %s: failed: [2J]0;xno. Is network "+
		"debugging on? (beam -t living tv adb setup)", h.serial()))
}

func TestADB_PairWithoutATerminal(t *testing.T) {
	// Paired, but with BEAM_NO_DISCOVERY adb isn't asked over mDNS for the port to connect on
	h := newTV(t)
	h.Beam("tv", "adb", "pair", "37099", "123456").Want(1, "paired.\n",
		errf(`now connect with the port under "IP address & Port": beam -t living tv adb connect <port>`))
	h.wantADB([]string{"pair", h.host + ":37099", "123456"})
}

func TestADB_PairWrongCode(t *testing.T) {
	newTV(t).Beam("tv", "adb", "pair", "37099", "654321").Want(1, "", errf("pairing didn't work: Failed: Wrong "+
		"password or connection was dropped. (the code changes each time the TV shows it)"))
}

func TestADB_PairUsage(t *testing.T) {
	h := newTV(t)
	h.Beam("tv", "adb", "pair", "37099").Want(1, "", errf("usage: beam -t living tv adb pair [<ip>:]<port> <code>   "+
		"(from \"Pair device with pairing code\")"))
	h.Beam("tv", "adb", "pair", nowhere+":37099", "123456").Want(1, "", errf("that's %s, not this TV (%s)", nowhere, h.host))
	h.wantADB()
}

func TestADB_SetupWithoutATerminal(t *testing.T) {
	newTV(t).Beam("tv", "adb", "setup").Want(1, "", errf("setup asks questions; without a terminal use: beam -t "+
		"living tv adb pair ... / beam -t living tv adb connect"))
}

func TestADB_Off(t *testing.T) {
	h := newTV(t)
	h.withADB(nil)
	h.Beam("tv", "adb", "off").Want(0, "Beam no longer uses network debugging on this TV; turn it off on the TV "+
		"too (Developer options), if nothing else uses it\n", "")
	h.wantFile(config, "BEAM_TV=living\nBEAM_TV_living='"+h.line(line{})+"'\n")
	h.wantADB([]string{"disconnect", h.serial()})
}

func TestADB_Unknown(t *testing.T) {
	newTV(t).Beam("tv", "adb", "nonsense").Want(1, "", "androidtv: unknown adb command 'nonsense'\n"+adbHelp)
}

func TestADB_AndroidTVHostElsewhere(t *testing.T) {
	h := newTV(t)
	h.withADB(nil)
	elsewhere := h.with("ANDROIDTV_HOST=" + nowhere)
	elsewhere.Beam("tv", "adb", "connect").Want(1, "", errf("network debugging is set up for the configured TV; "+
		"pick it with beam -t <name>, not ANDROIDTV_HOST"))
	elsewhere.Beam("tv", "shot").Want(1, "", needsADB("shot"))
}

func TestADB_Needed(t *testing.T) {
	h := newTV(t)
	for args, what := range map[string]string{"shot": "shot", "tv playing": "what's playing", "tv seek 10": "seek",
		"tv close netflix": "close"} {
		h.Beam(strings.Fields(args)...).Want(1, "", needsADB(what))
	}
	// (the home's PATH has no mpv, which peek asks for first)
	h.Beam("tv", "peek").Want(1, "", errf("peek needs mpv to show the TV's screen (%s)", installhint.MPV.Hint()))
	h.wantADB()
}

// ---------- screenshots ----------

func TestScreenshots_ToAFile(t *testing.T) {
	h := newTV(t)
	h.withADB(map[string]string{"screen.png": picture})
	out := h.Path("tv.png")
	h.Beam("shot", out).Want(0, out+"\n", "")
	h.wantFile("tv.png", picture)
	h.wantADB(append(h.connectCalls(), []string{"-s", h.serial(), "exec-out", "screencap -p"})...)
}

func TestScreenshots_ToStdout(t *testing.T) {
	h := newTV(t)
	h.withADB(map[string]string{"screen.png": picture})
	h.Beam("shot", "-").Want(0, picture, "")
}

func TestScreenshots_ToPictures(t *testing.T) {
	h := newTV(t)
	h.withADB(map[string]string{"screen.png": picture})
	pics := h.Path("pics")
	r := h.with("XDG_PICTURES_DIR=" + pics).Beam("shot")
	r.WantMatch(0, regexp.QuoteMeta(pics)+`/tv-\d{8}-\d{6}\.png\n`, "")
	if got, err := os.ReadFile(strings.TrimSpace(r.Out)); err != nil || string(got) != picture {
		t.Errorf("%s: %v, %q", r.Out, err, got)
	}
}

func TestScreenshots_Black(t *testing.T) {
	h := newTV(t)
	h.withADB(map[string]string{"screen.png": black})
	h.Beam("shot", "-").Want(0, black, "note: the screenshot is black: the TV hides protected video (Netflix, "+
		"Prime Video, live TV, HDMI inputs) from screenshots\n")
}

func TestScreenshots_NotAPicture(t *testing.T) {
	h := newTV(t)
	h.withADB(map[string]string{"screen.png": "error: no display\n"})
	h.Beam("shot", "-").Want(1, "", errf("the TV didn't send a picture: error: no display"))
}

// ---------- peek: ends by the signal that stops it, mpv closed and the TV's screenshots gone ----------

// mpv stands in for mpv: it takes the frames sent to its socket, noting its pid in
// $HOME/frames for each one.
func mpv(args []string) int {
	var sock string
	for _, a := range args {
		if s, ok := strings.CutPrefix(a, "--input-ipc-server="); ok {
			sock = s
		}
	}
	if slow, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), "mpv-slow")); err == nil { // an mpv slow to start
		d, _ := time.ParseDuration(strings.TrimSpace(string(slow)))
		time.Sleep(d)
	}
	l, err := net.Listen("unix", sock)
	if err != nil {
		fmt.Fprintln(os.Stderr, "mpv:", err)
		return 1
	}
	conn, err := l.Accept()
	if err != nil {
		return 1
	}
	for lines := bufio.NewScanner(conn); lines.Scan(); {
		if strings.Contains(lines.Text(), "loadfile") {
			f, err := os.OpenFile(filepath.Join(os.Getenv("HOME"), "frames"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
			if err != nil {
				return 1
			}
			fmt.Fprintln(f, os.Getpid())
			f.Close()
		}
	}
	return 0
}

// peeking is a home whose TV has a screen to show, and mpv to show it.
func peeking(t *testing.T) *home {
	h := newTV(t)
	h.withADB(map[string]string{"screen.png": pngOf(4, 2, color.NRGBA{10, 20, 30, 255})})
	h.Install("mpv")
	return h
}

// aFrame waits for mpv to have been sent a frame, the TV's screenshots in a folder.
func (h *home) aFrame() {
	h.t.Helper()
	h.Within(30*time.Second, "a frame", func() bool { b, _ := os.ReadFile(h.Path("frames")); return bytes.HasSuffix(b, []byte("\n")) })
	if len(h.peekFolders()) == 0 {
		h.t.Error("no folder of the TV's screenshots")
	}
}

func (h *home) peekFolders() []string {
	found, _ := filepath.Glob(h.Path("tmp", "lgtv-peek-*"))
	return found
}

// wantTidy checks mpv has gone, and the TV's screenshots with it.
func (h *home) wantTidy() {
	h.t.Helper()
	pid, err := strconv.Atoi(strings.Fields(h.read("frames"))[0])
	must(h.t, err)
	if err := syscall.Kill(pid, 0); err != syscall.ESRCH {
		h.t.Errorf("mpv (%d) is still there: %v", pid, err)
	}
	if left := h.peekFolders(); len(left) > 0 {
		h.t.Errorf("the TV's screenshots are still there: %q", left)
	}
}

func TestPeek_CtrlCStopsAScriptToo(t *testing.T) {
	h := peeking(t)
	tm := h.ScriptInTerminal(`for i in 1 2 3; do beam peek 0.3; echo "went on: $?"; done`)
	h.aFrame()
	tm.Type("\x03")
	if r := tm.End(); r.Code != 0 {
		t.Errorf("exit %d", r.Code)
	}
	if s := tm.Screen(); strings.Contains(s, "went on") || !strings.Contains(s, "ended -2\r\n") {
		t.Errorf("the terminal shows %q, want the script ended by SIGINT (ended -2)", s)
	}
	h.wantTidy()
}

// An mpv slow to start (its first start, building its font cache; a busy computer) is waited
// for while it runs: #405, where a loaded runner's took more than the 5 s peek gave it.
func TestPeek_AnMpvSlowToStart(t *testing.T) {
	h := peeking(t)
	h.File("mpv-slow", "6s", 0o600)
	p := h.Start("peek", "0.3")
	h.Within(30*time.Second, "a frame, or peek's end", func() bool {
		b, _ := os.ReadFile(h.Path("frames"))
		return bytes.HasSuffix(b, []byte("\n")) || p.Ended()
	})
	if p.Ended() {
		r := p.Wait()
		t.Fatalf("peek ended before mpv showed a frame: exit %d, stderr %q", r.Code, r.Err)
	}
	p.Signal(syscall.SIGTERM)
	if r := p.Wait(); r.Code != -int(syscall.SIGTERM) || r.Out != "" {
		t.Errorf("exit %d, stdout %q; stderr %q", r.Code, r.Out, r.Err)
	}
	h.wantTidy()
}

func TestPeek_SigtermAndSighup(t *testing.T) {
	t.Parallel()
	for _, s := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(s.String(), func(t *testing.T) {
			h := peeking(t)
			p := h.Start("peek", "0.3")
			h.aFrame()
			p.Signal(s)
			if r := p.Wait(); r.Code != -int(s) || r.Out != "" {
				t.Errorf("exit %d, stdout %q; stderr %q", r.Code, r.Out, r.Err)
			}
			h.wantTidy()
		})
	}
}

func TestPeek_ABlackScreen(t *testing.T) {
	// said once, however many frames come black (no test in Python had it)
	h := peeking(t)
	h.adb(map[string]string{"screen.png": black})
	p := h.Start("peek", "0.3")
	h.Until("two frames", func() bool { b, _ := os.ReadFile(h.Path("frames")); return bytes.Count(b, []byte("\n")) >= 2 })
	p.Signal(syscall.SIGTERM)
	r := p.Wait()
	if note := "watching the TV; close the window or press Ctrl+C to stop\nnote: the screenshot is black: the TV hides protected video (Netflix, Prime Video, live TV, HDMI " +
		"inputs) from screenshots\n"; r.Code != -int(syscall.SIGTERM) || r.Out != "" || r.Err != note {
		t.Errorf("exit %d, stdout %q, stderr %q; want the note once", r.Code, r.Out, r.Err)
	}
}

func TestPeek_BeforeItsWindowOpens(t *testing.T) {
	// adb is still being asked whether the TV is there
	t.Parallel()
	for _, s := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(s.String(), func(t *testing.T) {
			h := peeking(t)
			h.adb(map[string]string{"hang": "1"})
			p := h.Start("peek", "0.3")
			h.Until("adb", func() bool { return len(h.adbCalls()) > 0 })
			p.Signal(s)
			p.Wait().Want(-int(s), "", "")
			if _, err := os.Stat(h.Path("frames")); err == nil {
				t.Error("mpv was sent a frame")
			}
		})
	}
}

// ---------- what's playing, seeking, closing an app, Moonlight ----------

func TestPlaying(t *testing.T) {
	h := newTV(t)
	h.withADB(map[string]string{"dump": fixture("adb/uptime.txt") + fixture("adb/dumpsys-media_session-13.txt")})
	h.Beam("tv", "playing").Want(0, "app:      Netflix (com.netflix.ninja)\ntitle:    Stranger Things, Chapter One: "+
		"The Vanishing\nchannel:  Season 1\nstate:    paused\nposition: 30:34\n", "")
	h.wantADB(append(h.connectCalls(), h.shell("cat /proc/uptime; dumpsys media_session"))...)
}

func TestPlaying_JSON(t *testing.T) {
	h := newTV(t)
	h.withADB(map[string]string{"dump": fixture("adb/uptime.txt") + fixture("adb/dumpsys-media_session-14.txt")})
	h.Beam("tv", "playing", "--json").Want(0, `{"app": "Spotify", "package": "com.spotify.tv.android", "id": "", `+
		`"title": "Bohemian Rhapsody", "channel": "Queen", "state": "playing", "position": 70, "duration": 0}`+"\n", "")
}

func TestPlaying_Nothing(t *testing.T) {
	h := newTV(t)
	h.withADB(map[string]string{"dump": fixture("adb/uptime.txt")})
	h.Beam("tv", "playing").Want(1, "nothing is playing (or the app doesn't say)\n", "")
	h.Beam("tv", "playing", "--json").Want(0, "null\n", "")
}

func TestPlaying_PositionPast64Bits(t *testing.T) {
	// A deliberate difference: not a position, so 0:00. androidtv printed it, hours and all
	h := newTV(t)
	dump := strings.Replace(fixture("adb/dumpsys-media_session-13.txt"), "position=1834000", "position="+strings.Repeat("9", 30), 1)
	if !strings.Contains(dump, strings.Repeat("9", 30)) {
		t.Fatal("the fixture has no position=1834000")
	}
	h.withADB(map[string]string{"dump": fixture("adb/uptime.txt") + dump})
	r := h.Beam("tv", "playing")
	if lines := strings.Split(strings.TrimSuffix(r.Out, "\n"), "\n"); lines[len(lines)-1] != "position: 0:00" {
		t.Errorf("stdout %q, want it to end position: 0:00", r.Out)
	}
}

func TestPlaying_Seek(t *testing.T) {
	h := newTV(t)
	h.withADB(withPlayer("100", "10"))
	h.Beam("tv", "seek", "2:10").Want(0, "2:10\n", "")
	if at, err := strconv.ParseFloat(h.read("adb/position"), 64); err != nil || at != 130 {
		t.Errorf("the player is at %q", h.read("adb/position"))
	}
}

func TestPlaying_SeekRelative(t *testing.T) {
	h := newTV(t)
	h.withADB(withPlayer("100", "10"))
	h.Beam("tv", "seek", "-20").Want(0, "1:20\n", "")
}

func TestPlaying_SeekCloseEnough(t *testing.T) {
	h := newTV(t)
	h.withADB(withPlayer("100", "10"))
	h.Beam("tv", "seek", "104").Want(0, "1:40\n", "")
	if hasCall(h.adbCalls(), h.shell("cmd media_session dispatch fast-forward")) {
		t.Error("it fast-forwarded")
	}
}

func TestPlaying_SeekTooFar(t *testing.T) {
	// Bounded: a long way in small steps ends short, and says so
	h := newTV(t)
	h.withADB(withPlayer("0", "1"))
	h.Beam("tv", "seek", "1:00:00").Want(1, "2:01\n", errf("got to 2:01, not 1:00:00: the app jumps too little for "+
		"that distance; seek again, or seek in the app"))
}

func TestPlaying_SeekNothingPlaying(t *testing.T) {
	h := newTV(t)
	h.withADB(map[string]string{"dump": fixture("adb/uptime.txt")})
	h.Beam("tv", "seek", "10").Want(1, "", errf("nothing is playing that says where it is"))
}

func TestPlaying_SeekUsage(t *testing.T) {
	h := newTV(t)
	h.Beam("tv", "seek").Want(1, "", errf("usage: beam tv seek <secs|M:SS|H:MM:SS|+N|-N>"))
	h.Beam("tv", "seek", "soon").Want(1, "", errf("not a time: 'soon' (seconds, M:SS or H:MM:SS)"))
}

func TestPlaying_Close(t *testing.T) {
	h := newTV(t)
	h.withADB(map[string]string{"components": fixture("adb/query-activities.txt")})
	h.Beam("tv", "close", "netflix").Want(0, "closed com.netflix.ninja\n", "")
	h.Beam("tv", "close", "settings").Want(0, "closed com.android.tv.settings\n", "")
	var stopped [][]string
	for _, c := range h.adbCalls() {
		if strings.Contains(c[len(c)-1], "force-stop") {
			stopped = append(stopped, c)
		}
	}
	if want := [][]string{h.shell("am force-stop com.netflix.ninja"), h.shell("am force-stop com.android.tv.settings")}; fmt.Sprint(stopped) != fmt.Sprint(want) {
		t.Errorf("adb stopped %q, want %q", stopped, want)
	}
}

func TestPlaying_CloseUsage(t *testing.T) {
	newTV(t).Beam("tv", "close").Want(1, "", errf("usage: beam tv close <name|package>"))
}

func TestPlaying_Moonlight(t *testing.T) {
	h := newTV(t)
	h.withADB(map[string]string{"installed": "1"})
	h.Beam("tv", "moonlight", "0123456789abcdef", "5").Want(0, "opened Moonlight into the stream\n", "")
	h.wantADB(append(h.connectCalls(), h.shell("pm path com.limelight"), h.shell("am force-stop com.limelight"),
		h.shell("am start -n com.limelight/.ShortcutTrampoline --es UUID 0123456789abcdef --es AppId 5 --es AppName Desktop"))...)
	h.wantLaunches()
}

func TestPlaying_MoonlightNotInstalled(t *testing.T) {
	h := newTV(t)
	h.withADB(nil)
	h.Beam("tv", "moonlight").Want(1, "", errf("Moonlight isn't installed on the TV; install it from Google Play "+
		"(Moonlight Game Streaming)"))
}

func TestPlaying_MoonlightRefused(t *testing.T) {
	h := newTV(t)
	refused := "Error: Activity class {com.limelight/com.limelight.ShortcutTrampoline} does not exist."
	h.withADB(map[string]string{"installed": "1", "am_start_err": refused + "\n"})
	h.Beam("tv", "moonlight", "0123456789abcdef", "5").Want(1, "", errf("Moonlight didn't open: %s", refused))
}

func TestPlaying_MoonlightWithoutADB(t *testing.T) {
	// Through the remote: only to Moonlight's own screen
	h := newTV(t)
	h.Beam("tv", "moonlight", "0123456789abcdef", "5").Want(0, "opened Moonlight; on the TV, pick this computer, then "+
		"Desktop\n", "")
	h.Beam("tv", "moonlight").Want(0, "opened Moonlight\n", "")
	h.wantLaunches(market+"com.limelight", market+"com.limelight")
	h.Beam("tv", "moonlight", "one").Want(1, "", errf("usage: beam tv moonlight [<host-uuid> <app-id>]"))
}
