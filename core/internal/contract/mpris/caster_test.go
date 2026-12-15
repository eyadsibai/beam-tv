//go:build linux

package mpris

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// castStub is the caster's background service, as far as beam mpris sees it: on its socket
// ($XDG_RUNTIME_DIR/cast/control.sock), it says what it's doing, and tells the watchers
// (cast watch) each time that changes; it keeps every command it's sent. It runs as a
// process of its own (cast's client may stop a service it takes for another install's: it
// stops this one, not the test).
//
//	CAST_STUB_STATE  a file: the state, as JSON (cast status --json); the stand-in reads it
//	                 again whenever it changes, and sends it to its watchers
//	CAST_STUB_LOG    a file: each request, a JSON line
//
// To cast's client it's a service from another install that's playing (its hello says so):
// a command other than play and add goes to it, with a warning.
func castStub(args []string) int {
	dir := filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), "cast")
	sock := filepath.Join(dir, "control.sock")
	os.Remove(sock)
	l, err := net.Listen("unix", sock)
	if err != nil {
		fmt.Fprintln(os.Stderr, "cast-service:", err)
		return 1
	}
	s := &stub{stateFile: os.Getenv("CAST_STUB_STATE"), logFile: os.Getenv("CAST_STUB_LOG"), watchers: map[net.Conn]bool{}}
	s.state, _ = os.ReadFile(s.stateFile)
	go s.follow()
	for {
		c, err := l.Accept()
		if err != nil {
			return 1
		}
		go s.serve(c)
	}
}

type stub struct {
	stateFile, logFile string

	mu       sync.Mutex
	state    []byte
	watchers map[net.Conn]bool
}

// castRequest is a request to the service, as cast's client sends it.
type castRequest struct {
	Cmd  string         `json:"cmd"`
	Args []string       `json:"args"`
	Opts map[string]any `json:"opts"`
}

// follow reads the state file again as it changes, and tells the watchers.
func (s *stub) follow() {
	for range time.Tick(20 * time.Millisecond) {
		b, err := os.ReadFile(s.stateFile)
		s.mu.Lock()
		if err == nil && !bytes.Equal(b, s.state) {
			s.state = b
			for c := range s.watchers {
				c.SetWriteDeadline(time.Now().Add(5 * time.Second))
				if _, err := c.Write(append(bytes.Clone(b), '\n')); err != nil {
					c.Close()
					delete(s.watchers, c)
				}
			}
		}
		s.mu.Unlock()
	}
}

func (s *stub) serve(c net.Conn) {
	line, err := bufio.NewReader(c).ReadBytes('\n')
	if err != nil {
		c.Close()
		return
	}
	var req castRequest
	if json.Unmarshal(line, &req) != nil {
		c.Write([]byte(`{"error": "bad request"}` + "\n"))
		c.Close()
		return
	}
	s.mu.Lock()
	if f, err := os.OpenFile(s.logFile, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600); err == nil {
		b, _ := json.Marshal(req)
		f.Write(append(b, '\n'))
		f.Close()
	}
	state := s.state
	if req.Cmd == "watch" {
		c.Write(append(bytes.Clone(state), '\n'))
		s.watchers[c] = true
		s.mu.Unlock()
		return // it stays open, for what changes
	}
	s.mu.Unlock()
	defer c.Close()
	var st map[string]any
	json.Unmarshal(state, &st)
	var reply map[string]any
	switch req.Cmd {
	case "hello":
		reply = map[string]any{"ok": true, "script": "/nonexistent/cast", "build": "stand-in", "pid": os.Getpid(),
			"state": "playing", "host": "", "tv": "", "via": "dlna"}
	default:
		reply = map[string]any{"ok": true, "state": st}
	}
	b, _ := json.Marshal(reply)
	c.Write(append(b, '\n'))
}

// readCastLog is what the stand-in was sent.
func readCastLog(file string) []castRequest {
	b, _ := os.ReadFile(file)
	var out []castRequest
	for _, line := range bytes.Split(b, []byte("\n")) {
		var r castRequest
		if json.Unmarshal(line, &r) == nil {
			out = append(out, r)
		}
	}
	return out
}
