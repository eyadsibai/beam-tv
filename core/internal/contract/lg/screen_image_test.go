//go:build linux || darwin

package lg

import (
	"bufio"
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

const (
	screenBlack   = "note: the screenshot is black: the TV hides protected video (Netflix, Prime Video, live TV, HDMI inputs) from screenshots\n"
	screenPeeking = "watching the TV; close the window or press Ctrl+C to stop\n"
	// Digests of the original Python simulator's solid 960x540 JPEGs.
	screenDefaultJPEG = "c0dd01929d705f4da29e20d3790c019b5e5b8874a19bff618c4b1bb91f650814"
	screenBlackJPEG   = "0261e37c498f114e12a6b3ac914f733e323de62a31322d24ae8c959ac0ed06c4"
)

func TestScreenShot(t *testing.T) {
	screenAliases(t, func(h *home, prefix []string) {
		shot := screenCommand(prefix, "shot")
		r := h.Beam(shot...)
		r.WantMatch(0, regexp.QuoteMeta(h.Path("Pictures", "tv-"))+"[0-9]{8}-[0-9]{6}\\.png\n", "")
		if r.Code != 0 {
			h.t.FailNow()
		}
		got := screenPNG(h.t, screenRead(h.t, strings.TrimSuffix(r.Out, "\n")), 960, 540)
		want := color.NRGBA{R: 24, G: 32, B: 48, A: 255}
		if absColor(got.R, want.R) > 3 || absColor(got.G, want.G) > 3 || absColor(got.B, want.B) > 3 {
			h.t.Errorf("default screenshot RGB = %v, want within 3 of %v", got, want)
		}
		if got := h.state().Fetches; got != 1 {
			h.t.Errorf("fetched %d screenshots, want 1", got)
		}

		h.Beam(screenCommand(shot, "tv.jpg")...).Want(0, "tv.jpg\n", "")
		if got := screenDigest(screenRead(h.t, h.Path("tv.jpg"))); got != screenDefaultJPEG {
			h.t.Errorf("the simulator's JPEG was not saved byte for byte: SHA-256 %s", got)
		}
		must(h.t, os.Mkdir(h.Path("sub"), 0o700))
		h.Beam(screenCommand(shot, "./sub/../tv2.JPEG")...).Want(0, "sub/../tv2.JPEG\n", "")
		h.Beam(screenCommand(shot, "~/tv3.jpg")...).Want(0, h.Path("tv3.jpg")+"\n", "")

		r = h.Beam(screenCommand(shot, "-")...)
		r.Want(0, r.Out, "")
		screenPNG(h.t, []byte(r.Out), 960, 540)

		frame := image.NewNRGBA(image.Rect(0, 0, 64, 36))
		red := color.NRGBA{R: 200, G: 10, B: 10, A: 255}
		draw.Draw(frame, frame.Bounds(), image.NewUniform(red), image.Point{}, draw.Src)
		var data bytes.Buffer
		must(h.t, png.Encode(&data, frame))
		h.sim.Set(to{"screenshot": base64.StdEncoding.EncodeToString(data.Bytes())})
		h.Beam(screenCommand(shot, "a.png")...).Want(0, "a.png\n", "")
		if got := screenPNG(h.t, screenRead(h.t, h.Path("a.png")), 64, 36); got != red {
			h.t.Errorf("red PNG pixel = %v, want %v", got, red)
		}
		h.Beam(screenCommand(shot, "a.jpg")...).Want(0, "a.jpg\n", "")
		if got := screenRead(h.t, h.Path("a.jpg")); !bytes.HasPrefix(got, []byte("\xff\xd8\xff")) {
			h.t.Error("PNG screenshot was not converted to JPEG")
		}
		h.sim.Set(to{"screenshot": []int{0, 0, 0}})
		h.Beam(screenCommand(shot, "black.png")...).Want(0, "black.png\n", screenBlack)
		if got := screenPNG(h.t, screenRead(h.t, h.Path("black.png")), 960, 540); got != (color.NRGBA{A: 255}) {
			h.t.Errorf("black screenshot pixel = %v", got)
		}
	})
}

func TestScreenShotErrors(t *testing.T) {
	screenAliases(t, func(h *home, prefix []string) {
		for _, name := range []string{"tv.gif", "tv", ".png", ""} {
			h.Beam(screenCommand(prefix, "shot", name)...).Want(1, "", "lgtv: beam tv shot saves a .png or a .jpg\n")
		}
		if got := h.state().Shots; got != 0 {
			h.t.Errorf("invalid paths took %d screenshots", got)
		}
		h.sim.Set(to{"errors": to{"ssap://tv/executeOneShot": screenDenied}})
		h.Beam(screenCommand(prefix, "shot", "x.png")...).Want(1, "", "lgtv: shot failed: "+screenDenied+"\n")
		h.mpv(1).Beam(screenCommand(prefix, "peek")...).Want(1, "", screenPeeking+"lgtv: peek failed: "+screenDenied+"\n")
	})
}

func screenPNG(t *testing.T, data []byte, width, height int) color.NRGBA {
	t.Helper()
	got, err := png.Decode(bytes.NewReader(data))
	must(t, err)
	if size := got.Bounds().Size(); size.X != width || size.Y != height {
		t.Errorf("PNG dimensions = %v, want (%d,%d)", size, width, height)
	}
	return color.NRGBAModel.Convert(got.At(0, 0)).(color.NRGBA)
}

func absColor(got, want uint8) int { return max(int(got)-int(want), int(want)-int(got)) }

func screenRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	must(t, err)
	return data
}

func screenDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

type screenMPVLog struct {
	PID    int
	Args   []string
	Frames []string
}

func (h *home) mpv(frames int) *home {
	h.t.Helper()
	h.Install("mpv")
	if err := os.Remove(h.Path("mpv.log")); err != nil && !errors.Is(err, os.ErrNotExist) {
		h.t.Fatal(err)
	}
	return h.with("BEAM_TEST_MPV_FRAMES=" + strconv.Itoa(frames))
}

// screenMPV accepts mpv's local JSON IPC protocol, hashes each picture it was asked to
// display, and exits once it has seen the number specified by the test.
func screenMPV(args []string) int {
	var sock string
	for _, arg := range args {
		if value, ok := strings.CutPrefix(arg, "--input-ipc-server="); ok {
			sock = value
		}
	}
	frames, err := strconv.Atoi(cmp.Or(os.Getenv("BEAM_TEST_MPV_FRAMES"), "1"))
	if err != nil || sock == "" {
		return 2
	}
	srv, err := net.Listen("unix", sock)
	if err != nil {
		return 2
	}
	defer srv.Close()
	conn, err := srv.Accept()
	if err != nil {
		return 2
	}
	defer conn.Close()
	seen := screenMPVLog{PID: os.Getpid(), Args: make([]string, len(args))}
	for i, arg := range args {
		seen.Args[i] = strings.ReplaceAll(arg, sock, "SOCK")
	}
	log := filepath.Join(os.Getenv("HOME"), "mpv.log")
	lines := bufio.NewScanner(conn)
	for len(seen.Frames) < frames && lines.Scan() {
		var line struct {
			Command []string
		}
		if err := json.Unmarshal(lines.Bytes(), &line); err != nil || len(line.Command) < 2 || line.Command[0] != "loadfile" {
			return 2
		}
		frame, err := os.ReadFile(line.Command[1])
		if err != nil {
			return 2
		}
		seen.Frames = append(seen.Frames, screenDigest(frame))
		if _, err := conn.Write([]byte("{\"request_id\": 0, \"error\": \"success\"}\n")); err != nil {
			return 2
		}
		data, err := json.Marshal(seen)
		if err != nil {
			return 2
		}
		if err := os.WriteFile(log+".part", data, 0o600); err != nil {
			return 2
		}
		if err := os.Rename(log+".part", log); err != nil {
			return 2
		}
	}
	return 0
}

func (h *home) mpvFrames(count int) screenMPVLog {
	h.t.Helper()
	var seen screenMPVLog
	h.Until("mpv to show "+strconv.Itoa(count)+" frames", func() bool {
		data, err := os.ReadFile(h.Path("mpv.log"))
		return err == nil && json.Unmarshal(data, &seen) == nil && len(seen.Frames) >= count
	})
	return seen
}

func TestScreenPeek(t *testing.T) {
	screenAliases(t, func(h *home, prefix []string) {
		peek := screenCommand(prefix, "peek")
		h.Beam(peek...).Want(1, "", "lgtv: peek needs mpv to show the TV's screen (sudo pacman -S mpv)\n")
		for _, interval := range []string{"soon", "1,5", ""} {
			h.Beam(screenCommand(peek, interval)...).Want(1, "", "lgtv: usage: beam tv peek [seconds between frames]\n")
		}
		h.sim.Set(to{"screenshot": []int{0, 0, 0}})
		h.mpv(2).Beam(screenCommand(peek, "0.3")...).Want(0, "", screenPeeking+screenBlack)
		seen := h.mpvFrames(2)
		want := []string{"--really-quiet", "--title=LG TV", "--idle=yes", "--force-window=yes",
			"--image-display-duration=inf", "--keep-open=yes", "--no-osc", "--osd-level=0", "--input-ipc-server=SOCK"}
		if !slices.Equal(seen.Args, want) {
			h.t.Errorf("mpv args = %q, want %q", seen.Args, want)
		}
		if !slices.Equal(seen.Frames, []string{screenBlackJPEG, screenBlackJPEG}) {
			h.t.Errorf("mpv frames = %q, want two unmodified black JPEGs", seen.Frames)
		}
	})
}

func TestScreenPeekIntervals(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"screenshot": []int{0, 0, 0}})
	for _, interval := range []string{"٠.٣", "-nan", "+NaN"} {
		h.mpv(1).Beam("peek", interval).Want(0, "", screenPeeking+screenBlack)
	}
}

func TestScreenPeekSignals(t *testing.T) {
	h := newTV(t).inGo()
	h.t.Run("interrupt-script", func(t *testing.T) {
		term := h.mpv(1000000).ScriptInTerminal("for i in 1 2 3; do beam peek 0.3; echo 'went on'; done")
		pid := h.mpvFrames(2).PID
		term.Type("\x03")
		wantInterruptedScript(t, term)
		wantMPVGone(t, pid)
	})
	h.t.Run("ignored-interrupt", func(t *testing.T) {
		p := h.mpv(20).Script("trap '' INT; exec beam peek 0.3")
		h.mpvFrames(2)
		p.CtrlC()
		time.Sleep(700 * time.Millisecond)
		if p.Ended() {
			t.Error("peek ended by an ignored SIGINT")
		}
		p.Wait().Want(0, "", screenPeeking)
	})
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP} {
		h.t.Run(sig.String(), func(t *testing.T) {
			p := h.mpv(1000000).Start("peek", "0.3")
			pid := h.mpvFrames(2).PID
			entries, err := os.ReadDir(h.Path("tmp"))
			must(t, err)
			if len(entries) == 0 {
				t.Error("peek did not create a temporary frame directory")
			}
			p.Signal(sig)
			p.Wait().Want(-int(sig), "", screenPeeking)
			wantMPVGone(t, pid)
			entries, err = os.ReadDir(h.Path("tmp"))
			must(t, err)
			if len(entries) != 0 {
				t.Errorf("temporary frame directory was not removed: %v", entries)
			}
		})
	}
}

func wantMPVGone(t *testing.T, pid int) {
	t.Helper()
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("mpv is still alive: pid %d (%v)", pid, err)
	}
}

func wantInterruptedScript(t *testing.T, term *contract.Terminal) {
	t.Helper()
	term.WantEnd(0)
	if got := term.Screen(); !strings.Contains(got, "ended -2\r\n") || strings.Contains(got, "went on") {
		t.Errorf("Ctrl-C did not stop the loop: %q", got)
	}
}
