//go:build !linux && !darwin

package dlna

import "os"

// isatty takes only stdout's fd (cast.go's one use): os.NewFile(fd) would be closed, and
// stdout with it, when the garbage collector finalizes it.
func isatty(fd uintptr) bool {
	if fd != os.Stdout.Fd() {
		return false
	}
	st, err := os.Stdout.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}
