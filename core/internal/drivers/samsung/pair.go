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

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/jsonv"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
)

// beam pair: pair with the TV again, as samsungtv pair did.

// forgetBeam is how to undo a No, and to get a prompt back: in the TV's Device List.
const forgetBeam = "remove Beam from the TV's Settings > General > External Device Manager > " +
	"Device Connect Manager > Device List, then pair again. Deleting Rimokon's token doesn't clear that list."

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
	paired, err := d.pairInto(ctx, h, token, in.dev, out)
	if err != nil {
		if off := in.standby(); off != nil { // which it said before it was asked to pair
			err = device.Wrap(device.KindOf(err), err.Error(), errors.Join(err, off))
		}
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
			"unset SAMSUNGTV_HOST, or run rimokon pair without an address")
	}
	return d.pairAt(ctx, addr, out)
}

// PairForSetup pairs the TV that setup found (device.SetupPairer). A matching override still names that TV.
func (d *Driver) PairForSetup(ctx context.Context, addr string, out io.Writer) (string, error) {
	if host := override(); host != "" && host != addr {
		return "", device.Errorf(device.ErrCantDo, "SAMSUNGTV_HOST points at a different TV; unset it, then run rimokon setup again")
	}
	return d.pairAt(ctx, addr, out)
}

func (d *Driver) pairAt(ctx context.Context, addr string, out io.Writer) (string, error) {
	d.tighten()
	in, ok := d.deviceInfo(ctx, addr, 3*time.Second)
	if !ok || !in.described || !poweredOn(in.dev) {
		return "", device.Wrap(device.ErrUnreachable, addr+" doesn't look like a Samsung TV that's on", in.standby())
	}
	name, err := config.NameFor("samsung", addr, d.name)
	if err != nil {
		return "", device.Errorf(device.ErrCantDo, err.Error())
	}
	at := *d
	at.name, at.host, at.at = name, addr, &spot{}
	at.tighten()
	tmp, paired, err := at.pairTemp(ctx, at.mainToken(), out)
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp)
	// Into the config before its token is put in place: if it can't be saved, no token is
	// left behind, nor one it had replaced
	if at.name, err = config.AdoptTV("samsung", addr, d.name); err != nil {
		return "", device.Errorf(device.ErrCantDo, "can't save the TV in Rimokon's settings: "+osText(err))
	}
	at.mac = "" // d's; the one saved for the TV that's paired is
	if s, err := config.Settings(); err == nil {
		if _, all := config.TVs(s); all[at.name] != nil {
			at.mac = all[at.name].Value("mac")
		}
	}
	if err := at.place(tmp, at.mainToken(), addr, identity(in.dev), paired); err != nil {
		return "", err
	}
	os.Setenv("BEAM_TV", at.name) // the TV this run works on from here
	at.remember(in.dev)
	return pairedLine(paired) + stillPicks(at.name), nil
}

// stillPicks is what to add when name, just adopted, isn't the current TV after all: a
// read-only config's own default wins over what Beam saves beside it. "" when it is.
func stillPicks(name string) string {
	conf, err := config.ReadSettings(config.ConfigFile())
	if err != nil {
		return ""
	}
	was := conf.Value("BEAM_TV")
	if was == "" || was == name {
		return ""
	}
	return fmt.Sprintf("\nyour config (%s) is read-only and still picks %s: set default = %q in that file, or name the TV (rimokon -t %s ...)",
		config.ConfigFile(), was, name, name)
}

// pairInto pairs, saving the token the TV issues to token: true if it issued one (false:
// in without one, and any old token is removed).
func (d *Driver) pairInto(ctx context.Context, h, token string, dev *jsonv.Object, out io.Writer) (bool, error) {
	tmp, paired, err := d.pairTemp(ctx, token, out)
	if err != nil {
		return false, err
	}
	defer os.Remove(tmp)
	return paired, d.place(tmp, token, h, identity(dev), paired)
}

// pairTemp pairs, saving the token the TV issues to a new file beside token, for place (the
// caller removes it): paired is whether it issued one.
func (d *Driver) pairTemp(ctx context.Context, token string, out io.Writer) (tmp string, paired bool, err error) {
	dir := filepath.Dir(token)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", false, device.Errorf(device.ErrCantDo, "can't save the TV's token: "+osText(err))
	}
	f, err := os.CreateTemp(dir, filepath.Base(token)+".*.new") // 0600, and this run's alone
	if err != nil {
		return "", false, device.Errorf(device.ErrCantDo, "can't save the TV's token: "+osText(err))
	}
	made := f.Name()
	f.Close()
	defer func() {
		if err != nil {
			os.Remove(made)
		}
	}()
	fmt.Fprintln(out, "Accept the prompt on the TV...")
	s := &session{d: d, mode: device.PairAgain, pairInto: made}
	_, err = s.open(ctx)
	s.Close()
	if _, has := pair.Load(token); saysNo(err) && !has { // a token there may still do
		h, _ := d.address()
		pair.Refused(token, "", h)
	}
	var re *remoteErr
	if errors.As(err, &re) {
		return "", false, device.Wrap(re.kind, "pairing failed: "+re.why, err)
	}
	if err != nil {
		return "", false, err
	}
	b, err := os.ReadFile(made)
	if err != nil { // not "no token issued": the old token stays
		return "", false, device.Errorf(device.ErrCantDo, "can't read the TV's new token: "+osText(err))
	}
	return made, strings.TrimSpace(string(b)) != "", nil
}

// place makes tmp the TV's token file; a TV that let Beam in without a token (not paired)
// has none from then on: the old one goes, or it'd be sent on.
func (d *Driver) place(tmp, token, h, tv string, paired bool) error {
	kept, err := d.keep(token, func() error {
		if paired {
			return os.Rename(tmp, token)
		}
		if err := os.Remove(token); !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	})
	if err != nil {
		return device.Errorf(device.ErrCantDo, "can't save the TV's token: "+osText(err))
	}
	if !kept {
		return errGone
	}
	if paired {
		pair.Taken(token)
	} else {
		pair.LetIn(token, tv, h)
	}
	return nil
}
