//go:build linux || darwin

package websend

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

const (
	extension = "chrome-extension://abcdefghijklmnopabcdefghijklmnop"
	video     = "https://example.com/v.mp4"
	webPort   = 18770
)

type castCall struct {
	Args []string `json:"argv"`
	In   string   `json:"stdin"`
	TV   string   `json:"tv"`
}

func TestMain(m *testing.M) { contract.Main(m, contract.Programs{"cast": castStub}) }

func castStub(args []string) int {
	in, err := io.ReadAll(os.Stdin)
	if err != nil {
		return 99
	}
	f, err := os.OpenFile(filepath.Join(os.Getenv("HOME"), "casts"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return 99
	}
	defer f.Close()
	if err := json.NewEncoder(f).Encode(castCall{args, string(in), os.Getenv("BEAM_TV")}); err != nil {
		return 99
	}
	if bytes.Contains(in, []byte("fail.example")) {
		fmt.Fprintln(os.Stderr, "cast: yt-dlp can't play this link")
		return 1
	}
	return 0
}

type web struct {
	t *testing.T
	*contract.Home
	client     *http.Client
	url, token string
}

func newWeb(t *testing.T) *web {
	t.Helper()
	t.Parallel()
	h := contract.New(t)
	h.ConfigTOML("default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '127.0.0.20'\n[tv.bedroom]\nkind = 'androidtv'\nhost = '127.0.0.31'\n")
	h.Install("cast")
	for _, tool := range []string{"lgtv", "samsungtv", "androidtv", "cectv", "dlna", "tv-screen", "chromecast"} {
		h.Stub(tool, "echo "+tool+` >> "$HOME/unexpected"; exit 99`)
	}
	t.Cleanup(func() {
		if data, err := os.ReadFile(h.Path("unexpected")); !os.IsNotExist(err) {
			t.Errorf("unexpected tools: %q (%v)", data, err)
		}
	})
	// The packaged web command cannot inherit a listener or bind port zero.
	// Keep the fixed-port simulator turn until our process has been reaped,
	// rather than releasing an ephemeral port before starting it.
	host := contract.Loopback(t, webPort)
	port := strconv.Itoa(webPort)
	addr := net.JoinHostPort(host, port)
	p := h.Start("web", "--host", host, "--port", port)
	p.CloseInput()
	t.Cleanup(func() {
		if !p.Ended() {
			p.Signal(syscall.SIGTERM)
		}
		p.Wait()
	})
	client := &http.Client{
		Transport: &http.Transport{DisableKeepAlives: true},
		Timeout:   20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	w := &web{t: t, Home: h, client: client, url: "http://" + addr}
	h.Until("beam web to listen", func() bool {
		ready, err := w.ready(p)
		must(t, err)
		return ready
	})
	return w
}

func (w *web) ready(p *contract.Process) (bool, error) {
	// The already-running path also saves a token and prints a link. Only
	// the process that actually bound the port says how to stop its server.
	out := p.Out()
	if strings.Contains(out, "rimokon web is already running") {
		return false, errors.New("another rimokon web has the fixture port")
	}
	if p.Ended() {
		return false, errors.New("web exited before listening")
	}
	if !strings.Contains(out, "Ctrl+C stops it.") {
		return false, nil
	}
	key, err := os.ReadFile(w.Path("state/beam/web-token"))
	if err != nil {
		return false, err
	}
	token := strings.TrimSpace(string(key))
	if token == "" {
		return false, errors.New("rimokon web did not save a key")
	}
	// A public icon is not proof that this scratch home's web server is
	// listening. Pair through the same authenticated path as the real tests.
	req, err := http.NewRequest(http.MethodGet, w.url+"/tvs", nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Origin", extension)
	req.Header.Set("X-Beam-Token", token)
	resp, err := w.client.Do(req)
	if err != nil {
		return false, nil
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || p.Ended() {
		return false, fmt.Errorf("web did not accept its own key (HTTP %d)", resp.StatusCode)
	}
	w.token = token
	return true, nil
}

type response struct {
	code int
	head http.Header
	body []byte
}

type object = map[string]any

func (w *web) request(method, path, origin, token string, body object) response {
	w.t.Helper()
	var input io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		must(w.t, err)
		input = bytes.NewReader(data)
	}
	r, err := http.NewRequest(method, w.url+path, input)
	must(w.t, err)
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	if token != "" {
		r.Header.Set("X-Beam-Token", token)
	}
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	if method == http.MethodOptions {
		r.Header.Set("Access-Control-Request-Method", "POST")
		r.Header.Set("Access-Control-Request-Headers", "content-type,x-beam-token")
	}
	resp, err := w.client.Do(r)
	must(w.t, err)
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	must(w.t, err)
	return response{resp.StatusCode, resp.Header, data}
}

func (w *web) cast(body object) response {
	w.t.Helper()
	return w.request(http.MethodPost, "/cast", extension, w.token, body)
}

func (r response) json(t *testing.T) object {
	t.Helper()
	if got := r.head.Get("Content-Type"); got != "application/json" {
		t.Fatalf("response Content-Type = %q, want application/json", got)
	}
	var data object
	must(t, json.Unmarshal(r.body, &data))
	return data
}

func (r response) want(t *testing.T, code int, body string) {
	t.Helper()
	if r.code != code {
		t.Fatalf("HTTP status = %d, want %d: %s", r.code, code, r.body)
	}
	if body == "" {
		return
	}
	var expected object
	must(t, json.Unmarshal([]byte(body), &expected))
	if got := r.json(t); !reflect.DeepEqual(got, expected) {
		t.Errorf("response = %s, want %s", r.body, body)
	}
}

func (w *web) wantCasts(want ...castCall) {
	w.t.Helper()
	var got []castCall
	f, err := os.Open(w.Path("casts"))
	if !os.IsNotExist(err) {
		must(w.t, err)
		defer f.Close()
		dec := json.NewDecoder(f)
		for {
			var call castCall
			err := dec.Decode(&call)
			if err == io.EOF {
				break
			}
			must(w.t, err)
			got = append(got, call)
		}
	}
	if !reflect.DeepEqual(got, want) {
		w.t.Errorf("cast calls = %+v, want %+v", got, want)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Force the port selection race without relying on the kernel to choose the
// same ephemeral port. The second real command reports "already running" and
// makes its own key; a QR stand-in keeps it alive while readiness is checked.
func TestReadinessRejectsAnotherWebServersPort(t *testing.T) {
	w := newWeb(t)
	other := contract.New(t)
	other.ConfigTOML("default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '127.0.0.20'\n")
	other.Stub("qrencode", `cat >/dev/null; : > "$HOME/qr-blocked"
while [ ! -e "$HOME/qr-release" ]; do sleep 0.02; done`)
	host, port, err := net.SplitHostPort(strings.TrimPrefix(w.url, "http://"))
	must(t, err)
	p := other.Start("web", "--host", host, "--port", port)
	p.CloseInput()
	t.Cleanup(func() {
		other.File("qr-release", "", 0o600)
		other.Until("the second web command to exit", p.Ended)
		if p.Wait().Code != 0 {
			t.Error("the second web command did not report the existing server")
		}
	})
	other.Until("the second web command to report the existing server", func() bool {
		_, err := os.Stat(other.Path("qr-blocked"))
		return err == nil && strings.HasPrefix(p.Out(), "rimokon web is already running.")
	})
	if p.Ended() {
		t.Fatal("the second process was not held at the QR stand-in")
	}
	key, err := os.ReadFile(other.Path("state/beam/web-token"))
	must(t, err)
	loser := &web{t: t, Home: other, client: w.client, url: w.url, token: strings.TrimSpace(string(key))}
	if loser.token == "" || loser.token == w.token {
		t.Fatal("the second scratch home did not keep an independent key")
	}
	loser.cast(object{"url": "https://youtu.be/aqz-KE-bpKQ?si=abc", "start": 83}).want(t, 403,
		`{"ok":false,"error":"pairing rejected: the key is wrong or out of date"}`)
	w.wantCasts()
	if ready, err := loser.ready(p); ready || err == nil {
		t.Errorf("the rival server passed the second command's readiness check: ready=%v, err=%v", ready, err)
	}
}

func TestTheKeyIsNeeded(t *testing.T) {
	w := newWeb(t)
	for _, token := range []string{"", "wrong-key-wrong-key-wrong"} {
		r := w.request("POST", "/cast", extension, token, object{"url": video})
		r.want(t, 403, `{"ok":false,"error":"pairing rejected: the key is wrong or out of date"}`)
		if got := r.head.Get("Access-Control-Allow-Origin"); got != extension {
			t.Errorf("extension got allow-origin %q", got)
		}
	}
	w.request("GET", "/tvs", extension, "", nil).want(t, 403, "")
	r := w.request("POST", "/cast", "https://evil.example", w.token, object{"url": video})
	r.want(t, 403, "")
	if _, ok := r.head["Access-Control-Allow-Origin"]; ok {
		t.Error("an unrelated origin received an allow-origin header")
	}
	w.wantCasts()
}

func TestPlayNowOrQueueWithTheLinkOnStdin(t *testing.T) {
	w := newWeb(t)
	const link = "https://www.youtube.com/watch?v=aqz-KE-bpKQ&token=s3cret"
	w.cast(object{"url": link}).want(t, 200, `{"ok":true,"error":"","data":{"tv":null,"mode":"now"}}`)
	w.cast(object{"url": link, "mode": "queue"}).want(t, 200, `{"ok":true,"error":"","data":{"tv":null,"mode":"queue"}}`)
	w.wantCasts(castCall{[]string{"play", "--stdin"}, link + "\n", "living"},
		castCall{[]string{"add", "--stdin"}, link + "\n", "living"})
}

func TestWhichTV(t *testing.T) {
	w := newWeb(t)
	w.cast(object{"url": video, "tv": "bedroom"}).want(t, 200, `{"ok":true,"error":"","data":{"tv":"bedroom","mode":"now"}}`)
	w.cast(object{"url": video, "tv": "garage"}).want(t, 400, `{"ok":false,"error":"unknown TV"}`)
	w.wantCasts(castCall{[]string{"play", "--stdin"}, video + "\n", "bedroom"})
}

func TestAYouTubeStart(t *testing.T) {
	w := newWeb(t)
	const link = "https://youtu.be/aqz-KE-bpKQ?si=abc"
	w.cast(object{"url": link, "start": 83}).want(t, 200, "")
	w.wantCasts(castCall{[]string{"play", "--stdin"}, link + "&t=83\n", "living"})
}

func TestBadLinksAreRefused(t *testing.T) {
	w := newWeb(t)
	for _, link := range []any{"file:///etc/passwd", "javascript:alert(1)", "ftp://example.com/v.mp4", "-x", "",
		"https://a b", "https://a\nhttps://b", nil, 5} {
		r := w.cast(object{"url": link})
		r.want(t, 400, "")
		if r.json(t)["ok"] != false {
			t.Errorf("link %q was accepted", link)
		}
	}
	w.cast(object{"url": "https://example.com/", "start": 30}).want(t, 400,
		`{"ok":false,"error":"start is only for YouTube links"}`)
	w.wantCasts()
}

func TestALinkInTheQueryStringIsRefused(t *testing.T) {
	w := newWeb(t)
	for _, path := range []string{"/cast?url=https%3A%2F%2Fexample.com%2Fv.mp4", "/cast?t=x"} {
		w.request("POST", path, extension, w.token, object{"url": video}).want(t, 400,
			`{"ok":false,"error":"send the link in the JSON body, not in the address"}`)
	}
	w.wantCasts()
}

func TestWhatCastSaysWhenItFails(t *testing.T) {
	w := newWeb(t)
	w.cast(object{"url": "https://fail.example/v"}).want(t, 200,
		`{"ok":false,"error":"cast: yt-dlp can't play this link","data":{"tv":null,"mode":"now"}}`)
}

func TestTheTVsAndThePreflight(t *testing.T) {
	w := newWeb(t)
	w.request("GET", "/tvs", extension, w.token, nil).want(t, 200, `{"ok":true,"error":"","data":{
	    "tvs":[{"name":"living","kind":"lg","current":true,"can_cast":true},{"name":"bedroom","kind":"androidtv","current":false,"can_cast":true}],"pinned":""}}`)
	r := w.request("OPTIONS", "/cast", extension, "", nil)
	r.want(t, 204, "")
	for header, want := range map[string]string{"Access-Control-Allow-Origin": extension,
		"Access-Control-Allow-Methods": "GET, POST", "Access-Control-Allow-Headers": "Content-Type, X-Rimokon-Token, X-Beam-Token"} {
		if got := r.head.Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
	if _, present := r.head["Access-Control-Allow-Credentials"]; present {
		t.Error("preflight sent Access-Control-Allow-Credentials")
	}
	w.request("OPTIONS", "/cast", "https://evil.example", "", nil).want(t, 403, "")
}
