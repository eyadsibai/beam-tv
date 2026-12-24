package dlnatv

import (
	"context"
	"errors"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

// The session's own Foreground wins over NoApps's, with its own words.
func TestForegroundKeepsItsWords(t *testing.T) {
	_, err := (&session{}).Foreground(context.Background())
	if !errors.Is(err, device.ErrUnsupported) || err.Error() != "can't say what's on screen" {
		t.Errorf("Foreground: %v", err)
	}
}
