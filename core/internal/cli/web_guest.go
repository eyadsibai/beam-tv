package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
	"github.com/eyadsibai/rimokon/core/internal/shared/netdial"
	"github.com/eyadsibai/rimokon/core/internal/web"
)

// rimokon web --guest, --guest-list and --guest-revoke: they ask the rimokon web that's running on
// this computer, which has the guests' links in its memory (internal/web/guest.go).

type guestOptions struct {
	do      string // create, list or revoke; "" for rimokon web itself
	tv, id  string
	lasts   time.Duration
	most    int
	limited bool // --max-vol was given
}

// option takes one of the guest options: known is false for another one.
func (o *guestOptions) option(name, value string) (known bool, err error) {
	do := func(what string) error {
		if o.do != "" {
			return fmt.Errorf("--guest, --guest-list and --guest-revoke are for one at a time")
		}
		o.do = what
		return nil
	}
	switch name {
	case "--guest":
		return true, do("create")
	case "--guest-list":
		return true, do("list")
	case "--guest-revoke":
		o.id = value
		return true, do("revoke")
	case "--tv":
		o.tv = strings.TrimPrefix(value, "=")
	case "--expires":
		if o.lasts, err = time.ParseDuration(value); err != nil || o.lasts <= 0 {
			return true, fmt.Errorf("argument --expires: give a time such as 3h or 90m")
		}
	case "--max-vol":
		if o.most, err = strconv.Atoi(value); err != nil || o.most < 0 || o.most > 100 {
			return true, fmt.Errorf("argument --max-vol: must be 0 to 100")
		}
		o.limited = true
	default:
		return false, nil
	}
	return true, nil
}

// whole says what's missing, or doesn't go together.
func (o *guestOptions) whole() error {
	about := o.tv != "" || o.lasts != 0 || o.limited
	switch {
	case o.do == "create" && (o.tv == "" || o.lasts == 0 || !o.limited):
		return fmt.Errorf("--guest needs --tv, --expires and --max-vol")
	case o.do != "create" && about:
		return fmt.Errorf("--tv, --expires and --max-vol go with --guest")
	case o.do == "revoke" && o.id == "":
		return fmt.Errorf("argument --guest-revoke: give an ID from --guest-list")
	}
	return nil
}

// ownAddress is where the rimokon web that listens on host answers this computer: never another
// computer's address.
func ownAddress(host string) (string, bool) {
	switch host {
	case "0.0.0.0", "localhost":
		return "127.0.0.1", true
	case "::":
		return "::1", true
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || ip.IsLoopback() {
		return host, err == nil
	}
	all, _ := net.InterfaceAddrs()
	for _, a := range all {
		if own, err := netip.ParsePrefix(a.String()); err == nil && own.Addr().Unmap() == ip.Unmap() {
			return host, true
		}
	}
	return "", false
}

type guestLink struct {
	ID      string    `json:"id"`
	TV      string    `json:"tv"`
	Expires time.Time `json:"expires"`
	Most    int       `json:"max_volume"`
	Key     string    `json:"key"`
}

func (l guestLink) String() string {
	return fmt.Sprintf("%s, volume up to %d, until %s", l.TV, l.Most, l.Expires.Local().Format("Mon 2 Jan 15:04"))
}

func (b *beam) webGuest(ctx context.Context, host string, port int, o guestOptions) int {
	at, own := ownAddress(host)
	if !own {
		return b.die("guest links are made on the computer that runs rimokon web")
	}
	token := web.SavedToken()
	if token == "" {
		return b.die(guestNoServer)
	}
	ask := map[string]any{"action": o.do}
	switch o.do {
	case "create":
		ask["tv"], ask["expires"], ask["max_volume"] = o.tv, o.lasts.String(), o.most
	case "revoke":
		ask["id"] = o.id
	}
	body, err := json.Marshal(ask)
	if err != nil {
		return b.die(err.Error())
	}
	at = "http://" + net.JoinHostPort(at, strconv.Itoa(port)) + "/guest/owner"
	var word struct {
		Challenge string `json:"challenge"`
	}
	if err := askWeb(ctx, "GET", at, nil, "", &word); err != nil {
		return b.die(err.Error())
	}
	proof := web.GuestProof(token, word.Challenge, body)
	switch o.do {
	case "create":
		var link guestLink
		if err := askWeb(ctx, "POST", at, body, proof, &link); err != nil {
			return b.die(err.Error())
		}
		if everyAddress(host) {
			host = lanAddress()
		}
		address := "http://" + net.JoinHostPort(host, strconv.Itoa(port)) + "/guest?t=" + link.Key
		fmt.Fprintf(b.stdout, "\nA guest's remote for %s.\nOpen this on their phone (on the same Wi-Fi):\n\n  %s\n\n", link, address)
		b.showQR(ctx, address)
		fmt.Fprintf(b.stdout, "It's shown only now. Whoever has it can use it until it ends; it also ends when\n"+
			"`rimokon web` stops. To end it yourself: %s web --guest-revoke %s\n\n", naming.Command(), link.ID)
	case "list":
		var links []guestLink
		if err := askWeb(ctx, "POST", at, body, proof, &links); err != nil {
			return b.die(err.Error())
		}
		if len(links) == 0 {
			fmt.Fprintln(b.stdout, "no guest links")
		}
		for _, link := range links {
			fmt.Fprintf(b.stdout, "%s  %s\n", link.ID, link)
		}
	case "revoke":
		if err := askWeb(ctx, "POST", at, body, proof, nil); err != nil {
			return b.die(err.Error())
		}
		fmt.Fprintln(b.stdout, "the guest link has ended")
	}
	return 0
}

const guestNoServer = "rimokon web isn't running here; start it first (and give the same --host and --port, if any)"

// askWeb asks the rimokon web at address, and puts its answer's data in to.
func askWeb(ctx context.Context, method, address string, body []byte, proof string, to any) error {
	r, err := http.NewRequestWithContext(ctx, method, address, bytes.NewReader(body))
	if err != nil {
		return err
	}
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set(web.GuestProofHeader, proof)
	}
	c := http.Client{Timeout: 5 * time.Second,
		Transport:     &http.Transport{DialContext: netdial.Dialer{}.DialContext, DisableKeepAlives: true}, // no proxy
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(r)
	if err != nil {
		return fmt.Errorf("%s", guestNoServer)
	}
	defer resp.Body.Close()
	var said struct {
		OK    bool            `json:"ok"`
		Error string          `json:"error"`
		Data  json.RawMessage `json:"data"`
	}
	if resp.Header.Get("Server") != web.Name || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&said) != nil {
		return fmt.Errorf("what answers there isn't this version of rimokon web; restart it")
	}
	if !said.OK {
		return fmt.Errorf("%s", said.Error)
	}
	if to == nil {
		return nil
	}
	return json.Unmarshal(said.Data, to)
}
