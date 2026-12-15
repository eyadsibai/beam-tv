//go:build linux || darwin

package simtest

import (
	"bufio"
	"net"
	"strings"
	"testing"
)

// A line past 1500 characters is named by its length and hash after what changes from run to
// run has its name, as an HTTP reply is: here the media server's address, a new port each
// play.
func TestLongLineNamed(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				br := bufio.NewReader(c)
				for {
					line, err := br.ReadString('\n')
					if err != nil {
						return
					}
					c.Write([]byte(strings.TrimSuffix(line, "\n") + strings.Repeat("a", 1600) + "\n"))
				}
			}()
		}
	}()
	port := l.Addr().(*net.TCPAddr).Port
	tv := TV{Names: func(string) [][2]string { return nil }}
	steps := []Step{{Op: "line", ID: 1, Port: port, Text: "at {media}\n"}}
	first, second := tv.play(t, "127.0.0.1", steps), tv.play(t, "127.0.0.1", steps)
	if first != second || !strings.Contains(first, "SHA-256") {
		t.Errorf("not the same twice:\n%s\n%s", first, second)
	}
}

// A simulator that doesn't start is reported with what it wrote to stderr, all of it, and with
// no race on the buffer (under -race).
func TestPythonDidntStart(t *testing.T) {
	tv := TV{Script: "nothing.py"}
	cmd, err := tv.startPython([]string{"sh", "-c", "echo it went wrong >&2; exit 3", "sh"}, "127.0.0.1")
	if err == nil {
		cmd.Process.Kill()
		cmd.Wait()
		t.Fatal("it started")
	}
	if !strings.Contains(err.Error(), "it went wrong") {
		t.Errorf("%v", err)
	}
}
