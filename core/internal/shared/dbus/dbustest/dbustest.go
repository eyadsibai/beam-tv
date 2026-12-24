// Package dbustest starts a session bus of a test's own: dbus-daemon, with a config that
// listens on one socket in a folder the test names, and nowhere else. No test needs, or
// reaches, the bus of the desktop it runs on.
package dbustest

import (
	"bufio"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// Daemon is dbus-daemon's path, "" when this computer has none.
func Daemon() string {
	path, err := exec.LookPath("dbus-daemon")
	if err != nil {
		return ""
	}
	return path
}

// config is a session bus anyone of this user may use, on one socket: what a desktop's is,
// without its services (nothing is started on demand) or its limits on eavesdropping.
const config = `<!DOCTYPE busconfig PUBLIC "-//freedesktop//DTD D-BUS Bus Configuration 1.0//EN"
 "http://www.freedesktop.org/standards/dbus/1.0/busconfig.dtd">
<busconfig>
  <type>session</type>
  <listen>%s</listen>
  <auth>EXTERNAL</auth>
  <policy context="default">
    <allow send_destination="*" eavesdrop="true"/>
    <allow eavesdrop="true"/>
    <allow own="*"/>
  </policy>
</busconfig>
`

// Bus is a dbus-daemon that's running.
type Bus struct {
	Address string // the daemon's: unix:path=<the socket, escaped>,guid=...
	Socket  string
	cmd     *exec.Cmd
	stop    sync.Once
}

// Start starts a bus whose socket is socket (its folder must exist), for this test alone: it
// stops when the test ends. The test is skipped when there's no dbus-daemon, unless strict.
func Start(t testing.TB, socket string, strict bool) *Bus {
	t.Helper()
	daemon := Daemon()
	if daemon == "" {
		if strict {
			t.Fatal("no dbus-daemon on the PATH (RIMOKON_CONTRACT_STRICT is set)")
		}
		t.Skip("no dbus-daemon on the PATH, to run a session bus of the test's own")
	}
	b, err := start(daemon, socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Stop)
	return b
}

func start(daemon, socket string) (*Bus, error) {
	conf := filepath.Join(filepath.Dir(socket), filepath.Base(socket)+".conf")
	// The socket as an address (unix:path=, its bytes escaped as an address's value are), and
	// that as XML's text
	var listen strings.Builder
	if err := xml.EscapeText(&listen, []byte("unix:path="+escapeValue(socket))); err != nil {
		return nil, err
	}
	if err := os.WriteFile(conf, []byte(fmt.Sprintf(config, listen.String())), 0o600); err != nil {
		return nil, err
	}
	cmd := exec.Command(daemon, "--config-file="+conf, "--nofork", "--nopidfile", "--print-address=1", "--nosyslog")
	cmd.Env = []string{"PATH=/nonexistent", "LANG=C"} // it starts nothing; it needs nothing of ours
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	b := &Bus{Socket: socket, cmd: cmd}
	said := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(out).ReadString('\n')
		said <- strings.TrimSpace(line)
	}()
	select {
	case addr := <-said:
		if addr == "" {
			b.Stop()
			return nil, fmt.Errorf("dbus-daemon didn't start: %s", strings.TrimSpace(stderr.String()))
		}
		b.Address = addr
	case <-time.After(20 * time.Second):
		b.Stop()
		return nil, errors.New("dbus-daemon didn't start in 20 s")
	}
	return b, nil
}

// escapeValue is s as a value in a D-Bus address: every byte but [-0-9A-Za-z_/.\\*] as %xx.
// (dbus's own, which this can't import: dbus's tests import this.)
func escapeValue(s string) string {
	var b strings.Builder
	for i := range len(s) {
		c := s[i]
		if c == '-' || c == '_' || c == '/' || c == '.' || c == '\\' || c == '*' ||
			c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02x", c)
		}
	}
	return b.String()
}

// Stop stops the bus: every connection to it ends.
func (b *Bus) Stop() { b.stop.Do(b.end) }

// Freeze stops the daemon where it is (SIGSTOP): what's sent to the bus waits, unanswered,
// until Thaw or Stop.
func (b *Bus) Freeze() error { return b.cmd.Process.Signal(syscall.SIGSTOP) }

// Thaw lets a frozen bus go on.
func (b *Bus) Thaw() error { return b.cmd.Process.Signal(syscall.SIGCONT) }

func (b *Bus) end() {
	b.cmd.Process.Signal(syscall.SIGCONT) // a frozen one too
	b.cmd.Process.Signal(syscall.SIGTERM)
	done := make(chan struct{})
	go func() { b.cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		b.cmd.Process.Kill()
		<-done
	}
}
