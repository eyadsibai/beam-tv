package py

import "testing"

func TestInt(t *testing.T) {
	long := ""
	for range MaxIntDigits {
		long += "1"
	}
	for in, want := range map[string]string{"0": "0", "-0": "0", " 42\t": "42", "+5": "5", "-7": "-7", "4_2": "42", "４２": "42",
		"007": "7", "\x1c3": "3", long: long} {
		if n, ok := Int(in); !ok || n.String() != want {
			t.Errorf("Int(%.20q) = %v %v, want %.20s", in, n, ok, want)
		}
	}
	for _, in := range []string{"", " ", "-", "+-5", "_4", "4_", "4__2", "1.5", "1e3", "0x5", "²", "- 5", long + "1"} {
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
