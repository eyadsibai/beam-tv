package py

import (
	"testing"
	"unicode"
)

func TestInt(t *testing.T) {
	long := ""
	for range MaxIntDigits {
		long += "1"
	}
	for in, want := range map[string]string{"0": "0", "-0": "0", " 42\t": "42", "+5": "5", "-7": "-7", "4_2": "42", "４２": "42",
		"007": "7", long: long} {
		if n, ok := Int(in); !ok || n.String() != want {
			t.Errorf("Int(%.20q) = %v %v, want %.20s", in, n, ok, want)
		}
	}
	for _, in := range []string{"", " ", "-", "+-5", "_4", "4_", "4__2", "1.5", "1e3", "0x5", "²", "- 5", long + "1",
		"\x1c3", "3\x1f", " \x1d3 ", "3\x1e4"} {
		if n, ok := Int(in); ok {
			t.Errorf("Int(%.20q) = %v, want none", in, n)
		}
	}
}

func TestUnquote(t *testing.T) {
	for in, want := range map[string]string{"plain é": "plain é", "a%26b%3Dc%25d": "a&b=c%d", "%C3%A9%E2%82": "é�",
		"%zz%4%": "%zz%4%", "a%4": "a%4", "%4z": "%4z", "%z4": "%z4", "xab": "xab", "%00%0F%FF": "\x00\x0f\ufffd", "%41%5a%7A": "AZz", "é%c3%a9": "éé", "%ff%fe": "��", "%e2é%82%ac": "�é��"} {
		if got := Unquote(in); got != want {
			t.Errorf("Unquote(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestIntSpaces: the space around a number that int() takes, every code point of it, as
// Python 3.14's int(c + "1" + c) has it. str.strip() takes \x1c-\x1f as well, and int()
// refuses them (#321).
func TestIntSpaces(t *testing.T) {
	takes := map[rune]bool{0x85: true, 0xa0: true, 0x1680: true, 0x2028: true, 0x2029: true, 0x202f: true, 0x205f: true, 0x3000: true}
	for _, r := range "\t\n\v\f\r " {
		takes[r] = true
	}
	for r := rune(0x2000); r <= 0x200a; r++ {
		takes[r] = true
	}
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if r >= 0xd800 && r <= 0xdfff { // no string holds one
			continue
		}
		c := string(r)
		n, ok := Int(c + "1" + c)
		if got := ok && n.Int64() == 1; got != takes[r] {
			t.Errorf("Int(%q + 1 + itself) = %v %v, want it taken: %v", c, n, ok, takes[r])
		}
		if r >= 0x1c && r <= 0x1f {
			for _, in := range []string{c + "1", "1" + c, c + " 1", " 1" + c} {
				if n, ok := Int(in); ok {
					t.Errorf("Int(%q) = %v, want none", in, n)
				}
			}
		}
	}
}
