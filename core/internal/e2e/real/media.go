//go:build linux || darwin

package real

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/netdial"
)

func (r *runner) tool(name string) bool {
	_, err := os.Stat(filepath.Join(r.root, "tools", name))
	return err == nil
}

// Some distributions install yt-dlp with an env python3 shebang. Make
// only its resolved interpreter available in the scratch PATH while a
// local link journey runs. Standalone yt-dlp needs no interpreter.
func (r *runner) linkInterpreter() (func() error, error) {
	nothing := func() error { return nil }
	f, err := os.OpenFile(filepath.Join(r.root, "tools", "yt-dlp"), os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nothing, err
	}
	stat, err := f.Stat()
	if err != nil || !stat.Mode().IsRegular() || stat.Mode().Perm()&0o111 == 0 {
		return nothing, errors.Join(errors.New("the installed yt-dlp must be a regular executable"), err, f.Close())
	}
	var header [256]byte
	n, err := f.Read(header[:])
	closeErr := f.Close()
	if errors.Is(err, io.EOF) {
		err = nil
	}
	if err = errors.Join(err, closeErr); err != nil {
		return nothing, err
	}
	line, _, _ := strings.Cut(string(header[:n]), "\n")
	if !strings.HasPrefix(line, "#!") {
		return nothing, nil
	}
	words := strings.Fields(strings.TrimPrefix(line, "#!"))
	if len(words) < 2 || filepath.Base(words[0]) != "env" {
		return nothing, nil
	}
	words = words[1:]
	if words[0] == "-S" {
		words = words[1:]
	}
	if len(words) == 0 || words[0] != "python3" {
		return nothing, nil
	}
	// A version-manager shim may be first on PATH. It is not a
	// Python executable and can require the host HOME or extra tools.
	// Find the first actual interpreter in an absolute PATH directory.
	var path string
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if !filepath.IsAbs(dir) {
			continue
		}
		resolved, err := filepath.EvalSymlinks(filepath.Join(dir, "python3"))
		if err != nil || !strings.HasPrefix(filepath.Base(resolved), "python3") {
			continue
		}
		stat, err := os.Stat(resolved)
		if err != nil || !stat.Mode().IsRegular() {
			continue
		}
		if _, err := exec.LookPath(resolved); err == nil {
			path = resolved
			break
		}
	}
	if path == "" {
		return nothing, r.need(false, "the installed yt-dlp needs a resolved regular executable python3 interpreter")
	}
	link := filepath.Join(r.root, "tools", "python3")
	if err = os.Symlink(path, link); err != nil {
		return nothing, err
	}
	return func() error { return os.Remove(link) }, nil
}

func (r *runner) video(ctx context.Context) (string, error) {
	if !r.castPortFree {
		return "", skipped{"port 8765 (the one beam firewall opens for casting) is taken, probably by your own cast service: run beam cast quit, then these tests"}
	}
	if err := r.need(r.tool("ffmpeg") && r.tool("ffprobe"), "casting needs ffmpeg and ffprobe"); err != nil {
		return "", err
	}
	dir := filepath.Join(r.root, "Videos")
	path := filepath.Join(dir, clipName)
	if stat, err := os.Stat(path); err == nil && stat.Mode().IsRegular() && stat.Size() > 0 {
		return path, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	// Exactly the directed acceptance clip: six seconds of generated
	// H.264/AAC, no downloaded media or real-home input.
	argv := []string{filepath.Join(r.root, "tools", "ffmpeg"), "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc=duration=6:size=320x240:rate=25",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=6", "-c:v", "libx264", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-shortest", "-movflags", "+faststart", path}
	deadline, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	p, err := r.procs.start(deadline, argv, environment(r.env), childIO{})
	if err != nil {
		return "", err
	}
	result, err := p.wait(deadline)
	if err != nil {
		return "", err
	}
	if result.Code != 0 {
		return "", errors.New("ffmpeg could not generate the local test clip")
	}
	return path, nil
}

func (r *runner) castCleanup(ctx context.Context) error {
	// On a signal the complete final restore owns canceling and quitting.
	if ctx.Err() != nil {
		return nil
	}
	deadline, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return r.Run(deadline, "cast", "quit")
}

type castSnapshot struct {
	State string `json:"state"`
	Title string `json:"title"`
	Queue []struct {
		Src string `json:"src"`
	} `json:"queue"`
}

func (r *runner) castStatus(ctx context.Context) (castSnapshot, error) {
	result, err := r.ok(ctx, "cast", "status", "--json")
	if err != nil {
		return castSnapshot{}, err
	}
	var status castSnapshot
	if err = json.Unmarshal([]byte(result.Out), &status); err != nil {
		return castSnapshot{}, errors.New("cast status did not return JSON")
	}
	return status, nil
}

func (r *runner) playThenStop(ctx context.Context, title string) error {
	if err := waitFor(ctx, 60*time.Second, "beam cast status: playing", func(ctx context.Context) (bool, error) {
		state, err := r.castStatus(ctx)
		if err == nil && state.State == "error" {
			return false, errors.New("the local cast reported an error before playback")
		}
		return state.State == "playing", err
	}); err != nil {
		return err
	}
	if title != "" {
		status, err := r.castStatus(ctx)
		if err != nil {
			return err
		}
		if !strings.Contains(status.Title, title) {
			return errors.New("cast status did not report the test clip title")
		}
	}
	if err := r.Run(ctx, "cast", "stop"); err != nil {
		return err
	}
	return waitFor(ctx, 30*time.Second, "cast stopped", func(ctx context.Context) (bool, error) {
		state, err := r.castStatus(ctx)
		return state.State == "stopped" || state.State == "idle", err
	})
}

func (r *runner) cast(ctx context.Context, source string) error {
	result, err := r.beamResult(ctx, 120*time.Second, nil, "cast", source)
	if err != nil {
		return err
	}
	return expect(result.Code == 0, "beam cast did not start")
}

func castFile(ctx context.Context, r *runner, _ io.Writer) (err error) {
	video, err := r.video(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, r.castCleanup(ctx)) }()
	if err = r.cast(ctx, video); err != nil {
		return err
	}
	if err = r.playThenStop(ctx, "beam-e2e-clip"); err != nil {
		return err
	}
	status, err := r.castStatus(ctx)
	if err != nil {
		return err
	}
	return expect(len(status.Queue) > 0 && status.Queue[0].Src == video, "cast queue did not retain the local file")
}

func serveClip(path string) (link string, stop func() error, err error) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 30 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/"+clipName || r.Method != "GET" && r.Method != "HEAD" {
				http.NotFound(w, r)
				return
			}
			http.ServeFile(w, r, path)
		})}
	done := make(chan error, 1)
	go func() { done <- server.Serve(l) }()
	link = "http://" + l.Addr().String() + "/" + clipName
	return link, func() error {
		closeErr := server.Close()
		serveErr := <-done
		if errors.Is(serveErr, http.ErrServerClosed) {
			serveErr = nil
		}
		return errors.Join(closeErr, serveErr)
	}, nil
}

func castLink(ctx context.Context, r *runner, _ io.Writer) (err error) {
	video, err := r.video(ctx)
	if err != nil {
		return err
	}
	if err = r.need(r.tool("yt-dlp"), "casting a link needs yt-dlp"); err != nil {
		return err
	}
	interpreterCleanup, err := r.linkInterpreter()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, interpreterCleanup()) }()
	defer func() { err = errors.Join(err, r.castCleanup(ctx)) }()
	link, stop, err := serveClip(video)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, stop()) }()
	if err = r.cast(ctx, link); err != nil {
		return err
	}
	return r.playThenStop(ctx, "")
}

const extensionOrigin = "chrome-extension://abcdefghijklmnopabcdefghijklmnop"

// All web-client requests are directed to the test's local web service.
// Redirects are refused rather than letting the client reach another host.
var webClient = &http.Client{
	Transport:     &http.Transport{Proxy: nil, DisableKeepAlives: true, DialContext: dialWebLoopback},
	Timeout:       90 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func dialWebLoopback(ctx context.Context, network, address string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil || host != "127.0.0.1" || (network != "tcp" && network != "tcp4") {
		return nil, errors.New("directed web client requires literal loopback 127.0.0.1")
	}
	return netdial.Dialer{}.DialContext(ctx, network, address)
}

func freeLocalPort() (int, error) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := l.Addr().(*net.TCPAddr).Port
	return port, l.Close()
}

type webSession struct {
	port    int
	token   string
	process *child
}

func (r *runner) startWeb(ctx context.Context) (webSession, error) {
	port, err := freeLocalPort()
	if err != nil {
		return webSession{}, err
	}
	p, err := r.start(ctx, []string{"web", "--host", "127.0.0.1", "--port", strconv.Itoa(port)}, nil, childIO{})
	if err != nil {
		return webSession{}, err
	}
	tokenPath := filepath.Join(r.root, "state", "beam", "web-token")
	err = waitFor(ctx, 30*time.Second, "the web service to answer", func(ctx context.Context) (bool, error) {
		if p.isEnded() {
			return false, errors.New("beam web exited before becoming ready")
		}
		stat, err := os.Lstat(tokenPath)
		if os.IsNotExist(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if !stat.Mode().IsRegular() || stat.Mode().Perm() != 0o600 {
			return false, errors.New("the web token was not private")
		}
		req, err := http.NewRequestWithContext(ctx, "GET", webURL(port, "/icon.svg"), nil)
		if err != nil {
			return false, err
		}
		resp, err := webClient.Do(req)
		if err != nil {
			return false, nil
		}
		defer resp.Body.Close()
		_, err = io.Copy(io.Discard, io.LimitReader(resp.Body, maxOutput))
		return resp.StatusCode == http.StatusOK, err
	})
	if err != nil {
		return webSession{}, errors.Join(err, p.stop())
	}
	b, err := os.ReadFile(tokenPath)
	if err != nil {
		return webSession{}, errors.Join(err, p.stop())
	}
	token := strings.TrimSpace(string(b))
	if token == "" {
		return webSession{}, errors.Join(errors.New("empty web token"), p.stop())
	}
	return webSession{port, token, p}, nil
}

func webURL(port int, path string) string { return "http://127.0.0.1:" + strconv.Itoa(port) + path }

func webRequest(ctx context.Context, port int, method, path, token string, body any) (int, any, error) {
	var data []byte
	var err error
	if body != nil {
		data, err = json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, webURL(port, path), bytes.NewReader(data))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Origin", extensionOrigin)
	if token != "" {
		req.Header.Set("X-Beam-Token", token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := webClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxOutput+1))
	if err != nil {
		return 0, nil, err
	}
	if len(b) > maxOutput {
		return 0, nil, errors.New("web response is too large")
	}
	var result any = b
	if resp.Header.Get("Content-Type") == "application/json" {
		if err = json.Unmarshal(b, &result); err != nil {
			return 0, nil, errors.New("web response is not valid JSON")
		}
	}
	return resp.StatusCode, result, nil
}

func webTVsNeedsToken(ctx context.Context, r *runner, _ io.Writer) (err error) {
	web, err := r.startWeb(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, web.process.stop()) }()
	status, _, err := webRequest(ctx, web.port, "GET", "/tvs", "", nil)
	if err != nil {
		return err
	}
	if status != 403 {
		return errors.New("web /tvs did not reject the missing token")
	}
	status, body, err := webRequest(ctx, web.port, "GET", "/tvs", web.token, nil)
	if err != nil {
		return err
	}
	response, ok := body.(map[string]any)
	if !ok || status != 200 {
		return errors.New("web /tvs did not accept the correct token")
	}
	data, ok := response["data"].(map[string]any)
	if !ok || !reflect.DeepEqual(data["tvs"], []any{map[string]any{"name": r.selection.TV.Name, "kind": "lg", "current": true}}) {
		return errors.New("web /tvs did not expose exactly the selected TV")
	}
	// Even the denied request names a loopback URL, as in the native
	// simulator suite. A broken token guard cannot reach a real URL.
	status, body, err = webRequest(ctx, web.port, "POST", "/cast", "wrong-key-wrong-key-x", map[string]any{"url": "http://127.0.0.1:9/v.mp4"})
	if err != nil {
		return err
	}
	response, ok = body.(map[string]any)
	return expect(ok && status == 403 && response["ok"] == false, "web /cast did not reject the wrong token")
}

func webCast(ctx context.Context, r *runner, _ io.Writer) (err error) {
	video, err := r.video(ctx)
	if err != nil {
		return err
	}
	if err = r.need(r.tool("yt-dlp"), "casting a link needs yt-dlp"); err != nil {
		return err
	}
	interpreterCleanup, err := r.linkInterpreter()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, interpreterCleanup()) }()
	defer func() { err = errors.Join(err, r.castCleanup(ctx)) }()
	link, stop, err := serveClip(video)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, stop()) }()
	web, err := r.startWeb(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, web.process.stop()) }()
	status, body, err := webRequest(ctx, web.port, "POST", "/cast", web.token, map[string]any{"url": link})
	if err != nil {
		return err
	}
	if status != 200 || !reflect.DeepEqual(body, map[string]any{"ok": true, "error": "", "data": map[string]any{"tv": nil, "mode": "now"}}) {
		return errors.New("authenticated web /cast did not report the expected start")
	}
	return r.playThenStop(ctx, "")
}
