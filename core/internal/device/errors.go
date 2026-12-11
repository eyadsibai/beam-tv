package device

import "errors"

// The kinds of failure every driver reports. errors.Is(err, ErrOff) and so on work on an
// *Error of that kind.
var (
	ErrOff         = errors.New("the TV is off")
	ErrUnreachable = errors.New("the TV can't be reached")
	ErrNoAnswer    = errors.New("the TV didn't answer")
	ErrRefused     = errors.New("the TV refused")
	ErrNotPaired   = errors.New("not paired with the TV")
	ErrCantDo      = errors.New("the TV can't do that")
)

// Error is a driver's failure: its kind (one of the Err values above), what to tell the
// user, and the error underneath, if any.
type Error struct {
	Kind error
	Msg  string
	Err  error
}

func (e *Error) Error() string {
	switch {
	case e.Msg != "":
		return e.Msg
	case e.Err != nil:
		return e.Err.Error()
	}
	return e.Kind.Error()
}

// Is makes errors.Is(err, ErrOff) true for an Error of kind ErrOff.
func (e *Error) Is(target error) bool { return target == e.Kind }

func (e *Error) Unwrap() error { return e.Err }

// Errorf is an Error of this kind saying msg.
func Errorf(kind error, msg string) *Error { return &Error{Kind: kind, Msg: msg} }

// Wrap is err as an Error of this kind, saying msg ("" says err's own message).
func Wrap(kind error, msg string, err error) *Error { return &Error{Kind: kind, Msg: msg, Err: err} }

// KindOf is the kind of err (ErrOff, ...), or nil when it isn't one of them.
func KindOf(err error) error {
	for _, k := range []error{ErrOff, ErrUnreachable, ErrNoAnswer, ErrRefused, ErrNotPaired, ErrCantDo} {
		if errors.Is(err, k) {
			return k
		}
	}
	return nil
}
