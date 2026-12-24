package samsung

// What only the Python samsungtv's unit tests checked, kept when it went (#98, part 5).

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// The note that a TV won't list its apps lasts ten minutes; one from the future (the clock
// went back) is as good as none.
func TestUnlistedNoteExpires(t *testing.T) {
	fresh(t, living)
	s := connect(t, newFakeTV(t).driver())
	if s.wontList() {
		t.Error("no note")
	}
	os.MkdirAll(config.StateDir(), 0o700)
	os.WriteFile(s.unlistedNote(), nil, 0o600)
	for _, c := range []struct {
		age  time.Duration
		want bool
	}{{time.Second, true}, {unlistedFor - 10*time.Second, true}, {unlistedFor + 5*time.Second, false}, {-time.Minute, false}} {
		at := time.Now().Add(-c.age)
		os.Chtimes(s.unlistedNote(), at, at)
		if got := s.wontList(); got != c.want {
			t.Errorf("a note %v old: %v", c.age, got)
		}
	}
}

// A pairing's token lands in a file that's private before the TV issues it, and no other
// attempt's file is touched, whether it works or not.
func TestPairStagesPrivately(t *testing.T) {
	fresh(t, living)
	tv := newFakeTV(t)
	others := []string{"living.samsung-token.new", "living.samsung-token.other.new"}
	for _, f := range others {
		config.WritePrivate(filepath.Join(config.KeysDir(), f), []byte("THEIRS"))
	}
	staged := 0
	tv.set(func() {
		tv.onPrompt = func() {
			files, _ := filepath.Glob(filepath.Join(config.KeysDir(), "*.new"))
			for _, f := range files {
				if b, _ := os.ReadFile(f); len(b) != 0 {
					continue // another attempt's
				}
				staged++
				if st, err := os.Stat(f); err != nil || st.Mode().Perm() != 0o600 {
					t.Errorf("%s: %v %v", f, st, err)
				}
			}
		}
	})
	var out bytes.Buffer
	if _, err := tv.driver().Pair(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	tv.set(func() { tv.deny = "ms.channel.unauthorized" })
	if _, err := tv.driver().Pair(context.Background(), &out); err == nil {
		t.Error("denied: no error")
	}
	if staged != 1 {
		t.Errorf("%d files were being paired into", staged)
	}
	if got := strings.Join(keysDir(t), " "); got != "living.samsung-token "+strings.Join(others, " ") {
		t.Errorf("keys %s", got)
	}
	for _, f := range others {
		if b, _ := os.ReadFile(filepath.Join(config.KeysDir(), f)); string(b) != "THEIRS" {
			t.Errorf("%s: %q", f, b)
		}
	}
}

// The token of the TV at SAMSUNGTV_HOST and the configured TV's never take each other's place.
func TestOverrideTokensStayApart(t *testing.T) {
	fresh(t, "default = \"living\"\ntv.living.kind = \"samsung\"\ntv.living.host = \"127.0.0.9\"\n")
	tv := newFakeTV(t)
	d := tv.driver()
	d.host = "127.0.0.9"
	main := filepath.Join(config.KeysDir(), "living.samsung-token")
	own := filepath.Join(config.KeysDir(), "override-127.0.0.1.token")
	config.WritePrivate(main, []byte("CONFIGURED"))
	t.Setenv("SAMSUNGTV_HOST", "127.0.0.1")
	var out bytes.Buffer
	if _, err := d.Pair(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(own); string(b) != "12345678" {
		t.Errorf("the override's %q", b)
	}
	tv.set(func() { tv.noToken, tv.tokens = true, map[string]bool{} })
	if _, err := d.Pair(context.Background(), &out); err != nil { // no token issued: only its own goes
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(main); string(b) != "CONFIGURED" || fileExists(own) {
		t.Errorf("the configured TV's %q, the override's there: %v", b, fileExists(own))
	}
	// the configured TV's own address is the configured TV
	t.Setenv("SAMSUNGTV_HOST", "127.0.0.9")
	if f, err := d.tokenFile(); f != main || err != nil {
		t.Errorf("its own address: %s %v", f, err)
	}
	// an address that isn't a file name is still one file in keys/
	for _, addr := range []string{"fe80::1%en0/../x", "../../x", ".."} {
		t.Setenv("SAMSUNGTV_HOST", addr)
		if f, _ := d.tokenFile(); filepath.Dir(f) != config.KeysDir() || !strings.HasPrefix(filepath.Base(f), "override-") {
			t.Errorf("%s: %s", addr, f)
		}
	}
	// a token left from an override doesn't replace the one the configured TV has
	t.Setenv("SAMSUNGTV_HOST", "")
	config.WritePrivate(filepath.Join(config.KeysDir(), "override-127.0.0.9.token"), []byte("STALE"))
	if f, _ := d.tokenFile(); f != main {
		t.Errorf("with a stale one: %s", f)
	}
	if b, _ := os.ReadFile(main); string(b) != "CONFIGURED" {
		t.Errorf("with a stale one: %q", b)
	}
}

// A reply that isn't a TV's: not an object is no answer, and an object with no device
// description is a TV that's on, but never one the power toggle is sent to.
func TestOddReplies(t *testing.T) {
	fresh(t, living)
	tv := newFakeTV(t)
	d := tv.driver()
	ctx := context.Background()
	for _, body := range []string{"[]", `"text"`, "3", "[1]", "not json", ""} {
		tv.set(func() { tv.info = "=" + body })
		if in, ok := d.deviceInfo(ctx, "127.0.0.1", time.Second); ok {
			t.Errorf("%s: %v", body, in)
		}
	}
	for _, body := range []string{`{"device": "x"}`, `{"device": null}`, `{"device": 5}`, "{}"} {
		tv.set(func() { tv.info = "=" + body })
		if in, ok := d.deviceInfo(ctx, "127.0.0.1", time.Second); !ok || in.described || !poweredOn(in.dev) {
			t.Errorf("%s: %v %v", body, in, ok)
		}
		if _, err := d.TurnOff(ctx); err == nil || !strings.Contains(err.Error(), "isn't a device description") {
			t.Errorf("%s: off: %v", body, err)
		}
	}
	// an older TV, whose description doesn't say its power state, is on if it answers
	tv.set(func() { tv.info = `={"device": {"name": "older TV"}}` })
	if _, err := d.TurnOff(ctx); err != nil {
		t.Errorf("older: %v", err)
	}
	if keys, _, _, _, _ := tv.state(); strings.Join(keys, " ") != "KEY_POWER" {
		t.Errorf("keys %v", keys)
	}
}
