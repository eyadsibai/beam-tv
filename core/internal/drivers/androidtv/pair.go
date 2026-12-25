package androidtv

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/drivers/androidtv/remotev2"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/jsonv"
	"github.com/eyadsibai/rimokon/core/internal/shared/textfmt"
)

// beam pair [address]: pair this machine with the TV, as androidtv pair did. The TV shows
// a 6-character code, which the user types here. The code and the secret made from it
// are never printed or logged.

// stepTimeout is how long pairing waits for each of the TV's answers (the library's 10 s).
var stepTimeout = 10 * time.Second

// codeTries is how many codes pairing takes before it gives up.
const codeTries = 3

// PairWithCode pairs with the TV at address ("": the one set up), reading the code from
// in (device.CodePairer): it makes this machine's certificate if there's none it can use,
// reads the TV's name and MAC address from its certificate, and asks for the code up to
// three times. Then the TV at address becomes the current one, with its MAC address
// saved, unless ANDROIDTV_HOST names another TV than the one set up and no address was
// given: that pairing is for this command alone.
func (d *Driver) PairWithCode(ctx context.Context, address string, in io.Reader, out io.Writer) (string, error) {
	tighten()
	h := address
	if h == "" {
		var err error
		if h, err = d.address(); err != nil {
			return "", err
		}
	}
	_, pairPort, err := d.ports(h)
	if err != nil {
		return "", err
	}
	if err := ensureIdentity(ctx); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", device.Wrap(device.ErrCantDo, "can't make this machine's certificate: "+osText(err), err)
	}
	c, err := d.client()
	if err != nil {
		return "", err
	}
	c.StepTimeout = stepTimeout
	addr := net.JoinHostPort(h, strconv.Itoa(pairPort))
	cantReach := func(err error) error {
		why := "no answer"
		var status *remotev2.StatusError
		switch {
		case errors.As(err, &status): // the TV said no
			why = fmt.Sprintf("Received status: %d", status.Status)
		case errors.Is(err, remotev2.ErrNoResponse): // the library's words, its 10 s a float
			why = "No response from the Android TV within " + jsonv.FloatRepr(stepTimeout.Seconds()) + " seconds"
		case errors.Is(err, remotev2.ErrPairingClosed):
			why = "Connection has been lost"
		case errors.Is(err, syscall.ECONNREFUSED):
			why = "connection refused"
		}
		return device.Wrap(device.ErrUnreachable, fmt.Sprintf("can't reach an Android TV at %s (%s). Is it on?", h, why), err)
	}
	name, mac, err := c.PeerIdentity(ctx, addr)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", cantReach(err)
	}
	p, err := c.StartPairing(ctx, addr)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", cantReach(err)
	}
	defer func() { p.Close() }()
	fmt.Fprintf(out, "pairing with %s. The TV shows a 6-character code.\n", or(name, h))
	lines := bufio.NewReader(in)
	paired := false
	for range codeTries {
		fmt.Fprint(out, "code: ")
		code, ok := readLine(ctx, lines)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if !ok {
			return "", device.Errorf(device.ErrCantDo, "no code given")
		}
		err := p.Finish(ctx, textfmt.Strip(code))
		if err == nil {
			paired = true
			break
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if !errors.Is(err, remotev2.ErrWrongCode) {
			return "", d.ended(err)
		}
		fmt.Fprintln(out, "that code didn't match; try again")
		p.Close() // as androidtv: a new pairing, and a new code on the TV
		next, err := c.StartPairing(ctx, addr)
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", cantReach(err)
		}
		p = next // (never nil: it's closed at the end)
	}
	if !paired {
		return "", device.Errorf(device.ErrRefused, "pairing didn't finish")
	}
	if address == "" && d.elsewhere() {
		return "paired; not saved, since ANDROIDTV_HOST names a TV other than the one set up " +
			"(rimokon setup <ip> sets it up)", nil
	}
	if address == "" && d.info.Name != "" { // the TV set up, which isn't added again if it was removed since
		if still, err := (config.OpenedTV{Kind: "androidtv", Name: d.info.Name, Host: d.host, At: h}).Still(); err == nil && !still {
			return "", errGone
		}
	}
	saved, err := config.AdoptTV("androidtv", h, d.info.Name)
	if err != nil {
		return "", device.Wrap(device.ErrCantDo, "paired, but the TV couldn't be saved: "+err.Error(), err)
	}
	if err := replaceFingerprint(ctx, saved, h, p.Peer().Key); err != nil {
		return "", device.Wrap(device.ErrCantDo, "paired, but the TV's fingerprint couldn't be saved: "+osText(err), err)
	}
	if err := config.SaveTVMAC(saved, "androidtv", h, mac); err != nil {
		return "", device.Wrap(device.ErrCantDo, "paired, but the TV's MAC address couldn't be saved: "+err.Error(), err)
	}
	return "paired.", nil
}

// ended is the TV ending the pairing once it has the code. Only status 402 says the code was
// wrong; another one, or no answer in time, isn't explained.
func (d *Driver) ended(err error) error {
	said, why := "the TV closed the pairing", device.ErrPairClosed
	var status *remotev2.StatusError
	switch {
	case errors.As(err, &status) && status.Status == remotev2.StatusBadSecret:
		said, why = "the TV didn't take that code", device.ErrPairCode
	case status != nil || errors.Is(err, remotev2.ErrNoResponse):
		why = nil
	}
	return device.Wrap(device.ErrRefused, said+"; try again: "+d.beam("pair"), errors.Join(err, why))
}

// readLine is a line typed in reply to a prompt, as Python's input(): without its line
// end; ok is false at the end of input with nothing typed. ctx ending stops the wait.
func readLine(ctx context.Context, r *bufio.Reader) (string, bool) {
	type line struct {
		s  string
		ok bool
	}
	got := make(chan line, 1)
	go func() {
		s, err := r.ReadString('\n')
		if err != nil && s == "" {
			got <- line{}
			return
		}
		got <- line{s: trimEOL(s), ok: true}
	}()
	select {
	case l := <-got:
		return l.s, l.ok
	case <-ctx.Done():
		return "", false
	}
}

func trimEOL(s string) string {
	if n := len(s); n > 0 && s[n-1] == '\n' {
		s = s[:n-1]
	}
	return s
}

func or(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// Identity is the MAC address in the certificate of the TV at the address set up, read at its
// pairing port without pairing, as pairing saves it (device.Identifier). A computer that has
// no certificate of its own yet has never paired a TV, and doesn't make one for this.
func (d *Driver) Identity(ctx context.Context) string {
	tighten()
	if d.host == "" {
		return ""
	}
	_, pairPort, err := d.ports(d.host)
	if err != nil {
		return ""
	}
	if _, err := d.client(); err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, stepTimeout)
	defer cancel()
	p, err := remotev2.Ask(ctx, net.JoinHostPort(d.host, strconv.Itoa(pairPort)), 0)
	if err != nil {
		return ""
	}
	return p.MAC
}
