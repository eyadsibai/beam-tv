//go:build linux || darwin

// Package simtest plays the same traffic to a simulated TV and to the Python simulator it
// replaces, and writes down all each one says, so that the two can be compared.
//
// A scenario is a list of steps, a JSON object each. Its transcript is what came back, in
// order: every HTTP reply (status and its text, headers, body), every WebSocket reply to a
// handshake and every frame, every SSDP answer, and how each connection ended. Only what can't
// be the same twice is left out or given a name (see player.name): the address and the ids
// made from it, random ids and tokens, times, and the Date and Server headers. The order of an
// HTTP reply's headers isn't compared either.
//
// testdata/<scenario>.txt is the Python simulator's transcript (go test -args -update writes
// it, with BEAM_PYTHON_SIM set). Check compares the Go simulator with it, always, and the
// Python one too when BEAM_PYTHON_SIM says how to start it.
package simtest

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/netdial"
)

var update = flag.Bool("update", false, "write testdata's transcripts again, from the Python simulator")

// Step is one thing a client does. In Path, Body and Text, {host} is the TV's address,
// {media} a web server with a video, and {token:N} the Nth token the TV has issued, from 1.
type Step struct {
	// Op is one of:
	//
	//	http    a request
	//	open    a WebSocket, which is ID from now on
	//	send    a text message on it
	//	slow    the same, a byte at a time
	//	part    the start of one, and it hangs up
	//	frames  these bytes (Hex) on it
	//	close   it says goodbye
	//	drop    it hangs up
	//	gone    wait for the TV to end it
	//	raw     these bytes to a port, for the status that comes back; half a request: none
	//	udp     a datagram to 1900
	//	reset   POST /_sim/set with the TV's Reset
	//	until   wait till /_sim/state matches Text
	Op      string            `json:"op"`
	ID      int               `json:"id,omitempty"` // the WebSocket, of those open
	Port    int               `json:"port,omitempty"`
	Method  string            `json:"method,omitempty"`
	Path    string            `json:"path,omitempty"`
	Headers map[string]string `json:"headers,omitempty"` // for "open", instead of the right ones ("": left out)
	Body    string            `json:"body,omitempty"`
	Text    string            `json:"text,omitempty"`
	Hex     string            `json:"hex,omitempty"`
}

// Sim is a running Go simulator.
type Sim interface {
	Host() string
	Close() error
}

// TV is the simulator under test: how to start one, what its tokens look like, and its ports.
type TV struct {
	Start   func() (Sim, error)
	Python  []string                      // the Python simulator's options
	Script  string                        // and its name in tests/sim
	TLS     int                           // the port that speaks TLS
	Control int                           // the port of /_sim/
	Reset   string                        // what the Python suite sends /_sim/set before each test
	Names   func(host string) [][2]string // what to call ids made from its address
	Token   *regexp.Regexp                // a frame that issues a token (group 1)
}

// Load reads a scenario from a file: a step a line.
func Load(t *testing.T, path string) []Step {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var steps []Step
	for dec := json.NewDecoder(f); ; {
		var s Step
		if err := dec.Decode(&s); err == io.EOF {
			return steps
		} else if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		steps = append(steps, s)
	}
}

// Check plays the steps to the Go simulator, and fails unless it says what testdata/<name>.txt
// has the Python one saying. With BEAM_PYTHON_SIM set it holds the Python one to that as well.
func (tv TV) Check(t *testing.T, name string, steps []Step) {
	t.Helper()
	golden := filepath.Join("testdata", name+".txt")
	if python := strings.Fields(os.Getenv("BEAM_PYTHON_SIM")); len(python) > 0 {
		got := tv.python(t, python, steps)
		if *update {
			if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		compare(t, "the Python simulator", golden, got)
	} else if *update {
		t.Fatal("-update needs BEAM_PYTHON_SIM: the transcripts are the Python simulator's")
	}
	sim, err := tv.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer sim.Close()
	compare(t, "the Go simulator", golden, tv.play(t, sim.Host(), steps))
}

func compare(t *testing.T, who, golden, got string) {
	t.Helper()
	b, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	want, have := strings.Split(string(b), "\n"), strings.Split(got, "\n")
	for i := range max(len(want), len(have)) {
		w, h := "(the end)", "(the end)"
		if i < len(want) {
			w = want[i]
		}
		if i < len(have) {
			h = have[i]
		}
		if w != h {
			step := ""
			for j := min(i, len(have)-1); j >= 0 && step == ""; j-- {
				if strings.HasPrefix(have[j], "> ") || strings.HasPrefix(have[j], "== ") {
					step = have[j]
				}
			}
			t.Errorf("%s isn't as %s:%d has it, after %.300s\n got %s\nwant %s", who, golden, i+1, step, h, w)
			return
		}
	}
}

// python plays the steps to the Python simulator, on an address of its own: argv is how to run
// a Python script with what the simulator needs ("python3 -B", "uv run -q --script").
func (tv TV) python(t *testing.T, argv []string, steps []Step) string {
	t.Helper()
	sim, err := tv.Start() // for an address whose ports are free
	if err != nil {
		t.Fatal(err)
	}
	host := sim.Host()
	sim.Close()
	argv = append(append(argv, filepath.Join("..", "..", "..", "..", "tests", "sim", tv.Script), "--host", host), tv.Python...)
	cmd := exec.Command(argv[0], argv[1:]...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		cmd.Process.Signal(os.Interrupt)
		time.AfterFunc(10*time.Second, func() { cmd.Process.Kill() })
		cmd.Wait()
	}()
	r := bufio.NewReader(out)
	if line, err := r.ReadString('\n'); err != nil {
		t.Fatalf("%s didn't start: %q %s", tv.Script, line, stderr.String())
	}
	go io.Copy(io.Discard, r)
	return tv.play(t, host, steps)
}

// player is a scenario being played to one simulator.
type player struct {
	tv    TV
	t     *testing.T
	host  string
	media string
	http  *http.Transport
	out   strings.Builder
	conns map[int]*conn
	order []int
	names *strings.Replacer
	said  map[string]int // long replies, by the line each was first written on
	last  *py.Object     // the state, when it was last asked

	mu     sync.Mutex
	tokens []string // every token issued
}

func (tv TV) play(t *testing.T, host string, steps []Step) string {
	t.Helper()
	media, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/video.mp4" {
			w.Write(make([]byte, 200_000))
			return
		}
		// What the TV sent, as long as the state's count of the bytes then says it was
		from, _, _ := net.SplitHostPort(r.RemoteAddr)
		http.Error(w, fmt.Sprintln(r.Method, r.URL.RequestURI(), r.Header.Get("Range"), "from the TV:", from == host), 404)
	})}
	go srv.Serve(media)
	defer srv.Close()
	p := &player{tv: tv, t: t, host: host, media: media.Addr().String(), conns: map[int]*conn{}, said: map[string]int{},
		http: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, DisableCompression: true,
			DialContext: netdial.Dialer{}.DialContext}}
	defer p.http.CloseIdleConnections()
	names := []string{p.media, "MEDIA"}
	for _, n := range tv.Names(host) {
		names = append(names, n[0], n[1])
	}
	p.names = strings.NewReplacer(append(names, host, "HOST")...)
	for _, s := range steps {
		s.Path, s.Body, s.Text = p.fill(s.Path), p.fill(s.Body), p.fill(s.Text)
		p.step(s)
	}
	for _, id := range p.order {
		p.conns[id].close()
	}
	for _, id := range p.order {
		c := p.conns[id]
		c.conn.Close()
		p.say("== WebSocket %d, %s", id, c.path)
		for _, f := range c.heard {
			p.say("%s", f)
		}
	}
	return p.out.String()
}

var tokenName = regexp.MustCompile(`\{token:(\d+)\}`)

func (p *player) fill(s string) string {
	s = strings.NewReplacer("{host}", p.host, "{media}", p.media).Replace(s)
	return tokenName.ReplaceAllStringFunc(s, func(m string) string {
		p.mu.Lock()
		defer p.mu.Unlock()
		n, _ := strconv.Atoi(tokenName.FindStringSubmatch(m)[1])
		if n > len(p.tokens) {
			p.t.Fatalf("%s: the TV has issued %d", m, len(p.tokens))
		}
		return p.tokens[n-1]
	})
}

var (
	randomID = regexp.MustCompile(`"id": "[0-9a-f]{16}"`)
	times    = regexp.MustCompile(`"(key_times|action_times)": (\[(?:[^\[\]]|\[[^\[\]]*\])*\])`)
	number   = regexp.MustCompile(`[0-9]+\.[0-9]+(e-?[0-9]+)?`)
	at       = regexp.MustCompile(`"at": [0-9.e-]+`)
	position = regexp.MustCompile(`"position": [0-3],`) // a slow machine's clock runs on
)

// name gives what is never the same twice a name of its own.
func (p *player) name(s string) string {
	s = p.names.Replace(s)
	p.mu.Lock()
	defer p.mu.Unlock()
	for i, token := range p.tokens {
		s = strings.ReplaceAll(s, token, fmt.Sprintf("TOKEN%d", i+1))
	}
	s = randomID.ReplaceAllString(s, `"id": "ID"`)
	s = times.ReplaceAllStringFunc(s, func(m string) string { return number.ReplaceAllString(m, "T") })
	s = position.ReplaceAllString(s, `"position": 0,`)
	return at.ReplaceAllString(s, `"at": T`)
}

func (p *player) say(format string, args ...any) {
	p.out.WriteString(p.name(fmt.Sprintf(format, args...)) + "\n")
}

func (p *player) step(s Step) {
	p.t.Helper()
	switch s.Op {
	case "http":
		p.request(s)
	case "reset":
		p.request(Step{Method: "POST", Port: p.tv.Control, Path: "/_sim/set", Body: p.tv.Reset})
	case "open":
		p.open(s)
	case "send":
		c := p.conns[s.ID]
		c.write(0x81, []byte(s.Text))
		c.settle()
	case "frames":
		b, err := hex.DecodeString(s.Hex)
		if err != nil {
			p.t.Fatal(err)
		}
		c := p.conns[s.ID]
		c.conn.Write(b)
		c.settle()
	case "close":
		p.conns[s.ID].close()
	case "gone":
		select {
		case <-p.conns[s.ID].ended:
		case <-time.After(20 * time.Second):
			p.conns[s.ID].hear("still there")
		}
	case "drop":
		p.conns[s.ID].conn.Close()
		<-p.conns[s.ID].ended
	case "slow":
		c := p.conns[s.ID]
		for _, b := range frame(0x81, []byte(s.Text)) {
			c.conn.Write([]byte{b})
			time.Sleep(time.Millisecond)
		}
		c.settle()
	case "part": // the start of a text message, then gone
		c := p.conns[s.ID]
		c.conn.Write(frame(0x81, []byte(s.Text+"more"))[:len(s.Text)])
		c.conn.Close()
		<-c.ended
	case "raw":
		p.say("> %d %s", s.Port, strconv.Quote(s.Text))
		c := p.dial(s.Port)
		io.WriteString(c, s.Text)
		if !strings.Contains(s.Text, "\r\n\r\n") { // half a request: the client is gone
			c.Close()
			break
		}
		b, _ := io.ReadAll(c)
		c.Close()
		p.say("%.3s", strings.TrimLeft(strings.TrimPrefix(string(b), "HTTP/1."), "01 ")) // the status
	case "udp":
		p.search(s.Text)
	case "until":
		p.until(regexp.MustCompile(s.Text))
	default:
		p.t.Fatalf("no such step as %q", s.Op)
	}
}

func (p *player) dial(port int) net.Conn {
	p.t.Helper()
	c, err := netdial.Dialer{Timeout: 10 * time.Second}.DialContext(context.Background(), "tcp", net.JoinHostPort(p.host, strconv.Itoa(port)))
	if err != nil {
		p.t.Fatal(err)
	}
	c.SetDeadline(time.Now().Add(time.Minute))
	if port == p.tv.TLS {
		return tls.Client(c, &tls.Config{InsecureSkipVerify: true})
	}
	return c
}

func (p *player) request(s Step) {
	p.t.Helper()
	scheme := "http"
	if s.Port == p.tv.TLS {
		scheme = "https"
	}
	if s.Body != "" && s.Body == p.tv.Reset {
		p.say("> reset")
	} else {
		p.say("> %s %d %s %s", s.Method, s.Port, s.Path, s.Body)
	}
	// A TV can be told never to answer: then the client gives up, as here
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, s.Method, fmt.Sprintf("%s://%s:%d%s", scheme, p.host, s.Port, s.Path), strings.NewReader(s.Body))
	if err != nil {
		p.t.Fatal(err)
	}
	for k, v := range s.Headers {
		req.Header.Set(k, v)
	}
	resp, err := p.http.RoundTrip(req)
	if err != nil {
		p.say("no reply")
		return
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	p.say("%s", resp.Status)
	p.headers(resp.Header)
	switch {
	case err != nil:
		p.say("cut short")
	case s.Method != "HEAD" && resp.ContentLength != int64(len(body)):
		p.say("(Content-Length %d for %d bytes)", resp.ContentLength, len(body))
	}
	if strings.HasPrefix(s.Path, "/_sim/") && resp.StatusCode == 200 {
		p.state(string(body))
		return
	}
	// A long reply that came before is named by where it was
	text := p.name(string(body))
	if line, ok := p.said[text]; ok {
		p.say("(the reply at line %d)", line)
		return
	}
	if len(text) > 100 {
		p.said[text] = strings.Count(p.out.String(), "\n") + 1
	}
	p.say("%s", text)
}

// state says what changed in the TV's state since it was last asked, or all of it the first
// time, and whenever it isn't written as Python writes JSON.
func (p *player) state(body string) {
	body = p.name(body)
	v, _ := py.Load([]byte(body))
	now := py.AsObject(v)
	if now == nil || py.Dumps(now, true) != body || p.last == nil || !slices.Equal(p.last.Keys, now.Keys) {
		p.last = now
		p.say("%s", body)
		return
	}
	for _, k := range now.Keys {
		if v := py.Dumps(now.Get(k), true); v != py.Dumps(p.last.Get(k), true) {
			p.say("now %s: %s", k, v)
		}
	}
	p.last = now
}

// headers says a reply's, but for Date, Server and Content-Length.
func (p *player) headers(h http.Header) {
	var lines []string
	for k, vs := range h {
		for _, v := range vs {
			if k != "Date" && k != "Server" && k != "Content-Length" {
				lines = append(lines, k+": "+v)
			}
		}
	}
	slices.Sort(lines)
	for _, l := range lines {
		p.say("%s", l)
	}
}

func (p *player) search(text string) {
	p.t.Helper()
	p.say("> udp %s", strconv.Quote(text))
	to := &net.UDPAddr{IP: net.ParseIP(p.host), Port: 1900}
	var socks [2]net.PacketConn
	for i := range socks {
		c, err := net.ListenPacket("udp4", "127.0.0.1:0")
		if err != nil {
			p.t.Fatal(err)
		}
		defer c.Close()
		socks[i] = c
	}
	// The TV takes searches in turn. So once it has answered a second one, from a socket of
	// its own, it has said all it has to say to the first. (A TV in standby answers neither.)
	socks[0].WriteTo([]byte(text), to)
	socks[1].WriteTo([]byte("M-SEARCH * HTTP/1.1\r\nST: upnp:rootdevice\r\n\r\n"), to)
	buf := make([]byte, 4096)
	socks[1].SetReadDeadline(time.Now().Add(time.Second))
	if _, _, err := socks[1].ReadFrom(buf); err != nil {
		p.say("(no answer to any search)")
	}
	socks[0].SetReadDeadline(time.Now().Add(20 * time.Millisecond))
	for {
		n, from, err := socks[0].ReadFrom(buf)
		if err != nil {
			return
		}
		p.say("%s: %s", from, strconv.Quote(string(buf[:n])))
	}
}

func (p *player) until(want *regexp.Regexp) {
	p.t.Helper()
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		req, err := http.NewRequest("GET", fmt.Sprintf("http://%s:%d/_sim/state", p.host, p.tv.Control), nil)
		if err != nil {
			p.t.Fatal(err)
		}
		resp, err := p.http.RoundTrip(req)
		if err != nil {
			p.t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if want.Match(b) {
			return
		}
		if time.Now().After(end) {
			p.t.Fatalf("the state never matched %s: %s", want, b)
		}
	}
}

// conn is one WebSocket. A goroutine hears each frame as it comes, and answers a close, so
// that the TV never waits for a step that isn't this connection's.
type conn struct {
	p     *player
	path  string
	conn  net.Conn
	pings int
	pong  chan string   // the TV's answer to one of settle's pings
	ended chan struct{} // nothing more comes

	mu    sync.Mutex
	heard []string // every frame it got, in order, but for the pongs to its own pings
	bye   bool     // it has said goodbye
}

func (p *player) open(s Step) {
	p.t.Helper()
	c := &conn{p: p, path: s.Path, conn: p.dial(s.Port), pong: make(chan string, 8), ended: make(chan struct{})}
	br := bufio.NewReader(c.conn)
	p.conns[s.ID] = c
	p.order = append(p.order, s.ID)
	headers := map[string]string{"Host": p.host, "Upgrade": "websocket", "Connection": "Upgrade",
		"Sec-WebSocket-Key": base64.StdEncoding.EncodeToString(make([]byte, 16)), "Sec-WebSocket-Version": "13"}
	for k, v := range s.Headers {
		if headers[k] = v; v == "" {
			delete(headers, k)
		}
	}
	req := "GET " + s.Path + " HTTP/1.1\r\n"
	for k, v := range headers {
		req += k + ": " + v + "\r\n"
	}
	io.WriteString(c.conn, req+"\r\n")
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		c.hear("no reply to the handshake")
		close(c.ended)
		return
	}
	c.hear("%s", resp.Status)
	before := p.out.Len()
	p.headers(resp.Header)
	lines := p.out.String()
	p.out.Reset()
	p.out.WriteString(lines[:before])
	c.heard = append(c.heard, strings.Split(strings.TrimSuffix(lines[before:], "\n"), "\n")...)
	if resp.StatusCode != http.StatusSwitchingProtocols {
		b, _ := io.ReadAll(resp.Body)
		c.hear("%s", b)
		c.conn.Close()
		close(c.ended)
		return
	}
	go c.listen(br)
	c.settle()
}

func (c *conn) hear(format string, args ...any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.heard = append(c.heard, fmt.Sprintf(format, args...))
}

func (c *conn) write(first byte, payload []byte) { c.conn.Write(frame(first, payload)) }

// frame is a client's, so masked (with zeros).
func frame(first byte, payload []byte) []byte {
	hdr := []byte{first}
	switch n := len(payload); {
	case n < 126:
		hdr = append(hdr, 0x80|byte(n))
	case n <= 0xffff:
		hdr = binary.BigEndian.AppendUint16(append(hdr, 0x80|126), uint16(n))
	default:
		hdr = binary.BigEndian.AppendUint64(append(hdr, 0x80|127), uint64(n))
	}
	return append(append(hdr, 0, 0, 0, 0), payload...)
}

// settle hears all there is so far: it pings, and waits for the pong, or the end. The TV
// answers a ping in turn, after all that came before it.
func (c *conn) settle() {
	c.pings++
	mine := fmt.Sprintf("settle %d", c.pings)
	c.write(0x89, []byte(mine))
	for {
		select {
		case <-c.ended:
			return
		case got := <-c.pong:
			if got == mine {
				return
			}
		}
	}
}

// close says goodbye and hears the rest.
func (c *conn) close() {
	c.settle() // perhaps the TV has said it first
	c.goodbye([]byte{0x03, 0xe8}, "goodbye")
	<-c.ended
}

// goodbye sends a close, unless one has been; noted, when there's a note.
func (c *conn) goodbye(payload []byte, note string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.bye {
		if note != "" {
			c.heard = append(c.heard, note)
		}
		c.bye = true
		c.write(0x88, payload)
	}
}

// listen hears the frames.
func (c *conn) listen(br *bufio.Reader) {
	defer close(c.ended)
	for {
		op, payload, err := readFrame(br)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				c.hear("still open, and silent")
			} else {
				c.hear("the end")
			}
			return
		}
		switch text := string(payload); {
		case op == 0x8A && strings.HasPrefix(text, "settle "):
			c.pong <- text
		case op == 0x88:
			c.hear("close %x", payload)
			c.goodbye(payload, "")
		default:
			if m := c.p.tv.Token.FindStringSubmatch(text); m != nil {
				c.p.mu.Lock()
				c.p.tokens = append(c.p.tokens, m[1])
				c.p.mu.Unlock()
			}
			if op != 0x81 {
				text = fmt.Sprintf("(frame %x) %s", op, text)
			}
			c.hear("%s", text)
		}
	}
}

// readFrame is a server's frame: its first byte, and the payload.
func readFrame(br *bufio.Reader) (op byte, payload []byte, err error) {
	var h [8]byte
	if _, err = io.ReadFull(br, h[:2]); err != nil {
		return
	}
	op = h[0]
	n := uint64(h[1])
	switch n {
	case 126:
		_, err = io.ReadFull(br, h[:2])
		n = uint64(binary.BigEndian.Uint16(h[:]))
	case 127:
		_, err = io.ReadFull(br, h[:])
		n = binary.BigEndian.Uint64(h[:])
	}
	if err == nil {
		payload = make([]byte, n)
		_, err = io.ReadFull(br, payload)
	}
	return
}
