//go:build linux || darwin

package contract

import (
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// recorder is a test whose failures are noted, not failures.
type recorder struct {
	testing.TB
	said []string
	ends []func()
}

// Cleanup keeps what it's given for end.
func (r *recorder) Cleanup(f func()) { r.ends = append(r.ends, f) }

// end is the noted test's end: its clean-ups, and what they said.
func (r *recorder) end() string {
	for _, f := range slices.Backward(r.ends) {
		f()
	}
	return strings.Join(r.said, "\n")
}

func (r *recorder) Errorf(format string, args ...any) {
	r.said = append(r.said, fmt.Sprintf(format, args...))
}
func (r *recorder) FailNow()                          { runtime.Goexit() }
func (r *recorder) Fatal(args ...any)                 { r.Errorf("%s", fmt.Sprint(args...)); runtime.Goexit() }
func (r *recorder) Fatalf(format string, args ...any) { r.Errorf(format, args...); runtime.Goexit() }

// Failures is what do says when it's given h, and a test, with the failures noted and not
// failures: how a suite checks that what it mustn't do is refused. Clean-ups do runs are done
// before it returns.
func Failures(t testing.TB, h *Home, do func(h *Home, t testing.TB)) string {
	r := &recorder{TB: t}
	noted := *h
	noted.t = r
	done := make(chan struct{})
	go func() {
		defer close(done)
		do(&noted, r)
	}()
	<-done
	return r.end()
}

// failures is Failures, for this package's own tests.
func failures(t testing.TB, h *Home, do func(h *Home)) string {
	return Failures(t, h, func(h *Home, _ testing.TB) { do(h) })
}
