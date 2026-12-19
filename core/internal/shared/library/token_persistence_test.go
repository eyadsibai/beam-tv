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
	if got := l.Token(); got != "" {
		t.Fatal("a missing token file supplied a token")
	}
	if s, err := l.PasswordSession(); s != nil || err != nil {
		t.Fatal("a missing token file supplied a password session")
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
	if got := l.Token(); got != token {
		t.Error("saved token did not round-trip")
	}
	if s, err := l.PasswordSession(); err != nil || s == nil || s.token != token || s.deviceID != "" {
		t.Error("legacy password session did not round-trip")
	}
	other := l
	other.URL = "http://127.0.0.1:8"
	if other.Token() != "" {
		t.Error("the token was read for another address")
	}
	if s, err := other.PasswordSession(); s != nil || err == nil {
		t.Error("another address was given a session to sign out")
	}
	if err := l.SaveToken(token, false); err != nil {
		t.Fatal(err)
	}
	if s, err := l.PasswordSession(); s != nil || err != nil {
		t.Error("the user's API key was treated as a password session")
	}
}
