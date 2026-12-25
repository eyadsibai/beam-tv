//go:build linux || darwin

package lg

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestVolumePolicyRimokonPathsAndAliases(t *testing.T) {
	h := newTV(t)
	h.appendConfig(tvCaps + `
[volume_limits.tv.livng]
quiet_hours=[{from="00:00",to="12:00",max=10}]
`)
	prompts := h.state().Prompts
	// Before moving, Rimokon's selector wins over the old spelling and
	// reads the existing policy in the upgraded machine's old directory.
	h.With("BEAM_TV=missing", "RIMOKON_TV=living").Run("rimokon", "vol", "26").
		WantMatch(1, "^$", ".*volume limit is 25 right now.*\\n")
	h.Run("rimokon", "vol", "20").Want(0, "", "")
	h.wantVolume(20, false)
	olderLock := h.policyLockPath()
	olderInfo, err := os.Stat(olderLock)
	if err != nil {
		t.Fatal(err)
	}

	result := h.Run("rimokon", "settings", "move")
	if result.Code != 0 || result.Err != "" {
		t.Fatalf("settings move: %+v", result)
	}
	movedLock := h.Path("state/rimokon", filepath.Base(olderLock))
	movedInfo, err := os.Stat(movedLock)
	if err != nil || !os.SameFile(olderInfo, movedInfo) {
		t.Fatalf("policy lock changed identity during move: %v %v", movedInfo, err)
	}
	h.Run("beam", "vol", "26").WantMatch(1, "^$", ".*volume limit is 25 right now.*\\n")

	// Check a machine that has only the new directories, including when
	// a script still invokes the old command. No old state is recreated.
	for _, folder := range []string{"config", "state", "cache"} {
		path := h.Path(folder, "beam")
		if to, err := os.Readlink(path); err != nil || to != "rimokon" {
			t.Fatalf("old %s bridge = %q (%v)", folder, to, err)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	h.Run("rimokon", "vol", "26").WantMatch(1, "^$", ".*volume limit is 25 right now.*\\n")
	h.Run("beam", "vol", "25").Want(0, "", "")
	h.wantVolume(25, false)
	if r := h.Run("rimokon", "doctor", "--json"); !strings.Contains(r.Out, "[volume_limits.tv.livng] names an unknown TV; this limit is not applied") {
		t.Errorf("doctor did not identify the ignored rule in the new config: %s", r.Out)
	}
	p := h.pipe("tv").opened()
	h.File("config/rimokon/config.toml", "[volume_limits\nsecret = 'fixture-private-value'", 0600)
	p.send("key VOLUMEUP", "key LEFT")
	h.Until("pipe carries on using the policy after the new config is malformed", func() bool {
		return p.Ended() || strings.Contains(p.Err(), "volume limit is 25 right now") && slices.Contains(h.state().Keys, "LEFT")
	})
	p.CloseInput()
	const diagnostic = "lgtv pipe: config.toml could not be read; using last valid volume settings\nlgtv pipe: key: volume limit is 25 right now\n"
	if r := p.Wait(); r.Code != 0 || r.Err != diagnostic {
		t.Errorf("pipe exit=%d stderr=%q, want 0 and %q", r.Code, r.Err, diagnostic)
	}
	h.wantVolume(25, false)
	h.baseWantPrompts(prompts)
	for _, folder := range []string{"config", "state", "cache"} {
		if _, err := os.Lstat(h.Path(folder, "beam")); !os.IsNotExist(err) {
			t.Errorf("old %s path recreated: %v", folder, err)
		}
	}
}
