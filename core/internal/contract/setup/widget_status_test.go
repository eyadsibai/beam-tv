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
