//go:build linux || darwin

package setup

import (
	"os"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestInstallerWidgetStatus(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		code int
	}{
		{"enabled", `[{"id":"eyad.beam","enabled":true}]`, 0},
		{"enabled by state", `[{"id":"eyad.beam","state":"enabled"}]`, 0},
		{"disabled", `[{"id":"eyad.beam","enabled":false}]`, 1},
		{"absent", `[{"id":"another","enabled":true}]`, 1},
		{"empty", `[]`, 1},
		{"invalid", `not JSON`, 2},
		{"null", `null`, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := contract.New(t)
			h.ConfigTOML(`touch "$HOME/ran"`)
			h.Stub("omarchy", `test "$*" = 'plugin list --json' || exit 99; printf '%s\n' '`+tc.body+`'`)
			h.Beam("--widget-status").Want(tc.code, "", "")
			if _, err := os.Stat(h.Path("ran")); !os.IsNotExist(err) {
				t.Errorf("widget status ran settings: %v", err)
			}
		})
	}
	h := contract.New(t)
	h.Stub("omarchy", "exit 9")
	h.Beam("--widget-status").Want(2, "", "")
}

func TestWidgetBridgePrefersEnabledPlugin(t *testing.T) {
	for _, tc := range []struct{ name, list, want string }{
		{"old only", `[{"id":"eyad.beam","enabled":true}]`, "eyad.beam"},
		{"new only", `[{"id":"eyad.rimokon","enabled":true}]`, "eyad.rimokon"},
		{"both active", `[{"id":"eyad.beam","enabled":true},{"id":"eyad.rimokon","state":"enabled"}]`, "eyad.rimokon"},
		{"old still active", `[{"id":"eyad.rimokon","enabled":false},{"id":"eyad.beam","enabled":true}]`, "eyad.beam"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := contract.New(t)
			h.ConfigTOML(`invalid = [`)
			h.Stub("omarchy", `test "$*" = 'plugin list --json' || exit 99; printf '%s\n' '`+tc.list+`'`)
			h.Beam("--widget-status").Want(0, "", "")
			h.Beam("--widget-status", "id").Want(0, tc.want+"\n", "")
		})
	}
}

func TestWidgetMigrateAddsNewMirrorBeforeReplacingSlot(t *testing.T) {
	h := contract.New(t)
	h.ConfigTOML(`invalid = [`)
	const old = `{"version":1,"bar":{"layout":{"left":[{"id":"clock"},{"id":"eyad.beam","mediaKeys":false},{"id":"volume"}]}}}`
	const renamed = `{"version":1,"bar":{"layout":{"left":[{"id":"clock"},{"id":"eyad.rimokon","mediaKeys":false},{"id":"volume"}]}}}`
	h.File("layout.json", old, 0600)
	h.Stub("omarchy", `case "$*" in
 'plugin add https://github.com/eyadsibai/omarchy-rimokon-plugin --yes')
   mkdir -p "$HOME/.config/omarchy/plugins/eyad.rimokon"
   echo '{"id":"eyad.rimokon"}' > "$HOME/.config/omarchy/plugins/eyad.rimokon/manifest.json"
   echo add >> "$HOME/changes";;
 'plugin list --json')
   test -f "$HOME/.config/omarchy/plugins/eyad.rimokon/manifest.json" || exit 99
   if grep -q eyad.beam "$HOME/layout.json"; then echo '[{"id":"eyad.beam","enabled":true},{"id":"eyad.rimokon","enabled":false}]'; else echo '[{"id":"eyad.beam","enabled":false},{"id":"eyad.rimokon","enabled":true}]'; fi;;
 'bar set eyad.beam id eyad.rimokon')
   echo replace >> "$HOME/changes"
   printf '%s' '`+renamed+`' > "$HOME/layout.json";;
 *) exit 99;; esac`)
	h.Stub("omarchy-shell", `case "$*" in 'shell rescanPlugins') echo rescan >> "$HOME/changes";; 'shell listShellConfig') cat "$HOME/layout.json";; *) exit 99;; esac`)
	h.Beam("--widget-migrate").Want(0, "Rimokon widget is installed; existing bar settings kept.\n", "")
	if data, err := os.ReadFile(h.Path("layout.json")); err != nil || string(data) != renamed {
		t.Fatalf("layout %q (%v)", data, err)
	}
	if data, err := os.ReadFile(h.Path("changes")); err != nil || string(data) != "add\nrescan\nreplace\n" {
		t.Errorf("migration order %q (%v)", data, err)
	}
	// Both installation and placement are idempotent.
	h.Beam("--widget-migrate").Want(0, "Rimokon widget is installed; existing bar settings kept.\n", "")
	if data, err := os.ReadFile(h.Path("changes")); err != nil || string(data) != "add\nrescan\nreplace\nrescan\n" {
		t.Errorf("rerun %q (%v)", data, err)
	}
}
