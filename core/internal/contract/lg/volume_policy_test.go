//go:build linux || darwin

package lg

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

const tvCaps = `
[volume_limits]
timezone = "UTC"
[volume_limits.tv.living]
quiet_hours = [{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
`

func TestVolumePolicyLGCommandsAndKeys(t *testing.T) {
	h := newTV(t)
	h.appendConfig(tvCaps)
	for _, args := range [][]string{{"vol", "26"}, {"tv", "vol", "26"}} {
		h.Beam(args...).WantMatch(1, "^$", ".*volume limit is 25 right now\n")
		h.wantVolume(12, false)
	}
	h.Beam("vol", "25").Want(0, "", "")
	h.Beam("vol", "up").WantMatch(1, "^$", ".*volume limit is 25 right now\n")
	h.Beam("key", "VOLUMEUP").WantMatch(1, "^$", ".*volume limit is 25 right now\n")
	h.wantVolume(25, false)
	h.Beam("key", "VOLUMEDOWN").Want(0, "", "")
	h.wantVolume(24, false)
	h.Beam("key", "VOLUMEUP").Want(0, "", "")
	h.wantVolume(25, false)
	h.sim.Set(to{"volume": 40, "muted": true})
	h.Beam("unmute").WantMatch(1, "^$", ".*volume limit is 25 right now\n")
	h.wantVolume(40, true)
	h.Beam("mute").Want(0, "", "")
	h.wantVolume(40, true)
	h.sim.Set(to{"muted": false})
	h.Beam("key", "MUTE").Want(0, "", "")
	h.wantVolume(40, true)
	h.Beam("key", "MUTE").WantMatch(1, "^$", ".*volume limit is 25 right now\n")
	h.wantVolume(40, true)
}

func TestVolumePolicyLGPipeAndTerminalKeepWorkingAfterRefusal(t *testing.T) {
	h := newTV(t)
	h.appendConfig(tvCaps)
	h.sim.Set(to{"volume": 25})
	p := h.pipe("tv").opened()
	p.send("key VOLUMEUP", "key LEFT")
	h.Until("volume refusal", func() bool { return strings.Contains(p.Err(), "lgtv pipe: key: volume limit is 25 right now\n") })
	h.Until("next key", func() bool { return slices.Contains(h.state().Keys, "LEFT") })
	h.wantVolume(25, false)
	p.CloseInput()
	p.want(0, "lgtv pipe: key: volume limit is 25 right now\n")
	term := h.KeysTerminal("tv", "remote")
	screenRemoteLine(h, term.Out, 0, screenRemotePrompt)
	term.Type("+")
	screenRemoteLine(h, term.Out, 0, "volume limit is 25 right now")
	term.Type("h")
	h.Until("remote still works", func() bool { return slices.Contains(h.state().Keys, "HOME") })
	h.wantVolume(25, false)
	term.Type("q")
	term.WantEnd(0)
}

func TestVolumePolicyAppStartupAndFailure(t *testing.T) {
	h := newTV(t)
	h.appendConfig(tvCaps + "\napp_startup={netflix=20,amazon=30}")
	h.Beam("app", "Netflix").Want(0, "launched Netflix\n", "")
	h.wantVolume(20, false)
	h.baseWantApp("netflix")
	h.Beam("app", "prime").WantMatch(1, "^$", ".*volume limit is 25 right now.*\n")
	h.baseWantApp("netflix")
	h.wantVolume(20, false)
	h.sim.Set(to{"errors": to{"ssap://audio/setVolume": "401 denied"}})
	h.Beam("app", "netflix").WantMatch(1, "^$", ".*401 denied.*\n")
	if got := len(h.state().Launches); got != 1 {
		t.Fatalf("unsafe startup launched app: %d launches", got)
	}
	h.Beam("app", "youtube").Want(0, "launched YouTube\n", "")
	h.wantVolume(20, false)
}

func TestVolumePolicyScene(t *testing.T) {
	h := newTV(t)
	h.appendConfig(tvCaps)
	if err := os.MkdirAll(h.Path(scenes), 0700); err != nil {
		t.Fatal(err)
	}
	h.File(scenes+"/loud", "vol 40\n", 0o600)
	h.Beam("loud").WantMatch(1, "(?s).*", "(?s).*volume limit is 25 right now.*\n")
	h.wantVolume(12, false)
}

func TestVolumePolicyLGRetryReadsCurrentLimit(t *testing.T) {
	h := newTV(t)
	h.withMAC()
	h.appendConfig(strings.ReplaceAll(tvCaps, "max=25", "max=40"))
	h.sim.Set(to{"power": "off"})
	h.with(noWOL).Beam("on").Want(0, woken, "")
	h.sim.Set(to{"power": "on", "errors": to{"ssap://audio/setVolume": postWakeRefusal}})
	p := h.with("LGTV_DEBUG=1").start("vol", "35")
	h.Until("the refusal before retry", func() bool { return strings.Contains(p.Err(), "audio isn't ready yet") || p.Ended() })
	h.ConfigTOML("default='living'\n" + tvSettings("living", "lg", h.host, "mac='"+mac+"'") + tvCaps)
	h.sim.Set(to{"errors": to{}})
	p.Wait().WantMatch(1, "^$", "(?s).*volume limit is 25 right now.*\n")
	h.wantVolume(12, false)
}

func TestVolumePolicyLGPreservesMuteSupersession(t *testing.T) {
	h := newTV(t)
	h.withMAC()
	h.appendConfig(tvCaps)
	h.sim.Set(to{"power": "off", "muted": true})
	h.with(noWOL).Beam("on").Want(0, woken, "")
	h.sim.Set(to{"power": "on", "errors": to{"ssap://audio/setMute": postWakeRefusal}})
	older := h.with("LGTV_DEBUG=1").start("unmute")
	h.Until("unmute refused before retry", func() bool { return strings.Contains(older.Err(), "audio isn't ready yet") || older.Ended() })
	before := h.asked()
	newer := h.start("mute")
	// A new mute must note its intent even while the old request holds the
	// policy lock. Give the child a generous startup bound, then finish both.
	deadline := time.Now().Add(8 * time.Second)
	for h.asked() == before && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if h.asked() == before {
		t.Error("newer mute did not record its intent while policy lock was held")
	}
	h.sim.Set(to{"errors": to{}})
	older.Wait().WantMatch(1, "^$", "(?s).*superseded by a later mute/unmute.*\n")
	newer.Wait().Want(0, "", "")
	h.wantVolume(12, true)
}

// A pending guarded request may reserve a sequence before admission. The
// largest sequence (including reservations) witnesses that the later
// command reached the policy gate while the safe mute was retrying.
func (h *home) muteSequence() int64 {
	path := h.Path("state/beam/lg-" + h.host + ".want")
	data, _ := os.ReadFile(path)
	fields := strings.Fields(string(data))
	var n int64
	if len(fields) > 0 {
		n, _ = strconv.ParseInt(fields[0], 10, 64)
	}
	reserved, _ := os.ReadFile(path + ".seq")
	sequence, _ := strconv.ParseInt(strings.TrimSpace(string(reserved)), 10, 64)
	return max(n, sequence)
}

func TestVolumePolicyLGDeniedActionCannotCancelSafeMute(t *testing.T) {
	for _, tc := range []struct {
		name  string
		args  []string
		muted bool
	}{
		{"explicit unmute", []string{"unmute"}, false},
		{"raw toggle", []string{"key", "MUTE"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTV(t)
			h.withMAC()
			h.appendConfig(tvCaps)
			h.sim.Set(to{"power": "off", "muted": tc.muted, "volume": 40})
			h.with(noWOL).Beam("on").Want(0, woken, "")
			h.sim.Set(to{"power": "on", "errors": to{"ssap://audio/setMute": postWakeRefusal}})
			older := h.with("LGTV_DEBUG=1").start("mute")
			h.Until("mute refused before retry", func() bool { return strings.Contains(older.Err(), "audio isn't ready yet") || older.Ended() })
			before := h.muteSequence()
			newer := h.start(tc.args...)
			h.Until("later action reaches policy gate", func() bool { return h.muteSequence() > before || newer.Ended() })
			h.sim.Set(to{"errors": to{}})
			a, b := older.Wait(), newer.Wait()
			if b.Code == 0 || !strings.Contains(b.Err, "volume limit is 25 right now") {
				t.Errorf("unsafe action not refused: %+v", b)
			}
			if a.Code != 0 || !h.state().Muted {
				t.Errorf("denied action canceled safe mute: exit=%d err=%s muted=%t", a.Code, a.Err, h.state().Muted)
			}
		})
	}
}

func TestVolumePolicyLGAdmitsLaterSafeUnmuteInOrder(t *testing.T) {
	h := newTV(t)
	h.withMAC()
	h.appendConfig(tvCaps)
	h.sim.Set(to{"power": "off", "muted": false, "volume": 12})
	h.with(noWOL).Beam("on").Want(0, woken, "")
	h.sim.Set(to{"power": "on", "errors": to{"ssap://audio/setMute": postWakeRefusal}})
	holding := h.with("LGTV_DEBUG=1").start("mute")
	h.Until("mute refused before retry", func() bool { return strings.Contains(holding.Err(), "audio isn't ready yet") || holding.Ended() })
	before := h.muteSequence()
	unmute := h.start("unmute")
	h.Until("safe unmute reserves its order", func() bool { return h.muteSequence() > before || unmute.Ended() })
	h.sim.Set(to{"errors": to{}})
	// The admitted safe mute finishes, then the validated unmute takes effect.
	a, b := holding.Wait(), unmute.Wait()
	if a.Code != 0 || b.Code != 0 || h.state().Muted {
		t.Fatalf("admitted mute and unmute did not complete in order: %+v %+v muted=%t", a, b, h.state().Muted)
	}
}

func (h *home) policyLockPath() string {
	target := device.AudioTarget{Output: "tv", Info: device.Info{Kind: "lg", Host: h.host}}
	return h.Path("state/beam", target.PolicyLockNames(h.t.Context())[0])
}

func TestVolumePolicyLGLockUnavailable(t *testing.T) {
	for _, tc := range []struct {
		name string
		held bool
	}{
		{"held", true}, {"unwritable", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTV(t)
			h.appendConfig(tvCaps)
			path := h.policyLockPath()
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if tc.held {
				lock, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
				if err != nil {
					t.Fatal(err)
				}
				defer lock.Close()
				if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Mkdir(path, 0700); err != nil {
				t.Fatal(err)
			}
			h.sim.Set(to{"volume": 20, "muted": false})
			for _, args := range [][]string{{"mute"}, {"vol", "down"}} {
				p := h.start(args...)
				h.Within(8*time.Second, "safe command completes with lock unavailable", p.Ended)
				p.Wait().Want(0, "", "")
			}
			h.wantVolume(19, true)
			for _, args := range [][]string{{"unmute"}, {"vol", "up"}, {"key", "MUTE"}} {
				p := h.start(args...)
				h.Within(8*time.Second, "unsafe command refuses with lock unavailable", p.Ended)
				p.Wait().WantMatch(1, "^$", ".*volume policy lock.*\n")
			}
			h.wantVolume(19, true)
		})
	}
}

func TestVolumePolicyLGBadSequenceOutsideQuietHours(t *testing.T) {
	h := newTV(t)
	from := time.Now().UTC().Add(12 * time.Hour)
	h.appendConfig(fmt.Sprintf(`
[volume_limits]
timezone="UTC"
[volume_limits.tv.living]
quiet_hours=[{from=%q,to=%q,max=25}]
`, from.Format("15:04"), from.Add(time.Hour).Format("15:04")))
	h.sim.Set(to{"volume": 40, "muted": true})
	path := h.Path("state/beam/lg-" + h.host + ".want.seq")
	h.File("state/beam/lg-"+h.host+".want.seq", "broken", 0600)
	h.Beam("unmute").Want(0, "", "")
	h.wantVolume(40, false)
	data, err := os.ReadFile(path)
	if n, parseErr := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64); err != nil || parseErr != nil || n <= 0 {
		t.Errorf("sequence wasn't repaired: %q %v %v", data, err, parseErr)
	}
}

// A stopped process can hold the intent file lock independently of the
// volume-policy.lock or the per-TV command lock. Mute must still work,
// while an unmute with uncertain order must stop before a write.
func TestVolumePolicyLGIntentLockUnavailable(t *testing.T) {
	for _, tc := range []struct {
		name      string
		args      []string
		muted     bool
		wantMuted bool
		code      int
		err       string
	}{
		{"mute", []string{"mute"}, false, true, 0, "^$"},
		{"unmute", []string{"unmute"}, true, true, 1, ".*mute ordering lock.*\\n"},
		{"toggle", []string{"key", "MUTE"}, true, true, 1, ".*mute ordering lock.*\\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTV(t)
			h.appendConfig(tvCaps)
			h.sim.Set(to{"volume": 12, "muted": tc.muted})
			path := h.Path("state/beam/lg-" + h.host + ".want")
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			lock, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Close()
			if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
				t.Fatal(err)
			}
			p := h.start(tc.args...)
			h.Within(5*time.Second, "command completes with intent lock unavailable", p.Ended)
			p.Wait().WantMatch(tc.code, "^$", tc.err)
			h.wantVolume(12, tc.wantMuted)
		})
	}
}

func TestVolumePolicyLGIntentLockLostBeforeUnmute(t *testing.T) {
	h := newTV(t)
	h.appendConfig(tvCaps)
	h.sim.Set(to{"volume": 12, "muted": true})
	path := h.Path("state/beam/lg-" + h.host)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	tvLock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer tvLock.Close()
	if err := syscall.Flock(int(tvLock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	p := h.startAsked("unmute")
	intent, err := os.OpenFile(path+".want", os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer intent.Close()
	h.Within(5*time.Second, "admitted intent lock available", func() bool {
		return syscall.Flock(int(intent.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil
	})
	if err := syscall.Flock(int(tvLock.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	h.Within(5*time.Second, "unmute refuses after admitted intent becomes busy", p.Ended)
	p.Wait().WantMatch(1, "^$", ".*mute ordering lock.*\n")
	h.wantVolume(12, true)
}

func TestVolumePolicyLGIntentLockLostDuringRetry(t *testing.T) {
	h := newTV(t)
	h.withMAC()
	h.appendConfig(tvCaps)
	h.sim.Set(to{"power": "off", "volume": 12, "muted": true})
	h.with(noWOL).Beam("on").Want(0, woken, "")
	h.sim.Set(to{"power": "on", "errors": to{"ssap://audio/setMute": postWakeRefusal}})
	p := h.with("LGTV_DEBUG=1").start("unmute")
	h.Until("first unmute refusal", func() bool { return strings.Contains(p.Err(), "audio isn't ready yet") || p.Ended() })
	path := h.Path("state/beam/lg-" + h.host + ".want")
	intent, err := os.OpenFile(path, os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer intent.Close()
	h.Within(5*time.Second, "intent lock available during retry", func() bool {
		return syscall.Flock(int(intent.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil
	})
	h.sim.Set(to{"errors": to{}})
	h.Within(5*time.Second, "unmute retry refuses after intent becomes busy", p.Ended)
	p.Wait().WantMatch(1, "^$", "(?s).*mute ordering lock.*\n")
	h.wantVolume(12, true)
}

// A nonregular state path must never block before flock's deadline.
func TestVolumePolicyLGNonregularLockPaths(t *testing.T) {
	for _, tc := range []struct {
		name       string
		path       func(*home) string
		policyLock bool
	}{
		{"shared policy lock", func(h *home) string { return h.policyLockPath() }, true},
		{"mute intent", func(h *home) string { return h.Path("state/beam/lg-" + h.host + ".want") }, false},
		{"mute sequence", func(h *home) string { return h.Path("state/beam/lg-" + h.host + ".want.seq") }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTV(t)
			h.appendConfig(tvCaps)
			h.sim.Set(to{"volume": 12, "muted": false})
			path := tc.path(h)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := syscall.Mkfifo(path, 0600); err != nil {
				t.Fatal(err)
			}
			run := func(args ...string) *contract.Result {
				p := h.start(args...)
				h.Within(5*time.Second, "command completes despite nonregular state", p.Ended)
				return p.Wait()
			}
			run("mute").Want(0, "", "")
			h.wantVolume(12, true)
			run("vol", "down").Want(0, "", "")
			h.wantVolume(11, true)
			if tc.policyLock {
				run("unmute").WantMatch(1, "^$", ".*volume policy lock.*\n")
				run("key", "MUTE").WantMatch(1, "^$", ".*volume policy lock.*\n")
				h.wantVolume(11, true)
			} else {
				run("unmute").Want(0, "", "")
				h.wantVolume(11, false)
				h.sim.Set(to{"volume": 40, "muted": true})
				run("unmute").WantMatch(1, "^$", ".*volume limit is 25 right now.*\n")
				run("key", "MUTE").WantMatch(1, "^$", ".*volume limit is 25 right now.*\n")
				h.wantVolume(40, true)
			}
			if info, err := os.Lstat(path); err != nil || info.Mode()&os.ModeNamedPipe == 0 {
				t.Errorf("nonregular state path was replaced: %v %v", info, err)
			}
		})
	}
}

// A later successful mute must remain admitted after its process exits,
// even when the accepted intent file cannot be updated to its settled form.
func TestVolumePolicyLGLaterMuteSettlesDespiteContention(t *testing.T) {
	for _, tc := range []struct {
		name             string
		policy           bool
		unwritableMarker bool
	}{
		{"guarded", true, false},
		{"no policy", false, false},
		{"guarded with failed completion record", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTV(t)
			if tc.policy {
				h.appendConfig(tvCaps)
			}
			h.sim.Set(to{"volume": 12, "muted": false})
			unlock := h.lock()
			defer unlock()
			older := h.startAsked("unmute")
			h.signal(older, "older unmute", syscall.SIGSTOP)
			newer := h.startAsked("mute")
			path := h.Path("state/beam/lg-" + h.host + ".want")
			intent, err := os.OpenFile(path, os.O_RDWR, 0600)
			if err != nil {
				t.Fatal(err)
			}
			defer intent.Close()
			h.Within(5*time.Second, "later intent available", func() bool {
				return syscall.Flock(int(intent.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil
			})
			marker := filepath.Join(path+".sent", fmt.Sprintf("%d.%d", h.asked(), newer.PID()))
			if tc.unwritableMarker {
				if err := os.MkdirAll(marker, 0700); err != nil {
					t.Fatal(err)
				}
			}
			unlock()
			h.Within(5*time.Second, "later mute completes despite contention", newer.Ended)
			newer.Wait().Want(0, "", "")
			h.wantMuted(true)
			data, err := os.ReadFile(path)
			fields := strings.Fields(string(data))
			if err != nil || len(fields) != 3 || fields[1] != strconv.Itoa(newer.PID()) || fields[2] != "mute" {
				t.Fatalf("expected later mute's unsettled record: %q %v", data, err)
			}
			if err := syscall.Flock(int(intent.Fd()), syscall.LOCK_UN); err != nil {
				t.Fatal(err)
			}
			h.signal(older, "older unmute", syscall.SIGCONT)
			older.Wait().Want(0, "", "")
			h.wantMuted(true)
			// A later user command remains possible and the previous
			// completion record is removed when superseded.
			info, err := os.Lstat(marker)
			if err != nil || tc.unwritableMarker && !info.IsDir() || !tc.unwritableMarker && !info.Mode().IsRegular() {
				t.Fatalf("completion marker: %v %v", info, err)
			}
			h.Beam("unmute").Want(0, "", "")
			h.wantMuted(false)
			info, err = os.Lstat(marker)
			if tc.unwritableMarker {
				if err != nil || !info.IsDir() {
					t.Errorf("unrelated marker path replaced: %v %v", info, err)
				}
			} else if !os.IsNotExist(err) {
				t.Errorf("obsolete completion marker remains: %v %v", info, err)
			}
		})
	}
}

func TestVolumePolicyLGLaterKilledUnmuteDoesNotCancelMute(t *testing.T) {
	h := newTV(t)
	h.appendConfig(tvCaps)
	h.sim.Set(to{"volume": 12, "muted": false})
	unlock := h.lock()
	defer unlock()
	older := h.startAsked("mute")
	before := h.muteSequence()
	later := h.start("unmute")
	h.Until("later unmute reserves its order", func() bool { return h.muteSequence() > before || later.Ended() })
	if later.Ended() {
		t.Fatalf("later unmute ended before it could be interrupted: %+v", later.Wait())
	}
	later.Signal(syscall.SIGTERM)
	later.Wait()
	unlock()
	older.Wait().Want(0, "", "")
	h.wantMuted(true)
}

func TestVolumePolicyLGPipeKeepsLastGoodSettings(t *testing.T) {
	const invalid = "[volume_limits\nsecret = 'fixture-private-value'"
	const warning = "lgtv pipe: config.toml could not be read; using last valid volume settings\n"
	for _, limited := range []bool{false, true} {
		t.Run(fmt.Sprint("limited=", limited), func(t *testing.T) {
			h := newTV(t)
			if limited {
				h.appendConfig(tvCaps)
				h.sim.Set(to{"volume": 25})
			}
			p := h.pipe("tv").opened()
			h.ConfigTOML(invalid)
			p.send("key VOLUMEUP", "key LEFT")
			h.Until("pipe continues after invalid settings", func() bool {
				return slices.Contains(h.state().Keys, "LEFT") && (!limited || strings.Contains(p.Err(), "volume limit is 25 right now")) || p.Ended()
			})
			if p.Ended() {
				t.Fatalf("pipe disconnected: %s", p.Err())
			}
			wantErr := warning
			if limited {
				h.wantVolume(25, false)
				wantErr += "lgtv pipe: key: volume limit is 25 right now\n"
				if !strings.Contains(p.Err(), "volume limit is 25 right now") {
					t.Errorf("missing prior cap refusal: %s", p.Err())
				}
			} else {
				h.wantVolume(13, false)
				if !slices.Contains(h.state().Keys, "VOLUMEUP") {
					t.Fatal("no-rules volume key did not reach TV")
				}
			}
			p.send("key VOLUMEDOWN", "key UP")
			h.Until("another key during the same invalid edit", func() bool { return slices.Contains(h.state().Keys, "UP") || p.Ended() })
			if limited {
				h.wantVolume(24, false)
			} else {
				h.wantVolume(12, false)
			}
			h.ConfigTOML("default='living'\n" + tvSettings("living", "lg", h.host) + strings.ReplaceAll(tvCaps, "max=25", "max=10"))
			p.send("key VOLUMEUP", "key RIGHT")
			h.Until("pipe applies newly valid settings", func() bool {
				return slices.Contains(h.state().Keys, "RIGHT") && strings.Contains(p.Err(), "volume limit is 10 right now") || p.Ended()
			})
			if p.Ended() || !strings.Contains(p.Err(), "volume limit is 10 right now") {
				t.Fatalf("new cap not applied: %s", p.Err())
			}
			wantErr += "lgtv pipe: key: volume limit is 10 right now\n"
			h.ConfigTOML(invalid)
			p.send("key VOLUMEUP", "key HOME")
			h.Until("pipe keeps the new rule during a second invalid edit", func() bool { return slices.Contains(h.state().Keys, "HOME") || p.Ended() })
			wantErr += warning + "lgtv pipe: key: volume limit is 10 right now\n"
			p.CloseInput()
			if result := p.Wait(); result.Code != 0 || result.Err != wantErr {
				t.Errorf("pipe exit=%d stderr=%q, want exit=0 stderr=%q", result.Code, result.Err, wantErr)
			}
		})
	}
}

// An editor may leave config.toml missing or empty for a moment as it saves: an open remote keeps
// its limit then too (#752).
func TestVolumePolicyLGPipeKeepsItsLimitWhileTheConfigIsSaved(t *testing.T) {
	for _, how := range []string{"missing", "empty"} {
		t.Run(how, func(t *testing.T) {
			h := newTV(t)
			h.appendConfig(tvCaps)
			h.sim.Set(to{"volume": 25})
			p := h.pipe("tv").opened()
			h.ConfigTOML("")
			if how == "missing" {
				if err := os.Remove(h.Path("config/beam/config.toml")); err != nil {
					t.Fatal(err)
				}
			}
			p.send("key VOLUMEUP", "key LEFT")
			h.Until("the key after it", func() bool { return slices.Contains(h.state().Keys, "LEFT") || p.Ended() })
			h.wantVolume(25, false)
			p.CloseInput()
			const want = "lgtv pipe: config.toml could not be read; using last valid volume settings\nlgtv pipe: key: volume limit is 25 right now\n"
			if r := p.Wait(); r.Code != 0 || r.Err != want {
				t.Errorf("exit %d, stderr %q, want %q", r.Code, r.Err, want)
			}
		})
	}
}

func TestVolumePolicyNoRulesUnmuteWithUnwritableState(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"volume": 12, "muted": true})
	// Keep learned settings readable. Remove the test's ordering files
	// and forbid creating new ones in its private state directory.
	path := h.Path("state/beam")
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{".want", ".want.seq", ".lock"} {
		if err := os.Remove(filepath.Join(path, "lg-"+h.host+suffix)); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(path, 0500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(path, 0700)
	h.Beam("unmute").Want(0, "", "")
	h.wantVolume(12, false)
}

func TestVolumePolicyLGDoctorWarnsAboutMisspeltRule(t *testing.T) {
	h := newTV(t)
	h.appendConfig(tvCaps + `
[volume_limits.tv.livng]
quiet_hours=[{from="00:00",to="12:00",max=10}]
`)
	r := h.Beam("doctor", "--json")
	if !strings.Contains(r.Out, "[volume_limits.tv.livng] names an unknown TV; this limit is not applied") {
		t.Errorf("doctor didn't identify the ignored rule: %s", r.Out)
	}
	h.Beam("vol", "26").WantMatch(1, "^$", ".*volume limit is 25 right now.*\n")
	h.wantVolume(12, false)
}

// The app's startup volume isn't left behind when the TV refuses to open it.
func TestVolumePolicyStartupVolumeIsPutBack(t *testing.T) {
	for name, c := range map[string]struct {
		caps string
		want int
		says string
	}{
		"no limit":        {"[volume_limits]\ntimezone = \"UTC\"\n[volume_limits.tv.living]\n", 40, ""},
		"a limit of 25":   {tvCaps, 20, "the volume is still 20; it was 40 before\n"},
		"within its rule": {strings.ReplaceAll(tvCaps, "max=25", "max=45"), 40, ""},
	} {
		t.Run(name, func(t *testing.T) {
			h := newTV(t)
			h.appendConfig(c.caps + "\napp_startup={netflix=20}")
			h.sim.Set(to{"volume": 40, "errors": to{"ssap://system.launcher/launch": "500 not now"}})
			r := h.Beam("app", "netflix")
			if r.Code != 1 || r.Out != "" || !strings.Contains(r.Err, "500 not now") || strings.Contains(r.Err, "the volume is still") != (c.says != "") || !strings.Contains(r.Err, c.says) {
				t.Errorf("%+v", r)
			}
			h.wantVolume(c.want, false)
		})
	}
}
