package remotev2

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/pbwire"
)

// The golden bytes, made with androidtvremote2 (tests/fixtures/atvremote/make.py)
var fixtures = filepath.Join("..", "..", "..", "..", "..", "tests", "fixtures", "atvremote")

func golden(t *testing.T, name string) []byte {
	t.Helper()
	text, err := os.ReadFile(filepath.Join(fixtures, name+".hex"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := hex.DecodeString(strings.TrimSpace(string(text)))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The pairing steps are the library's, byte for byte.
func TestPairingMessagesAreTheLibrarys(t *testing.T) {
	for name, got := range map[string][]byte{
		"client-pairing-request": pairingRequest("Beam"),
		"client-options":         options(),
		"client-configuration":   configuration(),
	} {
		if want := golden(t, name); !bytes.Equal(got, want) {
			t.Errorf("%s:\n got %x\nwant %x", name, got, want)
		}
	}
	// the secret message, for secrets.json's first vector
	v := vectors(t)[0]
	secret, ok := Secret(v.client, v.server, v.Code)
	if !ok {
		t.Fatal("the first vector's code is refused")
	}
	if got, want := secretMessage(secret), golden(t, "client-secret"); !bytes.Equal(got, want) {
		t.Errorf("client-secret:\n got %x\nwant %x", got, want)
	}
}

// tv is the TV's end of a remote connection made with net.Pipe.
type tv struct {
	t *testing.T
	c net.Conn
	r *bufio.Reader
}

func pipeRemote(t *testing.T, on func(Event)) (*Remote, *tv) {
	t.Helper()
	return pipeRemoteWith(t, -1, 5*time.Second, on)
}

// pipeRemoteWith is pipeRemote with an idle timeout (negative: none) and a write timeout.
func pipeRemoteWith(t *testing.T, idle, write time.Duration, on func(Event)) (*Remote, *tv) {
	t.Helper()
	a, b := net.Pipe()
	r := newRemote(a, idle, write, on)
	t.Cleanup(func() { b.Close(); r.Close() })
	return r, &tv{t: t, c: b, r: bufio.NewReader(b)}
}

func (v *tv) say(msgs ...[]byte) {
	v.t.Helper()
	for _, m := range msgs {
		v.c.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if _, err := v.c.Write(pbwire.AppendFrame(nil, m)); err != nil {
			v.t.Fatal(err)
		}
	}
}

func (v *tv) hear() []byte {
	v.t.Helper()
	v.c.SetReadDeadline(time.Now().Add(5 * time.Second))
	m, err := pbwire.ReadFrame(v.r, maxFrame)
	if err != nil {
		v.t.Fatal(err)
	}
	return m
}

func (v *tv) expect(name string) {
	v.t.Helper()
	if got, want := v.hear(), golden(v.t, name); !bytes.Equal(got, want) {
		v.t.Errorf("%s:\n got %x\nwant %x", name, got, want)
	}
}

// The session make.py has the library go through, here: the same TV messages in, the
// same bytes out.
func TestARemoteSessionIsTheLibrarys(t *testing.T) {
	r, v := pipeRemote(t, nil)
	v.say(golden(t, "tv-configure"))
	v.expect("client-configure")
	v.say(golden(t, "tv-set-active"))
	v.expect("client-set-active")
	v.say(golden(t, "tv-ping"))
	v.expect("client-ping-response")
	v.say(golden(t, "tv-ime-key-inject-field"))
	// (the library takes a message in as it comes; here the reader takes it in on its own
	// goroutine, so the text's counters wait for it)
	waitFor(t, "the field's counters", func() bool { return r.State().FieldCounter == 1 })

	sends := []struct {
		name string
		send func() error
	}{
		{"client-key-power", func() error { return r.SendKey(mustKey(t, "POWER"), Short) }},
		{"client-key-dpad-up", func() error { return r.SendKey(mustKey(t, "KEYCODE_DPAD_UP"), Short) }},
		{"client-key-volume-mute", func() error { return r.SendKey(mustKey(t, "VOLUME_MUTE"), Short) }},
		{"client-app-link-market", func() error { return r.LaunchApp("market://launch?id=com.netflix.ninja") }},
		{"client-app-link-youtube", func() error { return r.LaunchApp("https://www.youtube.com/watch?v=dQw4w9WgXcQ") }},
		{"client-ime-batch-edit", func() error { return r.SendText("hello wörld") }},
	}
	for _, s := range sends {
		errc := make(chan error, 1)
		go func() { errc <- s.send() }() // (a pipe: the write waits for the read)
		v.expect(s.name)
		if err := <-errc; err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
	}
	if st := r.State(); st.Features != 615&tvFeatures(t) || st.App != "com.google.android.youtube.tv" ||
		st.ImeCounter != 2 || st.FieldCounter != 1 || st.Device.Vendor == "" || st.Device.Model == "" {
		t.Errorf("state: %+v", st)
	}
}

func tvFeatures(t *testing.T) int {
	m, _ := pbwire.Parse(golden(t, "tv-configure"))
	cfg, _, _ := m.Message(rmConfigure)
	return int(cfg.Int32(1))
}

func mustKey(t *testing.T, name string) KeyCode {
	t.Helper()
	k, ok := Key(name)
	if !ok {
		t.Fatalf("no key %q", name)
	}
	return k
}

// A message longer than 127 bytes goes with a two-byte length, as the library frames it.
func TestALongMessageIsFramedAsTheLibraryFramesIt(t *testing.T) {
	long := "https://www.youtube.com/watch?v=dQw4w9WgXcQ&list=PL" + strings.Repeat("x", 160)
	if got, want := appLinkLaunch(long), golden(t, "client-app-link-long"); !bytes.Equal(got, want) {
		t.Fatalf("got %x\nwant %x", got, want)
	}
	if got, want := pbwire.AppendFrame(nil, appLinkLaunch(long)), golden(t, "framed"); !bytes.Equal(got, want) {
		t.Fatalf("framed: got %x\nwant %x", got, want)
	}
}

// What the TV says goes into the state, and out as events, as the library takes it.
func TestWhatTheTVSays(t *testing.T) {
	events := make(chan Event, 16)
	r, v := pipeRemote(t, func(e Event) { events <- e })
	next := func() Event {
		t.Helper()
		select {
		case e := <-events:
			return e
		case <-time.After(5 * time.Second):
			t.Fatal("no event")
		}
		return Event{}
	}

	v.say(golden(t, "tv-start-standby"))
	if e := next(); e.Kind != EventPower || e.On {
		t.Errorf("start standby: %+v", e)
	}
	select {
	case <-r.startedCh:
	default:
		t.Error("remote_start starts the remote")
	}
	v.say(golden(t, "tv-start-on"))
	if e := next(); e.Kind != EventPower || !e.On || !r.State().On {
		t.Errorf("start on: %+v", e)
	}
	v.say(golden(t, "tv-volume-muted"))
	if e := next(); e.Kind != EventVolume || e.Volume != (Volume{Level: 7, Max: 100, Muted: true}) {
		t.Errorf("volume: %+v", e)
	}
	if vol := r.State().Volume; vol == nil || *vol != (Volume{Level: 7, Max: 100, Muted: true}) {
		t.Errorf("state volume: %+v", vol)
	}
	v.say(golden(t, "tv-ime-key-inject"))
	if e := next(); e.Kind != EventApp || e.App != "com.google.android.tvlauncher" {
		t.Errorf("app: %+v", e)
	}
	// counter 1, no field: the field counter is missing, so a batch edit's fills it, and
	// an ime_show_request's sets it
	st := r.State()
	if st.ImeCounter != 1 || st.FieldCounter != 0 {
		t.Errorf("counters: %+v", st)
	}
	edit := imeBatchEdit(9, 5, "x")
	v.say(edit)
	v.say(golden(t, "tv-start-on")) // (an event after it: the edit has been taken in)
	next()
	if st := r.State(); st.ImeCounter != 1 || st.FieldCounter != 5 {
		t.Errorf("a batch edit fills only the counter that's missing: %+v", st)
	}
	v.say(golden(t, "tv-ime-show"), golden(t, "tv-start-on"))
	next()
	if st := r.State(); st.FieldCounter != 1 {
		t.Errorf("ime_show_request sets the field counter: %+v", st)
	}

	// counters from the field's own status (both had): a batch edit leaves them alone
	v.say(golden(t, "tv-ime-key-inject-field"))
	next()
	v.say(imeBatchEdit(9, 5, "x"), golden(t, "tv-start-on"))
	next()
	if st := r.State(); st.ImeCounter != 2 || st.FieldCounter != 1 {
		t.Errorf("a batch edit after the field's status: %+v", st)
	}

	v.say(golden(t, "tv-link-refused"))
	e := next()
	if e.Kind != EventError || !e.RefusedLink() || len(e.Refused) != 1 {
		t.Errorf("a refused link: %+v", e)
	}
	if s := strings.ToLower(strings.Join(e.Refused, " ")); strings.Contains(s, "market") || strings.Contains(s, "nothing") {
		t.Errorf("the refused link is in the event: %q", s)
	}

	v.say([]byte{0xff}, golden(t, "tv-start-on")) // a message that doesn't parse is skipped
	next()
}

// The library answers a configure with what both sides do: what it asks for, and the TV has.
func TestTheFeaturesAreBothSides(t *testing.T) {
	_, v := pipeRemote(t, nil)
	v.say(remote(rmConfigure, pbwire.AppendInt3(nil, 1, FeatureKey|FeatureVoice)))
	m, _ := pbwire.Parse(v.hear())
	cfg, _, _ := m.Message(rmConfigure)
	if cfg.Int32(1) != FeatureKey {
		t.Fatalf("code1 %d, want %d", cfg.Int32(1), FeatureKey)
	}
	v.say(golden(t, "tv-set-active"))
	m, _ = pbwire.Parse(v.hear())
	act, _, _ := m.Message(rmSetActive)
	if act.Int32(1) != FeatureKey {
		t.Fatalf("set_active %d", act.Int32(1))
	}
}

// A TV that can't take keys, or links, is reported once, in the library's words; one that
// can is not.
func TestAMissingFeatureIsReported(t *testing.T) {
	both := FeatureKey | FeatureAppLink
	for has, want := range map[int][]string{both: nil, FeatureAppLink: {noKeys}, FeatureKey: {noAppLinks}, 0: {noKeys, noAppLinks}} {
		events := make(chan Event, 4)
		_, v := pipeRemote(t, func(e Event) { events <- e })
		v.say(remote(rmConfigure, pbwire.AppendInt3(nil, 1, int64(has))))
		v.hear()
		v.say(golden(t, "tv-start-on")) // its event comes after the configure's, if there was one
		var got []Event
		for {
			select {
			case e := <-events:
				if e.Kind != EventPower {
					got = append(got, e)
					continue
				}
			case <-time.After(5 * time.Second):
				t.Fatal("no event for remote_start")
			}
			break
		}
		if want == nil && len(got) == 0 {
			continue
		}
		if want == nil || len(got) != 1 || got[0].Kind != EventUnsupported || !slices.Equal(got[0].Unsupported, want) {
			t.Errorf("features %b: %+v, want %q", has, got, want)
		}
	}
}

func TestNoTextIsNoMessage(t *testing.T) {
	r, _ := pipeRemote(t, nil)
	if err := r.SendText(""); err == nil {
		t.Fatal("empty text was sent")
	}
}

// A message whose submessage doesn't parse is skipped whole, as the library's
// ParseFromString fails on it: a remote_configure like that gets no answer.
func TestAConfigureThatDoesntParseIsSkipped(t *testing.T) {
	_, v := pipeRemote(t, nil)
	v.say(remote(rmConfigure, []byte{0x08}))                             // its own fields cut short
	v.say(remote(rmConfigure, pbwire.AppendBytes(nil, 2, []byte{0x08}))) // its device_info's
	v.say(golden(t, "tv-configure"))
	v.expect("client-configure") // the first answer is to the good one
}
