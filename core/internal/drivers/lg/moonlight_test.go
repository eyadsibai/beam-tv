package lg

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMoonlightTestRepositoryNeverInstallsToNonLoopback(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("LGTV_HOST", "")
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	t.Setenv("BEAM_TEST_MOONLIGHT_MANIFEST_URL", "https://127.0.0.1/manifest.json")
	t.Setenv("BEAM_TEST_MOONLIGHT_CA_FILE", filepath.Join(home, "fake-ca"))
	bin := filepath.Join(home, "bin")
	t.Setenv("PATH", bin)
	write := func(path, data string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), mode); err != nil {
			t.Fatal(err)
		}
	}
	for _, host := range []string{"192.0.2.1", "localhost", "127.1"} {
		t.Run(host, func(t *testing.T) {
			write(filepath.Join(home, ".webos/ose/novacom-devices.json"), fmt.Sprintf(`[{"host":%q,"privateKey":"test-key"}]`, host), 0o600)
			write(filepath.Join(home, ".ssh/test-key"), "test only", 0o600)
			write(filepath.Join(bin, "ssh"), "#!/bin/sh\nprintf 'called' > \"$HOME/ssh-called\"\nexit 1\n", 0o700)
			err := (tvConf{name: "living", host: host}).installMoonlight(context.Background(), io.Discard)
			if err == nil || !strings.Contains(err.Error(), "test repository requires a numeric loopback TV") {
				t.Errorf("unexpected error: %v", err)
			}
			if _, err := os.Stat(filepath.Join(home, "ssh-called")); !os.IsNotExist(err) {
				t.Errorf("test repository reached a non-loopback SSH destination: %v", err)
				os.Remove(filepath.Join(home, "ssh-called"))
			}
		})
	}
}

// The exact upstream asset from the pinned release is verified offline. A
// whitespace-only change is still a checksum failure: parsing successfully
// must not bypass the manifest pin.
func TestMoonlightPublishedManifest(t *testing.T) {
	data, err := os.ReadFile("testdata/moonlight-1.6.36.manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	name, hash, err := verifyMoonlightManifest(data, false)
	if err != nil || name != "com.limelight.webos_1.6.36_arm.ipk" ||
		fmt.Sprintf("%x", hash) != "74d9788be634b57fed0591e7e82c9e3d8856dc46d14d29998a481724299d8824" {
		t.Fatalf("upstream release manifest: %q %x %v", name, hash, err)
	}
	_, _, err = verifyMoonlightManifest(append(data, '\n'), false)
	if err == nil || !strings.Contains(err.Error(), "manifest checksum mismatch") {
		t.Errorf("modified manifest was accepted: %v", err)
	}
}
