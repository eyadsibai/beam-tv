//go:build linux || darwin

// Package simtest plays the same traffic to a simulated TV and to the Python simulator it
// replaces, and writes down all each one says, so that the two can be compared.
//
// A scenario is a list of steps, a JSON object each. Its transcript is what came back, in
// order: every HTTP reply (status and its text, headers, body), every WebSocket reply to a
// handshake and every frame, every line a connection of lines answers with, every SSDP
// answer, how each connection ended, and a request that got nothing: hung up on, or only
// silence. What can't be the same twice is given a name (see player.name): the address and the
// ids made from it, and random ids and tokens, each by its number, so that two that are the
// same, or aren't, show.
//
// Not compared, so each simulator's own Go tests must look at what matters of it:
//   - times, but that they never go back; how long anything takes, up to the second an HTTP
//     request has, and the 20 s a step waits;
//   - where playback is, when that's 0 to 3 s: a slow machine's clock runs on;
//   - the form of random ids and tokens, past what TV.Random's regexps say;
//   - the Date and Server headers, and the order of an HTTP reply's;
//   - how a frame, or a reply, is cut into packets, and a hang-up from a reset;
//   - what came of a reply before the second it has ran out;
//   - a reply or a line past 64 KiB or 1500 bytes, but for its length and hash;
//   - the certificate, but for the name on it.
//
// testdata/<scenario>.txt is the Python simulator's transcript (go test -args -update writes
// it, with BEAM_PYTHON_SIM set). Check always compares the Go simulator with it. When TV.Script
// is empty, its retired Python simulator's transcript stays as a golden fixture: it cannot be
// regenerated. While TV.Script names a Python simulator, BEAM_PYTHON_SIM also checks that one.
package simtest

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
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
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/netdial"
)

var update = flag.Bool("update", false, "write testdata's transcripts again, from the Python simulator")

// Step is one thing a client does. In Path, Body and Text, {host} is the TV's address,
// {media} a web server with a video, and {token:N} the Nth token the TV has issued, from 1 (or
// another of TV.Random's).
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
	//	again   a GET of Path, twice on one connection; over TLS, whose certificate it is too
	//	udp     a datagram to 1900
	//	reset   POST /_sim/set with the TV's Reset
	//	until   wait till /_sim/state matches Text
	//	line    Text on a TCP connection of lines (HEOS's CLI, say), which is ID from now on; then
	//	        the lines it answers, up to the one TV.Answered says ends the answer
	//	lineend it hangs up on that connection
	Op      string            `json:"op"`
	ID      int               `json:"id,omitempty"` // the WebSocket or connection of lines, of those open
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

// TV is the simulator under test: how to start one, what it makes up, and its ports.
type TV struct {
	Start   func() (Sim, error)
	Python  []string                      // the Python simulator's options
	Script  string                        // its name in tests/sim (empty once retired)
	TLS     int                           // the port that speaks TLS
	Control int                           // the port of /_sim/
	Reset   string                        // what the Python suite sends /_sim/set before each test
	Names   func(host string) [][2]string // what to call ids made from its address
	// Random finds what it makes up as it goes, by what to call it: a token, say. Each is a
	// regexp whose group 1 is one, in a frame or a reply. The first is then {token:1} in a step,
	// and TOKEN1 in the transcript.
	Random map[string]*regexp.Regexp
	// Answered says whether a line a TV sent on a connection of lines ends its answer: lines
	// before it are events and the like (nil: every line ends one). With none that does, the
	// step waits a second.
	Answered func(line string) bool
}

// StopIfRunning kills cmd and waits for it, unless it has ended: a test's cleanup, for when it
// fails before it stops the simulator it started.
//
//	t.Cleanup(simtest.StopIfRunning(cmd))
func StopIfRunning(cmd *exec.Cmd) func() {
	return func() {
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
	}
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
// has the Python one saying. With BEAM_PYTHON_SIM set and a Script, it checks the Python
// simulator as well.
func (tv TV) Check(t *testing.T, name string, steps []Step) {
	t.Helper()
	golden := filepath.Join("testdata", name+".txt")
	if *update && tv.Script == "" {
		t.Fatal("-update cannot regenerate a retired simulator's transcript")
	}
	if python := strings.Fields(os.Getenv("BEAM_PYTHON_SIM")); tv.Script != "" && len(python) > 0 {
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
	host, cmd, err := tv.startPythonOnFreeHost(argv)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		cmd.Process.Signal(os.Interrupt)
		time.AfterFunc(10*time.Second, func() { cmd.Process.Kill() })
		cmd.Wait()
	}()
	return tv.play(t, host, steps)
}

// The Go simulator reserves all the ports it needs, but releases them before
// Python can bind. On Linux another fixture can get one in that gap. Try a
// fresh address on a demonstrated bind collision, leaving other failures visible.
const pythonStartAttempts = 20

func (tv TV) startPythonOnFreeHost(argv []string) (string, *exec.Cmd, error) {
	var host string
	var lastErr error
	for range pythonStartAttempts {
		sim, err := tv.Start()
		if err != nil {
			return "", nil, err
		}
		host = sim.Host()
		if err := sim.Close(); err != nil {
			return "", nil, err
		}
		cmd, err := tv.startPython(argv, host)
		if err == nil || runtime.GOOS != "linux" || !errors.Is(err, syscall.EADDRINUSE) {
			return host, cmd, err
		}
		lastErr = err
	}
	return host, nil, lastErr
}

// Preserve the original diagnostic while giving a confirmed bind error its errno.
type pythonBindError struct{ error }

func (pythonBindError) Unwrap() error { return syscall.EADDRINUSE }

func pythonAddressInUse(stderr string) bool {
	// Python's final traceback exception carries errno. Earlier mentions of
	// EADDRINUSE, including from an exception superseded by another, don't count.
	tail := strings.TrimSpace(stderr)
	at := strings.LastIndexByte(tail, '\n')
	return at >= 0 && strings.Contains(tail[:at], "Traceback (most recent call last):") &&
		strings.HasPrefix(tail[at+1:], fmt.Sprintf("OSError: [Errno %d] ", syscall.EADDRINUSE))
}

// startPython starts the Python simulator on host, and returns once it has written its first
// line; or, when it doesn't, an error with what it wrote to stderr.
func (tv TV) startPython(argv []string, host string) (*exec.Cmd, error) {
	argv = append(append(argv, filepath.Join("..", "..", "..", "..", "tests", "sim", tv.Script), "--host", host), tv.Python...)
	cmd := exec.Command(argv[0], argv[1:]...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		return nil, err
	}
	r := bufio.NewReader(out)
	if line, err := r.ReadString('\n'); err != nil {
		cmd.Process.Kill()
		cmd.Wait() // and so all its stderr is in, and no longer being written
		failure := fmt.Errorf("%s didn't start: %q %s", tv.Script, line, stderr.String())
		if pythonAddressInUse(stderr.String()) {
			return nil, pythonBindError{failure}
		}
		return nil, failure
	}
	go io.Copy(io.Discard, r)
	return cmd, nil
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
	lines map[int]*lineConn
	names *strings.Replacer
	said  map[string]int // long replies, by the line each was first written on
	last  *py.Object     // the state, when it was last asked

	mu     sync.Mutex
	random map[string][]string // all of each of TV.Random there has been
	named  [][2]string         // each, and its name; the longest first, as one may be in another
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
	p := &player{tv: tv, t: t, host: host, media: media.Addr().String(), conns: map[int]*conn{}, lines: map[int]*lineConn{},
		said:   map[string]int{},
		random: map[string][]string{},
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
	for _, c := range p.lines {
		c.conn.Close()
	}
	for _, id := range p.order {
		p.conns[id].close()
	}
	for _, id := range p.order {
		c := p.conns[id]
		c.conn.Close()
		p.say("== WebSocket %d, %s", id, c.path)
		for _, f := range c.heard {
			// So is a very long message
			f = p.name(f)
			if line, ok := p.said[f]; ok {
				f = fmt.Sprintf("(the message at line %d)", line)
			} else if len(f) > 1500 {
				p.said[f] = strings.Count(p.out.String(), "\n") + 1
			}
			p.say("%s", f)
		}
	}
	return p.out.String()
}

var randomName = regexp.MustCompile(`\{([a-z]+):(\d+)\}`)

func (p *player) fill(s string) string {
	s = strings.NewReplacer("{host}", p.host, "{media}", p.media).Replace(s)
	return randomName.ReplaceAllStringFunc(s, func(m string) string {
		p.mu.Lock()
		defer p.mu.Unlock()
		name := randomName.FindStringSubmatch(m)
		n, _ := strconv.Atoi(name[2])
		if n > len(p.random[name[1]]) {
			p.t.Fatalf("%s: there have been %d", m, len(p.random[name[1]]))
		}
		return p.random[name[1]][n-1]
	})
}

// learn finds what's random in something the TV said.
func (p *player) learn(said string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for name, re := range p.tv.Random {
		for _, m := range re.FindAllStringSubmatch(said, -1) {
			if !slices.Contains(p.random[name], m[1]) {
				p.random[name] = append(p.random[name], m[1])
				p.named = append(p.named, [2]string{m[1], strings.ToUpper(name) + strconv.Itoa(len(p.random[name]))})
				slices.SortStableFunc(p.named, func(a, b [2]string) int { return len(b[0]) - len(a[0]) })
			}
		}
	}
}

var (
	times    = regexp.MustCompile(`"(key_times|action_times)": (\[(?:[^\[\]]|\[[^\[\]]*\])*\])`)
	number   = regexp.MustCompile(`\b[0-9]+(\.[0-9]+)?(e-?[0-9]+)?\b`)
	at       = regexp.MustCompile(`"at": [0-9.e-]+`)
	position = regexp.MustCompile(`"position": [0-3],`) // a slow machine's clock runs on
)

// name gives what is never the same twice a name of its own.
func (p *player) name(s string) string {
	s = p.names.Replace(s)
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, r := range p.named {
		s = strings.ReplaceAll(s, r[0], r[1])
	}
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
	case "again":
		p.again(s)
	case "udp":
		p.search(s.Text)
	case "until":
		p.until(regexp.MustCompile(s.Text))
	case "line":
		p.line(s)
	case "lineend":
		if c := p.lines[s.ID]; c != nil {
			c.conn.Close()
			delete(p.lines, s.ID)
		}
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

// noReply says what there was instead.
func noReply(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "silence"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "nothing there"
	case strings.Contains(err.Error(), "malformed HTTP"):
		return "not HTTP"
	}
	return "hung up on"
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
	if !slices.Contains([]string{"GET", "HEAD", "OPTIONS", "TRACE"}, s.Method) {
		// On a new connection: the transport sends a GET again when a kept one has gone, but not
		// a POST, and a simulator may hang up after a reply that didn't say it would
		p.http.CloseIdleConnections()
	}
	resp, err := p.http.RoundTrip(req)
	if err != nil {
		p.say("%s", noReply(err))
		return
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	p.learn(string(body))
	p.say("%s", resp.Status)
	p.headers(resp.Header)
	switch {
	case errors.Is(err, context.DeadlineExceeded) || isTimeout(err): // what came in the second depends on the machine
		p.say("cut short by the deadline")
		return
	case err != nil && resp.ContentLength >= 0:
		p.say("cut short, at %d of the %d bytes it said", len(body), resp.ContentLength)
	case err != nil:
		p.say("cut short")
	case resp.Close:
		p.say("(and it hangs up)")
	case s.Method != "HEAD" && resp.ContentLength != int64(len(body)):
		p.say("(Content-Length %d for %d bytes)", resp.ContentLength, len(body))
	}
	if strings.HasPrefix(s.Path, "/_sim/") && resp.StatusCode == 200 {
		p.state(string(body))
		return
	}
	// A long reply that came before is only named, by where it was
	text := p.name(string(body))
	if !utf8.ValidString(text) || len(text) > 64<<10 {
		text = fmt.Sprintf("(%d bytes, SHA-256 %x)", len(body), sha256.Sum256(body))
	}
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
	if v, err := py.Load([]byte(body)); err == nil && py.AsObject(v) != nil {
		p.clocks(py.AsObject(v))
	}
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
	// its own, it has said all it has to say to the first: every answer is already queued
	// there, and is read without a deadline, which a slow reader (a loaded CI runner, -race)
	// would pass between two answers (#348). A TV in standby answers neither; one that's slow
	// gets a few seconds.
	socks[0].WriteTo([]byte(text), to)
	socks[1].WriteTo([]byte("M-SEARCH * HTTP/1.1\r\nST: upnp:rootdevice\r\n\r\n"), to)
	buf := make([]byte, 4096)
	socks[1].SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, _, err := socks[1].ReadFrom(buf); err != nil {
		p.say("(no answer to any search)")
	}
	for {
		n, from, err := queued(socks[0], buf)
		if err != nil {
			p.t.Fatal(err)
		}
		if from == nil {
			return
		}
		p.say("%s: %s", from, strconv.Quote(string(buf[:n])))
		if readPause != nil {
			readPause()
		}
	}
}

// readPause, if set, is a test's: a reader slowed between one answer and the next.
var readPause func()

// queued is the next datagram already waiting on c, without waiting for one: from is nil when
// there's none.
func queued(c net.PacketConn, buf []byte) (n int, from net.Addr, err error) {
	raw, err := c.(*net.UDPConn).SyscallConn()
	if err != nil {
		return 0, nil, err
	}
	var sa syscall.Sockaddr
	var rerr error
	if err := raw.Read(func(fd uintptr) bool {
		n, sa, rerr = syscall.Recvfrom(int(fd), buf, syscall.MSG_DONTWAIT)
		return true // done either way: nothing waiting isn't a reason to wait
	}); err != nil {
		return 0, nil, err
	}
	switch a := sa.(type) {
	case nil:
		if rerr == syscall.EAGAIN || rerr == syscall.EWOULDBLOCK {
			return 0, nil, nil
		}
		return 0, nil, rerr
	case *syscall.SockaddrInet4:
		return n, &net.UDPAddr{IP: net.IP(a.Addr[:]), Port: a.Port}, rerr
	default:
		return 0, nil, fmt.Errorf("an answer from %T", sa)
	}
}

// again is what a client that keeps its connection does.
func (p *player) again(s Step) {
	p.t.Helper()
	p.say("> again %d %s", s.Port, s.Path)
	c := p.dial(s.Port)
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if t, ok := c.(*tls.Conn); ok {
		if err := t.Handshake(); err != nil {
			p.t.Fatal(err)
		}
		cert := t.ConnectionState().PeerCertificates[0]
		p.say("certificate of %s, by %s", cert.Subject.CommonName, cert.Issuer.CommonName)
	}
	br := bufio.NewReader(c)
	for range 2 {
		fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: %s\r\n\r\n", s.Path, p.host)
		resp, err := http.ReadResponse(br, nil)
		if err != nil {
			p.say("%s", noReply(err))
			return
		}
		b, err := io.ReadAll(resp.Body)
		p.learn(string(b))
		p.say("%s, all of it %t", resp.Status, err == nil && len(b) > 0)
	}
}

// clocks fails when a time in the state is before the one before it.
func (p *player) clocks(state *py.Object) {
	p.t.Helper()
	var times func(v any, at string)
	last := map[string]float64{}
	times = func(v any, at string) {
		switch v := v.(type) {
		case py.Number:
			if v.Float() < last[at] {
				p.t.Errorf("%s: %v comes after %v", at, v, last[at])
			}
			last[at] = v.Float()
		case []any:
			for _, x := range v {
				times(x, at)
			}
		}
	}
	dlna := py.AsObject(state.Get("dlna"))
	times(state.Get("key_times"), "key_times")
	times(dlna.Get("action_times"), "action_times")
	fetches, _ := dlna.Get("fetches").([]any)
	for _, f := range fetches {
		times(py.AsObject(f).Get("at"), "fetches")
	}
}

func (p *player) until(want *regexp.Regexp) {
	p.t.Helper()
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second) // no wait without an end
		req, err := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("http://%s:%d/_sim/state", p.host, p.tv.Control), nil)
		if err != nil {
			p.t.Fatal(err)
		}
		resp, err := p.http.RoundTrip(req)
		if err != nil {
			p.t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		cancel()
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
			c.p.learn(text)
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

// lineConn is a TCP connection of lines: a request a line, and an answer of one or more.
type lineConn struct {
	conn net.Conn
	br   *bufio.Reader
	gone bool // it hung up
}

// line sends a request on a connection of lines (opening it, the first time), and says the
// lines that answer it, each quoted; one that's very long, by its length.
func (p *player) line(s Step) {
	p.t.Helper()
	p.say("> %d #%d %s", s.Port, s.ID, strconv.Quote(s.Text))
	c := p.lines[s.ID]
	if c == nil {
		conn := p.dial(s.Port)
		c = &lineConn{conn: conn, br: bufio.NewReader(conn)}
		p.lines[s.ID] = c
	}
	if c.gone {
		p.say("(it had hung up)")
		return
	}
	io.WriteString(c.conn, s.Text)
	for heard := false; ; heard = true {
		c.conn.SetReadDeadline(time.Now().Add(time.Second))
		line, err := c.br.ReadString('\n')
		if line != "" {
			p.learn(line)
			if text := p.name(line); !utf8.ValidString(text) { // not text: its bytes
				p.say("(%d bytes, SHA-256 %x)", len(line), sha256.Sum256([]byte(line)))
			} else if len(text) > 1500 { // named, as what changes from run to run is
				p.say("(%d bytes, SHA-256 %x)", len(text), sha256.Sum256([]byte(text)))
			} else {
				p.say("%s", strconv.Quote(text))
			}
		}
		var ne net.Error
		switch {
		case errors.As(err, &ne) && ne.Timeout():
			if !heard && line == "" {
				p.say("silence")
			} else {
				p.say("(and then silence)")
			}
			return
		case err != nil:
			p.say("hung up on")
			c.gone = true
			return
		case p.tv.Answered == nil || p.tv.Answered(line):
			return
		}
	}
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}
