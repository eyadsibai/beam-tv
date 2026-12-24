package dlna

import (
	"errors"
	"io"
	"regexp"
	"strconv"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

// rejected is an answer to a command that isn't a 2xx.
type rejected struct {
	text   string
	answer *httpError
}

func (e *rejected) Error() string { return e.text }
func (e *rejected) Unwrap() error { return e.answer }

// Answered says whether err is what the TV answered, not that it said nothing.
func Answered(err error) bool {
	var he *httpError
	return errors.As(err, &he)
}

var upnpErrorRE = regexp.MustCompile(`<errorCode>\s*(\d{1,5})\s*</errorCode>`)

// Why is what went wrong with a command, for a log: no address, and none of the TV's own words.
func Why(err error) string {
	var he *httpError
	if errors.As(err, &he) {
		why := "HTTP " + strconv.Itoa(he.code)
		if m := upnpErrorRE.FindSubmatch(he.body); m != nil {
			why += ", UPnP error " + string(m[1])
		}
		return why
	}
	var slow interface{ Timeout() bool }
	if errors.As(err, &slow) && slow.Timeout() {
		return "no answer"
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return "the TV hung up"
	}
	if s, ok := py.OSError(err); ok {
		return s
	}
	return "no answer"
}
