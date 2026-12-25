package samsung

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/jsonv"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
)

// Whether the TV would take keys from here without asking whether to pair, as far as is known without
// connecting to its remote control, which has it ask (#880, #884).

// identity is which TV this is.
func identity(dev *jsonv.Object) string {
	mac, _ := dev.Get("wifiMac").(string)
	id, _ := dev.Get("id").(string)
	return cmp.Or(config.NormMAC(mac), id)
}

func givesTokens(dev *jsonv.Object) bool {
	gives := dev.Get("TokenAuthSupport")
	return gives == "true" || gives == true
}

// wouldAsk is ErrNotPaired when showing token to the TV at h would have it ask. Without a token, that takes
// knowing which TV is there now.
func (d *Driver) wouldAsk(ctx context.Context, file, token, h string) error {
	notPaired := &remoteErr{device.ErrNotPaired, "not paired"}
	if token != "" {
		if pair.NotPaired(file, token, h) {
			return notPaired
		}
		return nil
	}
	if _, noted := pair.WithoutKey(file, "", h); !noted && !d.letInBefore(h) {
		return notPaired
	}
	in, ok := d.deviceInfo(ctx, h, 2*time.Second)
	if !ok {
		return notReachable(h)
	}
	if !d.letsIn(file, h, in.dev) {
		return notPaired
	}
	return nil
}

// letsIn says that the TV at h let this computer in without a token.
func (d *Driver) letsIn(file, h string, dev *jsonv.Object) bool {
	in, noted := pair.WithoutKey(file, identity(dev), h)
	// one that gives tokens and has none here isn't paired any more, whatever it did before
	return in || !noted && !givesTokens(dev) && d.letInBefore(h)
}

// noteLetIn notes that the TV at h let this computer in without a token.
func (d *Driver) noteLetIn(ctx context.Context, file, h string) {
	if in, ok := d.deviceInfo(ctx, h, 2*time.Second); ok {
		pair.LetIn(file, identity(in.dev), h)
	}
}

// letInBefore says that the TV at h let this computer in when the version in use didn't note it yet: it
// gave the list of its apps (rimokon apps saves it), or answered that it doesn't (unlistedNote). It
// does either only on its remote control's connection. (sdb asks for the list another way.)
func (d *Driver) letInBefore(h string) bool {
	if _, err := os.Stat((&session{d: d}).unlistedNote()); err == nil {
		return true
	}
	data, err := os.ReadFile(filepath.Join(config.StateDir(), "apps", cmp.Or(d.name, "tv")+".json"))
	var list struct{ Kind, Host string }
	return err == nil && json.Unmarshal(data, &list) == nil && list.Kind == "samsung" && list.Host == h && !d.sdb
}

// noteSilent notes that the TV at h said nothing on its remote control's connection, if it's on: one that's
// off or starting has said nothing about this computer.
func (d *Driver) noteSilent(ctx context.Context, file, token, h string) {
	if in, ok := d.deviceInfo(context.WithoutCancel(ctx), h, 2*time.Second); ok && poweredOn(in.dev) {
		pair.Silent(file, token, h, clock())
	}
}

// savedToken is the token file for the TV at h.
func (d *Driver) savedToken(h string) string {
	if d.elsewhere() {
		return overrideToken(h)
	}
	return d.mainToken()
}

// notPaired says that the TV at h won't take keys from here, without asking it: there's no token for
// it, though it gives them out, or it has refused what there is.
func (d *Driver) notPaired(h string, dev *jsonv.Object) bool {
	file := d.savedToken(h)
	token, ok := pair.Load(file)
	if !ok && !d.elsewhere() { // one paired by its address, before it was set up (tokenFile moves it)
		token, _ = pair.Load(overrideToken(d.host))
	}
	if token != "" {
		return pair.NotPaired(file, token, h)
	}
	_, noted := pair.WithoutKey(file, "", h)
	return (noted || givesTokens(dev)) && !d.letsIn(file, h, dev)
}

// saysNo is a TV that asked whether to pair, and wasn't told yes.
func saysNo(err error) bool {
	return errors.Is(err, errDenied) || errors.Is(err, device.ErrPairPromptTimeout)
}
