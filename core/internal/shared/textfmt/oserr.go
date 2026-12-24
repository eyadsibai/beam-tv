package textfmt

import (
	"errors"
	"fmt"
	"net"
	"os"
	"runtime"
	"strings"
	"syscall"
)

// OSError is how Python prints the OSError behind err: "[Errno 111] Connection refused",
// "timed out" for a socket timeout, getaddrinfo's "[Errno -2] Name or service not known".
// ok is false when err isn't one Python would raise as an OSError with that text; the
// caller then shows Go's own message.
func OSError(err error) (text string, ok bool) {
	// A failed lookup and an errno (ETIMEDOUT among them) before the timeouts: both say
	// Timeout() too, but Python names them
	var dns *net.DNSError
	if errors.As(err, &dns) {
		if runtime.GOOS == "darwin" {
			return "[Errno 8] nodename nor servname provided, or not known", true
		}
		if dns.IsNotFound {
			return "[Errno -2] Name or service not known", true
		}
		return "[Errno -3] Temporary failure in name resolution", true
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return fmt.Sprintf("[Errno %d] %s", int(errno), Strerror(errno)), true
	}
	// a deadline (Python's socket timeout)
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() || errors.Is(err, os.ErrDeadlineExceeded) {
		return "timed out", true
	}
	return "", false
}

// Strerror is the C library's message for errno, as os.strerror gives it: Go's table
// holds the same text with the first letter lowercased.
func Strerror(errno syscall.Errno) string {
	s := errno.Error()
	if s == "" || strings.HasPrefix(s, "errno ") {
		return "Unknown error " + fmt.Sprint(int(errno))
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
