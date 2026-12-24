//go:build linux || darwin

package library

import (
	"strings"
	"syscall"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

func (l *libraries) terminal(args ...string) *contract.Terminal {
	l.t.Helper()
	tm := l.h.With("TERM=xterm").Terminal(append([]string{"library", "add"}, args...)...)
	l.t.Cleanup(func() { l.shown = append(l.shown, tm.Screen()) })
	return tm
}

func TestOnATerminal_TheUserAndThePassword(t *testing.T) {
	l := newLibraries(t)
	tm := l.terminal("jellyfin", l.jf.URL)
	tm.WaitFor("Jellyfin user: ")
	tm.Type(user + "\n")
	tm.WaitFor("Password for " + user + ": ")
	tm.Type(password + "\n")
	tm.WantEnd(0)
	if !strings.Contains(tm.Screen(), "added Home as the library jellyfin") {
		t.Errorf("missing confirmation on the terminal: %q", tm.Screen())
	}
	_, credential := l.saved("jellyfin")
	if credential != token {
		t.Error("wrong password-session token")
	}
}

func TestOnATerminal_AToken(t *testing.T) {
	l := newLibraries(t)
	tm := l.terminal("plex", l.px.URL)
	tm.WaitFor("Plex token: ")
	tm.Type(paste)
	tm.WantEnd(0)
}

func TestOnATerminal_TheEndOfInputCancels(t *testing.T) {
	l := newLibraries(t)
	for _, c := range []struct {
		prompt string
		more   []string
	}{
		{"Jellyfin user: ", nil}, {"API key: ", []string{"--api-key"}},
	} {
		tm := l.terminal(append([]string{"jellyfin", l.jf.URL}, c.more...)...)
		tm.WaitFor(c.prompt)
		tm.Type("\x04")
		tm.WantEnd(1)
		if !strings.Contains(tm.Screen(), "rimokon: cancelled") {
			t.Errorf("missing cancellation: %q", tm.Screen())
		}
	}
	if len(l.jf.paths()) != 0 {
		t.Error("cancelled prompt reached the server")
	}
}

func TestOnATerminal_CtrlCPutsTheTerminalBack(t *testing.T) {
	l := newLibraries(t)
	tm := l.terminal("plex", l.px.URL)
	tm.WaitFor("Plex token: ")
	tm.CtrlC()
	tm.WantEnd(-int(syscall.SIGINT))
	if !strings.Contains(tm.Screen(), "rimokon: cancelled") {
		t.Errorf("missing cancellation: %q", tm.Screen())
	}
	if len(l.px.paths()) != 0 {
		t.Error("cancelled prompt reached Plex")
	}
}
