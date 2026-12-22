package cli

import (
	"context"
	"io"
	"os"
	"testing"
	"unicode"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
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
