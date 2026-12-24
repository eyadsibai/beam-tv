package device

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

func TestErrorsAreTyped(t *testing.T) {
	under := errors.New("connection refused")
	err := fmt.Errorf("status: %w", Wrap(ErrUnreachable, "TV at 192.0.2.5 not reachable", under))
	if !errors.Is(err, ErrUnreachable) || errors.Is(err, ErrOff) {
		t.Error("errors.Is doesn't follow the kind")
	}
	if !errors.Is(err, under) {
		t.Error("the error underneath is lost")
	}
	if KindOf(Errorf(ErrBusy, "busy")) != ErrBusy {
		t.Error("KindOf(ErrBusy)")
	}
	if KindOf(err) != ErrUnreachable || KindOf(under) != nil {
		t.Error("KindOf")
	}
	var de *Error
	if !errors.As(err, &de) || de.Error() != "TV at 192.0.2.5 not reachable" {
		t.Errorf("message: %v", de)
	}
	for _, c := range []struct {
		err  *Error
		want string
	}{
		{Errorf(ErrCantDo, "can't"), "can't"},
		{Wrap(ErrNoAnswer, "", under), "connection refused"},
		{&Error{Kind: ErrNotPaired}, "not paired with the TV"},
	} {
		if c.err.Error() != c.want {
			t.Errorf("%q, want %q", c.err.Error(), c.want)
		}
	}
}

type fake struct{ c Config }

func (f fake) Info() Info { return Info{Kind: f.c.Kind, Name: f.c.Name, Host: f.c.Host} }
func (f fake) Connect(context.Context, PairMode) (Session, error) {
	return nil, Errorf(ErrOff, "off")
}

func TestRegistry(t *testing.T) {
	Register("test-fake", Kind{New: func(c Config) Driver { return fake{c} }})
	t.Cleanup(func() {
		tvs.forget("test-fake")
	})
	if !Has("test-fake") || Has("test-none") {
		t.Error("Has")
	}
	found := false
	for _, k := range Kinds() {
		found = found || k == "test-fake"
	}
	if !found {
		t.Errorf("Kinds: %q", Kinds())
	}
	d, err := Open(Config{Name: "den", Kind: "test-fake", Host: "192.0.2.7"})
	if err != nil {
		t.Fatal(err)
	}
	if got := d.Info(); !reflect.DeepEqual(got, Info{"test-fake", "den", "192.0.2.7"}) {
		t.Errorf("Info: %+v", got)
	}
	if _, err := d.Connect(context.Background(), PairNever); !errors.Is(err, ErrOff) {
		t.Errorf("Connect: %v", err)
	}
	if _, err := Open(Config{Name: "x", Kind: "test-none"}); err == nil || err.Error() != "no driver for test-none TVs (x)" {
		t.Errorf("a kind with no driver: %v", err)
	}
	if _, err := Open(Config{Name: "x", Kind: "test-none"}); !errors.Is(err, ErrCantDo) {
		t.Errorf("a kind with no driver: %v", err)
	}
	defer func() {
		if got := recover(); got != "device: two drivers for test-fake" {
			t.Errorf("a second driver for a kind: %v", got)
		}
	}()
	Register("test-fake", Kind{New: func(c Config) Driver { return fake{c} }})
}

type fakeSpeaker struct {
	Speaker
	c SpeakerConfig
}

func (f fakeSpeaker) Info() Info { return Info{Kind: f.c.Kind, Name: f.c.Name, Host: f.c.Host} }

func TestSpeakerRegistry(t *testing.T) {
	RegisterSpeaker("test-spk", func(c SpeakerConfig) (Speaker, error) {
		if c.Field("port") == "bad" {
			return nil, errors.New("bad port")
		}
		return fakeSpeaker{c: c}, nil
	})
	t.Cleanup(func() {
		speakers.forget("test-spk")
	})
	if !HasSpeaker("test-spk") || HasSpeaker("test-none") || Has("test-spk") {
		t.Error("HasSpeaker")
	}
	found := false
	for _, k := range SpeakerKinds() {
		found = found || k == "test-spk"
	}
	if !found {
		t.Errorf("SpeakerKinds: %q", SpeakerKinds())
	}
	s, err := OpenSpeaker(SpeakerConfig{Name: "den", Kind: "test-spk", Host: "192.0.2.8"})
	if err != nil || s.Info() != (Info{"test-spk", "den", "192.0.2.8"}) {
		t.Errorf("OpenSpeaker: %v %v", s, err)
	}
	if _, err := OpenSpeaker(SpeakerConfig{Kind: "test-spk", Fields: map[string]string{"port": "bad"}}); err == nil {
		t.Error("the driver's error is lost")
	}
	if _, err := OpenSpeaker(SpeakerConfig{Name: "y", Kind: "test-none"}); err == nil || err.Error() != "no driver for test-none speakers (y)" {
		t.Errorf("a kind of speaker with no driver: %v", err)
	}
	if _, err := OpenSpeaker(SpeakerConfig{Kind: "test-none"}); !errors.Is(err, ErrCantDo) {
		t.Errorf("a kind with no driver: %v", err)
	}
	if KindOf(Errorf(ErrBadReply, "x")) != ErrBadReply {
		t.Error("KindOf(ErrBadReply)")
	}
	defer func() {
		if got := recover(); got != "device: two speaker drivers for test-spk" {
			t.Errorf("a second speaker driver for a kind: %v", got)
		}
	}()
	RegisterSpeaker("test-spk", func(SpeakerConfig) (Speaker, error) { return nil, nil })
}

func TestPlayingJSONAndClock(t *testing.T) {
	if PlayingJSON(nil) != nil {
		t.Error("nothing isn't null")
	}
	p := &Playing{App: "A", Package: "a.b", Title: "T", State: "paused", Position: 61500 * time.Millisecond}
	if got := py.Dumps(PlayingJSON(p), false); got != `{"app": "A", "package": "a.b", "id": "", "title": "T", "channel": "", "state": "paused", "position": 61, "duration": 0}` {
		t.Errorf("%s", got)
	}
	for d, want := range map[time.Duration]string{0: "0:00", 59 * time.Second: "0:59", time.Hour - time.Second: "59:59", time.Hour: "1:00:00", 3723 * time.Second: "1:02:03"} {
		if got := Clock(d); got != want {
			t.Errorf("%v: %s", d, got)
		}
	}
}
