//go:build linux || darwin

package lg

import (
	"errors"
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
)

// Only a TV that says it asks has refused the key. One that's slow, starting or going off hasn't, and
// isn't said to be unpaired either (#884).
func TestWhatCountsAsRefusingAKey(t *testing.T) {
	for _, tc := range []struct {
		name, reply       string
		ends              bool // the connection does
		refused, unpaired bool
	}{
		{"it asks", `{"type":"response","id":"register","payload":{"pairingType":"PROMPT"}}`, false, true, true},
		{"it says no", `{"type":"error","id":"register","error":"403 User denied access"}`, false, false, true},
		{"it can't yet", `{"type":"error","id":"register","error":"500 Application error"}`, false, false, false},
		{"silence", "", false, false, false},
		{"it hangs up", "", true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "key")
			tv := &TV{host: "10.0.0.1", shown: "k", events: make(chan message, 1), done: make(chan struct{}), say: io.Discard}
			if tc.reply != "" {
				v, _ := py.Load([]byte(tc.reply))
				tv.events <- py.AsObject(v)
			}
			if tc.ends {
				tv.readErr = io.EOF
				close(tv.done)
			}
			err := tv.awaitRegistration(true, file, 100*time.Millisecond)
			if got := pair.NotPaired(file, "k", "10.0.0.1"); got != tc.refused {
				t.Errorf("the key counts as refused: %t", got)
			}
			if got := errors.Is(err, errNotPaired) || errors.Is(err, device.ErrNotPaired); got != tc.unpaired {
				t.Errorf("the TV counts as not paired: %t (%v)", got, err)
			}
		})
	}
}
