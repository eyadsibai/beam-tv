package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
)

// A TV that can't be saved isn't half set up: setup says what to add, with the current TV only
// where there's none, and has nothing to put back.
func TestSetupOfATVThatCantBeSaved(t *testing.T) {
	const tvs = "tv = { box = { kind = 'dlna', host = '192.0.2.40' } }\n"
	const line = "[tv.dlna]\nkind = 'dlna'\nhost = '192.0.2.9'\n"
	for conf, add := range map[string]string{tvs: "default = 'dlna'\n" + line, "default = 'box'\n" + tvs: line} {
		setupBox(t, conf, discover.Device{IP: "192.0.2.9", Kind: "dlna", Name: "Bravia", CanCast: true})
		code, _, errs, _ := runBeam(t, "setup")
		if want := "Add this to " + config.ConfigFile() + " yourself, then run rimokon setup again:\n" + add; code != 2 || !strings.HasSuffix(errs, want) {
			t.Errorf("exit %d, stderr %q; want it to end in %q", code, errs, want)
		}
		if strings.Contains(errs, "put the settings back") || configNow(t) != conf {
			t.Errorf("stderr %q, the config %q", errs, configNow(t))
		}
	}
}

// Stopped as the search ends, setup says nothing of what it found, nor of what it didn't.
func TestSetupStoppedAsTheSearchEnds(t *testing.T) {
	const conf = "[speaker.den]\nkind = 'sonos'\nhost = '192.0.2.16'\n"
	for name, found := range map[string][]discover.Device{
		"nothing": nil, "a speaker": {{IP: "192.0.2.17", Kind: "heos", Name: "Kitchen"}},
		"a TV": {{IP: "192.0.2.9", Kind: "dlna", Name: "Bravia", CanCast: true}},
	} {
		setupBox(t, conf)
		ctx, cancel := context.WithCancel(context.Background())
		findDevices = func(context.Context, string, io.Writer) ([]discover.Device, bool, error) {
			cancel()
			return found, false, nil
		}
		var stdout, stderr bytes.Buffer
		b := &beam{stdout: &stdout, stderr: &stderr, undo: &undoable{}}
		if err := b.setUp(ctx, "", false); !errors.Is(err, context.Canceled) {
			t.Errorf("%s: setup returned %v", name, err)
		}
		if stdout.String() != "searching the network for TVs and speakers...\n" || stderr.String() != "" || configNow(t) != conf {
			t.Errorf("%s: stdout %q, stderr %q, the config %q", name, stdout.String(), stderr.String(), configNow(t))
		}
	}
}

// When the settings can't be put back, a new TV is to be taken out, and one set up before is to
// be paired again.
func TestSetupThatCantPutTheSettingsBack(t *testing.T) {
	host := refuseSetupPorts(t, 3001)
	for as, says := range map[string]string{
		"":    "lg may still be there, half set up; to take it out: rimokon forget lg\n",
		"den": "den may have to be paired again: rimokon setup " + host + "\n",
	} {
		conf := ""
		if as != "" {
			conf = "[tv.den]\nkind = 'lg'\nhost = '" + host + "'\nspeaker = 'den'\n"
		}
		setupBox(t, conf)
		var terminal bytes.Buffer
		// While the TV is asked, something else puts a folder where the config was
		stderr := &interruptAt{Writer: &terminal, at: "connecting (", interrupt: func() {
			if err := errors.Join(os.Remove(config.ConfigFile()), os.MkdirAll(filepath.Join(config.ConfigFile(), "taken"), 0o700)); err != nil {
				t.Error(err)
			}
		}}
		b := &beam{stdout: io.Discard, stderr: stderr, undo: &undoable{}}
		if _, err := b.setUpTV(context.Background(), discover.Device{IP: host, Kind: "lg", Name: "Den"}, as, nil); err == nil {
			t.Error("a TV that refuses was set up")
		}
		if got := terminal.String(); !strings.Contains(got, "couldn't put the settings back as they were: ") || !strings.HasSuffix(got, "\n"+says) {
			t.Errorf("saved as %q: the terminal shows %q; want it to end in %q", as, got, says)
		}
	}
}
