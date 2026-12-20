//go:build linux || darwin

package simtest

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A fixed address in a captured request is data even when the simulator's
// address happens to have the same spelling. It must remain distinct through
// request logging, HTTP echoes, state diffs and quoted TCP replies.
func TestLiteralLoopbackStaysDistinctFromHost(t *testing.T) {
	const host = "127.0.0.1"
	const other = "127.0.0.2"
	const longer = "127.0.0.10"
	listener, err := net.Listen("tcp4", host+":0")
	if err != nil {
		t.Fatal(err)
	}
	wires := make(chan string, 3)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		select {
		case wires <- string(body):
		default:
			http.Error(w, "unexpected echo request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(body)
	})}
	go srv.Serve(listener)
	defer srv.Close()
	lines, err := net.Listen("tcp4", host+":0")
	if err != nil {
		t.Fatal(err)
	}
	defer lines.Close()
	lineDone := make(chan error, 1)
	go func() {
		c, err := lines.Accept()
		if err == nil {
			defer c.Close()
			c.SetDeadline(time.Now().Add(3 * time.Second))
			var line string
			line, err = bufio.NewReader(c).ReadString('\n')
			if err == nil {
				_, err = io.WriteString(c, line)
			}
		}
		lineDone <- err
	}()
	port := listener.Addr().(*net.TCPAddr).Port
	body := `{"literal": "127.0.0.1", "dynamic": "{host}", "other": "127.0.0.2", "longer": "127.0.0.10"}`
	initial := strings.Replace(body, host, "{host}", 1)
	line := "literal=" + host + " dynamic={host} other=" + other + " longer=" + longer + "\r\n"
	tv := TV{Names: func(string) [][2]string { return nil }, LiteralLoopback: true}
	got := tv.play(t, host, []Step{
		{Op: "http", Method: "POST", Port: port, Path: "/echo", Body: body},
		{Op: "http", Method: "POST", Port: port, Path: "/_sim/set", Body: initial},
		{Op: "http", Method: "POST", Port: port, Path: "/_sim/set", Body: body},
		{Op: "line", ID: 1, Port: lines.Addr().(*net.TCPAddr).Port, Text: line},
		{Op: "lineend", ID: 1},
	})
	select {
	case err := <-lineDone:
		if err != nil {
			t.Fatalf("echoing the TCP fixture: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the TCP fixture did not finish")
	}
	wantBody := strings.ReplaceAll(body, "{host}", "HOST")
	for _, want := range []string{
		wantBody, "now literal: " + strconv.Quote(host), strconv.Quote(strings.ReplaceAll(line, "{host}", "HOST")),
	} {
		if !slices.Contains(strings.Split(got, "\n"), want) {
			t.Errorf("transcript lost %q:\n%s", want, got)
		}
	}
	// Verify the outgoing request and echoed literal are independently
	// representable on the wire, and leave the other two addresses alone.
	if len(wires) != 3 {
		t.Fatalf("got %d HTTP requests, want 3", len(wires))
	}
	var wire map[string]string
	if err := json.Unmarshal([]byte(<-wires), &wire); err != nil {
		t.Fatal(err)
	}
	ip := net.ParseIP(wire["literal"])
	if ip == nil || !ip.IsLoopback() || wire["literal"] == host || wire["literal"] == other || wire["literal"] == longer ||
		wire["dynamic"] != host || wire["other"] != other || wire["longer"] != longer {
		t.Fatalf("literal and dynamic wire addresses must be distinct: %v", wire)
	}
}
