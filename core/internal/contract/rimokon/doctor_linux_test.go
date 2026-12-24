package rimokon

import (
	"fmt"
	"net/netip"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/doctor"
)

func TestDoctor_SilentDevicesCostOneWait(t *testing.T) {
	t.Parallel()
	h := doctorHome(t)
	var lines []string
	for i := range 6 {
		port := fullDoctorQueue(t, h.here)
		lines = append(lines, fmt.Sprintf(`[tv.t%d]
kind = 'androidtv'
host = 'HERE'
api_port = %d
`, i, port))
	}
	h.config(lines...)
	start := time.Now()
	rows := readDoctorReport(t, h.Home)
	if took := time.Since(start); took <= 1400*time.Millisecond || took >= 6*time.Second {
		t.Errorf("six silent TVs took %v, want a single probe's wait", took)
	}
	for i := range 6 {
		group := fmt.Sprintf("tv t%d", i)
		if !slices.ContainsFunc(rows, func(c doctor.Check) bool {
			return c.Group == group && c.Title == "answers" && c.Status == doctor.Fail
		}) {
			t.Errorf("no failed probe for %s", group)
		}
	}
}

// Linux drops new connection requests when this listener's accept queue is full.
func fullDoctorQueue(t *testing.T, host string) int {
	t.Helper()
	s, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	must(t, err)
	t.Cleanup(func() { syscall.Close(s) })
	must(t, syscall.Bind(s, &syscall.SockaddrInet4{Addr: netip.MustParseAddr(host).As4()}))
	must(t, syscall.Listen(s, 0))
	addr, err := syscall.Getsockname(s)
	must(t, err)
	for range 4 {
		c, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC|syscall.SOCK_NONBLOCK, 0)
		must(t, err)
		t.Cleanup(func() { syscall.Close(c) })
		if err := syscall.Connect(c, addr); err != syscall.EINPROGRESS {
			must(t, err)
		}
	}
	return addr.(*syscall.SockaddrInet4).Port
}
