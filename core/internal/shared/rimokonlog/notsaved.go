package rimokonlog

import (
	"errors"
	"sync"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

var saidNotSaved sync.Map // by TV kind

// NotSaved says, once a run, why the address a TV of this kind answered at isn't saved, when
// that's the config's doing: beam then looks for the TV each time. False for
// any other error, which its driver logs.
func NotSaved(kind string, err error) bool {
	var unsafe config.Unsafe
	var notPlain config.NotPlain
	var why string
	switch {
	case errors.As(err, &unsafe):
		why = unsafe.ForLog()
	case errors.As(err, &notPlain):
		why = notPlain.ForLog()
	default:
		return false
	}
	if _, said := saidNotSaved.LoadOrStore(kind, true); !said {
		LogSafe("beam-core", "INFO", kind+": the TV's address isn't saved, so it may be looked for each time: "+
			"the config isn't changed: "+why, "")
	}
	return true
}
