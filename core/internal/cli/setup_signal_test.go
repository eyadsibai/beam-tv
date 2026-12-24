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

// A signal that comes before the TV is saved leaves the settings alone: there's nothing to put
// back, and nothing that a second signal could interrupt.
func TestSetupStoppedBeforeATVIsSavedDoesntTouchTheSettings(t *testing.T) {
	conf := "[tv.attic]\nkind = 'androidtv'\nhost = '127.250.250.250'\n"
	setupBox(t, conf)
	before, err := os.Stat(config.ConfigFile())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(gotSignal{syscall.SIGINT})
	var terminal bytes.Buffer
	b := &beam{stdout: io.Discard, stderr: &terminal, undo: &undoable{}}
	b.undo.stop(func() {})
	_, err = b.setUpTV(ctx, discover.Device{IP: "127.250.250.250", Kind: "androidtv", Name: "Attic"}, "attic", nil)
	after, statErr := os.Stat(config.ConfigFile())
	if !errors.Is(err, context.Canceled) || statErr != nil || !os.SameFile(before, after) || configNow(t) != conf {
		t.Errorf("setup returned %v; the settings were written again: %v (%v), and are %q", err, !os.SameFile(before, after), statErr, configNow(t))
	}
	if strings.Contains(terminal.String(), "putting your settings back") {
		t.Errorf("the terminal shows %q", terminal.String())
	}
}

// With what reads beam's output gone there's nobody to tell.
func TestSetupThatNobodyReadsSaysNothingOfTheRollback(t *testing.T) {
	host := refuseSetupPorts(t, 3001)
	conf := "[tv.den]\nkind = 'lg'\nhost = '" + host + "'\nspeaker = 'den'\n"
	setupBox(t, conf)
	for sig, says := range map[syscall.Signal]bool{syscall.SIGPIPE: false, syscall.SIGTERM: true} {
		ctx, cancel := context.WithCancelCause(context.Background())
		var terminal bytes.Buffer
		// The signal comes while the TV is asked
		stderr := &interruptAt{Writer: &terminal, at: "connecting (", interrupt: func() { cancel(gotSignal{sig}) }}
		b := &beam{stdout: io.Discard, stderr: stderr, undo: &undoable{}}
		_, err := b.setUpTV(ctx, discover.Device{IP: host, Kind: "lg", Name: "Den"}, "den", nil)
		if err == nil || configNow(t) != conf || strings.Contains(terminal.String(), "putting your settings back") != says {
			t.Errorf("%v: setup returned %v, the config is %q; the terminal shows %q", sig, err, configNow(t), terminal.String())
		}
		cancel(nil)
	}
}

type interruptAt struct {
	io.Writer
	at        string
	interrupt func()
}

func (w *interruptAt) Write(p []byte) (int, error) {
	if strings.Contains(string(p), w.at) {
		w.interrupt()
	}
	return w.Writer.Write(p)
}

// Until a TV's settings are back a second signal waits: only then may it end beam outright.
func TestSetupLetsASecondSignalEndItOnlyOnceTheSettingsAreBack(t *testing.T) {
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
	b := &beam{stdout: io.Discard, undo: &undoable{}}
	var atReset []string
	half := false
	b.stderr = &interruptAtCode{interrupt: func() {
		half = b.undo.stop(func() { atReset = append(atReset, configNow(t)) })
		cancel(gotSignal{syscall.SIGINT})
	}}
	d := discover.Device{IP: tv.Host(), Kind: "androidtv", Name: tv.Name()}
	if _, err := b.setUpTV(ctx, d, "attic", nil); !errors.Is(err, context.Canceled) || !half {
		t.Fatalf("setup returned %v; the TV was half set up at the signal: %v", err, half)
	}
	if len(atReset) != 1 || atReset[0] != conf {
		t.Errorf("a second signal could end beam with the settings at %q; want them back, once, as %q", atReset, conf)
	}
}
