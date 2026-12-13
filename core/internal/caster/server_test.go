package caster

import (
	"bufio"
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

func freePort(t *testing.T) int {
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

// The server listens at the address it's given, and no other, until the last TV there is done.
func TestItListensOnlyTowardsTheTVs(t *testing.T) {
	s := &Server{Port: freePort(t)}
	port := strconv.Itoa(s.Port)
	base, one, err := s.Open("127.0.0.1", []string{"192.0.2.7", "2001:DB8::7%eth0"})
	if err != nil || base != "http://127.0.0.1:"+port {
		t.Fatal(base, err)
	}
	_, two, err := s.Open("127.0.0.1", []string{"192.0.2.7"})
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "linux" { // the only system with more than one loopback address
		if listens("127.0.0.2:" + port) {
			t.Error("it listens on every address")
		}
		_, three, err := s.Open("127.0.0.2", nil)
		if err != nil || !listens("127.0.0.2:"+port) {
			t.Error("a second address: ", err)
		}
		three()
		if listens("127.0.0.2:" + port) {
			t.Error("the second door is still open")
		}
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
		"Stop it, or set DLNA_PORT to a free port and run: cast quit; beam firewall", s.Port, filepath.Base(os.Args[0]), os.Getpid())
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
	if _, err := s.Relay([]Media{{URL: "http://x/"}}, ""); !errors.As(err, &cant) || len(s.relays) != 0 {
		t.Error("the relay: ", err)
	}
}

// serving is a server with something to send, and a GET from it.
func serving(t *testing.T, v *Sent) (s *Server, get func(method, path string, headers ...string) (*http.Response, string), lines func() string) {
	t.Helper()
	var mu sync.Mutex
	var logged []string
	s = &Server{Port: freePort(t), Log: func(level, line string) {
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
		captions := "http://127.0.0.1:" + strconv.Itoa(s.Port) + v.SubsPath("srt", 0)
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
	const silent = `echo $$ >"${0%/*}/pid"; echo start; read -r line </dev/tcp/127.0.0.1/1 || :; while :; do read -r -t 60 line <> <(:) || :; done`
	for _, c := range []struct {
		name, ffmpeg string
		end          func(c net.Conn, v *Sent, close func())
	}{
		{"the TV hangs up", endless, func(c net.Conn, _ *Sent, _ func()) { c.Close() }},
		{"taken back while it's read", endless, func(c net.Conn, v *Sent, _ func()) { go io.Copy(io.Discard, c); v.Back() }},
		{"taken back with a TV that has stopped reading", endless, func(_ net.Conn, v *Sent, _ func()) { time.Sleep(300 * time.Millisecond); v.Back() }},
		{"taken back while ffmpeg says nothing", silent, func(_ net.Conn, v *Sent, _ func()) { v.Back() }},
		{"the server's door closes", endless, func(_ net.Conn, _ *Sent, close func()) { close() }},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir, _ := tools(t, map[string]string{"ffmpeg": c.ffmpeg})
			s := &Server{Port: freePort(t)}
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

// A TV may shut its side of the connection once it has asked, and still read the answer.
func TestATVThatShutsItsSide(t *testing.T) {
	tools(t, map[string]string{"ffmpeg": `echo one; read -r -t 0.3 x <> <(:); echo two`})
	v := &Sent{Convert: conversion(false)}
	s, _, _ := serving(t, v)
	conn, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(s.Port))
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
