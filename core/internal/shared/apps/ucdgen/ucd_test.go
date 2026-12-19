package ucdgen

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestDefaultFullCasefold(t *testing.T) {
	fold, err := parseCaseFolding(strings.NewReader(`
0041; C; 0061; # A
0049; C; 0069;
0049; T; 0131;
00DF; F; 0073 0073;
0130; F; 0069 0307;
0130; T; 0069;
0345; C; 03B9;
03C2; C; 03C3;
1E9E; F; 0073 0073;
1E9E; S; 00DF;
10400; C; 10428;
`))
	if err != nil {
		t.Fatal(err)
	}
	want := map[rune]string{'A': "a", 'I': "i", 'ß': "ss", 'İ': "i\u0307", '\u0345': "ι", 'ς': "σ", 'ẞ': "ss", '\U00010400': "\U00010428"}
	if !reflect.DeepEqual(fold, want) {
		t.Fatalf("default full fold = %v, want %v", fold, want)
	}
	for _, bad := range []string{
		"0041; C; 0061;\n0041; F; 0062;",
		"0041; X; 0061;",
		"110000; C; 0061;",
		"0041; C; D800;",
		"0041; C; ;",
	} {
		if _, err := parseCaseFolding(strings.NewReader(bad)); err == nil {
			t.Errorf("accepted malformed fold %q", bad)
		}
	}
}

// The record builder is independent of the parser and uses the official field order.
func dataLine(cp, name, category string) string {
	return strings.Join([]string{cp, name, category, "0", "L", "", "", "", "", "N", "", "", "", "", ""}, ";") + "\n"
}

func TestUnicodeDataRanges(t *testing.T) {
	source := dataLine("0041", "A", "Lu") +
		dataLine("4E00", "<CJK, First>", "Lo") +
		dataLine("4E02", "<CJK, Last>", "Lo") +
		dataLine("D800", "<Surrogate, First>", "Cs") +
		dataLine("DBFF", "<Surrogate, Last>", "Cs")
	ranges, err := parseUnicodeData(strings.NewReader(source))
	if err != nil {
		t.Fatal(err)
	}
	for cp, want := range map[rune]string{'A': "Lu", 'B': "", 0x4E00: "Lo", 0x4E01: "Lo", 0x4E02: "Lo", 0x4E03: "", 0xD800: "Cs", 0xDBFF: "Cs"} {
		if got := categoryAt(ranges, cp); got != want {
			t.Errorf("category(%U) = %q, want %q", cp, got, want)
		}
	}
	for _, bad := range []string{
		dataLine("4E00", "<CJK, First>", "Lo"),
		dataLine("4E02", "<CJK, Last>", "Lo"),
		dataLine("4E00", "<CJK, First>", "Lo") + dataLine("4E02", "<Other, Last>", "Lo"),
		dataLine("4E00", "<CJK, First>", "Lo") + dataLine("4E02", "<CJK, Last>", "Lm"),
		dataLine("4E02", "<CJK, First>", "Lo") + dataLine("4E00", "<CJK, Last>", "Lo"),
		dataLine("0041", "A", "ZZ"),
	} {
		if _, err := parseUnicodeData(strings.NewReader(bad)); err == nil {
			t.Errorf("accepted malformed UnicodeData %q", bad)
		}
	}
}

func TestNumericType(t *testing.T) {
	ranges, err := parseNumericType(strings.NewReader(`
4E00 ; Numeric # a Han numeral
00B2 ; Digit
0030..0039 ; Decimal
2160..216B ; Numeric
`))
	if err != nil {
		t.Fatal(err)
	}
	for _, cp := range []rune{'0', '9', '²', 'Ⅻ', '一'} {
		if !numericAt(ranges, cp) {
			t.Errorf("%U wasn't numeric", cp)
		}
	}
	for _, cp := range []rune{'/', ':', 'A', '⦆'} {
		if numericAt(ranges, cp) {
			t.Errorf("%U was numeric", cp)
		}
	}
	for _, bad := range []string{"0039..0030 ; Decimal", "0030..0039 ; Decimal\n0035 ; Numeric", "0030 ; Unknown"} {
		if _, err := parseNumericType(strings.NewReader(bad)); err == nil {
			t.Errorf("accepted malformed numeric type %q", bad)
		}
	}
}

func TestOracleMatchesIndependentCategoryAndFoldRules(t *testing.T) {
	source := dataLine("0021", "EXCLAMATION", "Po") +
		dataLine("002B", "PLUS", "Sm") +
		dataLine("0030", "ZERO", "Nd") +
		dataLine("0041", "A", "Lu") +
		dataLine("0061", "a", "Ll") +
		dataLine("0069", "i", "Ll") +
		dataLine("0073", "s", "Ll") +
		// Synthetic numeric property on punctuation makes the independent
		// numeric property, rather than the category alone, observable.
		dataLine("00A7", "SECTION", "Po") +
		dataLine("00B2", "SUPERSCRIPT TWO", "No") +
		dataLine("00DF", "SHARP S", "Ll") +
		dataLine("0130", "DOTTED I", "Lu") +
		dataLine("0307", "DOT", "Mn") +
		dataLine("0345", "YPOGEGRAMMENI", "Mn") +
		dataLine("03B9", "IOTA", "Ll") +
		dataLine("4E00", "<CJK, First>", "Lo") +
		dataLine("4E02", "<CJK, Last>", "Lo") +
		dataLine("D800", "SURROGATE", "Cs") +
		dataLine("E000", "PRIVATE", "Co") +
		dataLine("E001", "UNASSIGNED", "Cn")
	categories, err := parseUnicodeData(strings.NewReader(source))
	if err != nil {
		t.Fatal(err)
	}
	numeric, err := parseNumericType(strings.NewReader("0030 ; Decimal\n00A7 ; Numeric\n00B2 ; Digit"))
	if err != nil {
		t.Fatal(err)
	}
	fold, err := parseCaseFolding(strings.NewReader("0041; C; 0061;\n00DF; F; 0073 0073;\n0130; F; 0069 0307;\n0345; C; 03B9;"))
	if err != nil {
		t.Fatal(err)
	}
	oracle := makeOracle(fold, categories, numeric)
	want := map[rune]string{
		'!': "", '+': "+", '0': "0", 'A': "a", 'a': "a", 'i': "i", 's': "s", '§': "§", '²': "²", 'ß': "ss",
		'İ': "i", '\u0307': "", '\u0345': "ι", 'ι': "ι", 0x4E00: "一", 0x4E01: "丁", 0x4E02: "丂",
	}
	got := map[rune]string{}
	for _, span := range oracle.Ranges {
		for cp := span.Start; cp <= span.End; cp++ {
			result := string(cp)
			if span.Answer != nil {
				result = *span.Answer
			}
			got[cp] = result
		}
	}
	if oracle.Count != len(want) || !reflect.DeepEqual(got, want) {
		t.Fatalf("oracle has %d rows: %v, want %d: %v", oracle.Count, got, len(want), want)
	}
	last := oracle.Ranges[len(oracle.Ranges)-1]
	if last.Start != 0x4E00 || last.End != 0x4E02 || last.Category != "Lo" || last.Answer != nil {
		t.Fatalf("identity range not compressed: %+v", last)
	}
}

func TestPinnedInputRejectsChangedBytes(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "input.txt")
	data := []byte("official fixture\n")
	if err := os.WriteFile(name, data, 0600); err != nil {
		t.Fatal(err)
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	got, err := readPinned(name, hash)
	if err != nil || string(got) != string(data) {
		t.Fatalf("readPinned = %q, %v", got, err)
	}
	if err := os.WriteFile(name, []byte("changed\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readPinned(name, hash); err == nil {
		t.Fatal("accepted bytes not matching the pin")
	}
}

func TestHistoricalOracleComparison(t *testing.T) {
	const honest = `{"python":"3.14.10","unicode":"16.0.0","count":2,"ranges":[{"start":65,"end":65,"category":"Lu","answer":"a"},{"start":97,"end":97,"category":"Ll","answer":null}]}`
	fold, _ := parseCaseFolding(strings.NewReader("0041; C; 0061;"))
	categories, _ := parseUnicodeData(strings.NewReader(dataLine("0041", "A", "Lu") + dataLine("0061", "a", "Ll")))
	generated := makeOracle(fold, categories, nil)
	if err := verifyHistorical([]byte(honest), generated); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		strings.Replace(honest, `"answer":"a"`, `"answer":"b"`, 1),
		strings.Replace(honest, `"answer":null`, `"answer":""`, 1),
		strings.Replace(honest, `"count":2`, `"count":1`, 1),
		strings.Replace(honest, `"category":"Lu"`, `"category":"Ll"`, 1),
		strings.Replace(honest, `"unicode":"16.0.0"`, `"unicode":"17.0.0"`, 1),
	} {
		if err := verifyHistorical([]byte(bad), generated); err == nil {
			t.Errorf("accepted divergent historical oracle: %s", bad)
		}
	}
}

func TestCasefoldSource(t *testing.T) {
	code, err := casefoldSource(map[rune]string{'ß': "ss", 'A': "a", '\U00010400': "\U00010428"})
	if err != nil {
		t.Fatal(err)
	}
	const want = `// Code generated by ucdgen from Unicode 16.0.0 CaseFolding.txt; DO NOT EDIT.

package apps

// casefold is str.casefold for every code point it changes.
var casefold = map[rune]string{
	0x0041:  "\u0061",
	0x00DF:  "\u0073\u0073",
	0x10400: "\U00010428",
}
`
	if string(code) != want {
		t.Fatalf("generated source:\n%s\nwant:\n%s", code, want)
	}
}

func TestRunRejectsTamperedInputBeforeWriting(t *testing.T) {
	dir := t.TempDir()
	output := filepath.Join(dir, "candidates")
	if err := os.WriteFile(filepath.Join(dir, "CaseFolding.txt"), []byte("0041; C; 0061;\n"), 0600); err != nil {
		t.Fatal(err)
	}
	err := Run([]string{"-ucd-dir", dir, "-out-dir", output}, &strings.Builder{}, &strings.Builder{})
	if err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("tampered input: %v", err)
	}
	if _, err := os.Stat(output); !os.IsNotExist(err) {
		t.Fatalf("tampered input created candidates: %v", err)
	}
}
