//go:build linux || darwin

package refusals

import (
	"encoding/json"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// The kind of another configured TV must not decide how a command for the
// selected TV is handled. The old Bash hand-over matrix tested eligibility
// based on the whole config; this contract pins the public refusal and alias
// interpretation irrespective of which other profiles are present.
func TestSelectedKindIsIndependentOfOtherProfiles(t *testing.T) {
	for _, tc := range []struct {
		name, line, kind string
	}{
		{"alone", "", ""},
		{"commented CEC", "# [tv.desk]\n# kind = 'cec'\n# host = 'auto'\n", ""},
		{"another unknown kind", "[tv.desk]\nkind = 'bose'\nhost = '127.250.250.251'\n", "bose"},
		{"CEC", "[tv.desk]\nkind = 'cec'\nhost = 'auto'\n", "cec"},
		{"HDMI", "[tv.desk]\nkind = 'HDMI'\n", "cec"},
		{"HDMI CEC", "[tv.desk]\nkind = 'hdmicec'\n", "cec"},
		{"Android TV", "[tv.desk]\nkind = 'androidtv'\nhost = '127.250.250.251'\n", "androidtv"},
		{"Android", "[tv.desk]\nkind = 'android'\nhost = '127.250.250.251'\n", "androidtv"},
		{"Google TV", "[tv.desk]\nkind = 'GoogleTV'\nhost = '127.250.250.251'\n", "androidtv"},
		{"LG", "[tv.desk]\nkind = 'lg'\nhost = '127.250.250.251'\n", "lg"},
		{"Samsung", "[tv.desk]\nkind = 'samsung'\nhost = '127.250.250.251'\n", "samsung"},
		{"Tizen", "[tv.desk]\nkind = 'Tizen'\nhost = '127.250.250.251'\n", "samsung"},
		{"Samsung TV", "[tv.desk]\nkind = 'samsungtv'\n", "samsung"},
		{"commented Samsung", "# [tv.desk]\n# kind = 'samsung'\n# host = '127.250.250.251'\n", ""},
		{"DLNA", "[tv.desk]\nkind = 'dlna'\nhost = '127.250.250.251'\n", "dlna"},
		{"Other", "[tv.desk]\nkind = 'Other'\nhost = '127.250.250.251'\n", "dlna"},
		{"Chromecast", "[tv.desk]\nkind = 'chromecast'\nhost = '127.250.250.251'\n", "chromecast"},
		{"Nest", "[tv.desk]\nkind = 'Nest'\nhost = '127.250.250.251'\n", "chromecast"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := contract.New(t)
			h.ConfigTOML("default = 'den'\n[tv.den]\nkind = 'bose'\nhost = '127.250.250.250'\n" + tc.line)
			const refused = "beam: TV 'den' has an unknown kind 'bose' (lg, samsung, androidtv, roku, chromecast, dlna or cec)\n"
			h.Beam("tv", "vol").Want(1, "", refused)

			r := h.Beam("tvs", "--json")
			var got []struct {
				Name    string `json:"name"`
				Kind    string `json:"kind"`
				Current bool   `json:"current"`
			}
			if r.Code != 0 || r.Err != "" {
				t.Fatalf("beam tvs: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
			}
			if err := json.Unmarshal([]byte(r.Out), &got); err != nil {
				t.Fatal(err)
			}
			wantCount := 1
			if tc.kind != "" {
				wantCount++
			}
			if len(got) != wantCount || got[0].Name != "den" || got[0].Kind != "bose" || !got[0].Current {
				t.Fatalf("TV list %+v, want %d profiles with den as current", got, wantCount)
			}
			if tc.kind != "" && (got[1].Name != "desk" || got[1].Kind != tc.kind || got[1].Current) {
				t.Errorf("desk: %+v, want kind %q and not current", got[1], tc.kind)
			}
			// Explicitly selecting den, using the TV tool without a subcommand,
			// or turning it on/off all resolve the selected kind first as well.
			if tc.kind == "lg" {
				for _, args := range [][]string{{"-t", "den", "tv", "find"}, {"tv"}, {"tv", "on"}, {"tv", "off"}} {
					h.Beam(args...).Want(1, "", refused)
				}
			}
		})
	}
}
