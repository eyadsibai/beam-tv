package caster

import (
	"io"
	"os"
	"testing"
	"time"
)

// A screen check and a message hold the service's lock, and no service is coming: who only asks doesn't
// wait for one.
func TestStatusBesideAScreenCheckOrAMessage(t *testing.T) {
	run, err := os.MkdirTemp("", "fg") // short: a socket's path has a limit
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	t.Setenv("XDG_RUNTIME_DIR", run)
	for name, hold := range map[string]func(dir string) (func(), error){
		"a screen check": func(string) (func(), error) { _, unlock, err := LockScreenCheck(); return unlock, err },
		"a message": func(dir string) (func(), error) {
			_, unlock, err := reserveMessage(dir, MessageTarget{}, false)
			return unlock, err
		},
	} {
		dir, unlock, err := LockScreenCheck() // it makes the folder
		if err != nil {
			t.Fatal(err)
		}
		unlock()
		if unlock, err = hold(dir); err != nil {
			t.Fatal(name, err)
		}
		c := newClient(dir, t.TempDir(), io.Discard)
		c.heldWait = time.Hour
		for _, cmd := range []string{"status", "stop"} {
			done := make(chan error, 1)
			go func() { _, err := c.send(cmd, nil, nil, nil); done <- err }()
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("%s beside %s: %v", cmd, name, err)
				}
			case <-time.After(20 * time.Second):
				t.Errorf("%s waits for a service beside %s", cmd, name)
			}
		}
		unlock()

		// A service that takes the lock is waited for again, also after one of these was killed
		if err := os.WriteFile(lockIn(dir), []byte("left by one that was killed"), 0o600); err != nil {
			t.Fatal(err)
		}
		if unlock, err = (&Service{dir: dir}).claim(0); err != nil {
			t.Fatal(name, err)
		}
		opened := make(chan struct{})
		c.heldWait = time.Second
		began := time.Now()
		go func() { c.send("status", nil, nil, nil); close(opened) }()
		if <-opened; time.Since(began) < time.Second {
			t.Errorf("after %s, a service that's starting isn't waited for", name)
		}
		unlock()
	}
}
