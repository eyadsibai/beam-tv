package cec

import (
	"math"
	"os"
	"strconv"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/jsonv"
	"github.com/eyadsibai/beam-tv/core/internal/shared/textfmt"
)

// secs is a wait in seconds, kept as cectv keeps it, so that the messages that name one
// ("within 25s", or "within 3.0s" with a fractional BEAM_TEST_CEC_WAIT) read the same: a
// whole number unless a fractional cap made it a float.
type secs struct {
	n     float64
	float bool
}

func (s secs) String() string {
	if s.float {
		return jsonv.FloatRepr(s.n)
	}
	return strconv.FormatFloat(s.n, 'f', 0, 64)
}

func (s secs) plus(o secs) secs { return secs{s.n + o.n, s.float || o.float} }

func (s secs) dur() time.Duration { return time.Duration(s.n * float64(time.Second)) }

// waits are cectv's: opening an adapter takes a second or two (a USB one), and a command
// on the bus well under one, but a TV that doesn't answer makes libcec retry.
type waits struct {
	lock    secs // for another command (the bar's status, the remote) to let the adapter go
	open    secs // for cec-client to open the adapter
	command secs // for one command's answer
	active  secs // `as` in single-command mode waits up to 15 s for the switch itself
	list    secs // cec-client -l
	poll    secs // the pipe asks the TV's power this often
	stop    secs // for a cec-client sent SIGINT to close the adapter and end, before it's killed
}

// idle is how long the remote and the pipe hold the adapter unused before letting it go,
// so the bar's status and other commands get it between bursts of keys. Not capped.
const idle = 3 * time.Second

// MaxSteps is how many times vol N presses volume up or down at most.
const maxSteps = 60

// waitsNow are the waits, each capped by BEAM_TEST_CEC_WAIT=<secs> (for tests only, as in
// cectv: a stuck adapter or a held lock then takes seconds) when it's a positive number.
// The wait for a cec-client to stop isn't: a test looks at how it was stopped, so there it's
// long instead, and one that a slow computer holds up isn't killed before it has said.
func waitsNow() waits {
	w := waits{lock: secs{n: 20}, open: secs{n: 15}, command: secs{n: 10}, active: secs{n: 25}, list: secs{n: 15},
		poll: secs{n: 15}, stop: secs{n: 5}}
	f, ok := textfmt.ParseFloat(os.Getenv("BEAM_TEST_CEC_WAIT"))
	if !ok || !(f > 0) || math.IsInf(f, 1) {
		return w
	}
	w.stop = secs{n: 60}
	capped := secs{n: f, float: f != math.Trunc(f)}
	for _, s := range []*secs{&w.lock, &w.open, &w.command, &w.active, &w.list, &w.poll} {
		if capped.n < s.n { // min(w, cap): the wait itself when they're equal
			*s = capped
		}
	}
	return w
}
