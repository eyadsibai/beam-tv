package caster

import (
	"context"
	"errors"
	"io"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// With DLNA_PORT=0 the server takes a port when a door opens. A link that leads to that port of
// this computer leads to the caster itself: the look before a TV is woken refuses it, as it does
// the configured port (#610, #625).
func TestALinkToThePortTheCasterTookIsRefused(t *testing.T) {
	web := onTheWeb(t) // on this computer, though it counts as the web
	k := newTable(t)
	_, done, err := k.server.Open(web, []string{"192.0.2.1"})
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	own := "http://" + net.JoinHostPort(web, strconv.Itoa(k.server.port())) + "/v.mp4"
	k.prep.visit = func(_ context.Context, link string) *Page { return &Page{URL: link} }
	k.prep.resolve = func(context.Context, string, *Encoder) (*Link, error) {
		return &Link{Media: []Media{{URL: own}}}, nil
	}
	_, err = k.prep.lookUp(context.Background(), "https://page.example/w")
	if why := (*Error)(nil); !errors.As(err, &why) || !strings.Contains(why.Error(), "leads to") {
		t.Errorf("a link to the caster's own port: %v", err)
	}
}

// The service's player asks the server for its port each time: the relays' look, and the TV's
// search, which goes out from the casting port too.
func TestThePlayerUsesThePortTheServerTook(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	s := newService(dir, 0, &serviceLog{w: io.Discard})
	p := NewPlayer(nil)(s, dir).(*queuePlayer)
	if got := p.prep.relayPort(); got != 0 {
		t.Errorf("before any door: the relays' port is %d", got)
	}
	_, done, err := p.server.Open("127.0.0.1", []string{"192.0.2.1"})
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	took := p.server.port()
	if took == 0 || p.prep.relayPort() != took || p.finder.searchPort() != took {
		t.Errorf("the server took %d; the relays' port is %d, the search's %d", took, p.prep.relayPort(), p.finder.searchPort())
	}
	var asked []int
	stand := newTable(t).tvs["192.0.2.1"]
	p.finder.facing = func(context.Context, string) (string, error) { return "127.0.0.1", nil }
	p.finder.stands = func(_ context.Context, host string) []string { return []string{host} }
	p.finder.dlna = func(_ context.Context, _ string, port int) (screen, error) {
		asked = append(asked, port)
		return stand, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := p.finder.find(ctx, tv{name: "tv1", host: "192.0.2.1", via: "dlna"}, func(string) {}); err != nil || len(asked) != 1 || asked[0] != took {
		t.Errorf("the search went out from %v, not %d: %v", asked, took, err)
	}
}
