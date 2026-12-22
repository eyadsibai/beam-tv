package device

import "context"

// Stubs for what a kind of TV can't do at all, to embed in a Session. Each method is the
// Unsupported error beam says for it; a driver that can do one part defines that method
// itself, and its own wins over the embedded one.

// NoApps is a TV with no apps beam can list, open, close or see on screen.
type NoApps struct{}

func (NoApps) Apps(context.Context) ([]App, error) { return nil, Unsupported("list its apps") }

func (NoApps) Launch(context.Context, App, Params) error { return Unsupported("open apps") }

func (NoApps) Quit(context.Context, App) error { return Unsupported("close apps") }

func (NoApps) Foreground(context.Context) (App, error) {
	return App{}, Unsupported("say which app is on screen")
}

// NoInputs is a TV with no inputs beam can list or switch to.
type NoInputs struct{}

func (NoInputs) Inputs(context.Context) ([]Input, error) { return nil, Unsupported("list its inputs") }

func (NoInputs) SetInput(context.Context, Input) error { return Unsupported("switch inputs") }

// NoKeys is a TV that takes no remote keys.
type NoKeys struct{}

func (NoKeys) Key(context.Context, Key) error { return Unsupported("press keys") }
