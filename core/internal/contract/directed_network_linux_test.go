package contract

import (
	"encoding/json"
	"testing"
)

func TestDirectedE2ENetworkContainsOnlyLoopbackAndBroadcastHost(t *testing.T) {
	const lo = `[{"ifname":"lo","link_type":"loopback","addr_info":[{"local":"127.0.0.1"},{"local":"::1"}]}]`
	const routes = `[{"dst":"127.0.0.0/8","dev":"lo"},{"dst":"127.255.255.255","dev":"lo","type":"broadcast"},{"dst":"::1","dev":"lo"}]`
	const broadcast = `{"dst":"255.255.255.255","dev":"lo","type":"broadcast"}`
	for _, tc := range []struct {
		name, links, routes         string
		withBroadcast, socket, want bool
	}{
		{"before", lo, routes, false, false, true},
		{"after", lo, routes[:len(routes)-1] + "," + broadcast + "]", true, false, true},
		{"not explicit", lo, "[" + broadcast + "]", false, false, false},
		{"missing broadcast", lo, routes, true, false, false},
		{"wrong route type", lo, `[{"dst":"255.255.255.255","dev":"lo"}]`, true, false, false},
		{"wrong route device", lo, `[{"dst":"255.255.255.255","dev":"eth0","type":"broadcast"}]`, true, false, false},
		{"default route", lo, `[{"dst":"default","dev":"lo"}]`, false, false, false},
		{"broad broadcast", lo, `[{"dst":"255.255.255.0/24","dev":"lo","type":"broadcast"}]`, true, false, false},
		{"route with gateway", lo, `[{"dst":"127.0.0.0/8","dev":"lo","gateway":"127.0.0.1"}]`, false, false, false},
		{"other loopback prefix", lo, `[{"dst":"127.0.0.0/7","dev":"lo"}]`, false, false, false},
		{"test net route", lo, `[{"dst":"192.0.2.0/24","dev":"lo"}]`, false, false, false},
		{"other address", `[{"ifname":"lo","link_type":"loopback","addr_info":[{"local":"192.0.2.1"}]}]`, routes, false, false, false},
		{"other interface", `[{"ifname":"lo","link_type":"loopback"},{"ifname":"eth0","link_type":"ether"}]`, routes, false, false, false},
		{"resolver socket", lo, routes, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var links []labLink
			var routes []labRoute
			if err := json.Unmarshal([]byte(tc.links), &links); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(tc.routes), &routes); err != nil {
				t.Fatal(err)
			}
			err := checkDirectedE2ENetwork(links, routes, tc.withBroadcast, func(string) bool { return tc.socket })
			if (err == nil) != tc.want {
				t.Fatalf("network acceptance: %v, wanted %t", err, tc.want)
			}
		})
	}
}
