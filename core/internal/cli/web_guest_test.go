package cli

import "testing"

// The owner's commands never go to another computer, whose rimokon web would get a proof of the key.
func TestGuestCommandsStayHere(t *testing.T) {
	for host, want := range map[string]string{
		"0.0.0.0": "127.0.0.1", "::": "::1", "localhost": "127.0.0.1", "127.0.0.1": "127.0.0.1", "127.8.9.10": "127.8.9.10", "::1": "::1",
		"192.0.2.7": "", "2001:db8::7": "", "tv.example.com": "", "": "",
	} {
		if got, own := ownAddress(host); got != want && own || own != (want != "") {
			t.Errorf("%q: %q, %t", host, got, own)
		}
	}
}
