package discover

import (
	"net/netip"
	"testing"
)

func TestMediaServerDescriptionBelongsToSender(t *testing.T) {
	source := netip.MustParseAddr("192.0.2.3")
	reply := func(host, id string) []byte {
		return []byte("HTTP/1.1 200 OK\r\nST: " + mediaServerType + "\r\nUSN: " + id + "::" + mediaServerType + "\r\nLOCATION: http://" + host + "/description.xml\r\n\r\n")
	}
	for _, host := range []string{"192.0.2.4", "example.org", "192.0.2.4@192.0.2.3"} {
		if _, ok := serverReply(source, reply(host, "uuid:nas")); ok {
			t.Fatal("unrelated description accepted")
		}
	}
	if _, ok := serverReply(source, reply(source.String(), "")); ok {
		t.Fatal("no identity")
	}
	if got, ok := serverReply(source, reply(source.String(), "uuid:nas")); !ok || got.UDN != "uuid:nas" {
		t.Fatal("missing server")
	}
}
