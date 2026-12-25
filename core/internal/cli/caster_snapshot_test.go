package cli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/mpris"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

func TestCasterUsesOneSettingsSnapshot(t *testing.T) {
	sandbox(t, "")
	t.Setenv("BEAM_TV_KIND", "")
	t.Setenv("BEAM_TV_HOST", "")
	t.Setenv("BEAM_TV_box", "")
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	if err := os.WriteFile(filepath.Join(bin, "cast"), []byte("#!/bin/sh\nprintf '%s %s\\n' \"$BEAM_TV_HOST\" \"$CAST_HOST\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	path := config.ConfigFile()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	// Replace the path while the first read still has the original file open.
	replacement := path + ".next"
	if err := os.WriteFile(replacement, []byte("default = 'box'\n[tv.box]\nkind = 'dlna'\nhost = '127.0.0.8'\n[environment]\nCAST_HOST = '127.0.0.7'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		f, err := os.OpenFile(path, os.O_WRONLY, 0)
		if err != nil {
			done <- err
			return
		}
		defer f.Close()
		if err := os.Rename(replacement, path); err != nil {
			done <- err
			return
		}
		_, err = fmt.Fprint(f, "default = 'box'\n[tv.box]\nkind = 'dlna'\nhost = '127.0.0.9'\n[environment]\nCAST_HOST = '127.0.0.6'\n")
		done <- err
	}()
	var out, errs bytes.Buffer
	b := &beam{stdout: &out, stderr: &errs}
	code := b.run(context.Background(), []string{"cast", "pause"})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if code != 0 || out.String() != "127.0.0.9 127.0.0.6\n" || errs.Len() != 0 {
		t.Errorf("cast: exit %d, stdout %q, stderr %q", code, out.String(), errs.String())
	}
}

func TestTOMLDiscoveryOptOutStaysSticky(t *testing.T) {
	sandbox(t, "[discovery]\ndisabled = false\n")
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	snapshot, err := config.ReadDispatchSettings()
	if err != nil {
		t.Fatal(err)
	}
	(&beam{}).exportSnapshot(snapshot.Environment, nil)
	if os.Getenv("BEAM_NO_DISCOVERY") != "1" {
		t.Fatal("saved discovery settings enabled discovery despite process opt-out")
	}
}

func TestSettingsCommandsUseOneTOMLSnapshot(t *testing.T) {
	for _, command := range []string{"apps", "videos"} {
		t.Run(command, func(t *testing.T) {
			home := sandbox(t, "")
			dir := filepath.Join(home, "Videos")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "example.mp4"), []byte("fixture"), 0o600); err != nil {
				t.Fatal(err)
			}
			path := config.ConfigFile()
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := syscall.Mkfifo(path, 0o600); err != nil {
				t.Fatal(err)
			}
			replacement := path + ".next"
			if err := os.WriteFile(replacement, []byte("apps = ['Netflix']\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				f, err := os.OpenFile(path, os.O_WRONLY, 0)
				if err != nil {
					done <- err
					return
				}
				defer f.Close()
				if err := os.Rename(replacement, path); err != nil {
					done <- err
					return
				}
				_, err = fmt.Fprint(f, "apps = []\nvideo_dirs = []\n")
				done <- err
			}()
			var out, errs bytes.Buffer
			b := &beam{stdout: &out, stderr: &errs}
			if code := b.run(context.Background(), []string{command, "--json"}); code != 0 {
				t.Fatalf("%s: exit %d, stderr %q", command, code, errs.String())
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if strings.Contains(out.String(), "Netflix") || strings.Contains(out.String(), "example.mp4") {
				t.Errorf("%s used settings from a later snapshot: %s", command, out.String())
			}
		})
	}
}

// replaceTOMLOnRead atomically replaces the path while the initial configuration
// snapshot is still open. The caller must consume the original FIFO.
func replaceTOMLOnRead(t *testing.T, first, later string) <-chan error {
	t.Helper()
	sandbox(t, "")
	path := config.ConfigFile()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	replacement := path + ".next"
	if err := os.WriteFile(replacement, []byte(later), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		f, err := os.OpenFile(path, os.O_WRONLY, 0)
		if err != nil {
			done <- err
			return
		}
		defer f.Close()
		if err := os.Rename(replacement, path); err != nil {
			done <- err
			return
		}
		_, err = fmt.Fprint(f, first)
		done <- err
	}()
	return done
}

func TestScreenAliasUsesOneSettingsSnapshot(t *testing.T) {
	if !screenHere() {
		t.Skip("wireless screen requires Linux")
	}
	var seen string
	kind := screenTestDriver("snapshot-screen", func(c device.Config) device.Driver {
		seen = c.Host
		return debugged{}
	})
	text := "default = 'living'\n[tv.living]\nkind = '" + kind + "'\nhost = '%s'\n"
	done := replaceTOMLOnRead(t, fmt.Sprintf(text, "127.0.0.9"), fmt.Sprintf(text, "127.0.0.8"))
	var out, errs bytes.Buffer
	b := &beam{stdout: &out, stderr: &errs}
	code := b.screenCommand(context.Background(), []string{"--help"})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if code != 0 || errs.Len() != 0 || seen != "127.0.0.9" {
		t.Errorf("screen alias selected %q, exit %d, stderr %q", seen, code, errs.String())
	}
}

func TestMprisUsesOneSettingsSnapshot(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("MPRIS requires Linux")
	}
	done := replaceTOMLOnRead(t, "[tv.living]\nkind = 'cec'\nhost = 'auto'\n", "[tv.living]\nkind = 'dlna'\nhost = '127.0.0.9'\n")
	previous := runMpris
	t.Cleanup(func() { runMpris = previous })
	var chosen mpris.Options
	runMpris = func(_ []string, o mpris.Options) int { chosen = o; return 0 }
	var out, errs bytes.Buffer
	b := &beam{stdout: &out, stderr: &errs}
	code := b.mpris(nil)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if code != 0 || errs.Len() != 0 || !chosen.Remote || chosen.Asked { // as for HDMI-CEC, and not DLNA
		t.Errorf("MPRIS was told %+v, exit %d, stderr %q", chosen, code, errs.String())
	}
}

func TestLibraryCommandsUseOneSettingsSnapshot(t *testing.T) {
	for _, args := range [][]string{{"--complete", "libraries"}, {"library", "list", "--json"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			done := replaceTOMLOnRead(t, "[library.first]\nkind = 'plex'\nurl = 'http://127.0.0.1:32400'\n", "[library.later]\nkind = 'plex'\nurl = 'http://127.0.0.1:32400'\n")
			var out, errs bytes.Buffer
			b := &beam{stdout: &out, stderr: &errs}
			code := b.run(context.Background(), args)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if code != 0 || errs.Len() != 0 || !strings.Contains(out.String(), "first") || strings.Contains(out.String(), "later") {
				t.Errorf("beam %v: exit %d, stdout %q, stderr %q", args, code, out.String(), errs.String())
			}
		})
	}
}
