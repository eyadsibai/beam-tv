package kindtable

import "testing"

func TestTable(t *testing.T) {
	tab := New("lg", "cec", "dlna")
	tab.Add("lg", "lg", "vol", "exit 0\nthe lg says 20, not algae\n\n")
	tab.Add("dlna", "dlna", "vol", "exit 0\nthe dlna says 20, not algae")
	tab.Add("cec", "cec", "vol", "\nno")
	tab.Add("cec", "cec", "off", "")
	want := "vol\n  lg dlna:\n    exit 0\n    the <kind> says 20, not algae\n  cec:\n\n    no\noff\n  cec:\n\n"
	if got := tab.text(); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if d := differ(want, want); d != "" {
		t.Error(d)
	}
	for _, c := range [][3]string{
		{"a\n  x\nb\n  y\n", "a\n  x\nb\n  z\n", "about b:\n got   y\nwant   z"},
		{"a\n  x", "a\n  x\n  y", "about a:\n got (the end)\nwant   y"},
		{"a\n  x\n  y", "a\n  x", "about a:\n got   y\nwant (the end)"},
	} {
		if d := differ(c[0], c[1]); d != c[2] {
			t.Errorf("differ(%q, %q) = %q", c[0], c[1], d)
		}
	}
}
