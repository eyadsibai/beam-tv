package lgtv

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

func utf8Valid(s string) bool { return utf8.ValidString(s) }

// caller makes a request on the TV's socket and returns its payload.
type caller func(uri string) (*py.Object, error)

// maxPixels is the most pixels a screenshot may have (Pillow's own limit; a 4K screen is
// 8.3 million): the picture comes over the network, and a tiny file can declare a huge size.
const maxPixels = 89478485

// maxFile is the most a screenshot file may be: a 4K JPEG is a few MB, a 4K PNG under 30.
const maxFile = 64 << 20

// screenshot is a picture of the TV's screen: the file the TV sent (a JPEG, usually), and
// its pixels as RGB.
type screenshot struct {
	data []byte
	w, h int
	rgb  []byte
}

// decodeScreenshot reads the picture's pixels, as Pillow's convert("RGB") does.
func decodeScreenshot(data []byte) (*screenshot, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("couldn't decode the TV's screenshot: %v", err)
	}
	if cfg.Width*cfg.Height > maxPixels || cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, errors.New("the TV's screenshot is too big to read")
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("couldn't decode the TV's screenshot: %v", err)
	}
	b := img.Bounds()
	s := &screenshot{data: data, w: b.Dx(), h: b.Dy(), rgb: make([]byte, 0, b.Dx()*b.Dy()*3)}
	switch m := img.(type) {
	case *image.YCbCr:
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				c := m.YCbCrAt(x, y)
				r, g, bl := ycbcrToRGB(c.Y, c.Cb, c.Cr)
				s.rgb = append(s.rgb, r, g, bl)
			}
		}
	default:
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				r, g, bl, a := img.At(x, y).RGBA()
				// Pillow's convert("RGB") drops alpha without blending
				if a != 0 && a != 0xffff {
					r, g, bl = r*0xffff/a, g*0xffff/a, bl*0xffff/a
				}
				s.rgb = append(s.rgb, byte(r>>8), byte(g>>8), byte(bl>>8))
			}
		}
	}
	return s, nil
}

// ycbcrToRGB is libjpeg's conversion (the one Pillow uses), with its rounding.
func ycbcrToRGB(y, cb, cr uint8) (uint8, uint8, uint8) {
	yy := float64(y)
	cbf, crf := float64(cb)-128, float64(cr)-128
	clamp := func(v float64) uint8 {
		v += 0.5
		if v < 0 {
			return 0
		}
		if v > 255 {
			return 255
		}
		return uint8(v)
	}
	return clamp(yy + 1.402*crf), clamp(yy - 0.344136*cbf - 0.714136*crf), clamp(yy + 1.772*cbf)
}

// at is the (r, g, b) at x, y, clamped to the picture's edges.
func (s *screenshot) at(x, y int) (int, int, int) {
	x = min(max(x, 0), s.w-1)
	y = min(max(y, 0), s.h-1)
	i := (y*s.w + x) * 3
	return int(s.rgb[i]), int(s.rgb[i+1]), int(s.rgb[i+2])
}

// gray is the brightness at x, y, weighted as Pillow's convert("L") (ITU-R 601-2).
func (s *screenshot) gray(x, y int) int {
	r, g, b := s.at(x, y)
	return (r*19595 + g*38470 + b*7471 + 0x8000) >> 16
}

// brightest is the largest channel value anywhere in the picture.
func (s *screenshot) brightest() int {
	m := 0
	for _, c := range s.rgb {
		if int(c) > m {
			m = int(c)
		}
	}
	return m
}

func (s *screenshot) image() *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, s.w, s.h))
	for i, j := 0, 0; i < len(s.rgb); i, j = i+3, j+4 {
		img.Pix[j], img.Pix[j+1], img.Pix[j+2], img.Pix[j+3] = s.rgb[i], s.rgb[i+1], s.rgb[i+2], 255
	}
	return img
}

// encode is the picture as a "png" or "jpeg" file.
func (s *screenshot) encode(format string) ([]byte, error) {
	var buf bytes.Buffer
	var err error
	if format == "jpeg" {
		err = jpeg.Encode(&buf, s.image(), &jpeg.Options{Quality: 90})
	} else {
		err = png.Encode(&buf, s.image())
	}
	return buf.Bytes(), err
}

// fetchScreenshot is the picture file at the TV's uri, refused past limit.
func fetchScreenshot(uri string, limit int) ([]byte, error) {
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
		Proxy:           http.ProxyFromEnvironment,
		TLSClientConfig: tlsConfig(""),
		DialContext:     (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
	}}
	resp, err := client.Get(uri)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP Error %d: %s", resp.StatusCode, strings.TrimPrefix(resp.Status, fmt.Sprint(resp.StatusCode)+" "))
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > limit {
		return nil, errors.New("the TV's screenshot is too big to read")
	}
	return data, nil
}

// tvScreenshot is the TV's screen. A TV busy loading an app's artwork can time out one
// capture; the next usually works.
func tvScreenshot(call caller) (*screenshot, error) {
	for attempt := 1; ; attempt++ {
		p, err := call("ssap://tv/executeOneShot")
		if err != nil {
			return nil, err
		}
		uri, ok := p.Get("imageUri").(string)
		if !ok {
			return nil, keyError{"imageUri"}
		}
		data, err := fetchScreenshot(uri, maxFile)
		var shot *screenshot
		if err == nil {
			shot, err = decodeScreenshot(data)
		}
		if err == nil {
			return shot, nil
		}
		if attempt == 2 {
			return nil, err
		}
		time.Sleep(500 * time.Millisecond)
	}
}

const blackNote = "the screenshot is black: the TV hides protected video (Netflix, Prime Video, " +
	"live TV, HDMI inputs) from screenshots"

func looksBlack(s *screenshot) bool { return s.brightest() < 16 }

// expandUser is os.path.expanduser.
func expandUser(p string) string {
	if !strings.HasPrefix(p, "~") {
		return p
	}
	rest := p[1:]
	i := strings.IndexByte(rest, '/')
	user := rest
	if i >= 0 {
		user = rest[:i]
	}
	if user != "" {
		return p // another user's home: as Python, only when it can be looked up; kept as is
	}
	home := os.Getenv("HOME")
	if home == "" {
		return p
	}
	return strings.TrimRight(home, "/") + rest
	// (os.path.expanduser("~") with HOME="/" is "/")
}

// pathStr is str(pathlib.Path(p)): repeated slashes and "." parts gone.
func pathStr(p string) string {
	if p == "" {
		return "."
	}
	abs := strings.HasPrefix(p, "/")
	var parts []string
	for _, part := range strings.Split(p, "/") {
		if part != "" && part != "." {
			parts = append(parts, part)
		}
	}
	out := strings.Join(parts, "/")
	if abs {
		if strings.HasPrefix(p, "//") && !strings.HasPrefix(p, "///") {
			return "//" + out
		}
		return "/" + out
	}
	if out == "" {
		return "."
	}
	return out
}

// suffix is pathlib's Path.suffix.
func suffix(p string) string {
	name := filepath.Base(p)
	if i := strings.LastIndexByte(name, '.'); i > 0 && i < len(name)-1 {
		return name[i:]
	}
	return ""
}

// picturesDir is where screenshots go: the XDG pictures folder.
func picturesDir() string {
	d := os.Getenv("XDG_PICTURES_DIR")
	if d == "" {
		if out, ok := runOutput(2*time.Second, "xdg-user-dir", "PICTURES"); ok {
			d = py.Strip(out)
		}
	}
	home := pathStr(os.Getenv("HOME"))
	if d == "" || d == home {
		return filepath.Join(home, "Pictures")
	}
	return pathStr(d)
}

func isJPEG(data []byte) bool { return bytes.HasPrefix(data, []byte{0xff, 0xd8, 0xff}) }

func cmdShot(tv *TV, args []string) error {
	out := ""
	if len(args) > 0 && args[0] != "-" {
		out = pathStr(expandUser(args[0]))
		switch py.Lower(suffix(out)) {
		case ".png", ".jpg", ".jpeg":
		default:
			die("lgtv shot saves a .png or a .jpg")
		}
	}
	img, err := tvScreenshot(tvCaller(tv))
	if err != nil {
		return err
	}
	if looksBlack(img) {
		fmt.Fprintf(os.Stderr, "note: %s\n", blackNote)
	}
	// The TV sends a JPEG: a .jpg gets that file as it came, anything else a PNG of it
	var data []byte
	if s := py.Lower(suffix(out)); out != "" && (s == ".jpg" || s == ".jpeg") {
		if isJPEG(img.data) {
			data = img.data
		} else if data, err = img.encode("jpeg"); err != nil {
			return err
		}
	} else if data, err = img.encode("png"); err != nil {
		return err
	}
	if len(args) > 0 && args[0] == "-" {
		_, err := os.Stdout.Write(data)
		return err
	}
	if out == "" {
		out = filepath.Join(picturesDir(), time.Now().Format("tv-20060102-150405.png"))
		if err := os.MkdirAll(filepath.Dir(out), 0o777); err != nil {
			die(oserr(err, filepath.Dir(out)))
		}
	}
	if err := os.WriteFile(out, data, 0o666); err != nil {
		die(oserr(err, out))
	}
	fmt.Println(out)
	return nil
}

// oserr is how Python prints an OSError about a file: "[Errno 2] No such file or directory: 'x'".
func oserr(err error, path string) string {
	if s, ok := py.OSError(err); ok {
		return s + ": " + py.Repr(path)
	}
	return err.Error()
}

func peekViewer(sock string) []string {
	if _, err := exec.LookPath("mpv"); err != nil {
		die("peek needs mpv to show the TV's screen (sudo pacman -S mpv)")
	}
	return []string{"mpv", "--really-quiet", "--title=LG TV", "--idle=yes", "--force-window=yes",
		"--image-display-duration=inf", "--keep-open=yes", "--no-osc", "--osd-level=0",
		"--input-ipc-server=" + sock}
}

func cmdPeek(tv *TV, args []string) error {
	// Each screenshot is a file that mpv is told to load: fed as a stream on stdin, mpv
	// stays on the first frame, as the frames carry no usable timestamps.
	every := 1.0
	if len(args) > 0 {
		f, ok := pyFloat(args[0])
		if !ok {
			die("usage: lgtv peek [seconds between frames]")
		}
		every = max(0.3, f)
	}
	tmp, err := os.MkdirTemp("", "lgtv-peek-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	sockPath := filepath.Join(tmp, "mpv.sock")
	argv := peekViewer(sockPath)
	path, _ := exec.LookPath("mpv")
	viewer := exec.Command(path, argv[1:]...)
	viewer.Args[0] = "mpv"
	viewer.Stdout, viewer.Stderr = os.Stdout, os.Stderr
	if err := viewer.Start(); err != nil {
		return err
	}
	exited := make(chan struct{})
	go func() { viewer.Wait(); close(exited) }()
	stop := func() {
		viewer.Process.Signal(sigterm)
		<-exited
		os.RemoveAll(tmp)
	}
	forget := atInterrupt(stop)
	defer func() { forget(); stop() }()
	for i := 0; i < 100; i++ { // mpv makes its socket as it starts
		if _, err := os.Stat(sockPath); err == nil {
			break
		}
		select {
		case <-exited:
		case <-time.After(50 * time.Millisecond):
			continue
		}
		break
	}
	conn, err := net.Dial("unix", sockPath)
	if err != nil {
		forget()
		stop()
		die("mpv didn't start")
	}
	defer conn.Close()
	drained := make(chan struct{})
	go func() { // mpv's replies and events; unread, they would stall it
		io.Copy(io.Discard, conn)
		close(drained)
	}()
	fmt.Fprintln(os.Stderr, "watching the TV; close the window or press Ctrl+C to stop")
	warned, n := false, 0
	wait := func(d time.Duration) bool {
		select {
		case <-exited:
			return false
		case <-drained:
			return false
		case <-time.After(d):
			return true
		}
	}
	for {
		select {
		case <-exited:
			return nil
		case <-drained:
			return nil
		default:
		}
		start := time.Now()
		img, err := tvScreenshot(tvCaller(tv))
		if err != nil {
			var te tvError
			var ke keyError
			var lost errLost
			if errors.As(err, &te) || errors.As(err, &ke) || errors.As(err, &lost) {
				return err
			}
			// a busy TV misses one now and then (or doesn't answer); keep going
			if !wait(time.Duration(every * float64(time.Second))) {
				return nil
			}
			continue
		}
		if looksBlack(img) && !warned {
			fmt.Fprintf(os.Stderr, "note: %s\n", blackNote)
			warned = true
		}
		// Two files in turn, so mpv never reads one while the next is written
		frame := filepath.Join(tmp, fmt.Sprintf("frame%d.jpg", n%2))
		n++
		if err := os.WriteFile(frame+".part", img.data, 0o666); err != nil {
			return err
		}
		if err := os.Rename(frame+".part", frame); err != nil {
			return err
		}
		line := `{"command": ["loadfile", ` + py.DumpsString(frame) + `, "replace"]}` + "\n"
		if _, err := conn.Write([]byte(line)); err != nil {
			return nil
		}
		if !wait(max(0, time.Duration(every*float64(time.Second))-time.Since(start))) {
			return nil
		}
	}
}

// pyFloat is float(s) for a command-line argument.
func pyFloat(s string) (float64, bool) {
	t := py.Strip(s)
	if t == "" || strings.ContainsAny(t, "xXpP") {
		return 0, false
	}
	if strings.Contains(t, "_") { // only between two digits, and dropped
		for i := 0; i < len(t); i++ {
			if t[i] == '_' && (i == 0 || i == len(t)-1 || !isDigit(t[i-1]) || !isDigit(t[i+1])) {
				return 0, false
			}
		}
		t = strings.ReplaceAll(t, "_", "")
	}
	f, err := strconv.ParseFloat(t, 64)
	if err != nil {
		var ne *strconv.NumError
		if !errors.As(err, &ne) || ne.Err != strconv.ErrRange {
			return 0, false
		}
	}
	if math.IsNaN(f) {
		f = math.Inf(-1) // max(0.3, nan) is 0.3
	}
	return f, true
}

var sigterm = syscall.SIGTERM

func isDigit(c byte) bool { return c >= '0' && c <= '9' }
