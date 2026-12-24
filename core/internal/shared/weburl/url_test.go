package weburl

import "testing"

func TestCheckNetloc(t *testing.T) {
	for host, ok := range map[string]bool{"x\uff0fy": false, "a\u2100b": false, "\ufe6bx": false, "b\u00fccher.de": true,
		"tv.local:8080": true, "user@host": true, "": true} {
		if err := CheckNetloc(host); (err == nil) != ok {
			t.Errorf("%q: %v", host, err)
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
