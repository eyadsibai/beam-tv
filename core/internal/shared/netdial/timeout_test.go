package netdial

import (
	"errors"
	"net"
	"os"
	"testing"
	"time"
)

// Each read and each write has the timeout from its own start: a slow peer that keeps
// answering isn't cut off, and one that stops is.
func TestWithIOTimeout(t *testing.T) {
	near, far := net.Pipe()
	defer far.Close()
	c := WithIOTimeout(near, 500*time.Millisecond)
	defer c.Close()
	go func() {
		buf := make([]byte, 1)
		for range 4 {
			time.Sleep(200 * time.Millisecond) // less than the timeout each time, more in all
			far.Write([]byte("x"))
		}
		far.Read(buf)
	}()
	buf := make([]byte, 1)
	for i := range 4 {
		if _, err := c.Read(buf); err != nil {
			t.Fatalf("read %d: %v", i, err)
		}
	}
	if _, err := c.Write([]byte("y")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := c.Read(buf); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("read with nothing coming: %v, want a timeout", err)
	}
	if _, err := c.Write([]byte("z")); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("write with nobody reading: %v, want a timeout", err)
	}
}
