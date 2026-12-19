//go:build linux || darwin

package desktop

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"log"
	"math/big"
	mrand "math/rand/v2"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// What pairing is given in the tests: Sunshine's login, the PIN Moonlight shows, and the ID of
// the pairing that waits for it.
const (
	User      = "eve"
	Password  = "s3cr3t-Pa55word"
	PIN       = "7294"
	TVPairing = "0123456789abcdef0123456789abcdef"
)

// Cert is a certificate Sunshine might have: its key stays in the test's memory, and only the
// certificate is written, to the home (Sunshine.Folder).
type Cert struct {
	tls tls.Certificate
	PEM []byte
}

// Certs are this run's two: Sunshine's own and another program's. They're made once a run,
// never written outside a test's home.
var Certs = sync.OnceValue(func() [2]Cert {
	return [2]Cert{newCert("Sunshine Gamestream Host"), newCert("Sunshine Gamestream Host")}
})

func newCert(name string) Cert {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	serial, err := rand.Int(rand.Reader, big.NewInt(1<<62))
	if err != nil {
		panic(err)
	}
	now := time.Now()
	der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: name},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour),
	}, &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: name}}, &key.PublicKey, key)
	if err != nil {
		panic(err)
	}
	return Cert{tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key},
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
}

// Pairing is one that waits for a PIN, as Sunshine lists it.
type Pairing struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Address string `json:"address"`
}

// Answer is what Sunshine answers instead (Sunshine.Says).
type Answer struct {
	Code    int
	Body    any
	Headers [][2]string
}

// Request is one Sunshine was sent: its Authorization header, and its JSON body.
type Request struct {
	Method, Path, Auth string
	Body               map[string]any
}

// Sunshine is a stand-in for Sunshine's web API on 127.0.0.1, as much of it as pairing uses:
// basic auth, the way to /welcome without a login, /api/clients/list, /api/password and
// /api/pin (with the list of pairings that wait, or the older API without it). It listens
// while the pretend desktop's Sunshine runs, from the time Late says: beam screen on first
// checks that nobody else has its ports. It was tests/contract/sunshine_stub.py.
type Sunshine struct {
	// Port is its web pages': sunshine.conf's port is one less
	Port int

	mu       sync.Mutex
	conf     SunshineConf
	requests []Request
	cmdlines [][]byte
	server   *http.Server
}

// SunshineConf is what the stand-in does.
type SunshineConf struct {
	Login   *[2]string        // its username and password; nil: none yet
	Lists   bool              // it lists the pairings that wait (from 2026.9)
	Boost   bool              // an older one: every value a string ("true"), as Boost writes JSON
	Pending []Pairing         // the pairings that wait
	Says    map[string]Answer // a path: what it answers instead
	Garbage string            // what it answers in place of HTTP
	Slow    time.Duration     // before it answers a PIN
	Late    time.Duration     // from its start until its web API answers
	Paired  func(name string) // what pairing does besides
}

// NewSunshine is the stand-in for h's Sunshine, with Sunshine's certificate (Certs()[0]),
// a login, and the TV's pairing waiting; it ends with the test.
func NewSunshine(t testing.TB, h *Home, tvHost string) *Sunshine {
	t.Helper()
	s := &Sunshine{Port: sunshinePorts(t) + 1, conf: SunshineConf{
		Login: &[2]string{User, Password}, Lists: true, Says: map[string]Answer{},
		Pending: []Pairing{{TVPairing, "", "::ffff:" + tvHost}}, Paired: func(string) {},
	}}
	over, done := make(chan struct{}), make(chan struct{})
	go s.follow(h.Desk, over, done)
	t.Cleanup(func() { close(over); <-done })
	return s
}

// Change changes what it does.
func (s *Sunshine) Change(change func(c *SunshineConf)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change(&s.conf)
}

// Requests are those it was sent, in order.
func (s *Sunshine) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request(nil), s.requests...)
}

// Pins are the requests that gave it a PIN.
func (s *Sunshine) Pins() []Request {
	var pins []Request
	for _, r := range s.Requests() {
		if r.Method == "POST" && r.Path == "/api/pin" {
			pins = append(pins, r)
		}
	}
	return pins
}

// Cmdlines are the command lines of this user's processes as each request came (Linux).
func (s *Sunshine) Cmdlines() [][]byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][]byte(nil), s.cmdlines...)
}

// follow has it listen while the desktop's Sunshine runs, Late after it started.
func (s *Sunshine) follow(desk string, over, done chan struct{}) {
	defer close(done)
	var started time.Time
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-over:
			s.stop()
			return
		case <-tick.C:
		}
		st, err := Load(desk)
		switch {
		case err != nil || !st.Units[Unit]:
			started = time.Time{}
			s.stop()
		case started.IsZero():
			started = time.Now()
		case s.server == nil && time.Since(started) >= s.late():
			s.start()
		}
	}
}

func (s *Sunshine) late() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conf.Late
}

func (s *Sunshine) start() {
	l, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(s.Port)))
	if err != nil {
		return // tried again at the next look
	}
	s.server = &http.Server{Handler: http.HandlerFunc(s.answer), ErrorLog: quiet,
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{Certs()[0].tls}}}
	go s.server.ServeTLS(l, "", "") //nolint:errcheck // it ends with Close
}

func (s *Sunshine) stop() {
	if s.server != nil {
		s.server.Close()
		s.server = nil
	}
}

func (s *Sunshine) answer(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if data, _ := io.ReadAll(r.Body); len(data) > 0 {
		_ = json.Unmarshal(data, &body)
	}
	cmdlines := commandLines()
	s.mu.Lock()
	s.requests = append(s.requests, Request{r.Method, r.URL.Path, r.Header.Get("Authorization"), body})
	s.cmdlines = append(s.cmdlines, cmdlines...)
	c := s.conf
	s.mu.Unlock()
	reply := func(code int, body any, headers ...[2]string) {
		data, ok := body.([]byte)
		if !ok {
			if body == nil {
				body = map[string]any{}
			}
			data, _ = json.Marshal(body)
		}
		for _, h := range headers {
			w.Header().Add(h[0], h[1])
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.WriteHeader(code)
		w.Write(data)
	}
	yes := func(ok bool) any {
		if c.Boost {
			return strconv.FormatBool(ok)
		}
		return ok
	}
	switch path := r.URL.Path; {
	case c.Garbage != "":
		if conn, buf, err := http.NewResponseController(w).Hijack(); err == nil {
			buf.WriteString(c.Garbage)
			buf.Flush()
			conn.Close()
		}
	case c.Says[path].Code != 0:
		a := c.Says[path]
		reply(a.Code, a.Body, a.Headers...)
	case path == "/api/password" && r.Method == "POST":
		if c.Login != nil {
			reply(401, map[string]any{"status": false})
			return
		}
		user, _ := body["newUsername"].(string)
		password, _ := body["newPassword"].(string)
		s.Change(func(c *SunshineConf) { c.Login = &[2]string{user, password} })
		reply(200, map[string]any{"status": yes(true)})
	case c.Login == nil:
		reply(307, nil, [2]string{"Location", "/welcome"})
	case r.Header.Get("Authorization") != "Basic "+base64.StdEncoding.EncodeToString([]byte(c.Login[0]+":"+c.Login[1])):
		reply(401, map[string]any{"status": false, "error": "Unauthorized"})
	case path == "/api/clients/list":
		reply(200, map[string]any{"named_certs": []any{}, "status": true})
	case path == "/api/pin" && r.Method == "GET":
		if !c.Lists {
			reply(404, map[string]any{"error": "Not Found"})
			return
		}
		reply(200, map[string]any{"pairings": c.Pending})
	case path == "/api/pin":
		time.Sleep(c.Slow)
		ok := body["pin"] == PIN && (!c.Lists || body["pairing_id"] == TVPairing)
		if name, _ := body["name"].(string); ok {
			c.Paired(name)
		}
		reply(200, map[string]any{"status": yes(ok)})
	default:
		reply(404, nil)
	}
}

// commandLines are those of the processes this user can read, now (Linux).
func commandLines() [][]byte {
	procs, _ := os.ReadDir("/proc")
	var lines [][]byte
	for _, p := range procs {
		if _, err := strconv.Atoi(p.Name()); err == nil {
			if line, err := os.ReadFile(filepath.Join("/proc", p.Name(), "cmdline")); err == nil {
				lines = append(lines, line)
			}
		}
	}
	return lines
}

// sunshinePorts is a `port` for sunshine.conf whose four ports (HTTPS, HTTP, the web pages and
// RTSP) are free, and the test's alone until it ends: out of the range other tests are given,
// and each held by a lock every other stand-in looks for, in this run or another one on this
// computer (an abstract socket: nothing is written, and it goes with the process).
//
// The Python stand-in's were from the range the Python harness gives other tests
// (harness.free_port, 20000 to 32767), and no other test knew of them: one alongside took a
// port before beam screen on checked it ("port 29177, which Sunshine needs, is in use by
// another program", #384).
func sunshinePorts(t testing.TB) int {
	t.Helper()
	bases := sunshineBases()
	for range 200 {
		base := bases[mrand.IntN(len(bases))]
		locks, ok := lockPorts(base)
		if ok && free(base) {
			t.Cleanup(func() { unlock(locks) })
			return base
		}
		unlock(locks)
	}
	t.Fatal("no four free ports for Sunshine")
	return 0
}

// The ports Sunshine's stand-ins have: no other test listens there, and no system gives them
// to connections out (32768 and up on Linux, 49152 on macOS).
const sunshineLow, sunshineHigh = 10000, 20000

// lockPorts takes the lock of each of base's ports: ok, unless another stand-in has one.
// (macOS has no abstract sockets, and no wireless screen to test.)
func lockPorts(base int) (locks []net.Listener, ok bool) {
	if runtime.GOOS != "linux" {
		return nil, true
	}
	for _, off := range SunshineOffsets {
		l, err := net.Listen("unix", "@beam-contract-sunshine-"+strconv.Itoa(base+off))
		if err != nil {
			return locks, false
		}
		locks = append(locks, l)
	}
	return locks, true
}

func unlock(locks []net.Listener) {
	for _, l := range locks {
		l.Close()
	}
}

// SunshineOffsets are the ports beam screen checks, from sunshine.conf's port.
var SunshineOffsets = []int{-5, 0, 1, 21}

// Pairing tests check for the synthetic PIN anywhere in output, logs and
// command lines. Exclude its digits from every port of the stand-in so a
// harmless diagnostic cannot resemble a leak (e.g. port 17294, #547).
var sunshineBases = sync.OnceValue(func() []int {
	bases := make([]int, 0, sunshineHigh-sunshineLow-5-21)
candidate:
	for base := sunshineLow + 5; base < sunshineHigh-21; base++ {
		for _, off := range SunshineOffsets {
			if strings.Contains(strconv.Itoa(base+off), PIN) {
				continue candidate
			}
		}
		bases = append(bases, base)
	}
	return bases
})

// free is whether each of base's ports is free, now.
func free(base int) bool {
	for _, off := range SunshineOffsets {
		l, err := net.Listen("tcp4", ":"+strconv.Itoa(base+off))
		if err != nil {
			return false
		}
		l.Close()
	}
	return true
}

var quiet = log.New(io.Discard, "", 0)
