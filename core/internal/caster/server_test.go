package caster

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// candidatePort is used only by the relay fixture's bounded bind retry.
func candidatePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func listens(address string) bool {
	c, err := net.DialTimeout("tcp", address, time.Second)
	if err == nil {
		c.Close()
	}
	return err == nil
}

type doorListener struct {
	accept func() (net.Conn, error)
	close  func()
}

func (l doorListener) Accept() (net.Conn, error) { return l.accept() }
func (l doorListener) Close() error              { l.close(); return nil }
func (l doorListener) Addr() net.Addr            { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }

// Close waits for Accept to return. An admission check in Accept must be able to
// take the caster lock while the HTTP server is closing.
func TestClosingADoorLetsAdmissionFinish(t *testing.T) {
	for _, name := range []string{"tv", "relay"} {
		t.Run(name, func(t *testing.T) {
			const facing, tv = "127.0.0.1", "127.0.0.2"
			s := &Server{}
			accepting := make(chan struct{})
			closingHTTP := make(chan struct{})
			rawClosed := make(chan struct{})
			unlocked := make(chan bool, 1)
			closeRaw := sync.OnceFunc(func() { close(rawClosed) })
			closeHTTP := sync.OnceFunc(func() { close(closingHTTP) })
			t.Cleanup(closeHTTP)
			ended, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			d := &door{listener: doorListener{close: closeRaw}, server: &http.Server{Handler: s}, close: cancel}
			s.doors = map[string]*door{facing: d}
			var done func()
			var err error
			if name == "tv" {
				_, done, err = s.Open(facing, []string{tv})
				if !s.admits(tv) {
					t.Fatal("the TV was not admitted")
				}
			} else {
				_, err = s.Relay(nil, nil)
				done = s.ForgetRelays
			}
			if err != nil {
				t.Fatal(err)
			}
			l := doorListener{close: closeHTTP, accept: func() (net.Conn, error) {
				close(accepting)
				<-closingHTTP
				// Probe without getting the test stuck on the old lock cycle.
				available := s.mu.TryLock()
				if available {
					s.mu.Unlock()
					s.admits(tv)
				}
				unlocked <- available
				return nil, net.ErrClosed
			}}
			go d.server.Serve(guarded{l, s})
			select {
			case <-accepting:
			case <-time.After(5 * time.Second):
				t.Fatal("the HTTP server did not enter Accept")
			}
			done()
			select {
			case available := <-unlocked:
				if !available {
					t.Error("the caster lock was held while the HTTP server waited for Accept")
				}
			default:
				t.Error("shutdown did not wait for the HTTP server")
			}
			select {
			case <-rawClosed:
			default:
				t.Error("the listener was left open")
			}
			if ended.Err() == nil || len(s.doors) != 0 || s.admits(tv) {
				t.Error("the door or admission was left active")
			}
		})
	}
}

func TestStreamReadsAfterAStallNeedANewFlowWindow(t *testing.T) {
	const tv = "127.0.0.1"
	now := time.Unix(1, 0)
	video := Sent{server: &Server{now: func() time.Time { return now }}}
	video.took(tv, 128)

	now = now.Add(flowFor + flowGap)
	video.took(tv, 128)
	if video.Fetched(tv).flowing(now) {
		t.Error("one read after a stall counted as continuous playback")
	}

	wantBytes := int64(256)
	for elapsed := time.Second; elapsed <= flowFor; elapsed += time.Second {
		now = now.Add(time.Second)
		video.took(tv, 128)
		wantBytes += 128
	}
	fetched := video.Fetched(tv)
	if !fetched.flowing(now) {
		t.Error("sustained reads after the stall did not count as playback")
	}
	if elapsed := now.Sub(fetched.First); elapsed != flowFor {
		t.Errorf("playback clock includes the stall: got %v, want %v", elapsed, flowFor)
	}
	if fetched.Bytes != wantBytes {
		t.Errorf("fetched %d bytes, want %d including the read before the stall", fetched.Bytes, wantBytes)
	}
}

func TestEphemeralPortAdvertisedByEveryDoor(t *testing.T) {
	for _, collide := range []bool{false, true} {
		t.Run(fmt.Sprint("collision=", collide), func(t *testing.T) {
			claim := func(addr string) (net.Listener, error) {
				if collide {
					collide = false
					// Deliberately take the freshly closed port before the
					// assertion's listener can claim it.
					hold, err := net.Listen("tcp", addr)
					if err != nil {
						return nil, err
					}
					t.Cleanup(func() { hold.Close() })
				}
				return net.Listen("tcp", addr)
			}
			var err error
			for range 8 {
				err = checkEphemeralPortAdvertisedByEveryDoor(t, claim)
				if err == nil {
					return
				}
				if !errors.Is(err, syscall.EADDRINUSE) {
					t.Fatal(err)
				}
			}
			t.Fatalf("could not claim a newly closed ephemeral port: %v", err)
		})
	}
}

func checkEphemeralPortAdvertisedByEveryDoor(t *testing.T, claim func(string) (net.Listener, error)) error {
	t.Helper()
	s := &Server{}
	base, done, err := s.Open("127.0.0.1", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	addr := s.doors["127.0.0.1"].listener.Addr().String()
	if base != "http://"+addr || !listens(addr) {
		t.Fatalf("advertised %s, listening on %s", base, addr)
	}
	links, err := s.Relay([]Media{{URL: "https://example.test/video"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.ForgetRelays()
	if len(links) != 1 || !strings.HasPrefix(links[0], base+"/") {
		t.Fatalf("relay advertised %q, want %s", links, base)
	}
	// Once every door has closed, a subsequent cast must bind a new port
	// even when another process has claimed the old one.
	s.ForgetRelays()
	done()
	other, err := claim(addr)
	if err != nil {
		return err
	}
	defer other.Close()
	fresh, closeFresh, err := s.Open("127.0.0.1", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer closeFresh()
	if fresh == base || fresh != "http://"+s.doors["127.0.0.1"].listener.Addr().String() {
		t.Fatalf("new door advertised %s after %s", fresh, base)
	}
	return nil
}

// withSecondDoor opens a server with first and a door of it at address too, until done. The port may be
// taken there: then it's another server, on another port, while the one before still has its own.
func withSecondDoor(t *testing.T, address string, first func() *Server) (s *Server, done func()) {
	t.Helper()
	var err error
	for range 50 {
		s = first()
		if _, done, err = s.Open(address, nil); err == nil {
			t.Cleanup(done)
			return s, done
		}
		if !errors.Is(err, syscall.EADDRINUSE) {
			break
		}
	}
	t.Fatal("a second address: ", err)
	return nil, nil
}

// The server listens at the address it's given, and no other, until the last TV there is done.
func TestItListensOnlyTowardsTheTVs(t *testing.T) {
	var s *Server
	var port string
	var one func()
	open := func() *Server {
		s := &Server{}
		base, done, err := s.Open("127.0.0.1", []string{"192.0.2.7", "2001:DB8::7%eth0"})
		if port = strconv.Itoa(s.port()); err != nil || base != "http://127.0.0.1:"+port {
			t.Fatal(base, err)
		}
		t.Cleanup(done)
		one = done
		return s
	}
	if runtime.GOOS == "linux" { // the only system with more than one loopback address
		var second func()
		s, second = withSecondDoor(t, "127.0.0.2", open) // fails if the first door is at every address
		if !listens("127.0.0.2:" + port) {
			t.Error("it doesn't listen at a second address")
		}
		second()
		if listens("127.0.0.2:" + port) {
			t.Error("the second door is still open")
		}
	} else {
		s = open()
	}
	_, two, err := s.Open("127.0.0.1", []string{"192.0.2.7"})
	if err != nil {
		t.Fatal(err)
	}
	from := func(ip string) int {
		r, w := httptest.NewRequest("GET", "/x", nil), httptest.NewRecorder()
		r.RemoteAddr = net.JoinHostPort(ip, "5")
		s.ServeHTTP(w, r)
		return w.Code
	}
	for ip, want := range map[string]int{"192.0.2.7": 404, "::ffff:192.0.2.7": 404, "2001:db8::7": 404, "2001:db8::7%eth1": 404, "127.0.0.1": 404, "::1": 404,
		"192.0.2.8": 403, "127.0.0.2": 403} {
		if got := from(ip); got != want {
			t.Errorf("from %s: %d, want %d", ip, got, want)
		}
	}
	one()
	one() // counts once
	if !listens("127.0.0.1:"+port) || from("192.0.2.7") != 404 || from("2001:db8::7") != 403 {
		t.Error("the first TV's end is the second's too")
	}
	two()
	if listens("127.0.0.1:"+port) || from("192.0.2.7") != 403 {
		t.Error("it still listens after the last TV")
	}
}

// One address, and never all of them: "" and 0.0.0.0 are what a failed look for it gives.
func TestItNeverListensOnEveryAddress(t *testing.T) {
	for _, a := range []string{"", "0.0.0.0", "::", "::ffff:0.0.0.0", "0", "localhost", "224.0.0.1", "ff02::1", "255.255.255.255", "127.0.0.1:80", "::%lo", "::%1", "::ffff:0.0.0.0%1", "ff02::1%lo"} {
		s := &Server{}
		if _, done, err := s.Open(a, nil); err == nil {
			done()
			t.Errorf("%q: it listens", a)
		} else if err.Error() != "can't tell which of this computer's addresses the TV can reach" || len(s.doors) != 0 {
			t.Errorf("%q: %v", a, err)
		}
	}
}

func TestAnAddressItCantListenOn(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	s := &Server{Port: l.Addr().(*net.TCPAddr).Port}
	_, _, err = s.Open("127.0.0.1", []string{"192.0.2.7"})
	var cant *CannotListen
	if !errors.As(err, &cant) || !errors.Is(err, syscall.EADDRINUSE) {
		t.Fatal(err)
	}
	// this test has it
	want := fmt.Sprintf("can't listen on 127.0.0.1 port %d (Address already in use): %s (process %d) has the port. "+
		"Stop it, or set DLNA_PORT to a free port and run: cast quit; rimokon firewall", s.Port, filepath.Base(os.Args[0]), os.Getpid())
	if runtime.GOOS == "linux" {
		want = strings.Replace(want, "(Address", "([Errno 98] Address", 1)
	} else {
		want = strings.Replace(want, "(Address", "([Errno 48] Address", 1)
	}
	if err.Error() != want {
		t.Errorf("%v\nnot %s", err, want)
	}
	cant.holder = holder{}
	if err := cant.Error(); !strings.Contains(err, "in use); is something else casting? Stop it, or set DLNA_PORT") {
		t.Error(err)
	}
	if len(s.doors) != 0 || len(s.tvs) != 0 {
		t.Error("the TV was let in, or another door opened")
	}
	if _, err := s.Relay([]Media{{URL: "http://x/"}}, nil); !errors.As(err, &cant) || len(s.relays) != 0 {
		t.Error("the relay: ", err)
	}
}

// Another program that listens on every address with the port, as Python's servers do. macOS
// lets Go's listener (SO_REUSEADDR) have one of them all the same, and the TV's connections there
// with it: on a Mac, test_its_port_is_taken saw the video play.
func TestAPortHeldOnEveryAddress(t *testing.T) {
	look(t, true)
	for _, n := range []struct{ network, all, one string }{{"tcp4", "0.0.0.0", "127.0.0.1"}, {"tcp6", "::", "::1"}} {
		l, err := net.Listen(n.network, net.JoinHostPort(n.all, "0"))
		if err != nil {
			t.Log(n.network, err) // no IPv6 here
			continue
		}
		port := l.Addr().(*net.TCPAddr).Port
		if err := heldOnEveryAddress(n.one, port); !errors.Is(err, syscall.EADDRINUSE) {
			t.Errorf("%s: %v", n.all, err)
		}
		s := &Server{Port: port}
		_, _, err = s.Open(n.one, []string{"192.0.2.7"})
		var cant *CannotListen
		if !errors.As(err, &cant) || !errors.Is(err, syscall.EADDRINUSE) || cant.Address != n.one || len(s.doors) != 0 {
			t.Errorf("%s: %v", n.one, err)
		}
		// A connection this end closed first: it stays a while, in the way of a socket without
		// SO_REUSEADDR
		c, err := net.Dial(n.network, net.JoinHostPort(n.one, strconv.Itoa(port)))
		if err != nil {
			t.Fatal(err)
		}
		ours, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		ours.Close()
		io.Copy(io.Discard, c)
		c.Close()
		l.Close()
		if err := heldOnEveryAddress(n.one, port); err != nil {
			t.Errorf("%s once it's free: %v", n.one, err)
		}
	}
	// Nothing to tell from
	if err := heldOnEveryAddress("not an address", 1); err != nil {
		t.Error(err)
	}
}

// look has a door look at every address first, or not, for the test.
func look(t *testing.T, does bool) {
	was := everyAddressToo
	everyAddressToo = does
	t.Cleanup(func() { everyAddressToo = was })
}

// What another's look holds for a moment, bound and not listening: it isn't in the way.
func TestAnotherLookAtEveryAddress(t *testing.T) {
	// Ask the kernel for a port on the wildcard socket itself. A port that
	// was free on 127.0.0.1 can already be in use on another interface, or
	// another test can take it between closing a listener and this bind.
	syscall.ForkLock.RLock()
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
	if err == nil {
		syscall.CloseOnExec(fd)
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	release := sync.OnceFunc(func() { syscall.Close(fd) })
	defer release()
	if err := syscall.Bind(fd, &syscall.SockaddrInet4{Port: 0}); err != nil { // no SO_REUSEADDR: in the way on Linux too
		t.Fatal(err)
	}
	at, err := syscall.Getsockname(fd)
	if err != nil {
		t.Fatal(err)
	}
	port := at.(*syscall.SockaddrInet4).Port
	// The first real probe must find the socket in the way. With it still
	// held, the second bind must also fail, after exactly one retry wait.
	waits := 0
	if err := heldOnEveryAddressWithWait("127.0.0.1", port, func() { waits++ }); !errors.Is(err, syscall.EADDRINUSE) || waits != 1 {
		t.Fatalf("the other look wasn't in the way: %v, waits: %d", err, waits)
	}
	// Release only at the actual retry boundary, with no scheduler race.
	waits = 0
	err = heldOnEveryAddressWithWait("127.0.0.1", port, func() {
		waits++
		release()
	})
	if err != nil || waits != 1 {
		t.Fatalf("the second look did not find the free port: %v, waits: %d", err, waits)
	}
	// Ask the kernel for a free port atomically; that path must not retry.
	waits = 0
	if err := heldOnEveryAddressWithWait("127.0.0.1", 0, func() { waits++ }); err != nil || waits != 0 {
		t.Fatalf("a free port needed another look: %v, waits: %d", err, waits)
	}
}

// A TV on this computer and one on the network: two doors with one port, on 127.0.0.1 and the
// computer's own address. A look at every address that found its own doors would refuse every
// cast but the first.
func TestTwoDoorsOnOnePort(t *testing.T) {
	var lan string
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if ip, ok := a.(*net.IPNet); ok && ip.IP.To4() != nil && !ip.IP.IsLoopback() && !ip.IP.IsLinkLocalUnicast() {
				lan = ip.IP.String()
				break
			}
		}
	}
	if lan == "" && runtime.GOOS == "linux" {
		lan = "127.0.0.2" // another address all the same: all of 127/8 is the loopback's there
	} else if lan == "" {
		t.Skip("no address but the loopback one")
	}
	s, _ := withSecondDoor(t, lan, func() *Server {
		s := &Server{}
		_, done, err := s.Open("127.0.0.1", []string{"192.0.2.7"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(done)
		return s
	})
	for _, a := range []string{"127.0.0.1", lan} {
		if !listens(net.JoinHostPort(a, strconv.Itoa(s.port()))) {
			t.Error(a, ": it doesn't listen")
		}
	}
}

// serving is a server with something to send, and a GET from it.
func serving(t *testing.T, v *Sent) (s *Server, get func(method, path string, headers ...string) (*http.Response, string), lines func() string) {
	t.Helper()
	var mu sync.Mutex
	var logged []string
	s = &Server{Log: func(level, line string) {
		mu.Lock()
		defer mu.Unlock()
		logged = append(logged, strings.TrimSpace(level+" "+line))
	}}
	base, done, err := s.Open("127.0.0.1", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(done)
	s.Send(v)
	client := &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{DisableKeepAlives: true, DisableCompression: true}}
	return s, func(method, path string, headers ...string) (*http.Response, string) {
			t.Helper()
			r, _ := http.NewRequest(method, base+path, nil)
			for i := 0; i < len(headers); i += 2 {
				r.Header.Set(headers[i], headers[i+1])
			}
			resp, err := client.Do(r)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			return resp, string(body)
		}, func() string {
			mu.Lock()
			defer mu.Unlock()
			return strings.Join(logged, "\n")
		}
}

func TestAFileAndItsSubtitles(t *testing.T) {
	dir := t.TempDir()
	film, subs := filepath.Join(dir, "a film #1.mkv"), filepath.Join(dir, "a.srt")
	os.WriteFile(film, []byte("0123456789"), 0o600)
	os.WriteFile(subs, []byte("1\n00:01:05,000 --> 00:01:06,000\nhi\n"), 0o600)
	for _, cast := range []bool{false, true} {
		v := &Sent{File: film, Subs: subs, Cast: cast}
		s, get, _ := serving(t, v)
		if !regexp.MustCompile(`^/file/[\w-]{16}/a%20film%20%231\.mkv$`).MatchString(v.FilePath()) {
			t.Error(v.FilePath())
		}
		letIn := map[bool]string{true: "*"}[cast]
		resp, body := get("GET", v.FilePath(), "Range", "bytes=2-4")
		if resp.StatusCode != 206 || body != "234" || resp.Header.Get("Content-Type") != "video/x-matroska" ||
			resp.Header.Get("Access-Control-Allow-Origin") != letIn {
			t.Errorf("%d %q %v", resp.StatusCode, body, resp.Header)
		}
		if a, b := v.SubsPath("srt", 0.9), v.SubsPath("vtt", 60.7); a != "/subs/"+v.token+"/subtitles.srt" || b != "/subs/"+v.token+"/t60/subtitles.vtt" {
			t.Error(a, b)
		}
		captions := "http://127.0.0.1:" + strconv.Itoa(s.port()) + v.SubsPath("srt", 0)
		if resp, body = get("HEAD", v.FilePath()); resp.ContentLength != 10 || body != "" || resp.Header.Get("CaptionInfo.sec") != captions {
			t.Errorf("HEAD: %v", resp.Header)
		}
		for path, want := range map[string][2]string{
			v.SubsPath("srt", 0.9):  {"text/srt", "1\n00:01:05,000 --> 00:01:06,000\nhi\n"},
			v.SubsPath("srt", 60.7): {"text/srt", string(ShiftSubs([]byte("1\n00:01:05,000 --> 00:01:06,000\nhi\n"), 60))},
			v.SubsPath("vtt", 0):    {"text/vtt", string(ToVTT([]byte("1\n00:01:05,000 --> 00:01:06,000\nhi\n")))},
		} {
			resp, body := get("GET", path)
			if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != want[0] || body != want[1] || resp.Header.Get("Access-Control-Allow-Origin") != letIn {
				t.Errorf("%s: %d %v\n%s", path, resp.StatusCode, resp.Header, body)
			}
		}
		for _, path := range []string{"/", "/file", "/file/", "/file/x/a.mkv", "/stream/" + v.token + "/video.mkv", "/" + v.token, strings.ToUpper(v.FilePath())} {
			if resp, _ := get("GET", path); resp.StatusCode != 404 {
				t.Errorf("%s: %d, want 404", path, resp.StatusCode)
			}
		}
		if resp, _ := get("POST", v.FilePath()); resp.StatusCode != 501 {
			t.Errorf("POST: %d", resp.StatusCode)
		}
		os.Rename(subs, subs+"x")
		if resp, _ := get("GET", v.SubsPath("srt", 0)); resp.StatusCode != 404 {
			t.Errorf("subtitles that have gone: %d", resp.StatusCode)
		}
		os.Rename(subs+"x", subs)
		v.Back()
		if resp, _ := get("GET", v.FilePath()); resp.StatusCode != 404 {
			t.Errorf("taken back: %d, want 404", resp.StatusCode)
		}
	}
}

func conversion(mp4 bool) *Conversion {
	return &Conversion{Inputs: []string{"film.mkv"}, MP4: mp4, Video: []string{"-c:v", "gpu"}, Audio: []string{"-an"}}
}

func TestAConversion(t *testing.T) {
	_, ran := tools(t, map[string]string{"ffmpeg": "echo converted; echo oops >&2"})
	for _, mp4 := range []bool{false, true} {
		v := &Sent{Convert: conversion(mp4), Subs: "/a.srt", Cast: mp4}
		_, get, log := serving(t, v)
		path, kind := v.StreamPath(90, 3), "video/x-matroska"
		if mp4 {
			kind = "video/mp4"
		}
		if want := "/stream/" + v.token + "/video." + map[bool]string{false: "mkv", true: "mp4"}[mp4] + "?t=90&n=3"; path != want {
			t.Errorf("%s, want %s", path, want)
		}
		resp, _ := get("HEAD", path)
		if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != kind || v.Done() {
			t.Errorf("HEAD: %d %v", resp.StatusCode, resp.Header)
		}
		if got := ran(); got[0] != "" {
			t.Errorf("a HEAD ran %q", got)
		}
		resp, body := get("GET", path)
		if body != "converted\n" || !resp.Close || len(resp.TransferEncoding) != 0 || resp.Header.Get("contentFeatures.dlna.org") != "DLNA.ORG_OP=00;DLNA.ORG_FLAGS=01700000000000000000000000000000" ||
			!strings.HasSuffix(resp.Header.Get("CaptionInfo.sec"), "/t90/subtitles.srt") || (resp.Header.Get("Access-Control-Allow-Origin") == "*") != mp4 {
			t.Errorf("%q %v", body, resp.Header)
		}
		if got := ran(); len(got) != 1 || !strings.Contains(got[0], " -ss 90.0 -i film.mkv ") {
			t.Errorf("ran %q", got)
		}
		if !v.Done() || log() != "" {
			t.Errorf("done: %v, log: %s", v.Done(), log())
		}
		if resp, _ := get("GET", "/file/"+v.token+"/video.mkv"); resp.StatusCode != 404 {
			t.Errorf("a file there isn't: %d, want 404", resp.StatusCode)
		}
		for _, bad := range []string{"x", "-1", "nan", "inf", "1e999"} {
			if resp, _ := get("GET", "/stream/"+v.token+"/video.mkv?t="+bad); resp.StatusCode != 404 {
				t.Errorf("t=%s: %d, want 404", bad, resp.StatusCode)
			}
		}
	}
}

func TestAConversionThatFails(t *testing.T) {
	for _, c := range []struct {
		name, ffmpeg string
		fallback     bool
		body, log    string
		ran          int
		done         bool
	}{
		{"before anything, with another way", `case "$*" in *gpu*) echo "first" >&2; echo "no gpu" >&2; echo >&2; exit 1;; esac; echo fine`, true, "fine\n",
			"ffmpeg: no gpu\nWARN hardware encode produced no output; falling back to libx264", 2, true},
		{"before anything, with no other way", `echo bad >&2; exit 1`, false, "", "ffmpeg: bad", 1, false},
		{"both ways", `echo bad >&2; exit 1`, true, "", "ffmpeg: bad\nWARN hardware encode produced no output; falling back to libx264\nffmpeg: bad", 2, false},
		{"part of the way", `echo part; exit 1`, true, "part\n", "", 1, false},
		{"nothing to convert", `exit 0`, true, "", "", 1, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, ran := tools(t, map[string]string{"ffmpeg": c.ffmpeg})
			v := &Sent{Convert: conversion(false)}
			if c.fallback {
				v.Convert.Fallback = []string{"-c:v", "cpu"}
			}
			_, get, log := serving(t, v)
			_, body := get("GET", v.StreamPath(0, 1))
			if body != c.body || log() != c.log || v.Done() != c.done {
				t.Errorf("%q, done %v, log %q", body, v.Done(), log())
			}
			if got := ran(); len(got) != c.ran {
				t.Errorf("ran %q", got)
			}
		})
	}
	tools(t, nil)
	v := &Sent{Convert: conversion(false)}
	_, get, log := serving(t, v)
	if _, body := get("GET", v.StreamPath(0, 1)); body != "" || log() != "WARN ffmpeg can't run" || v.Done() {
		t.Errorf("no ffmpeg: %q, %s", body, log())
	}
}

// Every way a conversion ends early leaves no ffmpeg behind: the TV hangs up, the video is
// taken back, whether the TV is reading or has stopped, and the last TV is done.
func TestAConversionEndedEarly(t *testing.T) {
	const endless = `echo $$ >"${0%/*}/pid"; while :; do printf "%1000000s"; done`
	// (with a child of its own that keeps its output open: ffmpeg's end is enough)
	const child = `echo $$ >"${0%/*}/pid"; (read -r -t 60 line <> <(:)) & echo start; while :; do read -r -t 60 line <> <(:) || :; done`
	const silent = `echo $$ >"${0%/*}/pid"; echo start; read -r line </dev/tcp/127.0.0.1/1 || :; while :; do read -r -t 60 line <> <(:) || :; done`
	for _, c := range []struct {
		name, ffmpeg string
		end          func(c net.Conn, v *Sent, close func())
	}{
		{"the TV hangs up", endless, func(c net.Conn, _ *Sent, _ func()) { c.Close() }},
		{"taken back while it's read", endless, func(c net.Conn, v *Sent, _ func()) { go io.Copy(io.Discard, c); v.Back() }},
		{"taken back with a TV that has stopped reading", endless, func(_ net.Conn, v *Sent, _ func()) { time.Sleep(300 * time.Millisecond); v.Back() }},
		{"taken back while ffmpeg says nothing", silent, func(_ net.Conn, v *Sent, _ func()) { v.Back() }},
		{"taken back, and ffmpeg has a child", child, func(_ net.Conn, v *Sent, _ func()) { v.Back() }},
		{"the server's door closes", endless, func(_ net.Conn, _ *Sent, close func()) { close() }},
		{"the server's door closes while ffmpeg says nothing", silent, func(_ net.Conn, _ *Sent, close func()) { close() }},
		{"the TV hangs up while ffmpeg says nothing", silent, func(c net.Conn, _ *Sent, _ func()) { c.Close() }},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir, _ := tools(t, map[string]string{"ffmpeg": c.ffmpeg})
			s := &Server{}
			if strings.HasPrefix(c.name, "the TV hangs up while") {
				s.quietTime = 300 * time.Millisecond
			} // else nothing may wait for it
			base, done, err := s.Open("127.0.0.1", nil)
			if err != nil {
				t.Fatal(err)
			}
			defer done()
			v := &Sent{Convert: conversion(false)}
			v.Convert.Fallback = []string{"-c:v", "cpu"}
			s.Send(v)
			defer v.Back()
			conn, err := net.Dial("tcp", strings.TrimPrefix(base, "http://"))
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			io.WriteString(conn, "GET "+v.StreamPath(0, 1)+" HTTP/1.1\r\nHost: x\r\n\r\n")
			r := bufio.NewReader(conn)
			for line := ""; line != "\r\n"; { // past the headers, to the video's first byte
				if line, err = r.ReadString('\n'); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := r.ReadByte(); err != nil {
				t.Fatal(err)
			}
			b, _ := os.ReadFile(filepath.Join(dir, "pid"))
			pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
			if err != nil {
				t.Fatal(err)
			}
			c.end(conn, v, done)
			for end := time.Now().Add(10 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(10 * time.Millisecond) {
				if time.Now().After(end) {
					syscall.Kill(pid, syscall.SIGKILL) // our own child
					t.Fatal("ffmpeg is still there")
				}
			}
			if v.Done() {
				t.Error("it counts as played to its end")
			}
		})
	}
}

// Nor does one whose TV shut its side of the connection end while it has something to send.
func TestAConversionForATVThatShutItsSide(t *testing.T) {
	tools(t, map[string]string{"ffmpeg": `for i in 1 2 3 4 5 6 7 8 9; do echo $i; read -r -t 0.1 x <> <(:) || :; done`})
	v := &Sent{Convert: conversion(false)}
	s, _, _ := serving(t, v)
	s.quietTime = 500 * time.Millisecond
	conn, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(s.port()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	io.WriteString(conn, "GET "+v.StreamPath(0, 1)+" HTTP/1.1\r\nHost: x\r\n\r\n")
	conn.(*net.TCPConn).CloseWrite()
	if got, _ := io.ReadAll(conn); !strings.HasSuffix(string(got), "8\n9\n") || !v.Done() {
		t.Errorf("%q", got)
	}
}

// Nor one that shut its side and is paused: what it's sent waits, for as long as it likes.
func TestAPausedTVThatShutItsSide(t *testing.T) {
	dir, _ := tools(t, map[string]string{"ffmpeg": `printf %026000000d 0
while [ ! -e "${0%/*}/resume" ]; do read -r -t 0.02 x <> <(:) || :; done
printf %04000000d 0; echo end`})
	v := &Sent{Convert: conversion(false)}
	// A quiet budget the TV stays paused for longer than, with a write in flight all that time:
	// one counted as quiet would end the stream. It's still well above the producer's own gap
	// below (and the 200 ms of #513 that a busy runner's descheduling went past).
	const quiet, paused = 2 * time.Second, 4 * time.Second
	s, _, _ := serving(t, v)
	s.quietTime = quiet
	conn, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(s.port()), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(conn, "GET "+v.StreamPath(0, 1)+" HTTP/1.1\r\nHost: x\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	if err := conn.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(paused) // ffmpeg's 26 MB fill the sockets, and its write waits for the TV
	r := bufio.NewReader(conn)
	for line := ""; line != "\r\n"; { // past the headers, to the video's first byte
		if line, err = r.ReadString('\n'); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := io.CopyN(io.Discard, r, 26000000); err != nil {
		t.Fatalf("first part: %d bytes, %v", n, err)
	}
	// A healthy conversion can temporarily produce nothing between chunks,
	// e.g. if descheduled on a busy runner. Hold a real producer gap before
	// allowing the remaining bytes, independently of TCP backpressure.
	time.Sleep(350 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(dir, "resume"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(r); err != nil || len(got) != 4000004 || !strings.HasSuffix(string(got), "end\n") || !v.Done() {
		t.Errorf("%d resumed bytes, %v, conversion done %v", len(got), err, v.Done())
	}
}

// A TV has its headers before ffmpeg has anything: some give up on a server that takes its time.
func TestHeadersComeBeforeTheVideo(t *testing.T) {
	dir, _ := tools(t, map[string]string{"ffmpeg": `while [ ! -e "${0%/*}/go" ]; do read -r -t 0.02 x <> <(:); done; echo video`})
	v := &Sent{Convert: conversion(false)}
	s, _, _ := serving(t, v)
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Get("http://127.0.0.1:" + strconv.Itoa(s.port()) + v.StreamPath(0, 1))
	if err != nil {
		t.Fatal(err) // ffmpeg waits for this test
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "video/x-matroska" {
		t.Error(resp.StatusCode, resp.Header)
	}
	os.WriteFile(filepath.Join(dir, "go"), nil, 0o600)
	if body, _ := io.ReadAll(resp.Body); string(body) != "video\n" {
		t.Errorf("%q", body)
	}
}

// ffmpeg has ended well, and a child of its own hasn't: the stream ends, played to its end.
func TestAChildOfFFmpegs(t *testing.T) {
	tools(t, map[string]string{"ffmpeg": `(read -r -t 30 x <> <(:)) >/dev/null & echo video`})
	v := &Sent{Convert: conversion(false)}
	_, get, _ := serving(t, v)
	start := time.Now()
	if _, body := get("GET", v.StreamPath(0, 1)); body != "video\n" || !v.Done() || time.Since(start) > 15*time.Second {
		t.Errorf("%q, done %v, after %s", body, v.Done(), time.Since(start))
	}
}

// A request has to come within a time, and be of a usual size; a stranger has no say at all.
func TestWhoHoldsTheServerUp(t *testing.T) {
	logged := make(chan string, 50)
	s := &Server{headerTime: 300 * time.Millisecond, Debug: true, Log: func(_, line string) { logged <- line }}
	_, done, err := s.Open("127.0.0.1", []string{"127.0.0.3"})
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	ask := func(from, text string) (answer string, after time.Duration) {
		t.Helper()
		d := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(from)}}
		c, err := d.Dial("tcp", "127.0.0.1:"+strconv.Itoa(s.port()))
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(20 * time.Second))
		start := time.Now()
		io.WriteString(c, text)
		b, err := io.ReadAll(c)
		if errors.Is(err, os.ErrDeadlineExceeded) {
			t.Errorf("from %s: it's still open", from)
		}
		return string(b), time.Since(start)
	}
	const start = "GET /x HTTP/1.1\r\nHost: x\r\n"
	if got, after := ask("127.0.0.1", start); strings.HasPrefix(got, "HTTP/1.1 2") || after < 200*time.Millisecond {
		t.Errorf("half a request: %q after %s", got, after)
	}
	if got, _ := ask("127.0.0.1", start+"X: "+strings.Repeat("a", 100<<10)+"\r\n\r\n"); got != "" && !strings.HasPrefix(got, "HTTP/1.1 431 ") {
		t.Errorf("100 KB of headers: %q", got)
	}
	if runtime.GOOS != "linux" { // the only system with more than one loopback address
		return
	}
	if got, _ := ask("127.0.0.3", start+"\r\n"); !strings.HasPrefix(got, "HTTP/1.1 404 ") {
		t.Errorf("the TV: %q", got)
	}
	for _, text := range []string{"", start, start + "\r\n"} { // answered before it has asked
		if got, _ := ask("127.0.0.2", text); !strings.HasPrefix(got, "HTTP/1.1 403 ") {
			t.Errorf("a stranger: %q", got)
		}
		for line := ""; line != "refused 127.0.0.2, which isn't a TV being cast to"; {
			select {
			case line = <-logged:
			case <-time.After(10 * time.Second):
				t.Fatal("it isn't in the log")
			}
		}
	}
}

// What the relay's key is in, and what a site puts in an error, stays out of the log.
func TestALinkInWhatFFmpegSaid(t *testing.T) {
	tools(t, map[string]string{"ffmpeg": `echo "Error opening http://127.0.0.1:5/relay/KEY/v.mp4: 403" >&2; exit 1`})
	v := &Sent{Convert: conversion(false)}
	_, get, log := serving(t, v)
	get("GET", v.StreamPath(0, 1))
	if log() != "ffmpeg: Error opening the link 403" {
		t.Error(log())
	}
}

// The file goes away: while it's sent, what's open is sent; after that there's nothing.
func TestAFileThatGoes(t *testing.T) {
	film := filepath.Join(t.TempDir(), "a.mp4")
	os.WriteFile(film, make([]byte, 30<<20), 0o600) // more than a socket holds
	v := &Sent{File: film}
	s, _, _ := serving(t, v)
	address := "http://127.0.0.1:" + strconv.Itoa(s.port()) + v.FilePath()
	client := &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	resp, err := client.Get(address)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(film); err != nil {
		t.Fatal(err)
	}
	if n, err := io.Copy(io.Discard, resp.Body); n != 30<<20 || err != nil {
		t.Error(n, err)
	}
	resp.Body.Close()
	if resp, err := client.Get(address); err == nil {
		resp.Body.Close()
		t.Error("after it has gone: ", resp.Status)
	}
	// Cut short while it's sent, it isn't sent as if it were whole
	os.WriteFile(film, make([]byte, 30<<20), 0o600)
	if resp, err = client.Get(address); err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	os.Truncate(film, 20<<20)
	if n, err := io.Copy(io.Discard, resp.Body); err == nil || n > 25<<20 {
		t.Error(n, err)
	}
}

// A TV may shut its side of the connection once it has asked, and still read the answer.
func TestATVThatShutsItsSide(t *testing.T) {
	tools(t, map[string]string{"ffmpeg": `echo one; read -r -t 0.3 x <> <(:); echo two`})
	v := &Sent{Convert: conversion(false)}
	s, _, _ := serving(t, v)
	conn, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(s.port()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	io.WriteString(conn, "GET "+v.StreamPath(0, 1)+" HTTP/1.1\r\nHost: x\r\n\r\n")
	conn.(*net.TCPConn).CloseWrite()
	if got, _ := io.ReadAll(conn); !strings.HasSuffix(string(got), "\r\n\r\none\ntwo\n") {
		t.Errorf("%q", got)
	}
}

// CAST_DEBUG=1: what the TVs ask for, without what would let a reader fetch it too.
func TestWhatTheTVsAskForInTheLog(t *testing.T) {
	tools(t, map[string]string{"ffmpeg": "echo hi"})
	v := &Sent{Convert: conversion(false)}
	s, get, log := serving(t, v)
	s.Debug = true
	get("GET", v.StreamPath(5, 2), "Range", "bytes=0-")
	get("HEAD", "//stream//"+v.token)
	want := `127.0.0.1 "GET /stream/-/video.mkv?t=5&n=2 HTTP/1.1" 200 - [bytes=0-]` + "\nINFO stream ended: 3 bytes sent, ffmpeg ended\n" +
		`127.0.0.1 "HEAD //stream//- HTTP/1.1" 404 - []`
	if log() != want {
		t.Errorf("%s\nwant\n%s", log(), want)
	}
}

func TestTheEndOfWhatFFmpegSaid(t *testing.T) {
	w := &tail{}
	io.WriteString(w, strings.Repeat("noise ", 50000))
	io.WriteString(w, "\nwhy it fai")
	io.WriteString(w, "led \xff \n \n")
	if got := w.line(); got != "why it failed" || len(w.buf) > 1<<16 {
		t.Errorf("%q, %d bytes kept", got, len(w.buf))
	}
}

func TestSecretsAreRandom(t *testing.T) {
	if a, b := secret(12), secret(12); a == b || len(a) != 16 {
		t.Error(a, b)
	}
}

// A watcher can observe an expired idle timestamp just before the converter
// starts another write. Hold the actual ResponseWriter at a barrier, so the
// stale observation is used while a new write is in flight or has completed.
type pausedStreamWriter struct {
	*httptest.ResponseRecorder
	entered, resume chan struct{}
}

func (w pausedStreamWriter) Write(p []byte) (int, error) {
	close(w.entered)
	<-w.resume
	return w.ResponseRecorder.Write(p)
}

func TestAQuietExpiryCannotCancelAResumedWrite(t *testing.T) {
	const quiet = time.Hour
	shut := time.Now().Add(-2 * quiet).UnixNano()
	for _, completed := range []bool{false, true} {
		name := "while sending"
		if completed {
			name = "after another write"
		}
		t.Run(name, func(t *testing.T) {
			writer := pausedStreamWriter{httptest.NewRecorder(), make(chan struct{}), make(chan struct{})}
			to := &watched{ResponseWriter: writer}
			to.last.Store(shut)
			observed := to.last.Load() // what the watcher saw before the converter resumed
			finished := make(chan error, 1)
			resumed := sync.OnceFunc(func() { close(writer.resume) })
			defer resumed()
			go func() {
				_, err := to.Write([]byte("video"))
				finished <- err
			}()
			select {
			case <-writer.entered:
			case <-time.After(5 * time.Second):
				t.Fatal("the converter did not start writing")
			}
			waitForWrite := func() {
				t.Helper()
				select {
				case err := <-finished:
					if err != nil {
						t.Fatal(err)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("the converter did not finish writing")
				}
			}
			if completed {
				resumed()
				waitForWrite()
			}
			if _, expired := to.quietDelay(observed, shut, quiet); expired {
				t.Error("the stale idle observation would cancel a resumed stream")
			}
			if wait, expired := to.quietDelay(to.last.Load(), shut, quiet); expired || wait <= 0 || (!completed && wait != quiet) {
				t.Errorf("the new observation should wait, got %s, expired %v", wait, expired)
			}
			if !completed {
				resumed()
				waitForWrite()
			}
			if got := writer.Body.String(); got != "video" {
				t.Errorf("converter wrote %q", got)
			}
		})
	}
}

func TestAQuietExpiryPreventsANewWrite(t *testing.T) {
	const quiet = time.Hour
	shut := time.Now().Add(-2 * quiet).UnixNano()
	writer := httptest.NewRecorder()
	to := &watched{ResponseWriter: writer}
	to.last.Store(shut)
	if _, expired := to.quietDelay(to.last.Load(), shut, quiet); !expired {
		t.Fatal("an abandoned stream never expires")
	}
	if n, err := to.Write([]byte("video")); n != 0 || !errors.Is(err, errHungUp) || writer.Body.Len() != 0 {
		t.Errorf("expired stream started another write: %d bytes, %v, body %q", n, err, writer.Body.String())
	}
}
