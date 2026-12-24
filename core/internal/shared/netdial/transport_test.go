package netdial_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/drivers/speaker"
	"github.com/eyadsibai/rimokon/core/internal/shared/netdial"
	"github.com/eyadsibai/rimokon/core/internal/sim/simtest"
)

// A name's second address is tried in time when the first never answers, through a real
// http.Transport too, which hides the request's deadline from what dials: the speakers',
// whose only limit is the request's, and one with a Dialer's own Timeout, as the others have.
func TestSecondAddress(t *testing.T) {
	netdial.UseDNS(t, &netdial.DNS{})
	var port string
	l := simtest.SamePort(t, "127.0.0.2", func() string {
		_, port, _ = net.SplitHostPort(netdial.Hanging(t)) // 127.0.0.1's
		return port
	})
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "7") }))
	s.Listener.Close()
	s.Listener = l
	s.Start()
	defer s.Close()
	netdial.UseGetent(t, "printf '127.0.0.1 STREAM x\\n127.0.0.2 STREAM x\\n'\n")

	const limit = 2 * time.Second
	for name, tr := range map[string]func(context.Context) *http.Transport{
		"a speaker's": func(ctx context.Context) *http.Transport {
			return speaker.Transport(ctx, netdial.Dialer{}.DialContext, &speaker.FirstLine{})
		},
		"its own": func(context.Context) *http.Transport {
			return &http.Transport{DialContext: netdial.Dialer{Timeout: limit}.DialContext, DisableKeepAlives: true}
		},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), limit)
		req, _ := http.NewRequestWithContext(ctx, "GET", "http://den.local:"+port+"/", nil)
		resp, err := tr(ctx).RoundTrip(req)
		if err != nil {
			t.Errorf("%s: %v", name, err)
		} else {
			resp.Body.Close()
		}
		cancel()
	}
}
