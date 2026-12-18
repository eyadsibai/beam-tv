//go:build linux || darwin

package library

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
)

func machineDeviceID(t *testing.T) string {
	t.Helper()
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("beam\x00" + host))
	return hex.EncodeToString(sum[:16])
}

// The password, complete sign-in request, token file, check request and log line
// are held here as in test_jellyfin_with_a_password in the former Python suite.
func TestJellyfinPasswordSignIn(t *testing.T) {
	l := newLibraries(t)
	conf := l.h.Path("config/beam/config")
	l.beam(l.h.Input(user+"\n"+password+"\n"), "add", "jellyfin", l.jf.URL).Want(0,
		"added Home as the library jellyfin (saved in "+conf+"); try: beam library recent\n", "")
	wantConfig := "BEAM_LIBRARY_jellyfin='jellyfin " + l.jf.URL + " user=u1 server=jf-1'\n"
	if got, err := os.ReadFile(conf); err != nil || string(got) != wantConfig {
		t.Errorf("config = %q (%v)", got, err)
	}
	file := l.keys("jellyfin.token")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var record object
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatal("invalid saved token JSON")
	}
	device, _ := record["device_id"].(string)
	if decoded, err := hex.DecodeString(device); err != nil || len(decoded) != 16 || device == machineDeviceID(t) {
		t.Error("the password session does not have its own anonymous device identity")
	}
	if want := fmt.Sprintf("{\"url\": %q, \"token\": %q, \"session\": true, \"device_id\": %q}\n", l.jf.URL, token, device); string(data) != want {
		t.Error("the saved token did not match the expected format")
	}
	for path, mode := range map[string]os.FileMode{file: 0o600, filepath.Dir(file): 0o700} {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != mode {
			t.Errorf("private file or directory has the wrong mode (%v)", err)
		}
	}
	l.jf.mu.Lock()
	requests := slices.Clone(l.jf.asked)
	l.jf.mu.Unlock()
	if len(requests) != 2 {
		t.Fatalf("the sign-in made %d requests, want 2", len(requests))
	}
	signIn, check := requests[0], requests[1]
	var body map[string]string
	if err := json.Unmarshal(signIn.Body, &body); err != nil || len(body) != 2 || body["Username"] != user || body["Pw"] != password {
		t.Error("the sign-in did not carry the given credentials in JSON")
	}
	who := fmt.Sprintf(`MediaBrowser Client="Beam", Device="Beam", DeviceId="%s", Version="1"`, device)
	if signIn.Method != "POST" || signIn.Path != "/Users/AuthenticateByName" ||
		signIn.Header.Get("Content-Type") != "application/json" || signIn.Header.Get("Authorization") != who {
		t.Error("the sign-in method, destination or headers were wrong")
	}
	if check.Method != "GET" || check.Path != "/System/Info" ||
		check.Header.Get("Authorization") != who+`, Token="`+token+`"` ||
		check.Header.Get("Accept") != "application/json" {
		t.Error("the check method, destination or headers were wrong")
	}
	log, err := os.ReadFile(l.h.Path("state/beam/beam.log"))
	if err != nil || !regexp.MustCompile(`(?m) beam INFO \[\d+\] library add: exit 0 in `).Match(log) {
		t.Error("the successful library add did not have its log line")
	}
}
