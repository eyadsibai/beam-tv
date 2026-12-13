package device

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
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
	Register("test-fake", func(c Config) Driver { return fake{c} })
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
	if _, err := Open(Config{Name: "x", Kind: "test-none"}); !errors.Is(err, ErrCantDo) {
		t.Errorf("a kind with no driver: %v", err)
	}
	defer func() {
		if recover() == nil {
			t.Error("a second driver for a kind is taken")
		}
	}()
	Register("test-fake", func(c Config) Driver { return fake{c} })
}
