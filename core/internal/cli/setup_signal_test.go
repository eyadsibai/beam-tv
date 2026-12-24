package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/sim/atvremote"
)

type interruptAtCode struct {
	bytes.Buffer
	interrupt, notice func()
}

func (w *interruptAtCode) Write(p []byte) (int, error) {
	n, err := w.Buffer.Write(p)
	if string(p) == "code: " {
		w.interrupt()
	}
	if strings.Contains(string(p), "stopping, and putting your settings back") && w.notice != nil {
		w.notice()
	}
	return n, err
}

func TestSetupAnnouncesRollbackWhenPairingCancelsBeforeTheSignalWatcher(t *testing.T) {
	tv, err := atvremote.Start(atvremote.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer tv.Close()
	conf := fmt.Sprintf("[tv.attic]\nkind = 'androidtv'\nhost = '%s'\napi_port = %d\npair_port = %d\nspeaker = 'den'\n", tv.Host(), tv.APIPort(), tv.PairPort())
	setupBox(t, conf)
	t.Setenv("BEAM_TV_KIND", "")
	t.Setenv("BEAM_TV_HOST", "")
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	// A signal cancels pairing before the watcher runs its setup callback. Keep that
	// callback out of the way until the TV's settings are back.
	var staged, atNotice []byte
	var readErr, noticeErr error
	terminal := &interruptAtCode{interrupt: func() {
		staged, readErr = os.ReadFile(config.ConfigFile())
		cancel(gotSignal{syscall.SIGINT})
	}, notice: func() { atNotice, noticeErr = os.ReadFile(config.ConfigFile()) }}
	b := &beam{stdout: io.Discard, stderr: terminal, undo: &undoable{}}
	d := discover.Device{IP: tv.Host(), Kind: "androidtv", Name: tv.Name()}
	if _, err := b.setUpTV(ctx, d, "attic", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("setup returned %v before the code prompt; terminal shows %q", err, terminal.String())
	}
	if readErr != nil || !strings.Contains(string(staged), "default = 'attic'\n") {
		t.Fatalf("the config did not stage the current TV: %q (%v)", staged, readErr)
	}
	if got := configNow(t); got != conf {
		t.Errorf("the config is %q, want %q", got, conf)
	}
	if n := strings.Count(terminal.String(), "\nstopping, and putting your settings back...\n"); n != 1 {
		t.Errorf("said it's stopping %d times: %q", n, terminal.String())
	}
	// Said once the settings are back, after the prompt it stopped at
	if noticeErr != nil || string(atNotice) != conf {
		t.Errorf("said it's stopping with the config %q (%v), want it back as %q", atNotice, noticeErr, conf)
	}
	if !strings.HasSuffix(terminal.String(), "code: \nstopping, and putting your settings back...\n") {
		t.Errorf("the notice isn't last, after the prompt: %q", terminal.String())
	}
}

func TestSetupAnnouncesAnInterruptWhileRestoringAfterAPairingError(t *testing.T) {
	previousTimeout := restoreTime
	t.Cleanup(func() { restoreTime = previousTimeout })
	restoreTime = time.Hour
	var terminal bytes.Buffer
	b := &beam{stdout: io.Discard, stderr: &terminal}
	restoring, release := make(chan struct{}), make(chan struct{})
	result := make(chan int, 1)
	go func() {
		result <- b.withSetupUndo(context.Background(), func(ctx context.Context) int {
			if !b.undo.begin() {
				return 0
			}
			defer b.undo.end()
			// A pairing error is already sending setup down the rollback path.
			b.putBack(func() error {
				close(restoring)
				<-release
				return nil
			}, "attic", "127.0.0.1", false)
			return 1
		})
	}()
	select {
	case <-restoring:
	case code := <-result:
		t.Fatalf("setup returned %d without reaching restore", code)
	}
	t.Cleanup(func() {
		close(release)
		if code := <-result; code != 130 {
			t.Errorf("setup returned %d after the interrupt, want 130", code)
		}
	})
	catchers.Lock()
	var watcher *catching
	for c := range catchers.in {
		watcher = c
	}
	if len(catchers.in) != 1 {
		catchers.Unlock()
		t.Fatal("expected one setup signal watcher")
	}
	handTo(syscall.SIGINT)
	catchers.Unlock()
	<-watcher.read
	if n := strings.Count(terminal.String(), "\nstopping, and putting your settings back...\n"); n != 1 {
		t.Errorf("said it's stopping %d times while restore was active: %q", n, terminal.String())
	}
}
