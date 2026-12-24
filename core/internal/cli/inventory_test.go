package cli

import (
	"context"
	"io"
	"os"
	"testing"
	"time"
	"unicode"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

func TestInventorySanitizesDeviceFields(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	row := inventoryRow{}
	row.observe(device.Inventory{
		Reachable: true,
		Power:     "Active\x1b[31m",
		App:       "\nYouTube\u202e\t",
		Playback:  "\x00\x1b",
	})
	for label, value := range map[string]*string{"power": row.Power, "app": row.App, "playback": row.Playback} {
		if value != nil {
			for _, r := range *value {
				if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
					t.Errorf("%s contains a control character: %q", label, *value)
				}
			}
		}
	}
	if row.App == nil || *row.App != "YouTube" || row.Playback != nil || row.On != nil {
		t.Fatal("inventory retained an empty or invalid observation")
	}
}

func TestInventoryPreservesProcessSelection(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	environment := config.NewDict()
	for _, key := range []string{"BEAM_TV", "BEAM_SPEAKER", "BEAM_SONOS", "BEAM_TV_KIND", "BEAM_TV_HOST", "LGTV_HOST", "SAMSUNGTV_HOST", "ANDROIDTV_HOST", "CAST_HOST", "CECTV_ADAPTER"} {
		t.Setenv(key, "original")
		environment.Set(key, "settings")
	}
	b := beam{settings: config.NewDict(), stdout: io.Discard, stderr: io.Discard}
	if code := b.inventory(context.Background(), []string{"status", "--all", "--json"}, environment); code != 0 {
		t.Fatalf("inventory exited %d", code)
	}
	for _, key := range environment.Keys() {
		if os.Getenv(key) != "original" {
			t.Errorf("inventory changed the process selection: %s", key)
		}
	}
}

func TestInventoryTableWords(t *testing.T) {
	for raw, want := range map[string]string{
		"PLAYING": "playing", "PAUSED_PLAYBACK": "paused", "STOPPED": "stopped",
		"NO_MEDIA_PRESENT": "nothing playing", "TRANSITIONING": "starting",
		"UNKNOWN": "-", "": "-", "UNRECOGNIZED": "-",
	} {
		if got := inventoryPlayback(raw); got != want {
			t.Errorf("playback %q: got %q, want %q", raw, got, want)
		}
	}
}

func TestInventoryTableUsesLocalCalendarDays(t *testing.T) {
	// UTC dates alone would put both the first two observations yesterday.
	local := time.FixedZone("local", 3*60*60)
	now := time.Date(2026, 1, 1, 10, 42, 0, 0, local)
	for utc, want := range map[string]string{
		"2025-12-31T22:12:13Z": "01:12",
		"2025-12-31T19:10:00Z": "yesterday 22:10",
		"2025-12-30T20:00:00Z": "2025-12-30",
	} {
		seen, err := time.Parse(time.RFC3339, utc)
		if err != nil {
			t.Fatal(err)
		}
		if got := inventorySeen(seen, now); got != want {
			t.Errorf("seen %s: got %q, want %q", utc, got, want)
		}
	}
}
