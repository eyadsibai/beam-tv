package simkit

import "time"

var started = time.Now()

// Monotonic is the seconds since this process started: the standard library doesn't give
// macOS's own clock. Two times of one simulator can be compared, not those of two.
func Monotonic() float64 { return time.Since(started).Seconds() }
