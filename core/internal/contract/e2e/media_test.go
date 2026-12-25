//go:build linux || darwin

package e2e

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

func (h *journey) clip() string {
	h.t.Helper()
	h.mediaTool("ffmpeg")
	h.mediaTool("ffprobe")
	// A six-second H.264/AAC MP4 made locally, the old journey's clip.
	dir := h.Path("Videos")
	must(h.t, os.Mkdir(dir, 0o700))
	path := filepath.Join(dir, "beam-e2e-clip.mp4")
	r := h.Run("ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc=duration=6:size=320x240:rate=25",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=6", "-c:v", "libx264", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-shortest", "-movflags", "+faststart", path)
	if r.Code != 0 {
		h.t.Fatalf("ffmpeg: exit %d: %s", r.Code, r.Err)
	}
	h.t.Cleanup(func() { h.Beam("cast", "quit") })
	return path
}

func (h *journey) castStatus() map[string]any {
	h.t.Helper()
	return decode[map[string]any](h.t, h.ok("cast", "status", "--json").Out)
}

func (h *journey) seePlayThenStop(title string) {
	h.t.Helper()
	h.Within(60*time.Second, "beam cast status: playing", func() bool { return h.castStatus()["state"] == "playing" })
	h.waitTV("the TV to play it", 30*time.Second, func(s lg.State) bool {
		return s.DLNA != nil && s.DLNA.State == "PLAYING" && len(s.DLNA.Fetches) > 0
	})
	d := h.tv.State().DLNA
	for _, code := range d.Fetches {
		if code != http.StatusOK && code != http.StatusPartialContent {
			h.t.Fatalf("DLNA fetches: %v", d.Fetches)
		}
	}
	if !slices.Contains(d.Actions, "SetAVTransportURI") {
		h.t.Fatalf("DLNA actions: %v", d.Actions)
	}
	if title != "" {
		contains(h.t, h.castStatus()["title"].(string), title)
	}
	h.ok("cast", "stop")
	h.Within(30*time.Second, "cast stopped", func() bool {
		state := h.castStatus()["state"]
		return state == "stopped" || state == "idle"
	})
	h.Until("the TV to stop", func() bool {
		d := h.tv.State().DLNA
		return d != nil && d.State == "STOPPED"
	})
}

func (h *journey) clipURL(path string) string {
	h.t.Helper()
	h.mediaTool("yt-dlp")
	server := httptest.NewServer(http.FileServer(http.Dir(filepath.Dir(path))))
	h.t.Cleanup(server.Close)
	return server.URL + "/" + filepath.Base(path)
}

func TestCastAFileAndStop(t *testing.T) {
	h := newJourney(t, false)
	video := h.clip()
	h.ok("cast", video)
	h.seePlayThenStop("beam-e2e-clip")
	queue, ok := h.castStatus()["queue"].([]any)
	if !ok || len(queue) == 0 {
		t.Fatal("no cast queue")
	}
	item, ok := queue[0].(map[string]any)
	if !ok {
		t.Fatal("bad queue item")
	}
	want(t, item["src"], video)
}

func TestCastALinkAndStop(t *testing.T) {
	h := newJourney(t, false)
	url := h.clipURL(h.clip())
	h.ok("cast", url)
	h.seePlayThenStop("")
}

const extensionOrigin = "chrome-extension://abcdefghijklmnopabcdefghijklmnop"

func (h *journey) startWeb() (int, string) {
	h.t.Helper()
	p, address := h.WebOnFreePort("127.0.0.1", func(port string) *contract.Process {
		p := h.Start("web", "--host", "127.0.0.1", "--port", port)
		p.CloseInput()
		return p
	})
	_, digits, err := net.SplitHostPort(address)
	must(h.t, err)
	port, err := strconv.Atoi(digits)
	must(h.t, err)
	h.t.Cleanup(func() {
		if !p.Ended() {
			p.Signal(syscall.SIGTERM)
		}
		p.Wait()
	})
	tokenPath := h.Path("state/beam/web-token")
	h.Within(30*time.Second, "beam web to answer", func() bool {
		if p.Ended() {
			h.t.Fatalf("beam web exited: %s", p.Err())
		}
		if _, err := os.Stat(tokenPath); err != nil {
			return false
		}
		response, err := direct.Get(localURL("127.0.0.1", port, "/icon.svg"))
		if err != nil {
			return false
		}
		defer response.Body.Close()
		_, _ = io.Copy(io.Discard, response.Body)
		return response.StatusCode == http.StatusOK
	})
	return port, strings.TrimSpace(string(readFile(h.t, tokenPath)))
}

func webRequest(t *testing.T, port int, method, path, token string, body any) (int, any) {
	t.Helper()
	var b []byte
	var err error
	if body != nil {
		b, err = json.Marshal(body)
		must(t, err)
	}
	request, err := http.NewRequest(method, localURL("127.0.0.1", port, path), bytes.NewReader(b))
	must(t, err)
	request.Header.Set("Origin", extensionOrigin)
	if token != "" {
		request.Header.Set("X-Beam-Token", token)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := direct.Do(request)
	must(t, err)
	defer response.Body.Close()
	got, err := io.ReadAll(response.Body)
	must(t, err)
	if response.Header.Get("Content-Type") == "application/json" {
		return response.StatusCode, decode[any](t, string(got))
	}
	return response.StatusCode, got
}

func TestWebTVsNeedsTheToken(t *testing.T) {
	h := newJourney(t, false)
	port, token := h.startWeb()
	status, _ := webRequest(t, port, "GET", "/tvs", "", nil)
	want(t, status, 403)
	status, body := webRequest(t, port, "GET", "/tvs", token, nil)
	want(t, status, 200)
	want(t, body.(map[string]any)["data"].(map[string]any)["tvs"], []any{
		map[string]any{"name": tvName, "kind": "lg", "current": true, "can_cast": true},
	})
	// Even on a wrong token, use a loopback URL: no test asks Beam to
	// access an external address if the token guard breaks.
	status, body = webRequest(t, port, "POST", "/cast", "wrong-key-wrong-key-x", map[string]any{"url": "http://127.0.0.1:9/v.mp4"})
	want(t, status, 403)
	want(t, body.(map[string]any)["ok"], false)
}

func TestWebCastWithTheToken(t *testing.T) {
	h := newJourney(t, false)
	url := h.clipURL(h.clip())
	port, token := h.startWeb()
	status, body := webRequest(t, port, "POST", "/cast", token, map[string]any{"url": url})
	want(t, status, 200)
	want(t, body, map[string]any{"ok": true, "error": "", "data": map[string]any{"tv": nil, "mode": "now"}})
	h.seePlayThenStop("")
}

// Real yt-dlp is an optional explicitly installed test tool. Its env
// shebang, when present, must work without an ambient Python on Home's PATH.
func TestActualYTDLPFixtureDoesNotRequireAmbientPython(t *testing.T) {
	h := newJourney(t, false)
	h.Home = h.Without("PYTHONDONTWRITEBYTECODE")
	if err := os.Remove(h.Path("bin", "python3")); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	h.mediaTool("yt-dlp")
	got := h.Run("yt-dlp", "--version")
	if got.Code != 0 {
		t.Fatalf("actual yt-dlp fixture without ambient Python: exit %d %s", got.Code, got.Err)
	}
	if strings.TrimSpace(got.Out) == "" {
		t.Fatal("actual yt-dlp fixture didn't report its version")
	}
	// An env-shebang interpreter is installed only for the actual optional
	// tool that needs it. Isolated Python ignores environment variables;
	// importing a disposable module must still leave no bytecode cache.
	if _, err := os.Lstat(h.Path("bin", "python3")); err == nil {
		dir := h.Path("bytecode-module")
		must(t, os.Mkdir(dir, 0o700))
		h.File("bytecode-module/witness.py", "value = 7\n", 0o600)
		got = h.Run("python3", "-I", "-c",
			"import sys; sys.path.insert(0, sys.argv[1]); import witness; print(witness.value)", dir)
		want(t, got.Code, 0)
		want(t, got.Out, "7\n")
		if _, err := os.Stat(filepath.Join(dir, "__pycache__")); !os.IsNotExist(err) {
			t.Fatalf("isolated optional interpreter wrote a bytecode cache: %v", err)
		}
	} else if !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

// The actual optional launcher must prevent Python bytecode writes even
// when the generic test home no longer carries a Python environment.
func TestMediaToolBytecodeGuardDoesNotRelyOnAmbientEnv(t *testing.T) {
	h := newJourney(t, false)
	h.Home = h.Without("PYTHONDONTWRITEBYTECODE")
	dir := h.Path("fixture-media")
	must(t, os.Mkdir(dir, 0o700))
	h.File("fixture-media/yt-dlp", `#!/bin/sh
if [ "${PYTHONDONTWRITEBYTECODE:-}" != 1 ]; then
    echo 'fixture would write bytecode' >&2
    exit 42
fi
printf 'fixture version\n'
`, 0o700)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	h.mediaTool("yt-dlp")
	got := h.Run("yt-dlp", "--version")
	if got.Code != 0 {
		t.Fatalf("optional media launcher without ambient Python environment: exit %d %s", got.Code, got.Err)
	}
	want(t, got.Out, "fixture version\n")
	// The optional pinned SoCo launcher uses the same scoped environment.
	h.Stub("sonos", pythonBackedToolCommand(h.Path("fixture-media", "yt-dlp")))
	got = h.Run("sonos", "--version")
	want(t, got.Code, 0)
	want(t, got.Out, "fixture version\n")
	h.Stub("ordinary-env", `printf '%s\n' "${PYTHONDONTWRITEBYTECODE:-}"`)
	got = h.Run("ordinary-env")
	want(t, got.Code, 0)
	want(t, got.Out, "\n")
}

// A shell interpreter witness accepts the original env-split argv. It
// does not require an actual Python program to check the explicit -B.
func TestMediaInterpreterPreservesEnvSplitFlagsWithBytecodeGuard(t *testing.T) {
	for _, flag := range []string{"-I", "-E", "-IE"} {
		t.Run(flag, func(t *testing.T) {
			h := newJourney(t, false)
			h.Home = h.Without("PYTHONDONTWRITEBYTECODE")
			dir := h.Path("fixture-media")
			must(t, os.Mkdir(dir, 0o700))
			h.File("fixture-media/yt-dlp", "#!/usr/bin/env -S python3 "+flag+"\n", 0o700)
			h.File("fixture-media/python3.14", "#!/bin/sh\nprintf '%s\\n' \"$@\"\n", 0o700)
			must(t, os.Symlink("python3.14", filepath.Join(dir, "python3")))
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			h.mediaTool("yt-dlp")
			got := h.Run("yt-dlp", "--version", "space arg")
			want(t, got.Code, 0)
			want(t, got.Out, "-B\n"+flag+"\n"+filepath.Join(dir, "yt-dlp")+"\n--version\nspace arg\n")
		})
	}
}
