package apps

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"unicode"
)

// probes are names to find and normalise: every name and ID in the catalog, and some
// that test the edges.
func probes() []string {
	p := []string{"", " ", "netflix", "NETFLIX", "prime  video", "Disney Plus", "disney+", "hbo-max", "Straße",
		"STRASSE", "ΣΊΣΥΦΟΣ", "İstanbul", "ſ", "Ⅻ", "١٢٣", "Apple TV+", "apple tv", "nope", "com.netflix.ninja",
		"3201907018807", "11101200001", "org.tizen.browser", "Internet (browser)", "YouTube Music", "youtube",
		"ﬁ ﬂ ﬀ ﬃ", "ǰ", "ŉ", "ẖẗẘẙẚ", "ᾳ ᾼ ῳ ῼ ᾀ", "\u0345", "ꭰꮿ", "ı I İ", "ΣΣ ς", "Ǆ ǅ ǆ", "ﬆ", "Ⓐ ⓐ", "𐐀", "Spotify™ ①"}
	for _, a := range Catalog {
		p = append(append(append(p, a.Names()...), a.LG...), a.Samsung...)
		if a.AndroidTV != "" {
			p = append(p, a.AndroidTV)
		}
	}
	return p
}

// Find and Norm answer as tvapps.py did, before the Go beam replaced it: testdata/tvapps.json
// has its answers, [name, the label Find found (or null), Norm], for the probes there were then.
func TestAsTvappsAnswered(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "tvapps.json"))
	if err != nil {
		t.Fatal(err)
	}
	var rows [][3]*string
	if err := json.Unmarshal(b, &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) < len(probes())/2 {
		t.Fatalf("only %d answers", len(rows))
	}
	for _, r := range rows {
		q := *r[0]
		var found *string
		if a := Find(q); a != nil {
			found = &a.Label
		}
		if (found == nil) != (r[1] == nil) || found != nil && *found != *r[1] {
			t.Errorf("Find(%q) = %v, tvapps.py found %v", q, deref(found), deref(r[1]))
		}
		if got := Norm(q); got != *r[2] {
			t.Errorf("Norm(%q) = %q, tvapps.py said %q", q, got, *r[2])
		}
	}
}

func deref(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

// Every app has an ID somewhere, and no two names of apps are the same once normalised.
func TestCatalog(t *testing.T) {
	seen := map[string]string{}
	for _, a := range Catalog {
		if len(a.LG) == 0 && len(a.Samsung) == 0 && a.AndroidTV == "" {
			t.Errorf("%s has no ID", a.Label)
		}
		for _, n := range a.Names() {
			if other, ok := seen[Norm(n)]; ok {
				t.Errorf("%q (%s) is %s's name too", n, a.Label, other)
			}
			seen[Norm(n)] = a.Label
		}
	}
	if got := Find("Netflix").Samsung; !reflect.DeepEqual(got, []string{"3201907018807", "11101200001"}) {
		t.Errorf("Netflix's Samsung IDs: %v", got)
	}
}

func TestFind(t *testing.T) {
	for name, want := range map[string]string{"amazon prime": "Prime Video", "3201512006785": "Prime Video",
		"Disney  Plus": "Disney+", "org.tizen.browser": "Internet", "com.dazn": "DAZN"} {
		if a := Find(name); a == nil || a.Label != want {
			t.Errorf("Find(%q) = %v, want %s", name, a, want)
		}
	}
	if a := Find("--"); a != nil {
		t.Errorf("Find of nothing to match: %v", a.Label)
	}
	if ids := Find("YouTube").IDs("samsung"); !reflect.DeepEqual(ids, []string{"111299001912"}) {
		t.Errorf("YouTube's Samsung ID: %v", ids)
	}
}

// pyEveryChar records the independent CPython oracle for tvapps.py's norm. Adjacent
// assigned code points with the same category and answer are grouped into ranges.
// A null answer means the original character; an empty string means it is discarded.
const pyEveryChar = `import json, sys, unicodedata
def norm(text):
    return "".join(c for c in (text or "").casefold() if c.isalnum() or c == "+")
out = []
count = 0
for cp in range(sys.maxunicode + 1):
    cat = unicodedata.category(chr(cp))
    if cat not in ("Cs", "Co", "Cn"):
        want = norm(chr(cp))
        answer = None if want == chr(cp) else want
        count += 1
        if out and out[-1]["end"] == cp - 1 and out[-1]["category"] == cat and out[-1]["answer"] == answer:
            out[-1]["end"] = cp
        else:
            out.append({"start": cp, "end": cp, "category": cat, "answer": answer})
print("{")
print('  "python": ' + json.dumps(sys.version.split()[0]) + ",")
print('  "unicode": ' + json.dumps(unicodedata.unidata_version) + ",")
print('  "count": ' + str(count) + ",")
print('  "ranges": [')
print(",\n".join("    " + json.dumps(span) for span in out))
print("  ]")
print("}")
`

type normOracle struct {
	Python  string `json:"python"`
	Unicode string `json:"unicode"`
	Count   int    `json:"count"`
	Ranges  []struct {
		Start    rune    `json:"start"`
		End      rune    `json:"end"`
		Category string  `json:"category"`
		Answer   *string `json:"answer"`
	} `json:"ranges"`
}

// categories are Unicode's general categories, in a fixed order: never "LC" (Lu, Ll and Lt
// together), which a walk over unicode.Categories would find first half the time.
var categories = []string{"Lu", "Ll", "Lt", "Lm", "Lo", "Mn", "Mc", "Me", "Nd", "Nl", "No", "Pc", "Pd", "Ps",
	"Pe", "Pi", "Pf", "Po", "Sm", "Sc", "Sk", "So", "Zs", "Zl", "Zp", "Cc", "Cf", "Cs", "Co", "Cn"}

// goCategory is r's general category in Go's Unicode, "" when unassigned there.
func goCategory(r rune) string {
	for _, name := range categories {
		if t := unicode.Categories[name]; t != nil && unicode.Is(t, r) {
			return name
		}
	}
	return ""
}

// Norm is what tvapps.py's norm was, Python's casefold and isalnum, for every code point whose
// category Go's Unicode and the recorded Python Unicode agree on (a newer one in either is left
// out). The testdata oracle is captured independently from CPython, so ordinary Go tests need
// no interpreter. To refresh it with the chosen Python version, run from this package:
// BEAM_REFRESH_NORM_ORACLE=1 go test -count=1 -run '^TestNormEveryCodePoint$'
// Refresh casefold.go separately with casefold_gen.py when updating the Unicode table.
func TestNormEveryCodePoint(t *testing.T) {
	path := filepath.Join("testdata", "norm-codepoints.json")
	if os.Getenv("BEAM_REFRESH_NORM_ORACLE") == "1" {
		out, err := exec.Command("python3", "-I", "-c", pyEveryChar).Output()
		if err != nil {
			t.Fatalf("refresh CPython norm oracle: %v", err)
		}
		if err := os.WriteFile(path, out, 0644); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var oracle normOracle
	if err := json.Unmarshal(raw, &oracle); err != nil {
		t.Fatal(err)
	}
	if oracle.Python == "" || oracle.Unicode == "" {
		t.Fatal("missing CPython oracle provenance")
	}
	compared, assigned, bad := 0, 0, 0
	previous := rune(-1)
	for _, span := range oracle.Ranges {
		if span.Start <= previous || span.End < span.Start || span.End > unicode.MaxRune {
			t.Fatalf("invalid or overlapping code point range: %U..%U", span.Start, span.End)
		}
		if span.Category == "Cs" || span.Category == "Co" || span.Category == "Cn" || unicode.Categories[span.Category] == nil {
			t.Fatalf("invalid assigned category %q", span.Category)
		}
		previous = span.End
		assigned += int(span.End-span.Start) + 1
		for r := span.Start; r <= span.End; r++ {
			if goCategory(r) != span.Category {
				continue
			}
			compared++
			want := string(r)
			if span.Answer != nil {
				want = *span.Answer
			}
			if got := Norm(string(r)); got != want {
				bad++
				if bad <= 20 {
					t.Errorf("Norm(%U %q) = %q, Python says %q", r, string(r), got, want)
				}
			}
		}
	}
	if assigned != oracle.Count {
		t.Errorf("oracle contains %d code points, expected %d", assigned, oracle.Count)
	}
	if compared < 100000 {
		t.Errorf("only %d code points compared", compared)
	}
	if bad > 20 {
		t.Errorf("%d mismatches in total", bad)
	}
	t.Logf("CPython %s (Unicode %s), Go Unicode %s: compared %d of %d assigned code points",
		oracle.Python, oracle.Unicode, unicode.Version, compared, assigned)
}
