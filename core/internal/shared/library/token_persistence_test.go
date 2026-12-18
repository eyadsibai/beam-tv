package library

import (
	"os"
	"path/filepath"
	"testing"
)

// Tokens now have a dedicated on-disk JSON format, using the Go private-file
// writer. Starting without the directory is a normal first sign-in.
func TestTokenJSONPersistence(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "config"))
	l := Library{Name: "den", Kind: "jellyfin", URL: "http://127.0.0.1:9"}
	file := TokenFile(l.Name)
	if got := l.Token(); got != "" || l.SignedIn() {
		t.Fatal("a missing token file supplied a token")
	}
	if _, err := os.Stat(filepath.Dir(file)); !os.IsNotExist(err) {
		t.Fatalf("reading a missing token created its parent: %v", err)
	}
	const token = "fixture-only-123"
	if err := l.SaveToken(token, true); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `{"url": "http://127.0.0.1:9", "token": "fixture-only-123", "session": true}`+"\n" {
		t.Error("saved token JSON did not have the expected fields and trailing newline")
	}
	if got := l.Token(); got != token || !l.SignedIn() {
		t.Error("saved token did not round-trip")
	}
	other := l
	other.URL = "http://127.0.0.1:8"
	if other.Token() != "" {
		t.Error("the token was read for another address")
	}
}
