//go:build linux || darwin

package refusals

import (
	"encoding/json"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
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
		{"commented CEC", `# BEAM_TV_desk="cec auto"`, ""},
		{"another unknown kind", `BEAM_TV_desk="bose 127.250.250.251"`, "bose"},
		{"CEC", `BEAM_TV_desk="cec auto"`, "cec"},
		{"HDMI", "  export BEAM_TV_desk='HDMI'", "cec"},
		{"HDMI CEC", "BEAM_TV_desk=hdmicec", "cec"},
		{"Android TV", `BEAM_TV_desk="androidtv 127.250.250.251"`, "androidtv"},
		{"Android", `BEAM_TV_desk="android 127.250.250.251"`, "androidtv"},
		{"Google TV", `BEAM_TV_desk="GoogleTV 127.250.250.251"`, "androidtv"},
		{"LG", `BEAM_TV_desk="lg 127.250.250.251"`, "lg"},
		{"Samsung", `BEAM_TV_desk="samsung 127.250.250.251"`, "samsung"},
		{"Tizen", "  export BEAM_TV_desk='Tizen 127.250.250.251'", "samsung"},
		{"Samsung TV", "BEAM_TV_desk=samsungtv", "samsung"},
		{"commented Samsung", `# BEAM_TV_desk="samsung 127.250.250.251"`, ""},
		{"DLNA", `BEAM_TV_desk="dlna 127.250.250.251"`, "dlna"},
		{"Other", "BEAM_TV_desk='Other 127.250.250.251'", "dlna"},
		{"Chromecast", `BEAM_TV_desk="chromecast 127.250.250.251"`, "chromecast"},
		{"Nest", `BEAM_TV_desk="Nest 127.250.250.251"`, "chromecast"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := contract.New(t)
			h.Config("BEAM_TV=den", `BEAM_TV_den="bose 127.250.250.250"`, tc.line)
			const refused = "beam: TV 'den' has an unknown kind 'bose' (lg, samsung, androidtv, chromecast, dlna or cec)\n"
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
