//go:build linux || darwin

package simtest

import (
	"net/http"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/netdial"
)

// HTTP is what a simulator's own tests ask it with: each request on a new connection. Go's
// default client keeps one for the next request to that address, which may be another test's
// simulator: on a Mac they all have 127.0.0.1. A POST on a connection whose simulator has gone
// isn't sent again, and fails (#802).
var HTTP = &http.Client{
	Transport: &http.Transport{DialContext: netdial.Dialer{}.DialContext, DisableKeepAlives: true},
	Timeout:   10 * time.Second,
}
