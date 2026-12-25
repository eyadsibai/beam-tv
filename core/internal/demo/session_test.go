//go:build linux || darwin

package demo

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/ws"
	"github.com/eyadsibai/rimokon/core/internal/testguard"
	"github.com/pelletier/go-toml/v2"
)

func TestMain(m *testing.M) { testguard.Main(m) }

func TestSessionPrivateProfileAndEnvironment(t *testing.T) {
	base := t.TempDir()
	realHome := t.TempDir()
	sentinel := filepath.Join(realHome, "config.toml")
	if err := os.WriteFile(sentinel, []byte("untouched"), 0400); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", realHome)
	t.Setenv("XDG_CONFIG_HOME", realHome)
	s, err := Start(base)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	root := s.profile.root
	if !strings.HasPrefix(root, base+string(filepath.Separator)) {
		t.Fatal("session root outside its base")
	}
	if err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if d.IsDir() && info.Mode().Perm() != 0700 || !d.IsDir() && info.Mode().Perm() != 0600 {
			t.Errorf("%s mode %o", filepath.Base(path), info.Mode().Perm())
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	env := s.profile.environment([]string{"HOME=" + realHome, "XDG_CONFIG_HOME=" + realHome, "BEAM_TV=real", "LGTV_HOST=192.0.2.1", "CAST_HOST=192.0.2.1", "BEAM_NO_DISCOVERY=0", "HTTP_PROXY=http://192.0.2.1", "http_proxy=http://192.0.2.1", "BEAM_TEST_HELPER=1", "PATH=/untrusted", "TERM=xterm", "LANG=C.UTF-8"})
	values := map[string]string{}
	for _, kv := range env {
		key, value, _ := strings.Cut(kv, "=")
		if _, ok := values[key]; ok {
			t.Fatalf("duplicate %s", key)
		}
		values[key] = value
	}
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_RUNTIME_DIR", "TMPDIR", "PATH"} {
		if !strings.HasPrefix(values[key], root+string(filepath.Separator)) {
			t.Errorf("unsafe %s", key)
		}
	}
	for _, key := range []string{"BEAM_TV", "LGTV_HOST", "CAST_HOST", "HTTP_PROXY", "http_proxy", "BEAM_TEST_HELPER"} {
		if _, ok := values[key]; ok {
			t.Errorf("inherited %s", key)
		}
	}
	if values["BEAM_NO_DISCOVERY"] != "1" || values["TERM"] != "xterm" || values["LANG"] != "C.UTF-8" {
		t.Fatal("discovery guard or presentation environment wrong")
	}
	content, err := os.ReadFile(filepath.Join(values["XDG_CONFIG_HOME"], "rimokon", "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Default string
		TV      map[string]struct{ Kind, Host, Speaker string }
		Speaker map[string]struct {
			Kind, Host string
			Port       int
		}
		VideoDirs []string `toml:"video_dirs"`
		Discovery struct{ Disabled bool }
		Cast      struct {
			DLNAPort int `toml:"dlna_port"`
		}
	}
	if err := toml.Unmarshal(content, &doc); err != nil {
		t.Fatal(err)
	}
	tv := doc.TV[doc.Default]
	sp := doc.Speaker[tv.Speaker]
	if len(doc.TV) != 1 || len(doc.Speaker) != 1 || tv.Kind != "lg" || tv.Host != s.tv.Host() || sp.Kind != "sonos" || sp.Host != s.speaker.Host() || sp.Port != s.speaker.Port() || !doc.Discovery.Disabled || len(doc.VideoDirs) != 1 || doc.VideoDirs[0] != s.profile.mediaDir() || doc.Cast.DLNAPort != 0 {
		t.Fatalf("unexpected private configuration: %+v", doc)
	}
	clip, err := os.ReadFile(filepath.Join(s.profile.mediaDir(), "sample.mp4"))
	if err != nil || len(clip) < 1024 || !bytes.Equal(clip[4:8], []byte("ftyp")) {
		t.Fatalf("offline sample missing or not an MP4: %v", err)
	}
	if state := s.State(); state.TVVolume != 12 || state.SpeakerVolume != 25 || state.Power != "Active" {
		t.Fatalf("unexpected simulated state: %+v", state)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatal("session root not removed")
	}
	got, err := os.ReadFile(sentinel)
	if err != nil || string(got) != "untouched" {
		t.Fatal("real home sentinel changed")
	}
}

func TestConcurrentSessionsAreIndependent(t *testing.T) {
	first, err := Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if first.id == second.id || first.profile.root == second.profile.root || first.policy.Endpoints() == second.policy.Endpoints() {
		t.Fatal("session identity, endpoints or profile shared")
	}
	if err := first.tv.Set(map[string]any{"volume": 57}); err != nil {
		t.Fatal(err)
	}
	if err := first.speaker.Set(map[string]any{"volume": 42}); err != nil {
		t.Fatal(err)
	}
	if first.State().TVVolume != 57 || first.State().SpeakerVolume != 42 || second.State().TVVolume != 12 || second.State().SpeakerVolume != 25 {
		t.Fatal("simulation state crossed sessions")
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(second.profile.root); err != nil {
		t.Fatal("closing one removed the other")
	}
}

func TestProfileCloseDoesNotDeleteReplacement(t *testing.T) {
	p, err := newProfile(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(p.root, p.root+"-moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(p.root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.root, "sentinel"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); err == nil {
		t.Fatal("replacement accepted as original profile")
	}
	if _, err := os.Stat(filepath.Join(p.root, "sentinel")); err != nil {
		t.Fatal("replacement was deleted")
	}
}

// Only recognized button names appear in the observer; raw messages from the
// simulator's protocol endpoints are never published as UI state.
func TestStateOmitsUnrecognizedButtonPayload(t *testing.T) {
	s, err := Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	c, err := ws.Dial(ctx, "wss://"+s.policy.Endpoints().LGTLS.String()+"/")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Abort()
	stop := time.AfterFunc(4*time.Second, c.Abort)
	defer stop.Stop()
	if err := c.Send(`{"id":"reg","type":"register","payload":{"pairingType":"PROMPT","manifest":{}}}`); err != nil {
		t.Fatal(err)
	}
	msg, err := c.Recv()
	if err != nil || !strings.Contains(msg, "registered") {
		t.Fatalf("automatic demo registration failed: %v", err)
	}
	if err := c.Send(`{"id":"r","type":"request","uri":"ssap://com.webos.service.networkinput/getPointerInputSocket","payload":{}}`); err != nil {
		t.Fatal(err)
	}
	msg, err = c.Recv()
	if err != nil {
		t.Fatal(err)
	}
	var response struct {
		Payload struct {
			SocketPath string `json:"socketPath"`
		}
	}
	if err := json.Unmarshal([]byte(msg), &response); err != nil {
		t.Fatal(err)
	}
	p, err := ws.Dial(ctx, response.Payload.SocketPath)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Abort()
	wait := func(n int) {
		t.Helper()
		for len(s.tv.State().Keys) < n {
			if ctx.Err() != nil {
				t.Fatal("button never reached simulator")
			}
			time.Sleep(time.Millisecond)
		}
	}
	if err := p.Send("type:button\nname:HOME\n\n"); err != nil {
		t.Fatal(err)
	}
	wait(1)
	if s.State().LastKey != "HOME" {
		t.Fatal("recognized button did not appear")
	}
	if err := p.Send("type:button\nname:unrecognized-payload\n\n"); err != nil {
		t.Fatal(err)
	}
	wait(2)
	if s.State().LastKey != "" {
		t.Fatal("raw unrecognized button payload appeared in observer")
	}
}
