package lg

import "github.com/eyadsibai/beam-tv/core/internal/shared/term"

// The raw terminal is shared/term's now; the remote's and the pipe's tests here call it
// by the names it had in this package.
var (
	getTermios    = term.Get
	interruptible = term.Interruptible
)
