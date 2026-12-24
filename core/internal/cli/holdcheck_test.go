package cli

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

// checkedHolder holds keys, and knows which it has (device.KeyChecker).
type checkedHolder struct {
	fakeDriver
	held *[]device.Key
}

func (h checkedHolder) CheckKeys(keys []device.Key) error {
	for _, k := range keys {
		if k != "ENTER" {
			return device.Errorf(device.ErrCantDo, "no key called "+string(k))
		}
	}
	return nil
}

func (h checkedHolder) HoldKey(_ context.Context, key device.Key, _ time.Duration) error {
	*h.held = append(*h.held, key)
	return nil
}

// beam key --hold checks the key first, as beam key does, when the driver can: a key the TV
// hasn't is never pressed (#391).
func TestHoldKeyChecksTheKeyFirst(t *testing.T) {
	var held []device.Key
	var out, errOut bytes.Buffer
	c := &command{beam: &beam{stdout: &out, stderr: &errOut}, kind: "samsung", drv: checkedHolder{held: &held}}
	if code := c.holdKey(context.Background(), []string{"1s", "FROB"}); code != 1 || len(held) != 0 ||
		errOut.String() != "samsungtv: no key called FROB\n" {
		t.Errorf("a key it hasn't: exit %d, held %v, %q", code, held, errOut.String())
	}
	errOut.Reset()
	if code := c.holdKey(context.Background(), []string{"1s", "ENTER"}); code != 0 || len(held) != 1 || errOut.Len() != 0 {
		t.Errorf("a key it has: exit %d, held %v, %q", code, held, errOut.String())
	}
}
