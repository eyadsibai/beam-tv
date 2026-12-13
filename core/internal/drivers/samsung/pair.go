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
	if paired {
		return "paired.", nil
	}
	return "connected (this TV didn't issue a token).", nil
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
