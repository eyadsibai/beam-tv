package keypress

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// ofCommand is the environment variable that tells a rimokon command that it's run for a press of a
// key: how many ms ago that was, and with "x3" that a volume key was pressed 3 times.
const ofCommand = "BEAM_PRESS"

// Command is the environment for a rimokon command run for a press made then, times times.
func Command(made time.Time, times int) string {
	return fmt.Sprintf("%s=%dx%d", ofCommand, max(0, time.Since(made).Milliseconds()), times)
}

// NoPairing is the environment for a rimokon command that's run for a press: the TV mustn't ask
// whether to pair then.
const NoPairing = noPairing + "=1"

const noPairing = "BEAM_NO_PAIRING"

// MayPair says whether this command may have the TV ask.
func MayPair() bool { return os.Getenv(noPairing) == "" }

// ErrNotPaired is what one that mayn't says last.
var ErrNotPaired = errors.New("The TV isn't paired. On the computer, run: rimokon pair")

// OfCommand is the press this command is run for, if it is for one. What the command runs isn't.
func OfCommand() (made time.Time, times int, ok bool) {
	s, ok := os.LookupEnv(ofCommand)
	os.Unsetenv(ofCommand)
	if !ok {
		return time.Time{}, 0, false
	}
	age, n, several := strings.Cut(s, "x")
	ms, err := strconv.Atoi(age)
	times = 1
	if several && err == nil {
		times, err = strconv.Atoi(n)
	}
	if err != nil || ms < 0 || times < 1 {
		return time.Time{}, 0, false
	}
	return time.Now().Add(-time.Duration(ms) * time.Millisecond), times, true
}
