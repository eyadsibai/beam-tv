package dlna

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestMain gives every test here a scratch home: DLNA_PORT is read from the settings, and
// no test may read the real ones.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "beam-dlna-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	for k, v := range map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "config"),
		"XDG_STATE_HOME": filepath.Join(home, "state"), "XDG_DATA_HOME": filepath.Join(home, "share"),
		"XDG_CACHE_HOME": filepath.Join(home, "cache"), "XDG_RUNTIME_DIR": filepath.Join(home, "run"),
		"BEAM_TV": "", "BEAM_NO_DISCOVERY": "1", "DLNA_PORT": "0"} {
		os.Setenv(k, v)
	}
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

// renderer is a stand-in TV on a loopback address of its own: SSDP on its port 1900, and
// its description and RenderingControl over HTTP. It never touches the LAN.
type renderer struct {
	host    string
	mu      sync.Mutex
	actions []string // "SetVolume DesiredVolume=7", ...
	reply   map[string]string

	ln        net.Listener
	described func() // called as its description is asked for
}

func newRenderer(t *testing.T) *renderer {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("a loopback address of its own (127.x.y.z) needs Linux")
	}
	var udp *net.UDPConn
	var host string
	for range 20 {
		host = fmt.Sprintf("127.%d.%d.%d", 100+rand.IntN(100), rand.IntN(250), 2+rand.IntN(250))
		var err error
		if udp, err = net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(host), Port: 1900}); err == nil {
			break
		}
	}
	if udp == nil {
		t.Skip("no loopback address with port 1900 free")
	}
	var plain net.ListenConfig
	plain.SetMultipathTCP(false) // simkit.Deafen takes only TCP
	ln, err := plain.Listen(t.Context(), "tcp4", host+":0")
	if err != nil {
		udp.Close()
		t.Fatal(err)
	}
	r := &renderer{host: host, reply: map[string]string{}, ln: ln}
	base := "http://" + ln.Addr().String()
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/desc.xml" {
			if r.described != nil {
				r.described()
			}
			io.WriteString(w, `<root><device><serviceList><service><serviceType>`+RC+
				`</serviceType><controlURL>/rc</controlURL></service></serviceList></device></root>`)
			return
		}
		body, _ := io.ReadAll(req.Body)
		action := strings.TrimSuffix(strings.SplitN(req.Header.Get("Soapaction"), "#", 2)[1], `"`)
		rec := action
		for _, m := range regexp.MustCompile(`<(Desired\w+)>([^<]*)<`).FindAllStringSubmatch(string(body), -1) {
			rec += " " + m[1] + "=" + m[2]
		}
		r.mu.Lock()
		r.actions = append(r.actions, rec)
		out, ok := r.reply[action]
		r.mu.Unlock()
		if !ok {
			w.WriteHeader(500)
			io.WriteString(w, "no "+action)
			return
		}
		io.WriteString(w, out)
	})}
	go srv.Serve(ln)
	go func() {
		buf := make([]byte, 2048)
		for {
			_, src, err := udp.ReadFromUDP(buf)
			if err != nil {
				return
			}
			udp.WriteToUDP([]byte("HTTP/1.1 200 OK\r\nLOCATION: "+base+"/desc.xml\r\n\r\n"), src)
		}
	}()
	t.Cleanup(func() { udp.Close(); srv.Close() })
	return r
}

func (r *renderer) answer(action, body string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reply[action] = body
}

func (r *renderer) sent() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.actions...)
}

// The library: volume and mute in, errors out, never an exit.
func TestLibraryVolumeAndMute(t *testing.T) {
	tv := newRenderer(t)
	ctx := context.Background()
	tv.answer("GetVolume", "<CurrentVolume>23</CurrentVolume>")
	if level, known, err := Volume(ctx, tv.host); err != nil || !known || level != 23 {
		t.Errorf("Volume = %d %v %v, want 23", level, known, err)
	}
	tv.answer("GetVolume", "<CurrentVolume></CurrentVolume>")
	if _, known, err := Volume(ctx, tv.host); err != nil || known {
		t.Errorf("a reply with no level: known %v, err %v", known, err)
	}
	tv.answer("SetVolume", "<ok/>")
	tv.answer("SetMute", "<ok/>")
	for _, err := range []error{SetVolume(ctx, tv.host, 140), SetVolume(ctx, tv.host, -3),
		SetMute(ctx, tv.host, true), SetMute(ctx, tv.host, false)} {
		if err != nil {
			t.Error(err)
		}
	}
	for _, c := range []struct {
		reply string
		muted bool
	}{{"<CurrentMute>1</CurrentMute>", true}, {"<CurrentMute>0</CurrentMute>", false},
		{"<CurrentMute> true </CurrentMute>", true}} {
		tv.answer("GetMute", c.reply)
		if muted, err := GetMute(ctx, tv.host); err != nil || muted != c.muted {
			t.Errorf("GetMute on %s = %v %v", c.reply, muted, err)
		}
	}
	want := []string{"GetVolume", "GetVolume", "SetVolume DesiredVolume=100", "SetVolume DesiredVolume=0",
		"SetMute DesiredMute=1", "SetMute DesiredMute=0", "GetMute", "GetMute", "GetMute"}
	if got := tv.sent(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("sent %q, want %q", got, want)
	}
	tv.answer("GetMute", "<nothing/>")
	if _, err := GetMute(ctx, tv.host); err == nil {
		t.Error("GetMute with no CurrentMute: no error")
	}
	tv.mu.Lock()
	delete(tv.reply, "SetMute")
	tv.mu.Unlock()
	if err := SetMute(ctx, tv.host, true); err == nil || !strings.HasPrefix(err.Error(), "TV rejected SetMute: no SetMute") {
		t.Errorf("a refused SetMute: %v", err)
	}
}

// A TV that doesn't answer discovery is an error saying so, at once when ctx ends.
func TestLibraryNoAnswer(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("a loopback address of its own (127.x.y.z) needs Linux")
	}
	host := fmt.Sprintf("127.%d.%d.%d", 100+rand.IntN(100), rand.IntN(250), 2+rand.IntN(250))
	_, _, err := Volume(context.Background(), host)
	if err == nil || !strings.HasPrefix(err.Error(), host+" didn't answer DLNA discovery.") {
		t.Errorf("no TV: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, _, err := Volume(ctx, host); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > time.Second {
		t.Errorf("ctx's end: %v after %v", err, time.Since(start))
	}
	os.Setenv("DLNA_PORT", "x")
	defer os.Setenv("DLNA_PORT", "0")
	if err := SetMute(context.Background(), host, true); err == nil || err.Error() != "DLNA_PORT isn't a number: 'x'" {
		t.Errorf("a bad DLNA_PORT: %v", err)
	}
}

// A context's end is errors.Is through soap and fetch, whatever the phase; the words are
// urllib's as before.
func TestContextEndUnwraps(t *testing.T) {
	hold := make(chan struct{})
	tv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/body" { // the headers, then a body that never ends
			w.Header().Set("Content-Length", "100")
			w.WriteHeader(200)
			io.WriteString(w, "<partial")
			w.(http.Flusher).Flush()
		}
		select {
		case <-hold:
		case <-r.Context().Done():
		}
	}))
	defer tv.Close()
	defer close(hold) // first: the handlers end, so Close needn't wait on them
	for _, path := range []string{"/", "/body"} {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		_, err := soap(ctx, tv.URL+path, RC, "GetVolume", nil, 5*time.Second)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) || !strings.HasPrefix(err.Error(), "TV didn't answer GetVolume: ") {
			t.Errorf("%s: %v (%T)", path, err, errors.Unwrap(err))
		}
	}
}

func TestSeekRefusesNegative(t *testing.T) {
	if err := Seek(context.Background(), "127.0.0.1", -time.Second); err == nil {
		t.Error("a negative seek: no error")
	}
}
