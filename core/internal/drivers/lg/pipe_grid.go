package lg

import (
	"errors"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

// The interval for gathering adjacent grid edits. Tests hold it open.
var pipeGridGatherWait = 350 * time.Millisecond

// pipeErr is how the grid's failures read: str() of what Python raised.
func pipeErr(err error) string {
	var ke keyError
	if errors.As(err, &ke) {
		return ke.Error()
	}
	if errors.Is(err, errNoAnswer) {
		return ""
	}
	if s, ok := py.OSError(err); ok {
		return s
	}
	return err.Error()
}
