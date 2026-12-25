//go:build linux || darwin

package caster

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

const mediaSecret = "s3cr3t-t0ken"
const mediaM3U8 = "application/vnd.apple.mpegurl"

var mediaWebBody = func() []byte {
	b := make([]byte, 256*8)
	for i := range b {
		b[i] = byte(i)
	}
	return b
}()
var mediaRange = regexp.MustCompile(`^bytes=(\d+)-(\d*)$`)

type mediaPage struct {
	kind     string
	data     []byte
	redirect string
	short    int
}
type mediaRequest struct {
	method, path string
	headers      http.Header
}
type mediaSite struct {
	*httptest.Server
	mu    sync.Mutex
	pages map[string]mediaPage
	seen  []mediaRequest
}

// The origin server records each request. It can return redirects, partial
// responses, compression and truncated content as well as whole files.
func newMediaSite(t *testing.T, pages map[string]mediaPage) *mediaSite {
	t.Helper()
	s := &mediaSite{pages: pages}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}
func (s *mediaSite) put(path string, p mediaPage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pages[path] = p
}
func (s *mediaSite) requests() []mediaRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.seen)
}
func (s *mediaSite) clear() { s.mu.Lock(); defer s.mu.Unlock(); s.seen = nil }
func (s *mediaSite) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.seen = append(s.seen, mediaRequest{r.Method, r.URL.RequestURI(), r.Header.Clone()})
	p, found := s.pages[r.URL.Path]
	s.mu.Unlock()
	if !found {
		http.NotFound(w, r)
		return
	}
	if p.redirect != "" {
		w.Header().Set("Location", p.redirect)
		w.Header().Set("Content-Length", "0")
		w.WriteHeader(302)
		return
	}
	status, data := 200, p.data
	if m := mediaRange.FindStringSubmatch(r.Header.Get("Range")); m != nil {
		a, _ := strconv.Atoi(m[1])
		b := len(data) - 1
		if m[2] != "" {
			b, _ = strconv.Atoi(m[2])
		}
		if a > b || a >= len(data) {
			w.WriteHeader(416)
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", a, b, len(data)))
		data = data[a:min(b+1, len(data))]
		status = 206
	}
	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		var compressed bytes.Buffer
		z := gzip.NewWriter(&compressed)
		_, _ = z.Write(data)
		_ = z.Close()
		data = compressed.Bytes()
	}
	w.Header().Set("Content-Type", p.kind)
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)+p.short))
	if p.short > 0 {
		w.Header().Set("Connection", "close")
	}
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(data)
	}
}

type mediaLinks struct {
	*fixture
	web  *mediaSite
	link string
}

func newMediaLinks(t *testing.T) *mediaLinks { return newMediaLinksOn(t) }

func newMediaLinksOn(t *testing.T, names ...string) *mediaLinks {
	f := newFixture(t, names...)
	s := newMediaSite(t, map[string]mediaPage{"/media.mp4": {kind: "video/mp4", data: mediaWebBody}})
	return &mediaLinks{f, s, s.URL + "/watch?token=" + mediaSecret}
}
func (f *mediaLinks) playLink(path string, changes object) []string {
	f.t.Helper()
	plan := object{"title": "A song", "duration": 100, "vcodec": "avc1.64", "acodec": "mp4a.40.2", "url": f.web.URL + path + "?token=" + mediaSecret, "http_headers": object{"X-Auth": "h-" + mediaSecret}}
	for k, v := range changes {
		plan[k] = v
	}
	f.setPlan(object{"link": plan})
	n := len(f.conversions())
	f.Input(f.link+"\n").Run("cast", "play", "--stdin").Want(0, "", "")
	f.until(object{"state": "playing", "mode": "stream"})
	run := f.conversion(n)
	f.web.clear()
	var urls []string
	for i, a := range run {
		if a == "-i" && i+1 < len(run) {
			urls = append(urls, run[i+1])
		}
	}
	return urls
}
func (f *mediaLinks) oneLink(path string, changes object) string {
	f.t.Helper()
	urls := f.playLink(path, changes)
	mediaEqual(f.t, len(urls), 1)
	return urls[0]
}
func (f *fixture) relay(link, method string, headers ...string) (int, http.Header, []byte) {
	f.t.Helper()
	u, err := url.Parse(link)
	must(f.t, err)
	port, err := strconv.Atoi(u.Port())
	must(f.t, err)
	return f.mediaRequest(u.RequestURI(), "127.0.0.1", method, port, headers...)
}
func mediaNoSecret(t *testing.T, haystack string, needles ...string) {
	t.Helper()
	for _, s := range needles {
		if strings.Contains(haystack, s) {
			t.Fatalf("private %q appeared in logs, arguments or state", s)
		}
	}
}

func TestMediaLinksArguments(t *testing.T) {
	f := newMediaLinks(t)
	link := f.oneLink("/media.mp4", nil)
	runs := f.toolRuns("yt-dlp")
	mediaEqual(t, len(runs), 1)
	mediaEqual(t, mediaArgs(t, runs[0]), []string{"-j", "--no-playlist", "--no-warnings", "-f", "bv*[vcodec^=avc1][height<=1080]+ba[acodec^=mp4a]/b[vcodec^=avc1][height<=1080]/bv*[height<=1080]+ba/b", "--batch-file", "-"})
	mediaEqual(t, runs[0]["stdin"], f.link+"\n")
	if !regexp.MustCompile(fmt.Sprintf(`^http://127\.0\.0\.1:%d/relay/[\w-]{32}/v\.mp4$`, f.port)).MatchString(link) {
		t.Fatalf("unexpected relay %q", link)
	}
	mediaEqual(t, f.conversions()[0], slices.Concat([]string{"-hide_banner", "-loglevel", "error", "-nostdin", "-protocol_whitelist", "http,tcp,crypto,data", "-reconnect", "1", "-reconnect_streamed", "1", "-reconnect_delay_max", "5", "-i", link, "-map", "0:v:0", "-map", "0:a:0?"}, copyVideo, copyAudio, matroska))
	st := f.status()
	mediaEqual(t, []any{st["title"], st["duration"], st["kind"]}, []any{"A song", 100, "url"})
	var args [][]string
	for _, r := range f.toolRuns("") {
		args = append(args, mediaArgs(t, r))
	}
	mediaNoSecret(t, fmt.Sprint(args)+f.daemonLog()+f.beamText(), mediaSecret, "/watch")
}
func TestMediaLinksSeparateSound(t *testing.T) {
	f := newMediaLinks(t)
	f.web.put("/sound.m4a", mediaPage{kind: "audio/mp4", data: []byte("sound")})
	urls := f.playLink("/media.mp4", object{"requested_formats": []object{{"url": f.web.URL + "/media.mp4", "vcodec": "vp9", "acodec": "none", "width": 1280, "height": 720}, {"url": f.web.URL + "/sound.m4a", "vcodec": "none", "acodec": "opus", "http_headers": object{"X-Auth": "its own"}}}})
	mediaEqual(t, len(urls), 2)
	var bodies [][]byte
	for _, u := range urls {
		_, _, b := f.relay(u, "GET")
		bodies = append(bodies, b)
	}
	mediaEqual(t, bodies, [][]byte{mediaWebBody, []byte("sound")})
	var auth []string
	for _, r := range f.web.requests() {
		auth = append(auth, r.headers.Get("X-Auth"))
	}
	mediaEqual(t, auth, []string{"h-" + mediaSecret, "its own"})
	run := f.conversions()[0]
	i := slices.Index(run, "-map")
	if i < 0 {
		t.Fatal(run)
	}
	mediaEqual(t, run[i:], slices.Concat([]string{"-map", "0:v:0", "-map", "1:a:0?"}, onCPU, aacAudio, matroska))
}
func TestMediaLinksLive(t *testing.T) {
	f := newMediaLinks(t)
	f.oneLink("/media.mp4", object{"is_live": true, "duration": nil})
	f.ok("seek", "50")
	f.conversion(1)
	for _, r := range f.conversions() {
		if slices.Contains(r, "-ss") {
			t.Fatalf("live video sought backwards: %q", r)
		}
	}
}
func TestMediaLinksError(t *testing.T) {
	f := newMediaLinks(t)
	for _, c := range []struct{ err, want string }{{"ERROR: Unsupported URL: " + f.link, "Unsupported URL: the link"}, {"", "yt-dlp failed"}, {"WARNING: x\nERROR: [gen] Video unavailable", "[gen] Video unavailable"}, {"mise ERROR Python runtime unavailable\nmise ERROR Run with --verbose for more information", "mise ERROR Python runtime unavailable"}} {
		f.setPlan(object{"link": object{"fails": c.err}})
		f.Input(f.link+"\n").Run("cast", "play", "--stdin").Did("", "")
		if got := f.until(object{"state": "error"})["message"]; got != c.want {
			t.Errorf("extractor failure %q: got %q, want %q", c.err, got, c.want)
		}
	}
	if !strings.Contains(f.beamText(), "error (url, 1 of 1): the link couldn't be played") {
		t.Fatal(f.beamText())
	}
	mediaNoSecret(t, f.daemonLog()+f.beamText(), mediaSecret)
}
func TestMediaLinksYouTubeStart(t *testing.T) {
	f := newFixture(t)
	// The stand-in reports an HTTPS media address on the link's own host.
	// The relay goes only to the scratch home's dead loopback proxy for it,
	// without an external DNS lookup; ffmpeg never fetches the media.
	f.setPlan(object{"link": object{"title": "A song", "duration": 1000, "vcodec": "avc1", "acodec": "mp4a", "url": "https://youtu.be/v.mp4"}})
	f.ok("play", "https://youtu.be/dQw4w9WgXcQ?t=1m30s")
	mediaEqual(t, f.until(object{"state": "playing"})["resumed_from"], 90)
}
func TestMediaRelayFile(t *testing.T) {
	f := newMediaLinks(t)
	u := f.oneLink("/media.mp4", nil)
	code, h, b := f.relay(u, "GET")
	mediaEqual(t, []any{code, h.Get("Content-Type"), h.Get("Content-Length"), b}, []any{200, "video/mp4", strconv.Itoa(len(mediaWebBody)), mediaWebBody})
	code, h, b = f.relay(u, "GET", "Range", "bytes=10-19")
	mediaEqual(t, []any{code, h.Get("Content-Range"), b}, []any{206, fmt.Sprintf("bytes 10-19/%d", len(mediaWebBody)), mediaWebBody[10:20]})
	code, h, b = f.relay(u, "HEAD")
	mediaEqual(t, []any{code, h.Get("Content-Length"), len(b)}, []any{200, strconv.Itoa(len(mediaWebBody)), 0})
	seen := f.web.requests()
	var methods []string
	for _, r := range seen {
		methods = append(methods, r.method)
		mediaEqual(t, []string{r.path, r.headers.Get("X-Auth")}, []string{"/media.mp4?token=" + mediaSecret, "h-" + mediaSecret})
	}
	mediaEqual(t, methods, []string{"GET", "GET", "HEAD"})
}
func TestMediaRelayOnlyThisComputer(t *testing.T) {
	f := newMediaLinks(t)
	u := f.oneLink("/media.mp4", nil)
	path := mediaPath(t, u)
	key := mediaToken(t, path)
	if !contract.OneLoopback() {
		code, _, _ := f.get(path)
		mediaEqual(t, code, 403)
	}
	for _, bad := range []string{"/relay/nokey/v.mp4", "/relay/" + key + "/7.mp4", path + "/x", "/relay/", "/relay/" + key} {
		code, _, _ := f.mediaRequest(bad, "127.0.0.1", "GET", 0)
		mediaEqual(t, code, 404)
	}
	mediaEqual(t, len(f.web.requests()), 0)
}
func TestMediaRelaySiteAnswers(t *testing.T) {
	f := newMediaLinks(t)
	for path, redirect := range map[string]string{"/moved": "/media.mp4", "/off": "ftp://127.0.0.1/x.mp4", "/round": "/round"} {
		f.web.put(path, mediaPage{redirect: redirect})
	}
	var u string
	for _, c := range []struct {
		path string
		want int
	}{{"/moved", 200}, {"/off", 502}, {"/gone", 404}} {
		u = f.oneLink(c.path, nil)
		code, _, _ := f.relay(u, "GET")
		mediaEqual(t, code, c.want)
	}
	f.web.Close()
	code, _, _ := f.relay(u, "GET")
	mediaEqual(t, code, 502)
}
func TestMediaRelaySecretsStayAtOrigin(t *testing.T) {
	f := newMediaLinks(t)
	other := newMediaSite(t, map[string]mediaPage{"/film.mp4": {kind: "video/mp4", data: []byte("elsewhere")}})
	f.web.put("/away", mediaPage{redirect: other.URL + "/film.mp4?api_key=" + mediaSecret + "&q=1"})
	f.setPlan(object{"link": object{"url": f.web.URL + "/away", "vcodec": "avc1", "http_headers": object{"Cookie": mediaSecret}}})
	f.Input(f.link+"\n").Run("cast", "play", "--stdin").Did("", "")
	u, err := url.Parse(other.URL)
	must(t, err)
	f.until(object{"state": "error", "message": func(v any) bool {
		return strings.HasPrefix(text(v), "the link's video leads to port "+u.Port()+" of 127.0.0.1.")
	}})
	mediaEqual(t, len(other.requests()), 0)
	if !strings.Contains(f.beamText(), "the link's video leads to another port at home") {
		t.Fatal(f.beamText())
	}
}
func TestMediaRelayPlaylistAddresses(t *testing.T) {
	f := newMediaLinks(t)
	other := newMediaSite(t, map[string]mediaPage{"/cdn.ts": {kind: "video/mp2t", data: []byte("cdn")}})
	f.web.put("/live/index.m3u8", mediaPage{kind: mediaM3U8, data: []byte("#EXTM3U\n#EXT-X-KEY:METHOD=AES-128,URI=\"key.bin\"\n#EXTINF:2,\nseg1.ts\n#EXTINF:2,\n/abs/seg2.ts?sig=2\n#EXTINF:2,\n" + other.URL + "/cdn.ts?X-Plex-Token=" + mediaSecret + "\nhttp://[bad/x.ts\n")})
	f.web.put("/live/key.bin", mediaPage{kind: "application/octet-stream", data: []byte("key")})
	f.web.put("/live/seg1.ts", mediaPage{kind: "video/mp2t", data: []byte("one")})
	f.web.put("/abs/seg2.ts", mediaPage{kind: "video/mp2t", data: []byte("two")})
	u := f.oneLink("/live/index.m3u8", object{"http_headers": object{"X-Auth": "h-" + mediaSecret, "accept-encoding": "gzip, deflate"}})
	if !strings.HasSuffix(u, "/v.m3u8") {
		t.Fatal(u)
	}
	code, h, b := f.relay(u, "GET", "Range", "bytes=5-", "Accept-Encoding", "gzip")
	mediaEqual(t, []any{code, h.Get("Content-Type"), h.Get("Content-Length")}, []any{200, mediaM3U8, strconv.Itoa(len(b))})
	seen := f.web.requests()
	mediaEqual(t, len(seen), 1)
	mediaEqual(t, seen[0].headers.Get("Range"), "")
	mediaNoSecret(t, string(b), mediaSecret)
	lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	mediaEqual(t, lines[len(lines)-1], "http://[bad/x.ts")
	m := regexp.MustCompile(`URI="([^"]+)"`).FindStringSubmatch(string(b))
	if len(m) != 2 {
		t.Fatal(string(b))
	}
	refs := []string{m[1]}
	for _, line := range lines[:len(lines)-1] {
		if !strings.HasPrefix(line, "#") {
			refs = append(refs, line)
		}
	}
	base := u[:strings.LastIndexByte(u, '/')]
	var exts []string
	for _, r := range refs {
		if !strings.HasPrefix(r, base+"/") {
			t.Fatal(refs)
		}
		exts = append(exts, r[strings.LastIndexByte(r, '.')+1:])
	}
	mediaEqual(t, exts, []string{"bin", "ts", "ts", "ts"})
	for i, want := range []string{"key", "one", "two"} {
		_, _, body := f.relay(refs[i], "GET")
		mediaEqual(t, string(body), want)
	}
	for _, r := range f.web.requests() {
		mediaEqual(t, r.headers.Get("X-Auth"), "h-"+mediaSecret)
	}
	code, _, _ = f.relay(refs[3], "GET")
	mediaEqual(t, code, 403)
	mediaEqual(t, len(other.requests()), 0)
	_, _, again := f.relay(u, "GET")
	mediaEqual(t, again, b)
}
func TestMediaRelayPlaylistType(t *testing.T) {
	f := newMediaLinks(t)
	f.web.put("/list", mediaPage{kind: mediaM3U8, data: []byte("#EXTM3U\nseg1.ts\n")})
	u := f.oneLink("/list", nil)
	code, _, b := f.relay(u, "GET", "Range", "bytes=3-")
	mediaEqual(t, code, 200)
	if !bytes.HasPrefix(b, []byte("#EXTM3U\n")) || !bytes.Contains(b, []byte("/relay/")) {
		t.Fatal(string(b))
	}
}
func TestMediaRelayPlaylistLimits(t *testing.T) {
	f := newMediaLinks(t)
	var many strings.Builder
	many.WriteString("#EXTM3U\n")
	for i := 0; i < 20001; i++ {
		fmt.Fprintf(&many, "s%d.ts\n", i)
	}
	for _, c := range []struct {
		name  string
		data  string
		short int
	}{{"entry too long", "#EXTM3U\nseg1.ts\nseg" + strings.Repeat("x", 5000) + ".ts\n", 0}, {"too many entries", many.String(), 0}, {"cut short", "#EXTM3U\nseg1.ts\n", 100}, {"too big", "#EXTM3U\n" + strings.Repeat("#", 8<<20), 0}} {
		t.Log(c.name)
		f.web.put("/l.m3u8", mediaPage{kind: mediaM3U8, data: []byte(c.data), short: c.short})
		u := f.oneLink("/l.m3u8", nil)
		code, _, _ := f.relay(u, "GET")
		mediaEqual(t, code, 502)
	}
}
func TestMediaRelayForgetsPreviousLink(t *testing.T) {
	f := newMediaLinks(t)
	first := f.oneLink("/media.mp4", nil)
	f.oneLink("/media.mp4", nil)
	code, _, _ := f.relay(first, "GET")
	mediaEqual(t, code, 404)
}
