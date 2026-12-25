package discover

import (
	"context"
	"encoding/xml"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"

	"github.com/eyadsibai/rimokon/core/internal/shared/rokuecp"
)

const rokuPort = 8060

// rokuDescription probes only the address that answered the search (or a
// specifically requested address), at the well-known ECP origin. A foreign
// LOCATION never supplies its target. A blocked receiver is identifiable from
// its own ECP SSDP reply and an HTTP 403 at that same origin.
func rokuDescription(ctx context.Context, ip netip.Addr, advertisedLocation string) (description, bool) {
	if !Allowed(ip.String()) {
		return description{}, false
	}
	origin := "http://" + net.JoinHostPort(ip.String(), "8060")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/query/device-info", nil)
	if err != nil {
		return description{}, false
	}
	resp, err := asker.Do(req)
	if err != nil {
		return description{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden {
		// Limited/disabled control may refuse even device-info. Require the
		// Roku advertisement to name its own ECP origin, not another device.
		if ownRokuLocation(advertisedLocation, ip) {
			return description{roku: true, name: "Roku (control blocked)", maker: "Roku"}, true
		}
		return description{}, false
	}
	if resp.StatusCode != http.StatusOK {
		return description{}, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDescription+1))
	if err != nil || len(body) > maxDescription {
		return description{}, false
	}
	var info rokuecp.Info
	if xml.Unmarshal(body, &info) != nil || !info.Valid() {
		return description{}, false
	}
	name := short(Clean(info.Name))
	if name == "" {
		name = short(Clean(info.Friendly))
	}
	if name == "" {
		name = short(Clean(info.Model))
	}
	if name == "" {
		name = "Roku"
	}
	return description{roku: true, maker: "Roku", name: name, model: short(Clean(info.Model))}, true
}

func ownRokuLocation(location string, ip netip.Addr) bool {
	u, err := url.Parse(location)
	return err == nil && u.Scheme == "http" && u.User == nil && u.Hostname() == ip.String() && u.Port() == "8060" && (u.Path == "" || u.Path == "/") && u.RawQuery == "" && u.Fragment == ""
}
