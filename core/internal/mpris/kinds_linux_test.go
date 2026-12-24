package mpris

import (
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/dbus/dbustest"
)

// Which kinds are asked again and again what they play: not those with nothing to ask, nor one
// over HDMI-CEC, whose adapter it would keep busy.
func TestWhichKindsAreAsked(t *testing.T) {
	for kind, want := range map[string]bool{"lg": true, "samsung": true, "androidtv": true, "toaster": true,
		"chromecast": false, "dlna": false, "cec": false} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			asked, beam := filepath.Join(dir, "asked"), filepath.Join(dir, "beam")
			if err := os.WriteFile(beam, []byte("#!/bin/sh\n: >'"+asked+"'\nexit 1\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			bus := dbustest.Start(t, filepath.Join(dir, "bus"), os.Getenv("RIMOKON_CONTRACT_STRICT") != "")
			t.Setenv("DBUS_SESSION_BUS_ADDRESS", bus.Address)
			ended := make(chan int, 1)
			go func() {
				ended <- Run(nil, Options{Stdout: io.Discard, Stderr: io.Discard, Beam: beam, Cast: beam, Kind: kind})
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
