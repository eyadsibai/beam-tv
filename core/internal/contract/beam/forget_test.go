//go:build linux || darwin

package beam

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func readText(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	must(t, err)
	return string(b)
}

func TestForget_WithoutKeysFolder(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.Config(`BEAM_TV=den`, `BEAM_TV_den="lg 127.0.0.10"`, `BEAM_TV_den_2="lg 127.0.0.11"`)
	h.Beam("forget", "den").Want(0, "forgot den\n", "")
	want := "BEAM_TV=den_2\nBEAM_TV_den_2=\"lg 127.0.0.11\"\n"
	if got := readText(t, h.Path("config/beam/config")); got != want {
		t.Errorf("config:\n%s\nwant:\n%s", got, want)
	}
	goDid(t, h, "beam forget den")
}

func TestForget_WhenKeysCantBeListedOrRemoved(t *testing.T) {
	t.Parallel()
	if !contract.InGo() {
		t.Skip("tvcommon.py ignores unreadable keys/; Go beam reports it (docs/go-redesign.md)")
	}
	const (
		conf  = "BEAM_TV=den\nBEAM_TV_den=\"lg 127.0.0.10\"\nBEAM_TV_den_2=\"lg 127.0.0.11\"\n"
		after = "BEAM_TV=den_2\nBEAM_TV_den_2=\"lg 127.0.0.11\"\n"
	)

	t.Run("non-empty directory at key path with spaces", func(t *testing.T) {
		t.Parallel()
		h := contract.New(t)
		h.File("config/beam/config", conf, 0o600)
		keysDir := h.Path("config/beam/keys")
		denKey := filepath.Join(keysDir, "den.my backup")
		den2Key := filepath.Join(keysDir, "den_2.lg-client-key")
		must(t, os.MkdirAll(denKey, 0o700))
		must(t, os.WriteFile(filepath.Join(denKey, "stuck"), []byte("block"), 0o600))
		must(t, os.WriteFile(den2Key, []byte("other"), 0o600))

		h.Beam("forget", "den").WantMatch(1, "",
			regexp.QuoteMeta("beam: can't remove "+denKey+": ")+`.+; fix that and run beam forget again\n`)
		if got := readText(t, h.Path("config/beam/config")); got != conf {
			t.Errorf("config changed on failure:\n%s", got)
		}
		log := readText(t, h.Path("state/beam/beam.log"))
		for _, leak := range []string{"den.my", "backup"} {
			if strings.Contains(log, leak) {
				t.Errorf("beam.log leaked %q:\n%s", leak, log)
			}
		}

		must(t, os.Remove(filepath.Join(denKey, "stuck")))
		h.Beam("forget", "den").Want(0, "forgot den\n", "")
		if got := readText(t, h.Path("config/beam/config")); got != after {
			t.Errorf("config after retry:\n%s", got)
		}
		if _, err := os.Lstat(denKey); !os.IsNotExist(err) {
			t.Errorf("den key still present: %v", err)
		}
		if got := readText(t, den2Key); got != "other" {
			t.Errorf("den_2 key = %q", got)
		}
		goDid(t, h, "beam forget den")
	})

	if os.Geteuid() == 0 {
		return
	}
	for _, c := range []struct {
		name string
		mode os.FileMode
	}{
		{"unreadable keys folder", 0},
		{"read-only keys folder", 0o500},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h := contract.New(t)
			h.File("config/beam/config", conf, 0o600)
			keysDir := h.Path("config/beam/keys")
			must(t, os.MkdirAll(keysDir, 0o700))
			denKey := filepath.Join(keysDir, "den.lg-client-key")
			den2Key := filepath.Join(keysDir, "den_2.lg-client-key")
			must(t, os.WriteFile(denKey, []byte("secret"), 0o600))
			must(t, os.WriteFile(den2Key, []byte("other"), 0o600))

			must(t, os.Chmod(keysDir, c.mode))
			t.Cleanup(func() { os.Chmod(keysDir, 0o700) })
			wantErr := "beam: can't read " + keysDir + ": permission denied\n"
			if c.mode != 0 {
				wantErr = "beam: can't remove " + denKey + ": permission denied; fix that and run beam forget again\n"
			}
			h.Beam("forget", "den").Want(1, "", wantErr)
			if got := readText(t, h.Path("config/beam/config")); got != conf {
				t.Errorf("config changed on failure:\n%s", got)
			}

			must(t, os.Chmod(keysDir, 0o700))
			if readText(t, denKey) != "secret" || readText(t, den2Key) != "other" {
				t.Errorf("keys changed: den=%q den_2=%q", readText(t, denKey), readText(t, den2Key))
			}
			h.Beam("forget", "den").Want(0, "forgot den\n", "")
			if got := readText(t, h.Path("config/beam/config")); got != after {
				t.Errorf("config after retry:\n%s", got)
			}
			if _, err := os.Lstat(denKey); !os.IsNotExist(err) {
				t.Errorf("den key still present: %v", err)
			}
			if got := readText(t, den2Key); got != "other" {
				t.Errorf("den_2 key = %q", got)
			}
			goDid(t, h, "beam forget den")
		})
	}
}
