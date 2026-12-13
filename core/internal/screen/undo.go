package screen

import (
	"context"
	"os"
	"slices"
)

// undoList is what puts the desktop back, built up as a screen is started: each entry goes
// on before its step is taken (a step that was interrupted may have happened), so each must
// look at what's there and do nothing when there's nothing to undo. The last entry runs first.
type undoList []func(ctx context.Context)

func (u *undoList) add(f func(ctx context.Context)) { *u = append(*u, f) }

// run undoes it all, also after the signal that ended ctx. (Every program has a time limit
// of its own, so one that hangs can't hold up the rest.)
func (u *undoList) run(ctx context.Context) {
	ctx = context.WithoutCancel(ctx)
	for _, f := range slices.Backward(*u) {
		f(ctx)
	}
	*u = nil
}

// through does a step that must be done even if a signal comes: the program running then is
// cut short and the step done again (so it must be one that can be), without the signal.
func through(ctx context.Context, step func(ctx context.Context)) {
	if ctx.Err() == nil {
		step(ctx)
		if ctx.Err() == nil {
			return
		}
	}
	step(context.WithoutCancel(ctx))
}

// keepFiles is an undo that gives files back what's in them now, or their absence.
func keepFiles(paths ...string) func(context.Context) {
	type kept struct {
		path string
		text []byte
		mode os.FileMode
	}
	var was []kept
	for _, p := range paths {
		k := kept{path: p}
		if st, err := os.Stat(p); err == nil {
			k.text, err = os.ReadFile(p)
			if err != nil {
				continue // not readable: nothing here will write it either
			}
			k.mode = st.Mode().Perm()
			if k.text == nil {
				k.text = []byte{}
			}
		}
		was = append(was, k)
	}
	return func(context.Context) {
		for _, k := range was {
			if k.text == nil {
				os.Remove(k.path)
			} else if now, err := os.ReadFile(k.path); err != nil || string(now) != string(k.text) {
				os.WriteFile(k.path, k.text, k.mode)
			}
		}
	}
}
