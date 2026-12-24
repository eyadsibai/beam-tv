// The CPython transcript holds textfmt, jsonv and weburl to the same recorded results, so
// their checks against it are here together, outside the three packages.
package textfmt_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/shared/jsonv"
	"github.com/eyadsibai/rimokon/core/internal/shared/textfmt"
	"github.com/eyadsibai/rimokon/core/internal/shared/weburl"
)

// The frozen inputs and expected results are the independent CPython transcript from
// the former live comparisons. The netloc section encodes every non-ASCII Unicode
// scalar and its Boolean result compactly, with the rejected scalars listed explicitly.
type cpythonOracle struct {
	SourceCommit string `json:"source_commit"`
	Oracle       struct {
		Implementation string
		Version        string
		UnicodeVersion string `json:"unicode_version"`
	}
	Text struct {
		Inputs   []string
		Expected [][]any
	}
	URL struct {
		Inputs   [][2]string
		Expected [][]any
	}
	Values struct {
		Inputs   []string
		Expected [][]any
	}
	Netloc struct {
		Input struct {
			Prefix, Suffix string
			Ranges         [][2]rune `json:"rune_ranges_inclusive"`
		}
		CaseCount int `json:"case_count"`
		Expected  struct {
			Default  bool
			Rejected []rune `json:"rejected_codepoints"`
		}
	}
}

func readCPythonOracle(t *testing.T) cpythonOracle {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "cpython-helpers.json"))
	if err != nil {
		t.Fatal(err)
	}
	var o cpythonOracle
	if err := json.Unmarshal(b, &o); err != nil {
		t.Fatal(err)
	}
	if o.SourceCommit == "" || o.Oracle.Implementation != "CPython" || o.Oracle.Version == "" || o.Oracle.UnicodeVersion == "" {
		t.Fatal("missing CPython oracle provenance")
	}
	return o
}

// compareCPython uses the same JSON-normalized comparison as the live tests did, keeping
// each string result and the null/empty-list distinction exact.
func compareCPython(t *testing.T, input, got any, want []any) {
	t.Helper()
	gotJSON, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var g []any
	if err := json.Unmarshal(gotJSON, &g); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(g, want) {
		t.Errorf("%q:\n go     %v\n CPython %v", input, g, want)
	}
}

func TestTextHelpersMatchPython(t *testing.T) {
	o := readCPythonOracle(t).Text
	if len(o.Inputs) == 0 || len(o.Inputs) != len(o.Expected) {
		t.Fatal("incomplete CPython text transcript")
	}
	for i, s := range o.Inputs {
		root, ext := textfmt.Splitext(s)
		fields := textfmt.Fields(s)
		if fields == nil {
			fields = []string{}
		}
		lines := textfmt.SplitLines(s)
		if lines == nil {
			lines = []string{}
		}
		got := []any{textfmt.Strip(s), textfmt.RStrip(s), fields, lines, textfmt.Lower(s), textfmt.Repr(s), textfmt.ShellQuote(s), jsonv.DumpsString(s), weburl.Quote(s), []string{root, ext}, textfmt.IsDigits(s)}
		compareCPython(t, s, got, o.Expected[i])
	}
}

func TestURLHelpersMatchPython(t *testing.T) {
	o := readCPythonOracle(t).URL
	if len(o.Inputs) == 0 || len(o.Inputs) != len(o.Expected) {
		t.Fatal("incomplete CPython URL transcript")
	}
	for i, c := range o.Inputs {
		var joined, split any
		if j, err := weburl.Join(c[0], c[1]); err == nil {
			joined = j
		}
		if u, err := weburl.SplitURL(c[0]); err == nil {
			split = []any{u.Scheme, u.Netloc, u.Path, u.Query, u.Fragment, u.Hostname()}
		}
		compareCPython(t, c, []any{joined, split}, o.Expected[i])
	}
}

// Every non-ASCII Unicode scalar in a host, as CPython's urlsplit takes it.
func TestCheckNetlocMatchesPython(t *testing.T) {
	o := readCPythonOracle(t).Netloc
	ranges := [][2]rune{{0x80, 0xd7ff}, {0xe000, 0x10ffff}}
	const count = 0x110000 - 0x80 - (0xe000 - 0xd800)
	if o.Input.Prefix != "a" || o.Input.Suffix != "b" || !reflect.DeepEqual(o.Input.Ranges, ranges) || o.CaseCount != count || !o.Expected.Default {
		t.Fatal("incomplete CPython netloc transcript")
	}
	rejected := make(map[rune]bool, len(o.Expected.Rejected))
	var previous rune
	for _, r := range o.Expected.Rejected {
		if r <= previous || r < 0x80 || r > 0x10ffff || r >= 0xd800 && r <= 0xdfff {
			t.Fatalf("invalid rejected scalar %U", r)
		}
		rejected[r] = true
		previous = r
	}
	for _, interval := range o.Input.Ranges {
		for c := interval[0]; c <= interval[1]; c++ {
			host := o.Input.Prefix + string(c) + o.Input.Suffix
			want := !rejected[c]
			if got := weburl.CheckNetloc(host) == nil; got != want {
				t.Errorf("%q: %v, CPython %v", host, got, want)
			}
		}
	}
}

// JSON read as Python's json.loads reads it, and printed back as str(), repr() and
// json.dumps (with and without ensure_ascii) print it: held to the recorded CPython transcript.
func TestValuesMatchPython(t *testing.T) {
	o := readCPythonOracle(t).Values
	if len(o.Inputs) == 0 || len(o.Inputs) != len(o.Expected) {
		t.Fatal("incomplete CPython value transcript")
	}
	for i, d := range o.Inputs {
		v, err := jsonv.Load([]byte(d))
		if err != nil {
			t.Errorf("%s: %v", d, err)
			continue
		}
		got := []any{jsonv.Str(v), jsonv.Repr(v), jsonv.Dumps(v, true), jsonv.Dumps(v, false), jsonv.Truthy(v)}
		compareCPython(t, d, got, o.Expected[i])
	}
}
