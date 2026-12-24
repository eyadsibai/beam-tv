package cli

import "testing"

// Only an LG TV is looked for, and HDMI-CEC has no address: any other TV without one can't be
// asked, unless its kind's variable gives one.
func TestWhatHasNoAddress(t *testing.T) {
	variables := []string{"LGTV_HOST", "SAMSUNGTV_HOST", "ANDROIDTV_HOST", "CAST_HOST", "CECTV_ADAPTER"}
	for kind, itsOwn := range map[string]string{"samsung": "SAMSUNGTV_HOST", "androidtv": "ANDROIDTV_HOST",
		"chromecast": "CAST_HOST", "dlna": "CAST_HOST", "lg": "", "cec": ""} {
		t.Run(kind, func(t *testing.T) {
			sandbox(t, "[tv.den]\nkind = '"+kind+"'\n[tv.attic]\nkind = '"+kind+"'\nhost = '127.250.250.250'\n")
			for _, v := range variables {
				t.Setenv(v, "")
			}
			b := &beam{}
			always := itsOwn == ""
			if got := b.hasAddress("den"); got != always {
				t.Errorf("with no address: %v", got)
			}
			if !b.hasAddress("attic") || !b.hasAddress("gone") {
				t.Error("one with an address, or one that isn't set up, has none")
			}
			for _, v := range variables {
				t.Setenv(v, "127.250.250.251")
				if got, want := b.hasAddress("den"), always || v == itsOwn; got != want {
					t.Errorf("with %s: %v, want %v", v, got, want)
				}
				t.Setenv(v, "")
			}
		})
	}
}
