package mpris

import (
	"io"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/dbus/dbustest"
)

// A TV is asked again and again what it plays only when it's one to ask. (Which kinds are is cli's.)
func TestWhetherTheTVIsAsked(t *testing.T) {
	for _, want := range []bool{true, false} {
		t.Run(strconv.FormatBool(want), func(t *testing.T) {
			dir := t.TempDir()
			asked, beam := filepath.Join(dir, "asked"), filepath.Join(dir, "beam")
			if err := os.WriteFile(beam, []byte("#!/bin/sh\n: >'"+asked+"'\nexit 1\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			bus := dbustest.Start(t, filepath.Join(dir, "bus"), os.Getenv("RIMOKON_CONTRACT_STRICT") != "")
			t.Setenv("DBUS_SESSION_BUS_ADDRESS", bus.Address)
			ended := make(chan int, 1)
			go func() {
				ended <- Run(nil, Options{Stdout: io.Discard, Stderr: io.Discard, Beam: beam, Cast: beam, Remote: true, Asked: want})
			}()
			within := 10 * time.Second
			if !want {
				within = 500 * time.Millisecond
			}
			got := false
			for end := time.Now().Add(within); !got && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
				_, err := os.Stat(asked)
				got = err == nil
			}
			bus.Stop() // which ends it
			<-ended
			if got != want {
				t.Errorf("asked: %v, want %v", got, want)
			}
		})
	}
}
