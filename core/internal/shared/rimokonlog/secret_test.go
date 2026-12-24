package rimokonlog

import (
	"bytes"
	"testing"
)

// A noted secret, saved or not, is in nothing said on stderr, kept for the log, or redacted
// for it, wherever in the text it is; too short a one would take out ordinary words.
func TestNotedSecrets(t *testing.T) {
	t.Cleanup(func() { noted, notedHidden = nil, nil })
	if s := HideSecrets("pin 27182818"); s != "pin 27182818" {
		t.Errorf("before it's noted: %q", s)
	}
	for _, s := range []string{"", "12345", " 27182818\n", "27182818", "a/b+c=d", "2718281845"} {
		NoteSecret(s)
	}
	for in, want := range map[string]string{
		"x27182818y 27182818":       "xa keyy a key",
		"2718281845":                "a key", // the longest first
		"a/b+c=d and a%2Fb%2Bc%3Dd": "a key and a key",
		"12345 stays":               "12345 stays",
	} {
		if got := HideSecrets(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	if got := Redact("said 27182818x"); got != "said a keyx" { // no file of it: only noted
		t.Errorf("redacted: %q", got)
	}
	var out bytes.Buffer
	l := &LastLine{W: &out}
	line := "pairing failed: 27182818\n"
	if n, err := l.Write([]byte(line)); n != len(line) || err != nil { // as many as it was given
		t.Errorf("%d %v", n, err)
	}
	if out.String() != "pairing failed: a key\n" || l.Last() != "pairing failed: a key" {
		t.Errorf("wrote %q, kept %q", out.String(), l.Last())
	}
}
