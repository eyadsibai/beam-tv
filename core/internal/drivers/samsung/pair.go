package samsung

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

// beam pair: pair with the TV again, as samsungtv pair did.

// Pair pairs with the TV (device.Pairer): it checks the TV answers REST, says to accept
// the prompt on out, and pairs into a file of this attempt's own, which replaces the
// TV's token only once the TV has let Beam in, so a pairing that fails leaves the old
// token as it was. A TV that lets Beam in without issuing a token leaves none. The line
// to print after is "paired." or "connected (this TV didn't issue a token).".
func (d *Driver) Pair(ctx context.Context, out io.Writer) (string, error) {
	h, err := d.address()
	if err != nil {
		return "", err
	}
	d.tighten()
	in, ok := d.deviceInfo(ctx, h, 3*time.Second)
	if !ok {
		return "", device.Errorf(device.ErrUnreachable, h+" doesn't look like a Samsung TV that's on")
	}
	token, err := d.tokenFile()
	if err != nil {
		return "", device.Errorf(device.ErrCantDo, err.Error())
	}
	paired, err := d.pairInto(ctx, token, out)
	if err != nil {
		return "", err
	}
	d.remember(in.dev)
	return pairedLine(paired), nil
}

func pairedLine(paired bool) string {
	if paired {
		return "paired."
	}
	return "connected (this TV didn't issue a token)."
}

// PairAt pairs with the TV at addr, whichever TV d is (device.AddressPairer), as samsungtv
// pair <ip> did: one that says it's on, whose token goes in the file of the name it has in
// the config, or will have. Only once it has paired is it added to the config (or found
// there) and made the current TV, so a pairing that fails leaves the config as it was.
func (d *Driver) PairAt(ctx context.Context, addr string, out io.Writer) (string, error) {
	if override() != "" {
		return "", device.Errorf(device.ErrCantDo, "SAMSUNGTV_HOST and an address to pair both name a TV; "+
			"unset SAMSUNGTV_HOST, or run beam pair without an address")
	}
	d.tighten()
	in, ok := d.deviceInfo(ctx, addr, 3*time.Second)
	if !ok || !in.described || !poweredOn(in.dev) {
		return "", device.Errorf(device.ErrUnreachable, addr+" doesn't look like a Samsung TV that's on")
	}
	name, err := config.NameFor("samsung", addr)
	if err != nil {
		return "", device.Errorf(device.ErrCantDo, err.Error())
	}
	at := *d
	at.name, at.host = name, addr
	paired, err := at.pairInto(ctx, at.mainToken(), out)
	if err != nil {
		return "", err
	}
	if name, err = config.AdoptTV("samsung", addr); err != nil {
		return "", device.Errorf(device.ErrCantDo, "can't save the TV in Beam's settings: "+osText(err))
	}
	os.Setenv("BEAM_TV", name) // the TV this run, and remember, work on
	at.remember(in.dev)
	return pairedLine(paired), nil
}

// pairInto pairs, saving the token the TV issues to token: true if it issued one (false:
// in without one, and any old token is removed).
func (d *Driver) pairInto(ctx context.Context, token string, out io.Writer) (bool, error) {
	dir := filepath.Dir(token)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, device.Errorf(device.ErrCantDo, "can't save the TV's token: "+osText(err))
	}
	f, err := os.CreateTemp(dir, filepath.Base(token)+".*.new") // 0600, and this run's alone
	if err != nil {
		return false, device.Errorf(device.ErrCantDo, "can't save the TV's token: "+osText(err))
	}
	tmp := f.Name()
	f.Close()
	defer os.Remove(tmp)
	fmt.Fprintln(out, "Accept the prompt on the TV...")
	s := &session{d: d, mode: device.PairAgain, pairInto: tmp}
	_, err = s.open(ctx)
	s.Close()
	var re *remoteErr
	if errors.As(err, &re) {
		return false, device.Wrap(re.kind, "pairing failed: "+re.why, err)
	}
	if err != nil {
		return false, err
	}
	b, err := os.ReadFile(tmp)
	if err != nil { // not "no token issued": the old token stays
		return false, device.Errorf(device.ErrCantDo, "can't read the TV's new token: "+osText(err))
	}
	if strings.TrimSpace(string(b)) == "" { // in without a token: the old one goes, or it'd be sent on
		if err := os.Remove(token); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, device.Errorf(device.ErrCantDo, "can't save the TV's token: "+osText(err))
		}
		return false, nil
	}
	if err := os.Rename(tmp, token); err != nil {
		return false, device.Errorf(device.ErrCantDo, "can't save the TV's token: "+osText(err))
	}
	return true, nil
}
