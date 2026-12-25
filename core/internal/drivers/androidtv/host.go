package androidtv

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/drivers/androidtv/remotev2"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/follow"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
	"github.com/eyadsibai/rimokon/core/internal/shared/route"
)

// Which TV answers at the address, and where this one is when it isn't there any more (#187). A TV is
// known by the key of its certificate: the name and the MAC address in one can be anybody's.

// spot is where the TV is, once a command has looked.
type spot struct {
	mu     sync.Mutex
	moved  string    // where it was found instead of the address saved, "" while it wasn't
	looked time.Time // when it was last looked for elsewhere
	met    bool      // whether a session was opened: the TV is there
}

const (
	knockWait    = 700 * time.Millisecond // for the TV to take a connection, before it's looked for
	identityWait = 2 * time.Second        // for the TV to say which it is
)

// They're variables for the tests: the network, and how long after a search the next may come.
var (
	again       = discover.AndroidTVAgain
	searchEvery = time.Minute
)

// now is the address last used: ANDROIDTV_HOST, where the TV was found, or the one set up.
func (d *Driver) now() (string, error) {
	h, err := d.address()
	if err != nil || override() != "" {
		return h, err
	}
	d.at.mu.Lock()
	defer d.at.mu.Unlock()
	return or(d.at.moved, h), nil
}

// followed says whether h is where the TV was found, by its key, instead of the address set up.
func (d *Driver) followed(h string) bool {
	return d.info.Name != "" && override() == "" && h != d.host
}

// find is the TV's address, once try has been there: the one last used, or where the TV is now when
// that one takes no connection or is another TV's. try gets it with how long the TV has to take the
// connection, 0 for as long as it likes. The TV is looked for only by its fingerprint, and only once in a
// while; otherwise try has the address as it is.
func (d *Driver) find(ctx context.Context, try func(h string, wait time.Duration) error) error {
	h, err := d.now()
	if err != nil {
		return err
	}
	key := d.fingerprint()
	if key == "" || override() != "" || d.pinned || discover.Off() || route.Remote(d.host) || !d.mayLook() {
		return try(h, 0)
	}
	var first error
	way := follow.Way{Saved: h, Answers: func() bool {
		first = try(h, knockWait)
		return !remotev2.Unreached(first)
	}, Find: func(ctx context.Context) string {
		d.at.mu.Lock()
		d.at.looked = time.Now()
		d.at.mu.Unlock()
		return again(ctx, func(ctx context.Context, host string) bool { return d.proven(ctx, host, key) })
	}}
	return way.Use(ctx, func(there string) error {
		if there == h {
			if !remotev2.Unreached(first) {
				return first
			}
			return try(h, 0)
		}
		d.at.mu.Lock()
		d.at.moved = there
		d.at.mu.Unlock()
		follow.Remember("androidtv", d.info.Name, h, there)
		return try(there, 0)
	})
}

func (d *Driver) mayLook() bool {
	d.at.mu.Lock()
	defer d.at.mu.Unlock()
	return d.at.looked.IsZero() || time.Since(d.at.looked) >= searchEvery
}

// proven says whether what answered a search at host is the TV with this key. It isn't shown this
// computer's certificate.
func (d *Driver) proven(ctx context.Context, host, key string) bool {
	port, _, err := d.ports(d.host)
	if err != nil {
		return false
	}
	p, err := remotev2.Ask(ctx, net.JoinHostPort(host, strconv.Itoa(port)), knockWait)
	return err == nil && p.Key == key && !d.otherMAC(p)
}

// where is find for what goes to the TV by another way than its remote.
func (d *Driver) where(ctx context.Context) (string, error) {
	h, err := d.now()
	if err != nil || override() != "" || d.fingerprint() == "" {
		return h, err
	}
	err = d.find(ctx, func(there string, wait time.Duration) error {
		h = there
		port, _, err := d.ports(there)
		if err != nil {
			return err
		}
		if wait == 0 {
			wait = knockWait
		}
		actx, cancel := context.WithTimeout(ctx, identityWait)
		defer cancel()
		p, err := remotev2.Ask(actx, net.JoinHostPort(there, strconv.Itoa(port)), wait)
		if err != nil {
			return err
		}
		return d.theTV(there, p)
	})
	if errors.Is(err, follow.ErrAnother) || ctx.Err() != nil {
		return "", errors.Join(err, ctx.Err())
	}
	return h, nil // one that doesn't say who it is may be the TV in standby
}

// anotherTV is follow.ErrAnother in this driver's words, for the kind it has always been.
type anotherTV struct{ err *device.Error }

func (e anotherTV) Error() string      { return e.err.Error() }
func (anotherTV) Is(target error) bool { return target == follow.ErrAnother }
func (e anotherTV) Unwrap() error      { return e.err }

// theTV refuses another TV at h, before it has seen this computer's certificate. At the address set
// up that's one whose certificate has another MAC address than the one saved at pairing. Without one
// saved, or in the certificate, it's let be, and so is one with only another key: an update may have
// given the TV a new one. Where the TV was found it must have its key, too. A TV refused may be
// the right one all the same: androidtv pair <ip> could save one TV's MAC on another's line. That
// looks no different from two TVs that swapped addresses, so whoever runs it decides.
func (d *Driver) theTV(h string, p remotev2.Peer) error {
	if h != d.host {
		if now, _ := d.now(); override() != "" || h != now {
			return nil // an address given
		}
	}
	if !d.otherMAC(p) && (h == d.host || p.Key == d.fingerprint()) {
		return nil
	}
	return anotherTV{device.Errorf(device.ErrNotPaired, fmt.Sprintf("a different device answers at %s than the one saved for %s. "+
		"If it's the right TV, pair it again with: %s", h, or(d.info.Name, "this TV"), d.beam("pair")))}
}

// otherMAC says whether the MAC address in the TV's certificate is known not to be the one saved.
func (d *Driver) otherMAC(p remotev2.Peer) bool {
	saved, got := config.NormMAC(d.fields["mac"]), config.NormMAC(p.MAC)
	return saved != "" && got != "" && saved != got
}

// ---------- the fingerprint ----------

const identityFile = "fingerprint"

func fingerprintFile(name string) string { return pair.Path("androidtv", name, identityFile) }

var fingerprintRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// fingerprint is the saved one of the TV's key, "" when there's none.
func (d *Driver) fingerprint() string {
	if d.info.Name == "" {
		return ""
	}
	if key, _ := pair.Load(fingerprintFile(d.info.Name)); fingerprintRe.MatchString(key) {
		return key
	}
	return ""
}

// learn saves the fingerprint of the TV set up, at a good connection to its address, when none was
// saved: one paired before there were any. It never replaces one, as only pairing and setup do.
func (d *Driver) learn(ctx context.Context, h, key string) {
	if h != d.host || d.info.Name == "" || key == "" {
		return
	}
	none := func() bool {
		_, err := os.Lstat(fingerprintFile(d.info.Name))
		return errors.Is(err, fs.ErrNotExist)
	}
	if !none() {
		return
	}
	unlock, err := config.LockState(ctx, identityLock)
	if err == nil {
		defer unlock()
		if !none() {
			return
		}
		_, err = config.KeepKey(d.opened(h), func() error { return pair.Save(fingerprintFile(d.info.Name), key) })
	}
	if err != nil {
		rimokonlog.LogSafe("beam-core", "DEBUG", "androidtv: couldn't save the TV's fingerprint", osText(err))
	}
}

// replaceFingerprint saves the fingerprint of the TV that was paired as name.
func replaceFingerprint(ctx context.Context, name, h, key string) error {
	unlock, err := config.LockState(ctx, identityLock)
	if err != nil {
		return err
	}
	defer unlock()
	kept, err := config.KeepKey(config.OpenedTV{Kind: "androidtv", Name: name, Host: h}, func() error { return pair.Save(fingerprintFile(name), key) })
	if err == nil && !kept {
		return errGone
	}
	return err
}

// errGone is a pairing whose TV was removed or changed in the settings meanwhile.
var errGone = device.Errorf(device.ErrCantDo, "the TV was removed or changed in the settings meanwhile, so nothing was saved")
