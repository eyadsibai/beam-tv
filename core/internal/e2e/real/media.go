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
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	acceptance "github.com/eyadsibai/rimokon/core/internal/e2e"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
	"github.com/eyadsibai/rimokon/core/internal/shared/netdial"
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
	path, err := acceptance.YTDLPInterpreter(filepath.Join(r.root, "tools", "yt-dlp"), os.Getenv("PATH"))
	if errors.Is(err, acceptance.ErrYTDLPInterpreterUnavailable) {
		return nothing, r.need(false, err.Error())
	}
	if err != nil {
		return nothing, err
	}
	cleanupLink := nothing
	if path != "" {
		link := filepath.Join(r.root, "tools", "python3")
		wrapper, err := os.OpenFile(link, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
		if err != nil {
			return nothing, err
		}
		_, writeErr := io.WriteString(wrapper, "#!/bin/sh\n"+acceptance.PythonInterpreterCommand(path)+"\n")
		if err = errors.Join(writeErr, wrapper.Chmod(0o700), wrapper.Close()); err != nil {
			return nothing, errors.Join(err, os.Remove(link))
		}
		cleanupLink = func() error { return os.Remove(link) }
	}
	// The explicitly installed media tool may use Python via an
	// absolute shebang as well. Scope cache-write protection to the
	// link journey and its cast/web children, then restore the setting.
	const bytecode = "PYTHONDONTWRITEBYTECODE"
	previous, present := r.env[bytecode]
	r.env[bytecode] = "1"
	return func() error {
		if present {
			r.env[bytecode] = previous
		} else {
			delete(r.env, bytecode)
		}
		return cleanupLink()
	}, nil
}

func (r *runner) video(ctx context.Context) (string, error) { return r.clip(ctx, clipName, 6) }

// longVideo is long enough to seek in: beam seek stops 3 s before the end.
func (r *runner) longVideo(ctx context.Context) (string, error) { return r.clip(ctx, longClipName, 75) }

func (r *runner) clip(ctx context.Context, name string, seconds int) (string, error) {
	if !r.castPortFree {
		return "", skipped{"port 8765 (the one beam firewall opens for casting) is taken, probably by your own cast service: run beam cast quit, then these tests"}
	}
	if err := r.need(r.tool("ffmpeg") && r.tool("ffprobe"), "casting needs ffmpeg and ffprobe"); err != nil {
		return "", err
	}
	dir := filepath.Join(r.root, "Videos")
	path := filepath.Join(dir, name)
	if stat, err := os.Stat(path); err == nil && stat.Mode().IsRegular() && stat.Size() > 0 {
		return path, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	// Exactly the directed acceptance clips: seconds of generated
	// H.264/AAC, no downloaded media or real-home input.
	length := strconv.Itoa(seconds)
	sound := "sine=frequency=440:duration=" + length
	if name == timingClipName { // it plays for minutes
		sound = "anullsrc=duration=" + length
	}
	argv := []string{filepath.Join(r.root, "tools", "ffmpeg"), "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc=duration=" + length + ":size=320x240:rate=25",
		"-f", "lavfi", "-i", sound, "-c:v", "libx264", "-pix_fmt", "yuv420p"}
	if name == timingClipName { // its keyframes are where the seeks' judge has them
		apart := strconv.Itoa(25 * timingKeyframes)
		argv = append(argv, "-g", apart, "-keyint_min", apart, "-sc_threshold", "0")
	}
	argv = append(argv, "-c:a", "aac", "-shortest", "-movflags", "+faststart", path)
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
	State    string `json:"state"`
	Message  string `json:"message"`
	Title    string `json:"title"`
	Index    int    `json:"index"`
	Mode     string `json:"mode"`
	Position int    `json:"position"` // seconds
	Duration int    `json:"duration"`
	Leader   string `json:"leader"` // of a broadcast, with its TVs
	Group    []struct {
		Name  string `json:"name"`
		State string `json:"state"`
	} `json:"group"`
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

// castQueue casts two local clips and moves through the queue with
// next, jump 1 and prev (castQueueMoves).
func castQueue(ctx context.Context, r *runner, _ io.Writer) (err error) {
	first, err := r.longVideo(ctx)
	if err != nil {
		return err
	}
	second, err := r.clip(ctx, secondClipName, 75)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, r.castCleanup(ctx)) }()
	return castQueueMoves(ctx, r, first, second)
}

func castFile(ctx context.Context, r *runner, _ io.Writer) (err error) {
	video, err := r.longVideo(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, r.castCleanup(ctx)) }()
	if err = castFileChecks(ctx, r, video, strings.TrimSuffix(longClipName, ".mp4")); err != nil {
		return err
	}
	status, err := r.castStatus(ctx)
	if err != nil {
		return err
	}
	return expect(len(status.Queue) > 0 && status.Queue[0].Src == video, "cast queue did not retain the local file")
}

// castRightAfterWake is #606's first bug: on v0.10.0 the cast fails.
func castRightAfterWake(ctx context.Context, r *runner, _ io.Writer) (err error) {
	if err = r.canPowerCycle(); err != nil {
		return err
	}
	video, err := r.longVideo(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, r.castCleanup(ctx)) }()
	return castAfterWake(ctx, r, video)
}

// The public links are YouTube's: the 19-second public video the YouTube
// journey plays, and #606's 4K60 one, which Beam converts.
const (
	publicShortLink = "https://www.youtube.com/watch?v=" + publicYouTubeID
	public4KLink    = "https://www.youtube.com/watch?v=LXb3EKWsInQ"
)

// publicLinkDomains are what yt-dlp and the caster may fetch a YouTube
// video from; only the public cast commands get them past the dead proxy.
const publicLinkDomains = "youtube.com,googlevideo.com,ytimg.com,ggpht.com,googleapis.com"

func (r *runner) publicCast(ctx context.Context, needs4K bool, run func() error) (err error) {
	if !r.intent.optional.publicYouTube {
		return skipped{"set RIMOKON_E2E_PUBLIC_YOUTUBE=1 to authorize casting a public YouTube video"}
	}
	if needs4K && !r.intent.optional.fourK {
		return skipped{"set RIMOKON_E2E_4K=1 to authorize the heavy converted 4K60 cast"}
	}
	if !r.castPortFree {
		return skipped{"port 8765 (the one beam firewall opens for casting) is taken, probably by your own cast service: run beam cast quit, then these tests"}
	}
	if err = r.need(r.tool("yt-dlp") && r.tool("ffmpeg"), "casting a link needs yt-dlp and ffmpeg"); err != nil {
		return err
	}
	interpreterCleanup, err := r.linkInterpreter()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, interpreterCleanup()) }()
	defer func() { err = errors.Join(err, r.castCleanup(ctx)) }()
	return run()
}

func castPublicLinkToTheEnd(ctx context.Context, r *runner, _ io.Writer) error {
	return r.publicCast(ctx, false, func() error { return castToTheEnd(ctx, r, publicShortLink) })
}

// castConverted4K is #606's second bug: on v0.10.0 the position stands still.
func castConverted4K(ctx context.Context, r *runner, _ io.Writer) error {
	return r.publicCast(ctx, true, func() error { return castAdvances(ctx, r, public4KLink, 15*time.Second) })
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
	tokenPath := filepath.Join(naming.Path(filepath.Join(r.root, "state")), "web-token")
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
	if !ok || !reflect.DeepEqual(data["tvs"], []any{map[string]any{"name": r.selection.TV.Name, "kind": "lg", "current": true, "can_cast": true}}) {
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
