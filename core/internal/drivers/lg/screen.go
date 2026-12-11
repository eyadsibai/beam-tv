package lg

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/image"
)

func utf8Valid(s string) bool { return utf8.ValidString(s) }

// caller makes a request on the TV's socket and returns its payload.
type caller func(uri string) (*py.Object, error)

// tvScreenshot is the TV's screen. A TV busy loading an app's artwork can time out one
// capture; the next usually works.
func tvScreenshot(call caller) (*image.Shot, error) {
	for attempt := 1; ; attempt++ {
		p, err := call("ssap://tv/executeOneShot")
		if err != nil {
			return nil, err
		}
		uri, ok := p.Get("imageUri").(string)
		if !ok {
			return nil, keyError{"imageUri"}
		}
		data, err := image.Fetch(uri, image.MaxFile)
		var shot *image.Shot
		if err == nil {
			shot, err = image.Decode(data)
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
	if image.LooksBlack(img) {
		fmt.Fprintf(os.Stderr, "note: %s\n", image.BlackNote)
	}
	// The TV sends a JPEG: a .jpg gets that file as it came, anything else a PNG of it
	var data []byte
	if s := py.Lower(suffix(out)); out != "" && (s == ".jpg" || s == ".jpeg") {
		if isJPEG(img.Data) {
			data = img.Data
		} else if data, err = img.Encode("jpeg"); err != nil {
			return err
		}
	} else if data, err = img.Encode("png"); err != nil {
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
		select { // a few seconds to go, as asked; then it's killed
		case <-exited:
		case <-time.After(5 * time.Second):
			viewer.Process.Kill()
			<-exited
		}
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
		if image.LooksBlack(img) && !warned {
			fmt.Fprintf(os.Stderr, "note: %s\n", image.BlackNote)
			warned = true
		}
		// Two files in turn, so mpv never reads one while the next is written
		frame := filepath.Join(tmp, fmt.Sprintf("frame%d.jpg", n%2))
		n++
		if err := os.WriteFile(frame+".part", img.Data, 0o666); err != nil {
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

// runOutput runs a command for its output, as subprocess.run(capture_output=True,
// timeout): false when it can't start or takes too long.
func runOutput(timeout time.Duration, name string, args ...string) (string, bool) {
	path, err := exec.LookPath(name)
	if err != nil {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Args[0] = name
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", false
	}
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) {
		return "", false
	}
	return string(out), true
}
