package device

import (
	"errors"
	"syscall"
)

// Why pairing failed, in the same words for setup, pair and doctor (#758): what was seen, the
// likely cause where that's a guess, and one thing to do. Each driver names the cause in its
// errors and registers its kind's words, which can be read without opening a TV.

var (
	// ErrPairDenied is the TV refusing this computer: somebody said No to it there, now or
	// before. It's under an Error of another kind.
	ErrPairDenied = errors.New("the TV refused this computer")
	// ErrPairCode is the TV not taking the code typed, and ErrPairClosed the TV ending the
	// pairing with no reason given. They're under an Error of another kind.
	ErrPairCode   = errors.New("the TV didn't take the code")
	ErrPairClosed = errors.New("the TV closed the pairing")
	// ErrPairNoWord is a TV that took the connection to pair, and didn't say in time whether it
	// lets this computer in. It's under an Error of kind ErrNoAnswer.
	ErrPairNoWord = errors.New("the TV didn't say whether it accepts this computer")
)

// PairCause is why a pairing failed, as far as what the TV did tells.
type PairCause int

const (
	PairUnknown    PairCause = iota
	PairDenied               // the TV refused this computer
	PairUnanswered           // its prompt was up, and nobody answered it
	PairNoWord               // it took the connection, and didn't say in time whether it lets this computer in
	PairWrongCode            // it didn't take the code
	PairClosed               // it ended the pairing, and didn't say why
	PairStandby              // it says it isn't on
	PairPortShut             // its address answers, and refuses the port to pair at
)

// PairCauseOf is why pairing failed with err.
func PairCauseOf(err error) PairCause {
	for _, c := range []struct {
		err   error
		cause PairCause
	}{{ErrPairDenied, PairDenied}, {ErrPairPromptTimeout, PairUnanswered}, {ErrPairCode, PairWrongCode}, {ErrPairClosed, PairClosed},
		{ErrOff, PairStandby}, {syscall.ECONNREFUSED, PairPortShut}, {ErrPairNoWord, PairNoWord}} {
		if errors.Is(err, c.err) {
			return c.cause
		}
	}
	return PairUnknown
}

// PairAdvice is what to say of a cause. Seen is a fact ("" when the error has said it), Likely
// a guess ("" when there's nothing to guess), and Try one thing to do.
type PairAdvice struct{ Seen, Likely, Try string }

// Lines are the advice's, as they're printed.
func (a PairAdvice) Lines() (lines []string) {
	if a.Seen != "" {
		lines = append(lines, a.Seen)
	}
	if a.Likely != "" {
		lines = append(lines, "Likely: "+a.Likely)
	}
	if a.Try != "" {
		lines = append(lines, "Try: "+a.Try)
	}
	return lines
}

// PairWords are a kind's words, for the causes it can tell.
type PairWords map[PairCause]PairAdvice

var pairWords = newRegistry[PairWords]("pairing words")

// RegisterPairWords makes the words of a kind of TV known. Its driver does, once, from init.
func RegisterPairWords(kind string, words PairWords) { pairWords.register(kind, words) }

// PairAdviceFor is what this kind of TV has to say of a cause; ok is false when it's nothing.
func PairAdviceFor(kind string, cause PairCause) (advice PairAdvice, ok bool) {
	words, _ := pairWords.lookup(kind)
	advice, ok = words[cause]
	return advice, ok
}

// Way is how this computer reaches a TV, for when it doesn't answer.
type Way struct {
	Silent bool // nothing at the TV's address took a connection or refused one
	// Through is the interface that what's sent to the TV leaves by, and Home the one that's
	// in the TV's own network: "" when it isn't known, or there's none.
	Through, Home string
}

// advice names the VPN only when the TV is silent: some reach theirs through one on purpose.
func (w Way) advice() PairAdvice {
	if !w.Silent || w.Through == "" || w.Home == "" || w.Through == w.Home {
		return PairAdvice{}
	}
	return PairAdvice{Seen: "Traffic to this TV goes through " + w.Through + ", not " + w.Home + ".",
		Likely: "the VPN is in the way.", Try: "turn off the VPN on " + w.Through + " and run it again."}
}

// PairFailed are the lines to add to err, a failure to pair with a TV of this kind: none when
// there's nothing to add. way (nil: not looked at) is asked only when err doesn't say why.
func PairFailed(kind string, err error, way func() Way) []string {
	cause := PairCauseOf(err)
	if cause == PairUnknown {
		if way == nil {
			return nil
		}
		return way().advice().Lines()
	}
	advice, _ := PairAdviceFor(kind, cause)
	return advice.Lines()
}

// NothingAnswered are the lines for a search that nothing at all answered. When something did that
// isn't a TV, this computer can reach others on its network, and they aren't for it.
func NothingAnswered() []string {
	return PairAdvice{Seen: "Nothing answered on this network.",
		Likely: "the TV is off, or this is a guest network or a router that keeps devices apart.",
		Try:    "turn the TV on and use the same Wi-Fi as the TV."}.Lines()
}
