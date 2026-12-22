package device

import (
	"context"
	"errors"
	"testing"
)

// The embeddable stubs say what the TV can't do, in the words the drivers used.
func TestCantStubs(t *testing.T) {
	ctx := context.Background()
	_, apps := NoApps{}.Apps(ctx)
	_, fg := NoApps{}.Foreground(ctx)
	_, inputs := NoInputs{}.Inputs(ctx)
	for _, c := range []struct {
		err  error
		want string
	}{
		{apps, "can't list its apps"},
		{NoApps{}.Launch(ctx, App{}, nil), "can't open apps"},
		{NoApps{}.Quit(ctx, App{}), "can't close apps"},
		{fg, "can't say which app is on screen"},
		{inputs, "can't list its inputs"},
		{NoInputs{}.SetInput(ctx, Input{}), "can't switch inputs"},
		{NoKeys{}.Key(ctx, "HOME"), "can't press keys"},
	} {
		if !errors.Is(c.err, ErrUnsupported) || c.err.Error() != c.want {
			t.Errorf("%v, want %q (ErrUnsupported)", c.err, c.want)
		}
	}
}
