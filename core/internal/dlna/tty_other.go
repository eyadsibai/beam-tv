//go:build !linux && !darwin

package dlna

import "os"

func isatty(fd uintptr) bool {
	st, err := os.NewFile(fd, "").Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}
