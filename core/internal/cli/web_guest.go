package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/netdial"
	"github.com/eyadsibai/beam-tv/core/internal/web"
)

// guestOwnerHost only permits a literal local address, so the administrator
// credential is never sent to another machine, even with an explicit --host.
func guestOwnerHost(host string) (string, bool) {
	if everyAddress(host) {
		if host == "::" {
			return "::1", true
		}
		return "127.0.0.1", true
	}
	if host == "localhost" {
		return "127.0.0.1", true
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return "", false
	}
	if ip.IsLoopback() {
		return host, true
	}
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		return "", false
	}
	for _, address := range addresses {
		prefix, err := netip.ParsePrefix(address.String())
		if err == nil && prefix.Addr().Unmap() == ip.Unmap() {
			return host, true
		}
	}
	return "", false
}

type webGuestPass struct {
	ID        string    `json:"id"`
	TV        string    `json:"tv"`
	Expires   time.Time `json:"expires"`
	MaxVolume int       `json:"max_volume"`
	Token     string    `json:"token"`
}

func guestWord(s string) bool {
	bytes, err := base64.RawURLEncoding.DecodeString(s)
	return err == nil && len(bytes) == 32
}

func (b *beam) webGuest(ctx context.Context, host string, o webOptions) int {
	local, ok := guestOwnerHost(host)
	if !ok {
		return b.die("guest pass commands need the local beam web address")
	}
	token, err := web.ExistingToken()
	if err != nil {
		return b.die("run beam web first")
	}
	body := map[string]any{"action": o.guestAction}
	if o.guestAction == "create" {
		body["tv"], body["expires"], body["max_volume"] = o.guestTV, o.guestExpiry.String(), o.guestMax
	}
	if o.guestAction == "revoke" {
		body["id"] = o.guestID
	}
	data, err := json.Marshal(body)
	if err != nil {
		return b.die("could not make guest pass request")
	}
	address := "http://" + net.JoinHostPort(local, strconv.Itoa(o.port)) + "/guest/owner"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(data))
	if err != nil {
		return b.die("could not make guest pass request")
	}
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DialContext: netdial.Dialer{}.DialContext, DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	challengeReq, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return b.die("could not contact beam web; run beam web first")
	}
	challengeResponse, err := client.Do(challengeReq)
	if err != nil {
		return b.die("could not contact beam web; run beam web first")
	}
	var challenge struct {
		OK   bool `json:"ok"`
		Data struct {
			Instance string `json:"instance"`
		} `json:"data"`
	}
	err = json.NewDecoder(io.LimitReader(challengeResponse.Body, 4096)).Decode(&challenge)
	challengeResponse.Body.Close()
	if err != nil || challengeResponse.StatusCode != http.StatusOK || challengeResponse.Header.Get("Server") != web.Name || !challenge.OK || !guestWord(challenge.Data.Instance) {
		return b.die("beam web did not return a guest pass challenge")
	}
	proof, err := web.GuestOwnerProof(token.Get(), challenge.Data.Instance, data)
	if err != nil {
		return b.die("could not authenticate guest pass request")
	}
	req.Header.Set(web.GuestOwnerProofHeader, proof)
	response, err := client.Do(req)
	if err != nil {
		return b.die("could not contact beam web; run beam web first")
	}
	defer response.Body.Close()
	var reply struct {
		OK    bool            `json:"ok"`
		Error string          `json:"error"`
		Data  json.RawMessage `json:"data"`
	}
	if response.Header.Get("Server") != web.Name || json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&reply) != nil {
		return b.die("beam web did not return a guest pass response")
	}
	if !reply.OK || response.StatusCode != http.StatusOK {
		b.logErr = "guest pass request refused"
		fmt.Fprintln(b.stderr, "beam web: guest pass request refused:", reply.Error)
		return 1
	}
	switch o.guestAction {
	case "create":
		var pass webGuestPass
		if json.Unmarshal(reply.Data, &pass) != nil || !guestWord(pass.Token) || !guestWord(pass.ID) || pass.TV != o.guestTV || pass.MaxVolume != o.guestMax {
			return b.die("beam web did not return a valid guest pass")
		}
		if everyAddress(host) {
			host = lanAddress()
		}
		link := "http://" + net.JoinHostPort(host, strconv.Itoa(o.port)) + "/guest?t=" + pass.Token
		fmt.Fprintf(b.stdout, "Guest pass %s for %s, volume limit %d, ends %s.\n\nOpen this on the guest's phone (same Wi-Fi):\n\n  %s\n\n", pass.ID, pass.TV, pass.MaxVolume, pass.Expires.Local().Format(time.RFC3339), link)
		b.webQR(ctx, link)
		fmt.Fprintln(b.stdout, "Anyone with this link can use the guest remote until it ends. Keep it on your trusted network.\nUse beam web --guest-list and beam web --guest-revoke ID to manage passes.")
	case "list":
		var passes []webGuestPass
		if json.Unmarshal(reply.Data, &passes) != nil {
			return b.die("beam web did not return a valid guest pass list")
		}
		if len(passes) == 0 {
			fmt.Fprintln(b.stdout, "No active guest passes.")
		}
		for _, pass := range passes {
			if !guestWord(pass.ID) || pass.Token != "" {
				return b.die("beam web did not return a valid guest pass list")
			}
			fmt.Fprintf(b.stdout, "%s  %s  volume limit %d  ends %s\n", pass.ID, pass.TV, pass.MaxVolume, pass.Expires.Local().Format(time.RFC3339))
		}
	case "revoke":
		fmt.Fprintln(b.stdout, "Guest pass ended.")
	}
	return 0
}
