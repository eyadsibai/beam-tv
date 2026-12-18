//go:build linux || darwin

package cast_test

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/castv2"
	"github.com/eyadsibai/beam-tv/core/internal/sim/cast"
)

var update = flag.Bool("update", false, "record the old Python simulator's transcript")

func TestMain(m *testing.M) { contract.Main(m, nil) }

type event struct {
	Step  string `json:"step"`
	Value any    `json:"value"`
}
type transcript struct {
	t      *testing.T
	host   string
	events []event
	conns  map[string]net.Conn
	client *http.Client
}

func scenario(t *testing.T, host string) *transcript {
	transport := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, DisableKeepAlives: true}
	p := &transcript{t: t, host: host, conns: map[string]net.Conn{}, client: &http.Client{Transport: transport, Timeout: 3 * time.Second}}
	t.Cleanup(p.close)
	return p
}

func (p *transcript) close() {
	for _, c := range p.conns {
		c.Close()
	}
	p.client.CloseIdleConnections()
}

func (p *transcript) record(label string, v any) {
	p.t.Helper()
	p.normalize(v)
	p.events = append(p.events, event{label, v})
}

// The listening address can differ between runs and between platforms. Only
// normalize the actual Host header of Eureka requests, never media URLs.
func (p *transcript) normalize(v any) {
	switch obj := v.(type) {
	case map[string]any:
		for k, item := range obj {
			if k == "host" {
				for _, port := range []int{cast.HTTPPort, cast.HTTPSPort} {
					if item == p.addr(port) {
						obj[k] = fmt.Sprintf("CAST_HOST:%d", port)
						break
					}
				}
			}
			p.normalize(item)
		}
	case []any:
		for _, item := range obj {
			p.normalize(item)
		}
	}
}

func (p *transcript) normalizedBody(body []byte) string {
	text := string(body)
	for _, port := range []int{cast.HTTPPort, cast.HTTPSPort} {
		old := fmt.Sprintf(`"host": "%s"`, p.addr(port))
		text = strings.ReplaceAll(text, old, fmt.Sprintf(`"host": "CAST_HOST:%d"`, port))
	}
	return text
}

func (p *transcript) addr(port int) string { return fmt.Sprintf("%s:%d", p.host, port) }

func decode(t *testing.T, b []byte) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("JSON %q: %v", b, err)
	}
	return v
}

func (p *transcript) web(method, path, body string, port int, record bool) (int, any) {
	p.t.Helper()
	scheme := "http"
	if port == cast.HTTPSPort {
		scheme = "https"
	}
	r, err := http.NewRequest(method, scheme+"://"+p.addr(port)+path, strings.NewReader(body))
	if err != nil {
		p.t.Fatal(err)
	}
	resp, err := p.client.Do(r)
	if err != nil {
		p.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		p.t.Fatal(err)
	}
	v := decode(p.t, data)
	if record {
		p.record(fmt.Sprintf("%s %d %s %s", method, port, path, body), map[string]any{"code": resp.StatusCode, "body": v, "bodyText": p.normalizedBody(data)})
	}
	return resp.StatusCode, v
}

func (p *transcript) set(body string) {
	p.t.Helper()
	p.web("POST", "/_sim/set", body, cast.HTTPPort, true)
}
func (p *transcript) state() { p.t.Helper(); p.web("GET", "/_sim/state", "", cast.HTTPPort, true) }

func (p *transcript) waitConnections(want int) {
	p.t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		_, v := p.web("GET", "/_sim/state", "", cast.HTTPPort, false)
		if v.(map[string]any)["connections"] == float64(want) {
			return
		}
		if time.Now().After(deadline) {
			p.t.Fatalf("expected %d connections, got %v", want, v)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (p *transcript) rawHost(header string, port int) {
	p.t.Helper()
	c, err := p.dial(port)
	if err != nil {
		p.t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	fmt.Fprint(c, "GET /setup/eureka_info HTTP/1.0\r\n"+header+"\r\n")
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		p.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		p.t.Fatal(err)
	}
	p.record(fmt.Sprintf("raw %d %q", port, header), map[string]any{"code": resp.StatusCode, "body": decode(p.t, b), "bodyText": p.normalizedBody(b)})
}

func (p *transcript) dial(port int) (net.Conn, error) {
	d := &net.Dialer{Timeout: 3 * time.Second}
	if port == cast.HTTPPort {
		return d.Dial("tcp", p.addr(port))
	}
	return tls.DialWithDialer(d, "tcp", p.addr(port), &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12})
}

func (p *transcript) open(id string) {
	p.t.Helper()
	c, err := p.dial(cast.CastPort)
	if err != nil {
		p.t.Fatal(err)
	}
	p.conns[id] = c
	p.record("open "+id, "TLS")
}

func (p *transcript) wire(id string, frame []byte) {
	p.t.Helper()
	c := p.conns[id]
	c.SetWriteDeadline(time.Now().Add(3 * time.Second))
	if n, err := c.Write(frame); err != nil || n != len(frame) {
		p.t.Fatalf("%s write %d/%d: %v", id, n, len(frame), err)
	}
}

func (p *transcript) send(id, ns, dest, payload string) {
	p.t.Helper()
	p.record("send "+id, map[string]any{"namespace": ns, "destination": dest, "payload": payload})
	frame, err := (castv2.Message{Source: id, Dest: dest, Namespace: ns, Payload: payload}).Frame()
	if err != nil {
		p.t.Fatal(err)
	}
	p.wire(id, frame)
}

func (p *transcript) read(id string) map[string]any {
	p.t.Helper()
	c := p.conns[id]
	c.SetReadDeadline(time.Now().Add(7 * time.Second))
	m, err := castv2.ReadFrame(c)
	if err != nil {
		p.t.Fatalf("%s read: %v", id, err)
	}
	v := decode(p.t, []byte(m.Payload))
	p.record("reply "+id, map[string]any{"source": m.Source, "destination": m.Dest, "namespace": m.Namespace, "payload": v,
		"payloadText": m.Payload, "version": m.Version, "payloadType": m.PayloadType})
	return v.(map[string]any)
}

func (p *transcript) silence(id string) {
	p.t.Helper()
	c := p.conns[id]
	c.SetReadDeadline(time.Now().Add(75 * time.Millisecond))
	var b [1]byte
	n, err := c.Read(b[:])
	var ne net.Error
	if n != 0 || !errors.As(err, &ne) || !ne.Timeout() {
		p.t.Fatalf("%s should be silent: %d %v", id, n, err)
	}
	p.record("silence "+id, true)
}

func (p *transcript) gone(id string) {
	p.t.Helper()
	c := p.conns[id]
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	var b [1]byte
	n, err := c.Read(b[:])
	var ne net.Error
	if n != 0 || err == nil || errors.As(err, &ne) && ne.Timeout() {
		p.t.Fatalf("%s should have closed: %d %v", id, n, err)
	}
	p.record("closed "+id, true)
	c.Close()
	delete(p.conns, id)
}

func (p *transcript) request(id, ns, dest, payload string) map[string]any {
	p.t.Helper()
	p.send(id, ns, dest, payload)
	return p.read(id)
}

func (p *transcript) receiver(id, payload string) map[string]any {
	p.t.Helper()
	return p.request(id, castv2.NSReceiver, castv2.Platform, payload)
}

func (p *transcript) join(id, channel string) {
	p.t.Helper()
	p.send(id, castv2.NSConnection, channel, `{"type":"CONNECT"}`)
}

func (p *transcript) app(id string) string {
	p.t.Helper()
	v := p.receiver(id, `{"type":"GET_STATUS","requestId":1}`)
	return v["status"].(map[string]any)["applications"].([]any)[0].(map[string]any)["transportId"].(string)
}

func (p *transcript) media(id, tid, body string) map[string]any {
	p.t.Helper()
	return p.request(id, castv2.NSMedia, tid, body)
}

func mediaID(v map[string]any) int {
	return int(v["status"].([]any)[0].(map[string]any)["mediaSessionId"].(float64))
}

func (p *transcript) run() []event {
	p.t.Helper()
	const a, b = "sender-a", "sender-b"
	p.state()
	p.set(`{"volume":"45","muted":true}`)
	p.set(`{"volume":250.3,"muted":false}`)
	p.set(`{"volume":-100}`)
	p.web("GET", "/missing", "", cast.HTTPPort, true)
	p.web("GET", "/_sim/state", "", cast.HTTPSPort, true)
	p.web("POST", "/_sim/set", `[]`, cast.HTTPPort, true)
	p.set(`{"foreign":"load"}`)
	p.set(`{"finish":true}`)
	p.set(`{"app":"missing"}`)
	p.web("GET", "/setup/eureka_info", "", cast.HTTPPort, true)
	p.web("GET", "/setup/eureka_info?params=device_info,name", "", cast.HTTPSPort, true)
	p.set(`{"eureka_403":true}`)
	for _, port := range []int{cast.HTTPPort, cast.HTTPSPort} {
		for _, h := range []string{"", "Host:\r\n", "Host: numeric\r\n"} {
			p.rawHost(h, port)
		}
	}
	p.set(`{"name":"","model":"","eureka_403":false,"no_eureka":true}`)
	for _, port := range []int{cast.HTTPPort, cast.HTTPSPort} {
		p.web("GET", "/setup/eureka_info", "", port, true)
	}
	p.set(`{"no_eureka":false,"no_https_eureka":true}`)
	for _, port := range []int{cast.HTTPPort, cast.HTTPSPort} {
		p.web("GET", "/setup/eureka_info", "", port, true)
	}
	p.set(`{"reset":true,"speed":0,"duration":120}`)
	p.open(a)
	p.join(a, castv2.Platform)
	p.receiver(a, `{"type":"GET_STATUS","requestId":2}`)
	p.request(a, castv2.NSHeartbeat, castv2.Platform, `{"type":"PING"}`)
	p.send(a, castv2.NSReceiver, castv2.Platform, `not JSON`)
	p.send(a, castv2.NSReceiver, castv2.Platform, `[]`)
	p.send(a, "unknown", castv2.Platform, `{"type":"UNKNOWN"}`)
	p.silence(a)
	p.receiver(a, `{"type":"BOGUS","requestId":3}`)
	p.receiver(a, `{"type":"SET_VOLUME","requestId":4,"volume":{"level":1.5,"muted":true}}`)
	p.receiver(a, `{"type":"SET_VOLUME","requestId":5,"volume":{"level":-0.5,"muted":false}}`)
	p.set(`{"refuse_volume":true}`)
	p.receiver(a, `{"type":"SET_VOLUME","requestId":6,"volume":{"level":0.7}}`)
	p.set(`{"refuse_volume":false}`)
	p.receiver(a, `{"type":"LAUNCH","requestId":7,"appId":"wrong"}`)
	p.receiver(a, `{"type":"LAUNCH","requestId":8,"appId":"CC1AD845"}`)
	tid := p.app(a)
	p.join(a, tid)
	p.open(b)
	p.join(b, castv2.Platform)
	p.receiver(b, `{"type":"GET_STATUS","requestId":9}`)
	p.join(b, tid)
	p.media(b, tid, `{"type":"GET_STATUS","requestId":10}`) // confirms the channel arrived

	load := `{"type":"LOAD","requestId":11,"media":{"contentId":"http://127.0.0.1/movie.mp4","contentType":"video/mp4","streamType":"BUFFERED","metadata":{"metadataType":0,"title":"é 🔊"}},"currentTime":13,"autoplay":false,"activeTrackIds":[1,2]}`
	p.set(`{"refuse_load":true}`)
	p.media(a, tid, load)
	p.set(`{"refuse_load":false}`)
	session := mediaID(p.media(a, tid, load))
	p.read(b)
	p.send(b, castv2.NSConnection, tid, `{"type":"CLOSE"}`)
	p.media(b, tid, `{"type":"GET_STATUS","requestId":23}`) // confirms CLOSE was processed
	p.media(a, tid, fmt.Sprintf(`{"type":"PAUSE","requestId":24,"mediaSessionId":%d}`, session))
	p.silence(b) // a sender that closed this channel gets no broadcast
	p.join(b, tid)
	p.media(b, tid, `{"type":"GET_STATUS","requestId":25}`)
	p.media(a, tid, `{"type":"PLAY","requestId":12,"mediaSessionId":9999}`)
	p.media(a, tid, `{"type":"BOGUS","requestId":13}`)
	for _, step := range []struct{ verb, extra string }{
		{"PLAY", ""}, {"PAUSE", ""}, {"SEEK", `,"currentTime":-3,"resumeState":"PLAYBACK_PAUSE"`},
		{"SEEK", `,"currentTime":999,"resumeState":"PLAYBACK_PAUSE"`},
		{"SEEK", `,"currentTime":27,"resumeState":"PLAYBACK_START"`},
		{"PAUSE", ""}, {"STOP", ""},
	} {
		p.media(a, tid, fmt.Sprintf(`{"type":%q,"requestId":14,"mediaSessionId":%d%s}`, step.verb, session, step.extra))
		p.read(b)
	}
	p.media(a, tid, `{"type":"GET_STATUS","requestId":15}`)
	p.set(`{"playing":{"url":"http://127.0.0.1/other.mp4","state":"PAUSED"}}`)
	p.read(a)
	p.read(b)
	p.set(`{"foreign":"load"}`)
	p.read(a)
	p.read(b)
	p.set(`{"finish":true}`)
	p.read(a)
	p.read(b)
	p.set(`{"foreign":"app"}`)
	p.read(a)
	p.read(b)
	p.receiver(a, `{"type":"STOP","requestId":16}`)
	p.read(b)
	p.receiver(a, `{"type":"LAUNCH","requestId":17,"appId":"233637DE"}`)
	p.read(b)
	youtube := p.app(a)
	p.request(a, castv2.NSMDX, youtube, `{"type":"getMdxSessionStatus"}`)
	p.request(a, castv2.NSMDX, youtube, `{"type":"getMdxSessionStatus"}`)
	p.set(`{"no_mdx":true,"no_pong":true}`)
	p.send(a, castv2.NSMDX, youtube, `{"type":"getMdxSessionStatus"}`)
	p.send(a, castv2.NSHeartbeat, castv2.Platform, `{"type":"PING"}`)
	p.silence(a)
	p.set(`{"silent":true}`)
	p.send(a, castv2.NSReceiver, castv2.Platform, `{"type":"GET_STATUS","requestId":18}`)
	p.silence(a)
	p.set(`{"silent":false,"no_pong":false,"no_mdx":false}`)
	p.receiver(a, `{"type":"GET_STATUS","requestId":19}`)
	p.state()
	p.set(`{"drop":true}`)
	p.gone(a)
	p.gone(b)
	p.waitConnections(0)

	p.set(`{"clear":true,"drop_after":1}`)
	p.open(a)
	p.join(a, castv2.Platform)
	p.gone(a)
	p.waitConnections(0)
	p.open(a)
	p.receiver(a, `{"type":"GET_STATUS","requestId":20}`)
	p.gone(a)
	p.waitConnections(0)
	p.set(`{"drop_after":0}`)
	p.open(a)
	p.send(a, castv2.NSReceiver, castv2.Platform, `{"type":"SET_VOLUME","volume":42}`)
	p.gone(a)
	p.waitConnections(0)
	p.open(a)
	p.send(a, castv2.NSReceiver, castv2.Platform, `{"type":"SET_VOLUME","volume":{"level":"bad"}}`)
	p.gone(a)
	p.waitConnections(0)
	p.open(a)
	tid = p.app(a)
	p.send(a, castv2.NSMedia, tid, `{"type":"LOAD","media":42}`)
	p.gone(a)
	p.waitConnections(0)
	p.state()
	for _, malformed := range [][]byte{{0, 1, 0, 1}, binary.BigEndian.AppendUint32(nil, 0), {0, 0, 0, 1, 0x0b}, {0, 0, 0, 2, 0xff, 0xff}} {
		p.open(a)
		p.wire(a, malformed)
		p.gone(a)
		p.waitConnections(0)
	}
	p.set(`{"refuse":true}`)
	if c, err := p.dial(cast.CastPort); err == nil {
		c.Close()
		p.t.Fatal("refused listener accepted a connection")
	}
	p.record("refuse", true)
	p.set(`{"reset":true,"speed":0,"duration":0.05}`)
	p.open(a)
	p.receiver(a, `{"type":"LAUNCH","requestId":21,"appId":"CC1AD845"}`)
	tid = p.app(a)
	p.join(a, tid)
	p.media(a, tid, `{"type":"LOAD","requestId":22,"media":{"contentId":"http://127.0.0.1/short.mp4"}}`)
	// This transition depends on time. The intermediate control response isn't
	// compared; the clock's final FINISHED frame and subsequent state are.
	p.web("POST", "/_sim/set", `{"speed":100}`, cast.HTTPPort, false)
	p.read(a)
	p.state()
	p.set(`{"reset":true}`)
	p.gone(a)
	p.waitConnections(0)
	p.open(a)
	p.read(a) // the receiver's unsolicited PING after five seconds
	p.conns[a].Close()
	delete(p.conns, a)
	p.waitConnections(0)
	return p.events
}

func encode(t *testing.T, events []event) []byte {
	t.Helper()
	b, err := json.MarshalIndent(events, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return append(b, '\n')
}

func compare(t *testing.T, want, got []byte) {
	t.Helper()
	if bytes.Equal(want, got) {
		return
	}
	ws, gs := strings.Split(string(want), "\n"), strings.Split(string(got), "\n")
	for i := 0; i < max(len(ws), len(gs)); i++ {
		if i >= len(ws) || i >= len(gs) || ws[i] != gs[i] {
			t.Fatalf("transcript differs at line %d\nwant: %s\n got: %s", i+1, strings.Join(ws[max(0, i-8):min(len(ws), i+9)], "\n"), strings.Join(gs[max(0, i-8):min(len(gs), i+9)], "\n"))
		}
	}
}

func TestParity_Cast(t *testing.T) {
	host := contract.Loopback(t, cast.CastPort, cast.HTTPSPort, cast.HTTPPort)
	path := filepath.Join("testdata", "cast.json")
	if source := os.Getenv("BEAM_PYTHON_CAST_SIM"); source != "" {
		h := contract.New(t)
		openssl, err := exec.LookPath("openssl")
		contract.Need(t, err == nil, "the old Cast simulator needs openssl")
		h.Stub("openssl", "exec "+py.ShellQuote(openssl)+` "$@"`)
		p := h.Script("exec python3 -B " + py.ShellQuote(source) + " --host " + host)
		p.CloseInput()
		h.Within(60*time.Second, "the Python Cast simulator to start", func() bool { return strings.Contains(p.Out(), "Cast simulator on "+host) || p.Ended() })
		if p.Ended() {
			t.Fatalf("Python Cast simulator: %s", p.Wait().Err)
		}
		old := scenario(t, host)
		got := encode(t, old.run())
		old.close()
		p.Signal(syscall.SIGTERM)
		p.Wait()
		if *update {
			if err := os.WriteFile(path, got, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		compare(t, want, got)
	} else if *update {
		t.Fatal("-update needs BEAM_PYTHON_CAST_SIM")
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s, err := cast.Start(cast.Options{Host: host})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	current := scenario(t, host)
	compare(t, want, encode(t, current.run()))
}
