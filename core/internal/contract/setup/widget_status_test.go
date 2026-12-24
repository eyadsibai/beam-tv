//go:build linux || darwin

package setup

import (
	"os"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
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

func TestWidgetMigrateContinuesAfterOfflinePluginAdd(t *testing.T) {
	const old = `{"bar":{"layout":{"left":[{"id":"eyad.beam","mediaKeys":false}]}}}`
	const migrated = `eyad.rimokon`
	for _, tc := range []struct {
		name, manifest, diagnostic string
		wantSuccess                bool
	}{
		{"installed but shell offline", `{"id":"eyad.rimokon"}`, "omarchy-shell is not running", true},
		{"installed but rescan failed", `{"id":"eyad.rimokon"}`, "omarchy-shell is not responding", false},
		{"missing manifest", "", "omarchy-shell is not running", false},
		{"wrong manifest", `{"id":"eyad.beam"}`, "omarchy-shell is not running", false},
		{"different final error", `{"id":"eyad.rimokon"}`, "omarchy-shell is not running\nclone failed", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := contract.New(t)
			h.ConfigTOML(`invalid = [`)
			layout := ".config/omarchy/shell.json"
			if err := os.MkdirAll(h.Path(".config/omarchy"), 0700); err != nil {
				t.Fatal(err)
			}
			h.File(layout, old, 0600)
			h.Stub("omarchy", `test "$*" = 'plugin add https://github.com/eyadsibai/omarchy-rimokon-plugin --yes' || exit 99
echo add >> "$HOME/adds"
mkdir -p "$HOME/.config/omarchy/plugins/eyad.rimokon"
printf '%s' '`+tc.manifest+`' > "$HOME/.config/omarchy/plugins/eyad.rimokon/manifest.json"
printf '%s\n' '`+tc.diagnostic+`' >&2
exit 1`)
			h.Stub("omarchy-shell", `test "$*" = 'shell rescanPlugins' || exit 99
echo 'omarchy-shell is not running' >&2
exit 1`)
			r := h.Beam("--widget-migrate")
			if (r.Code == 0) != tc.wantSuccess {
				t.Errorf("exit %d, want success=%t: %s", r.Code, tc.wantSuccess, r.Err)
			}
			raw, err := os.ReadFile(h.Path(layout))
			if err != nil {
				t.Fatal(err)
			}
			if !tc.wantSuccess {
				if string(raw) != old {
					t.Errorf("failed add changed layout: %s", raw)
				}
				return
			}
			if !strings.Contains(string(raw), migrated) || strings.Contains(string(raw), "eyad.beam") || !strings.Contains(string(raw), `"mediaKeys": false`) {
				t.Errorf("offline migration lost the slot or settings: %s", raw)
			}
			h.Beam("--widget-migrate").Want(0, "Rimokon widget is installed; existing bar settings kept.\n", "")
			if adds, err := os.ReadFile(h.Path("adds")); err != nil || string(adds) != "add\n" {
				t.Errorf("reinstalled on rerun: %q (%v)", adds, err)
			}
		})
	}
}

// With no widget on the bar there's no place or setting to keep: the command says so, and how to
// put the new one there. An old widget that was switched off is not switched on.
func TestWidgetMigrateSaysWhenNothingIsOnTheBar(t *testing.T) {
	const (
		notOnBar = "Rimokon widget is installed, but it isn't on the bar. To put it there: omarchy plugin enable eyad.rimokon\n"
		stopped  = "Rimokon widget is installed, but it isn't on the bar. Start Omarchy's shell, then run: omarchy plugin enable eyad.rimokon\n"
		kept     = "Rimokon widget is installed; existing bar settings kept.\n"
		offline  = `echo 'omarchy-shell is not running' >&2; exit 1`
	)
	online := `case "$*" in 'shell rescanPlugins') ;; 'shell listShellConfig') cat "$HOME/layout.json";; *) exit 99;; esac`
	for _, tc := range []struct{ name, list, layout, shell, want string }{
		{"no widget", `[{"id":"eyad.rimokon","enabled":false}]`, `{"bar":{"layout":{"left":[{"id":"clock"}]}}}`, online, notOnBar},
		{"old one switched off", `[{"id":"eyad.beam","enabled":false},{"id":"eyad.rimokon","enabled":false}]`, `{"bar":{"layout":{"left":[{"id":"clock"}]}}}`, online, notOnBar},
		{"already moved", `[{"id":"eyad.rimokon","enabled":true}]`, `{"bar":{"layout":{"left":[{"id":"eyad.rimokon"}]}}}`, online, kept},
		{"shell stopped, none saved", "", "", offline, stopped},
		{"shell stopped, not in the layout", "", `{"bar":{"layout":{"left":[{"id":"clock"}]}}}`, offline, stopped},
		{"shell stopped, already moved", "", `{"bar":{"layout":{"left":["eyad.rimokon"]}}}`, offline, kept},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := contract.New(t)
			h.File("layout.json", tc.layout, 0600)
			if err := os.MkdirAll(h.Path(".config/omarchy/plugins/eyad.rimokon"), 0700); err != nil {
				t.Fatal(err)
			}
			h.File(".config/omarchy/plugins/eyad.rimokon/manifest.json", `{"id":"eyad.rimokon"}`, 0600)
			if tc.layout != "" {
				h.File(".config/omarchy/shell.json", tc.layout, 0600)
			}
			h.Stub("omarchy", `test "$*" = 'plugin list --json' || { echo "$*" >> "$HOME/changes"; exit 99; }; printf '%s\n' '`+tc.list+`'`)
			h.Stub("omarchy-shell", tc.shell)
			h.Beam("--widget-migrate").Want(0, tc.want, "")
			if changes, err := os.ReadFile(h.Path("changes")); !os.IsNotExist(err) {
				t.Errorf("changed the plugins: %q (%v)", changes, err)
			}
		})
	}
}
