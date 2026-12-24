package cli

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/schedule"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
	"github.com/eyadsibai/rimokon/core/internal/sim/samsung"
)

// Once it's paired, setup asks a TV that it controls, to learn how to wake it (over loopback an LG
// has no MAC address to learn, so the key that it gives shows it was asked), and notes that an Android
// TV takes Google Cast.
func TestWhatSetupLearnsOfEachKind(t *testing.T) {
	theLG := lgSim(t)
	theSamsung, err := samsung.Start(samsung.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer theSamsung.Close()
	for _, c := range []struct {
		kind, host  string
		asked, cast bool
	}{
		{"lg", theLG.Host(), true, false}, {"samsung", theSamsung.Host(), true, false},
		{"androidtv", "", false, true}, {"chromecast", "", false, false}, {"dlna", "", false, false}, {"cec", "", false, false},
	} {
		setupBox(t, "default = 'box'\n[tv.box]\nkind = '"+c.kind+"'\nhost = '"+c.host+"'\n")
		b := &beam{stdout: io.Discard, stderr: io.Discard}
		if err := b.oncePaired(t.Context(), discover.Device{IP: c.host, Kind: c.kind, Name: "Den", Cast: "id"}, "box"); err != nil {
			t.Fatal(err)
		}
		tv := parseTVConfig(t)
		_, key := pair.Load(pair.Path(c.kind, "box", "client-key"))
		if got := key || tv.Value("mac") != ""; got != c.asked {
			t.Errorf("%s: asked %v, want %v", c.kind, got, c.asked)
		}
		if got := tv.Value("cast") != ""; got != c.cast {
			t.Errorf("%s: noted that it takes Google Cast: %v, want %v", c.kind, got, c.cast)
		}
	}
}

// The inventory asks a TV that has no address only over HDMI-CEC, which needs none: no other
// kind is looked for.
func TestInventoryOfEachKindWithNoAddress(t *testing.T) {
	kinds := append([]string{screenTestDriver("invented-nowhere", func(c device.Config) device.Driver { return invented{c} })}, recordedKinds...)
	for _, kind := range kinds {
		setupBox(t, "")
		asked := filepath.Join(t.TempDir(), "asked")
		if err := os.WriteFile(filepath.Join(os.Getenv("PATH"), "cec-client"), []byte("#!/bin/sh\n: >'"+asked+"'\nexit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		tv := config.NewDict()
		tv.Set("kind", kind)
		row := inventoryRow{ID: "box", Kind: kind}
		row.askTV(t.Context(), tv)
		if _, err := os.Stat(asked); (err == nil) != (kind == "cec") || row.Reachable {
			t.Errorf("%s: asked over HDMI-CEC: %v, reachable %v", kind, err == nil, row.Reachable)
		}
	}
}

// A scheduled off over HDMI-CEC is cec-client's one command (-s), as rimokon off is: it doesn't
// open the adapter to stay.
func TestScheduledOffOverHDMICEC(t *testing.T) {
	setupBox(t, "")
	asked := filepath.Join(t.TempDir(), "asked")
	if err := os.WriteFile(filepath.Join(os.Getenv("PATH"), "cec-client"), []byte("#!/bin/sh\necho \"$1\" >>'"+asked+"'\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	tv := config.NewDict()
	for k, v := range map[string]string{"name": "box", "kind": "cec", "host": "/dev/ttyACM0"} {
		tv.Set(k, v)
	}
	_ = runScheduleAction(t.Context(), tv, schedule.Action{Target: schedule.Target{Type: "tv", Name: "box"}, Command: "off"})
	if said, err := os.ReadFile(asked); err != nil || string(said) != "-s\n" {
		t.Errorf("cec-client was run with %q (%v), want -s, once", said, err)
	}
}
