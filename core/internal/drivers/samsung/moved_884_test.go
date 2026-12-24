package samsung

import (
	"context"
	"errors"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
)

func press(t *testing.T, d *Driver, ctx context.Context) error {
	t.Helper()
	s := connect(t, d)
	defer s.Close()
	return s.Key(ctx, "home")
}

// movedTV is one that's saved at emptied, and is at 127.0.0.1 now.
func movedTV(t *testing.T) *fakeTV {
	fresh(t, savedAt(emptied, tvMAC))
	lan(t, "127.0.0.1", map[string]string{"127.0.0.1": tvMAC})
	return newFakeTV(t)
}

func asks(tv *fakeTV) int { _, _, _, n, _ := tv.state(); return n }

// What a TV said is asked about the TV and address it has now, not the one saved (#884, #187).
func TestMovedWithoutAToken(t *testing.T) {
	quiet := pair.ByItself(context.Background())
	tv := movedTV(t)
	tv.set(func() { tv.noToken = true })
	d := tv.at(emptied, tvMAC)
	if err := press(t, d, quiet); !errors.Is(err, device.ErrNotPaired) || tv.opened() != 0 {
		t.Errorf("not known: %v, opened %d", err, tv.opened())
	}
	pair.LetIn(d.mainToken(), config.NormMAC(tvMAC), emptied)
	if err := press(t, tv.at(emptied, tvMAC), quiet); err != nil {
		t.Errorf("let in at the old address: %v", err)
	}
}

func TestMovedAfterARefusal(t *testing.T) {
	quiet := pair.ByItself(context.Background())
	tv := movedTV(t)
	token(t, "12345678")
	tv.set(func() { tv.deny = "ms.channel.unauthorized" })
	d := tv.at(emptied, tvMAC)
	pair.Refused(d.mainToken(), "12345678", emptied)
	for i, want := range []int{1, 1, 1} { // the new address is tried once
		press(t, tv.at(emptied, tvMAC), quiet)
		if n := asks(tv); n != want {
			t.Errorf("press %d: asked %d times", i, n)
		}
	}
	saved := tv.at("127.0.0.1", tvMAC)
	in, ok := saved.deviceInfo(context.Background(), "127.0.0.1", identityWait)
	if !ok || !saved.notPaired("127.0.0.1", in.dev) {
		t.Errorf("status at the new address doesn't say it")
	}
	if n := asks(tv); n != 1 {
		t.Errorf("status: asked %d times", n)
	}
}

// Paired through SAMSUNGTV_HOST at the old address, set up since, then moved.
func TestMovedWithItsKeyUnderTheOldAddress(t *testing.T) {
	tv := movedTV(t)
	config.WritePrivate(overrideToken(emptied), []byte("12345678"))
	tv.set(func() { tv.tokens["12345678"] = true })
	if err := press(t, tv.at(emptied, tvMAC), pair.ByItself(context.Background())); err != nil || asks(tv) != 0 {
		t.Errorf("%v, asked %d times", err, asks(tv))
	}
	if key, _ := pair.Load(tv.at("127.0.0.1", tvMAC).mainToken()); key != "12345678" {
		t.Errorf("the key is %q", key)
	}
}
