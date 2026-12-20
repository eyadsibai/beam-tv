//go:build linux || darwin

package caster

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

const (
	mediaFlags = "DLNA.ORG_FLAGS=01700000000000000000000000000000"
	mediaSRT   = "1\n00:00:01,000 --> 00:00:02,500\nHello, at 10:30:00,5 of them\n\n2\n00:01:40,000 --> 00:01:45,000\nLater\n"
	mediaMP4   = "mov,mp4,m4a,3gp,3g2,mj2"
	mediaMKV   = "matroska,webm"
	mediaAVI   = "avi"
	mediaTS    = "mpegts"
)

var (
	copyVideo = []string{"-c:v", "copy"}
	aacAudio  = []string{"-c:a", "aac", "-b:a", "320k"}
	copyAudio = []string{"-c:a", "copy"}
	matroska  = []string{"-f", "matroska", "-live", "1", "pipe:1"}
	fragments = []string{"-f", "mp4", "-movflags", "frag_keyframe+empty_moov+default_base_moof", "pipe:1"}
	onCPU     = mediaX264("scale='min(1920,iw)':-2")
)

func mediaX264(scale string) []string {
	return []string{"-c:v", "libx264", "-preset", "veryfast", "-crf", "20", "-maxrate", "20M", "-bufsize", "40M",
		"-pix_fmt", "yuv420p", "-profile:v", "high", "-vf", scale}
}

func mediaInto(w, h int) string {
	return fmt.Sprintf("scale=w='min(%d,iw)':h='min(%d,ih)':force_original_aspect_ratio=decrease:force_divisible_by=2", w, h)
}

func mediaInfo(format, v, a string, options ...func(object)) object {
	video := object{"index": 0, "codec_type": "video", "codec_name": v, "pix_fmt": "yuv420p", "width": 1280,
		"height": 720, "avg_frame_rate": "25/1", "r_frame_rate": "25/1"}
	for _, opt := range options {
		opt(video)
	}
	var streams []object
	if v != "" {
		streams = append(streams, video)
	}
	if a != "" {
		streams = append(streams, object{"index": 1, "codec_type": "audio", "codec_name": a})
	}
	return object{"format": object{"duration": "600.0", "format_name": format}, "streams": streams}
}

func mediaPixmap(p string) func(object) { return func(v object) { v["pix_fmt"] = p } }
func mediaSize(w, h int) func(object)   { return func(v object) { v["width"], v["height"] = w, h } }
func mediaFPS(fps string) func(object) {
	return func(v object) { v["avg_frame_rate"], v["r_frame_rate"] = fps, fps }
}

func mediaMore(info object, streams ...object) object {
	info["streams"] = append(info["streams"].([]object), streams...)
	return info
}

func mediaDefault() object { return mediaInfo(mediaMP4, "h264", "aac") }

func mediaEqual(t *testing.T, got, want any) {
	t.Helper()
	if reflect.DeepEqual(got, want) {
		return
	}
	if a, ok := got.([]byte); ok {
		if b, ok := want.([]byte); ok {
			t.Fatalf("media content differs (got %d bytes, want %d)", len(a), len(b))
		}
	}
	// A decoded JSON number may be float64; the integer it describes is the
	// same assertion. Also handle lists of decoded []any vs. typed slices.
	j, err := json.Marshal(got)
	must(t, err)
	k, err := json.Marshal(want)
	must(t, err)
	if !bytes.Equal(j, k) {
		t.Fatalf("got %s; want %s", j, k)
	}
}

func mediaString(t *testing.T, value any) string {
	t.Helper()
	s, ok := value.(string)
	if !ok {
		t.Fatalf("want a string, got %#v", value)
	}
	return s
}

func mediaArgs(t *testing.T, run object) []string {
	t.Helper()
	values, ok := run["args"].([]any)
	if !ok {
		t.Fatalf("want arguments, got %#v", run)
	}
	args := make([]string, len(values))
	for i, v := range values {
		args[i] = mediaString(t, v)
	}
	return args
}

func (f *fixture) conversions() [][]string {
	var got [][]string
	for _, run := range f.toolRuns("ffmpeg") {
		args := mediaArgs(f.t, run)
		if len(args) > 0 && args[len(args)-1] == "pipe:1" {
			got = append(got, args)
		}
	}
	return got
}

func (f *fixture) conversion(n int) []string {
	f.t.Helper()
	var args []string
	f.Until("the next conversion", func() bool {
		runs := f.conversions()
		if len(runs) <= n {
			return false
		}
		args = runs[n]
		return true
	})
	return args
}

func mediaPath(t *testing.T, link string) string {
	t.Helper()
	u, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	return u.RequestURI()
}

func (f *fixture) mediaPath() string   { return mediaPath(f.t, f.tv.State().URI) }
func (f *fixture) mediaSource() string { return f.tv.Host() }

func mediaToken(t *testing.T, path string) string {
	t.Helper()
	parts := strings.Split(path, "/")
	if len(parts) < 3 || parts[2] == "" {
		t.Fatalf("no media token in %q", path)
	}
	return parts[2]
}

func mediaPlay(f *fixture, want object, args ...string) object {
	f.t.Helper()
	return f.playWant(want, args...)
}

func mediaTransport(source string) *http.Transport {
	return &http.Transport{DisableCompression: true,
		DialContext: (&net.Dialer{Timeout: 30 * time.Second, LocalAddr: &net.TCPAddr{IP: net.ParseIP(source)}}).DialContext}
}

func mediaClient(tr *http.Transport) *http.Client {
	return &http.Client{Transport: tr, Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func TestMediaClientDoesNotFollowRedirect(t *testing.T) {
	for _, tc := range []struct {
		name, target string
	}{{"deleted file", "/gone"}, {"range", "/contents"}} {
		t.Run(tc.name, func(t *testing.T) {
			site := newMediaSite(t, map[string]mediaPage{
				"/original": {redirect: tc.target},
				"/contents": {kind: "video/mp4", data: []byte("film")},
			})
			tr := mediaTransport("127.0.0.1")
			defer tr.CloseIdleConnections()
			req, err := http.NewRequest(http.MethodGet, site.URL+"/original", nil)
			must(t, err)
			if tc.name == "range" {
				req.Header.Set("Range", "bytes=0-0")
			}
			r, err := mediaClient(tr).Do(req)
			must(t, err)
			defer r.Body.Close()
			if r.StatusCode != http.StatusFound || len(site.requests()) != 1 {
				t.Fatalf("redirect followed: status %d, requests %v", r.StatusCode, site.requests())
			}
		})
	}
}

// HTTP requests are made from the selected simulated receiver's address.
func (f *fixture) mediaRequest(path, source, method string, port int, headers ...string) (int, http.Header, []byte) {
	f.t.Helper()
	if source == "" {
		source = f.mediaSource()
	}
	if method == "" {
		method = "GET"
	}
	if port == 0 {
		port = f.port
	}
	tr := mediaTransport(source)
	defer tr.CloseIdleConnections()
	client := mediaClient(tr)
	req, err := http.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d", port)+path, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	for i := 0; i < len(headers); i += 2 {
		if headers[i] == "Host" {
			req.Host = headers[i+1]
		} else {
			req.Header.Set(headers[i], headers[i+1])
		}
	}
	r, err := client.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer r.Body.Close()
	b, err := io.ReadAll(r.Body)
	if err != nil {
		f.t.Fatal(err)
	}
	return r.StatusCode, r.Header, b
}

func (f *fixture) get(path string, headers ...string) (int, http.Header, []byte) {
	return f.mediaRequest(path, "", "GET", 0, headers...)
}

func (f *fixture) head(path string, headers ...string) (int, http.Header, []byte) {
	return f.mediaRequest(path, "", "HEAD", 0, headers...)
}

func (f *fixture) mediaConn(source string) net.Conn {
	f.t.Helper()
	dialer := net.Dialer{Timeout: 30 * time.Second, LocalAddr: &net.TCPAddr{IP: net.ParseIP(source)}}
	c, err := dialer.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", f.port))
	must(f.t, err)
	f.t.Cleanup(func() { c.Close() })
	must(f.t, c.SetDeadline(time.Now().Add(30*time.Second)))
	return c
}

func mediaHeaderMap(h http.Header) map[string]string {
	m := map[string]string{}
	for k, v := range h {
		if k != "Date" {
			m[strings.ToLower(k)] = strings.Join(v, ", ")
		}
	}
	return m
}

func newMediaFile(t *testing.T) (*fixture, string, []byte) {
	f := newFixture(t)
	data := make([]byte, 256*40)
	for i := range data {
		data[i] = byte(i)
	}
	f.play(f.video("a film.mp4", data, nil))
	return f, f.mediaPath(), data
}

func TestMediaFilesWhole(t *testing.T) {
	f, path, data := newMediaFile(t)
	code, h, b := f.get(path)
	mediaEqual(t, code, 200)
	mediaEqual(t, b, data)
	mediaEqual(t, mediaHeaderMap(h), map[string]string{
		"content-type": "video/mp4", "accept-ranges": "bytes", "content-length": fmt.Sprint(len(data)),
		"transfermode.dlna.org": "Streaming", "contentfeatures.dlna.org": "DLNA.ORG_OP=01;" + mediaFlags})
}

func TestMediaFilesRanges(t *testing.T) {
	f, path, data := newMediaFile(t)
	n := len(data)
	for _, r := range []struct {
		ask         string
		first, last int
	}{
		{"bytes=0-", 0, n - 1}, {"bytes=10-19", 10, 19}, {"bytes=-5", n - 5, n - 1}, {fmt.Sprintf("bytes=%d-", n-1), n - 1, n - 1},
		{fmt.Sprintf("bytes=5-%d", n+100), 5, n - 1}, {fmt.Sprintf("bytes=-%d", n+100), 0, n - 1}} {
		t.Log(r.ask)
		code, h, b := f.get(path, "Range", r.ask)
		mediaEqual(t, code, 206)
		mediaEqual(t, h.Get("Content-Range"), fmt.Sprintf("bytes %d-%d/%d", r.first, r.last, n))
		mediaEqual(t, b, data[r.first:r.last+1])
		mediaEqual(t, h.Get("Content-Length"), fmt.Sprint(r.last-r.first+1))
	}
	for _, asked := range []string{fmt.Sprintf("bytes=%d-", n), "bytes=20-10", "bytes=-0"} {
		code, _, _ := f.get(path, "Range", asked)
		mediaEqual(t, code, 416)
	}
	for _, asked := range []string{"bytes=-", "lines=1-2", "bytes"} {
		code, _, b := f.get(path, "Range", asked)
		mediaEqual(t, code, 200)
		mediaEqual(t, b, data)
	}
}

func TestMediaFilesHead(t *testing.T) {
	f, path, data := newMediaFile(t)
	code, h, b := f.head(path)
	mediaEqual(t, code, 200)
	mediaEqual(t, len(b), 0)
	mediaEqual(t, h.Get("Content-Length"), fmt.Sprint(len(data)))
	code, h, b = f.head(path, "Range", "bytes=10-19")
	mediaEqual(t, code, 206)
	mediaEqual(t, len(b), 0)
	mediaEqual(t, h.Get("Content-Length"), "10")
}

func TestMediaFilesOneConnection(t *testing.T) {
	f, path, data := newMediaFile(t)
	tr := mediaTransport(f.mediaSource())
	defer tr.CloseIdleConnections()
	client := mediaClient(tr)
	var conn net.Conn
	for i := 0; i < 3; i++ {
		trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
			if conn != nil && conn != info.Conn {
				t.Error("file ranges opened another connection")
			}
			conn = info.Conn
		}}
		req, err := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d", f.port)+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req = req.WithContext(httptrace.WithClientTrace(req.Context(), trace))
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", i, i))
		r, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r.Body)
		r.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		mediaEqual(t, b, data[i:i+1])
		mediaEqual(t, r.StatusCode, 206)
	}
	if conn == nil {
		t.Fatal("no connection used")
	}
}

func TestMediaFilesOnlyByAddress(t *testing.T) {
	f, path, data := newMediaFile(t)
	token := mediaToken(t, path)
	for _, bad := range []string{"/", "/file", "/file/", "/file/" + token[:len(token)-1] + "/a%20film.mp4", "/file//a%20film.mp4", "/stream/" + token + "/video.mkv", "/subs/" + token + "/subtitles.srt", "/other/" + token + "/a%20film.mp4", "/status", "/../../etc/passwd", "/file/../../../../etc/passwd"} {
		code, _, _ := f.get(bad)
		mediaEqual(t, code, 404)
	}
	for _, bad := range []string{"/relay/", "/relay/x/v.mp4", "/relay/" + token + "/v.mp4"} {
		code, _, _ := f.mediaRequest(bad, "127.0.0.1", "GET", 0)
		mediaEqual(t, code, 404)
	}
	for _, same := range []string{"/file/" + token + "/other.mp4", "/file/" + token + "/../../../etc/passwd", "/file/" + token} {
		_, _, b := f.get(same)
		mediaEqual(t, b, data)
	}
	code, _, _ := f.mediaRequest(path, "", "POST", 0)
	mediaEqual(t, code, 501)
}

func TestMediaFilesOnlyForTVAndComputer(t *testing.T) {
	f, path, _ := newMediaFile(t)
	code, _, _ := f.mediaRequest(path, "127.0.0.1", "GET", 0)
	mediaEqual(t, code, 200)
	if runtime.GOOS != "linux" {
		t.Skip("a stranger needs an address of its own in 127.0.0.0/8 (Linux)")
	}
	// The stranger is a client, not another simulated TV. Even when the
	// simulator is restricted to 127.0.0.1, Linux can bind a separate client
	// address in the loopback network. Check that capability directly.
	const stranger = "127.9.8.7"
	probe, err := net.Listen("tcp4", net.JoinHostPort(stranger, "0"))
	contract.Need(t, err == nil, fmt.Sprintf("a stranger needs its own loopback address: %v", err))
	must(t, probe.Close())
	for _, p := range []string{path, "/", "/relay/x/v"} {
		// The listener may refuse the stranger before reading its request.
		// Read the reply directly, as the old socket client did: http.Transport's
		// idle read loop can discard such an early reply as unsolicited.
		c := f.mediaConn(stranger)
		_, err := fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: 127.0.0.1:%d\r\n\r\n", p, f.port)
		must(t, err)
		r, err := http.ReadResponse(bufio.NewReader(c), nil)
		must(t, err)
		_, err = io.ReadAll(r.Body)
		must(t, err)
		must(t, r.Body.Close())
		must(t, c.Close())
		mediaEqual(t, r.StatusCode, 403)
	}
}

func TestMediaFilesPreviousAddressForgotten(t *testing.T) {
	f, path, _ := newMediaFile(t)
	mediaPlay(f, object{"title": "b.mp4"}, f.video("b.mp4", nil, nil))
	code, _, _ := f.get(path)
	mediaEqual(t, code, 404)
	if mediaToken(t, path) == mediaToken(t, f.mediaPath()) {
		t.Fatal("old token reused")
	}
}

func TestMediaFilesStalledClients(t *testing.T) {
	f := newFixture(t)
	big := bytes.Repeat([]byte("0123456789abcdef"), 1<<20)
	mediaPlay(f, object{"title": "big.mp4"}, f.video("big.mp4", big, nil))
	path := f.mediaPath()
	stalled := make([]net.Conn, 20)
	for i := range stalled {
		stalled[i] = f.mediaConn(f.mediaSource())
	}
	for i, c := range stalled {
		if i%2 == 1 {
			_, err := io.WriteString(c, "GET /file/")
			if err != nil {
				t.Fatal(err)
			}
		} else {
			_, err := io.WriteString(c, "GET "+path+" HTTP/1.1\r\nHost: x\r\n\r\n")
			if err != nil {
				t.Fatal(err)
			}
			// Peek without draining the server's write buffer.
			if _, err := bufio.NewReader(c).Peek(1); err != nil {
				t.Fatal(err)
			}
		}
	}
	_, _, b := f.get(path, "Range", "bytes=16-31")
	mediaEqual(t, b, big[:16])
	f.ok("pause")
	f.until(object{"state": "paused"})
}

func TestMediaFilesDisappearingFile(t *testing.T) {
	f, path, _ := newMediaFile(t)
	if err := os.Remove(f.Path("Videos", "a film.mp4")); err != nil {
		t.Fatal(err)
	}
	tr := mediaTransport(f.mediaSource())
	defer tr.CloseIdleConnections()
	client := mediaClient(tr)
	r, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d", f.port) + path)
	if err == nil {
		r.Body.Close()
		mediaEqual(t, r.StatusCode, 404)
	}
	mediaEqual(t, f.status()["state"], "playing")
}

func TestMediaTypesMIME(t *testing.T) {
	f := newFixture(t)
	for _, c := range []struct{ name, mime, format string }{
		{"a.mp4", "video/mp4", mediaMP4}, {"a.m4v", "video/mp4", mediaMP4}, {"a.mov", "video/quicktime", mediaMP4},
		{"a.mkv", "video/x-matroska", mediaMKV}, {"a.webm", "video/webm", mediaMKV}, {"a.ts", "video/mp2t", mediaTS}, {"A.MKV", "video/x-matroska", mediaMKV}} {
		t.Log(c.name)
		mediaPlay(f, object{"title": c.name, "mode": "direct"}, f.video(c.name, nil, mediaInfo(c.format, "h264", "aac")))
		_, h, _ := f.head(f.mediaPath())
		mediaEqual(t, h.Get("Content-Type"), c.mime)
	}
}

func TestMediaTypesDIDL(t *testing.T) {
	f := newFixture(t)
	film := f.video("a & b <c>.mp4", nil, nil)
	if err := os.WriteFile(strings.TrimSuffix(film, ".mp4")+".srt", []byte(mediaSRT), 0o600); err != nil {
		t.Fatal(err)
	}
	f.play(film)
	first := f.metadata()
	mediaPlay(f, object{"title": "c.avi"}, f.video("c.avi", nil, mediaInfo(mediaAVI, "mpeg4", "aac")))
	second := f.metadata()
	base := fmt.Sprintf(`http://127\.0\.0\.1:%d`, f.port)
	// RE2 cannot use a backreference: capture each identical token explicitly.
	pat := `^<DIDL-Lite xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/" xmlns:dc="http://purl\.org/dc/elements/1\.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" xmlns:sec="http://www\.sec\.co\.kr/"><item id="0" parentID="-1" restricted="1"><dc:title>a &amp; b &lt;c&gt;\.mp4</dc:title><upnp:class>object\.item\.videoItem</upnp:class><res protocolInfo="http-get:\*:video/mp4:DLNA\.ORG_OP=01;DLNA\.ORG_CI=0;` + mediaFlags + `">` + base + `/file/([\w-]{16})/a%20%26%20b%20%3Cc%3E\.mp4</res><res protocolInfo="http-get:\*:text/srt:\*">` + base + `/subs/([\w-]{16})/subtitles\.srt</res><sec:CaptionInfoEx sec:type="srt">` + base + `/subs/([\w-]{16})/subtitles\.srt</sec:CaptionInfoEx></item></DIDL-Lite>$`
	m := regexp.MustCompile(pat).FindStringSubmatch(first)
	if len(m) != 4 || m[1] != m[2] || m[1] != m[3] {
		t.Fatalf("DIDL metadata mismatch: %s", first)
	}
	if !strings.Contains(second, `<res protocolInfo="http-get:*:video/x-matroska:DLNA.ORG_OP=00;DLNA.ORG_CI=1;`+mediaFlags+`">`) || strings.Contains(second, "srt") {
		t.Fatalf("unexpected converted video's metadata: %s", second)
	}
}
