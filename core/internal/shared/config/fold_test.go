package config

import (
	"encoding/json"
	"os"
	"testing"
)

func TestSlugFoldsAndPicksAccentedNames(t *testing.T) {
	for _, c := range []struct {
		in                         string
		want                       string
		folded, dropped, truncated bool
	}{
		{"den", "den", false, false, false},
		{"Den Screen", "den_screen", false, false, false},
		{"Salon d'été", "salon_d_ete", true, false, false},
		{"Salon d'e\u0301te\u0301", "salon_d_ete", true, false, false}, // NFD
		{"Küche", "kuche", true, false, false},
		{"Straße", "strasse", true, false, false},
		{"Łódź", "lodz", true, false, false},
		{"Ǿ", "o", true, false, false},
		{"Ø\u0301", "o", true, false, false}, // decomposed Ǿ
		{"ŀ ŋ ǽ ſ ƒ", "l_n_ae_s_f", true, false, false},
		{"Ǳ ǉ ǌ ﬁlm ﬂoor", "dz_lj_nj_film_floor", true, false, false},
		{"ＴＶ １２", "tv_12", true, false, false},
		{"📺 tv", "tv", false, true, false},
		{"📺", "", false, true, false},
		{"客厅", "", false, true, false},
		{"غرفة", "", false, true, false},
		{"кухня", "", false, true, false},
		{"!!!", "", false, false, false},
		{"TV 客厅", "tv", false, true, false},
		{"غرفة 1", "1", false, true, false},
		{"Salon d'été 客厅", "salon_d_ete", true, true, false},
		{"a_very_long_living_room_tv", "a_very_long_living_room", false, false, true},
		{"a_very_long_living_room_tv 客厅", "a_very_long_living_room", false, true, true},
	} {
		got, folded, dropped, truncated := SlugInfo(c.in)
		if got != c.want || folded != c.folded || dropped != c.dropped || truncated != c.truncated {
			t.Errorf("SlugInfo(%q) = (%q, folded=%v, dropped=%v, truncated=%v), want (%q, folded=%v, dropped=%v, truncated=%v)",
				c.in, got, folded, dropped, truncated, c.want, c.folded, c.dropped, c.truncated)
		}
		if def := Slug(c.in, "tv"); (c.want != "" && def != c.want) || (c.want == "" && def != "tv") {
			t.Errorf("Slug(%q, \"tv\") = %q", c.in, def)
		}
	}

	// Pick matches accented and fullwidth forms against the folded saved name
	for _, want := range []string{"Küche", "küc", "Salon d'été", "ﬁlm", "ＴＶ"} {
		got, err := Pick(want, []string{"kuche", "salon_d_ete", "film", "tv"}, "TV")
		if err != nil {
			t.Errorf("Pick(%q): %v", want, err)
			continue
		}
		if want == "Küche" || want == "küc" {
			if got != "kuche" {
				t.Errorf("Pick(%q) = %q, want kuche", want, got)
			}
		}
	}

	// TVs saved under the old unfolded slug (e.g. k_che for Küche) still resolve when no folded name matches
	for _, c := range []struct {
		want  string
		names []string
		match string
	}{
		{"Küche", []string{"k_che", "den"}, "k_che"},
		{"Küc", []string{"k_che", "den"}, "k_che"},
		{"Salon d'été", []string{"salon_d_t", "den"}, "salon_d_t"},
		{"Café", []string{"caf", "den"}, "caf"},
		{"Küche", []string{"k_che", "kuche"}, "kuche"}, // folded wins when both exist
		{"k_che", []string{"k_che", "kuche"}, "k_che"}, // exact match still picks old name
	} {
		got, err := Pick(c.want, c.names, "TV")
		if err != nil || got != c.match {
			t.Errorf("Pick(%q, %q) = (%q, %v), want (%q, nil)", c.want, c.names, got, err, c.match)
		}
	}
	if _, err := Pick("Ü", []string{"k_che"}, "TV"); err == nil {
		t.Errorf("Pick(\"Ü\", [k_che]) unexpectedly matched")
	}
	if _, err := Pick("Küche", []string{"k_che", "k_che_2"}, "TV"); err == nil {
		t.Errorf("Pick(\"Küche\", [k_che, k_che_2]) should be ambiguous")
	}
}

// TestSlugMatchesPython checks the former tvcommon.slug result across every BMP code
// point and the multi-character cases. The oracle was recorded before removing tvcommon.py.
func TestSlugMatchesPython(t *testing.T) {
	out, err := os.ReadFile("testdata/slug-python.json")
	if err != nil {
		t.Fatal(err)
	}
	var want struct {
		BMP    map[string]string `json:"bmp"`
		Extras map[string]string `json:"extras"`
	}
	if err := json.Unmarshal(out, &want); err != nil {
		t.Fatal(err)
	}
	for cp := rune(0x0080); cp < 0x10000; cp++ {
		if cp >= 0xD800 && cp <= 0xDFFF {
			continue
		}
		got := Slug("a"+string(cp)+"b", "")
		w, ok := want.BMP[strconvItoa(int(cp))]
		if !ok {
			w = "a_b"
		}
		if got != w {
			t.Errorf("U+%04X (%q): Go=%q Python=%q", cp, string(cp), got, w)
		}
	}
	for s, w := range want.Extras {
		if got := Slug(s, "tv"); got != w {
			t.Errorf("Slug(%q): Go=%q Python=%q", s, got, w)
		}
	}
}

func strconvItoa(n int) string {
	var b [12]byte
	i := len(b)
	for {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
		if n == 0 {
			return string(b[i:])
		}
	}
}
