package lg

import (
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/shared/ws/wstest"
	lgsim "github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

// A paired SSAP session can outlive the address. Its separate pointer socket
// must not deliver keys if the host now belongs to a different TV.
func TestRelocation187RecheckPointer(t *testing.T) {
	pointer := wstest.NewTLS(t, nil)
	tv := remoteTV(t, pointer)
	host := "127.0.0.1"
	tv.conf = tvConf{name: "den", host: host, mac: lgsim.DefaultMAC}
	tv.host = host
	neighbour := map[string]string{host: lgsim.DefaultMAC}
	network(t, "", neighbour)
	first, err := tv.buttons()
	if err != nil {
		t.Fatal(err)
	}
	first.Abort()
	neighbour[host] = "aa:bb:cc:dd:ee:ff"
	next, err := tv.buttons()
	if next != nil {
		next.Abort()
	}
	if err == nil || next != nil {
		t.Fatal("the replacement TV was accepted as a pointer destination")
	}
}
