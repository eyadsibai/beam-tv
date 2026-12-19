package py

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"syscall"
	"testing"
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
		root, ext := Splitext(s)
		fields := Fields(s)
		if fields == nil {
			fields = []string{}
		}
		lines := SplitLines(s)
		if lines == nil {
			lines = []string{}
		}
		got := []any{Strip(s), RStrip(s), fields, lines, Lower(s), Repr(s), ShellQuote(s), DumpsString(s), Quote(s), []string{root, ext}, IsDigits(s)}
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
		if j, err := Join(c[0], c[1]); err == nil {
			joined = j
		}
		if u, err := SplitURL(c[0]); err == nil {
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
			if got := CheckNetloc(host) == nil; got != want {
				t.Errorf("%q: %v, CPython %v", host, got, want)
			}
		}
	}
}

func TestCheckNetloc(t *testing.T) {
	for host, ok := range map[string]bool{"x\uff0fy": false, "a\u2100b": false, "\ufe6bx": false, "b\u00fccher.de": true,
		"tv.local:8080": true, "user@host": true, "": true} {
		if err := CheckNetloc(host); (err == nil) != ok {
			t.Errorf("%q: %v", host, err)
		}
	}
}

func TestDecodeIgnore(t *testing.T) {
	for in, want := range map[string]string{"ok": "ok", "a\xe2\x82b": "ab", "\xff\xfeA\xed\xa0\x80": "A", "\xc3\xa9": "\u00e9"} {
		if got := DecodeIgnore([]byte(in)); got != want {
			t.Errorf("DecodeIgnore(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDigitValue(t *testing.T) {
	for r, want := range map[rune]int{'0': 0, '9': 9, '\u0665': 5, '\u0966': 0, '\U0001D7D9': 1, 'a': -1, '\u00b2': -1} {
		if got := DigitValue(r); got != want {
			t.Errorf("DigitValue(%q) = %d, want %d", r, got, want)
		}
	}
}

// An errno, even ETIMEDOUT, and a failed lookup, even one that timed out, are named as
// Python names them; only a deadline is "timed out".
func TestOSErrorTimeouts(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{&net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ETIMEDOUT)},
			fmt.Sprintf("[Errno %d] %s", int(syscall.ETIMEDOUT), Strerror(syscall.ETIMEDOUT))},
		{&net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)},
			fmt.Sprintf("[Errno %d] %s", int(syscall.ECONNREFUSED), Strerror(syscall.ECONNREFUSED))},
		{&net.OpError{Op: "read", Err: os.ErrDeadlineExceeded}, "timed out"},
	}
	if runtime.GOOS != "darwin" {
		cases = append(cases, struct {
			err  error
			want string
		}{&net.DNSError{IsTimeout: true}, "[Errno -3] Temporary failure in name resolution"})
	}
	for _, c := range cases {
		if got, ok := OSError(c.err); !ok || got != c.want {
			t.Errorf("%v: %q, %v; want %q", c.err, got, ok, c.want)
		}
	}
}

func TestDecodeReplace(t *testing.T) {
	// as Python's errors="replace": one U+FFFD for each bad byte, or for the start of a
	// character that's cut short
	for in, want := range map[string]string{"a\xffb": "a\ufffdb", "\xe2\x82": "\ufffd", "\xe2\x82x": "\ufffdx",
		"\xf0\x9f\x98": "\ufffd", "\xed\xa0\x80": "\ufffd\ufffd\ufffd", "\xc0\xaf": "\ufffd\ufffd",
		"\xe0\x80\x80": "\ufffd\ufffd\ufffd", "\xf4\x90\x80\x80": "\ufffd\ufffd\ufffd\ufffd", "\xc3\xa9\x80": "\u00e9\ufffd"} {
		if got := DecodeReplace([]byte(in)); got != want {
			t.Errorf("DecodeReplace(%q) = %q, want %q", in, got, want)
		}
	}
}
