package discover

import (
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"testing"
)

func TestVerifiedRokuIsControlOnly(t *testing.T) {
	d := description{roku: true, maker: "Roku", name: "Fixture", plays: true}
	c := &Cast{Video: true, Name: "Other cast advertisement"}
	kind := kindOf(&heard{}, nil, d, c)
	if kind != "roku" {
		t.Fatalf("kind=%s", kind)
	}
	got := deviceOf(netip.MustParseAddr("127.0.0.1"), kind, d, c)
	if !got.CanControl || got.CanCast || got.Cast != "" {
		t.Fatalf("capabilities: %+v", got)
	}
}

func TestRelocatedClaimCannotLabelAnotherDeviceAsBlockedRoku(t *testing.T) {
	l := newLab(t)
	listen, err := net.Listen("tcp4", labB+":8060")
	if err != nil {
		t.Skip(err)
	}
	const id = "uuid:receiver"
	actual := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/query/device-info" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		io.WriteString(w, `<root><device><friendlyName>Renderer</friendlyName><UDN>`+id+`</UDN><serviceType>urn:schemas-upnp-org:service:AVTransport:1</serviceType></device></root>`)
	})}
	go actual.Serve(listen)
	defer actual.Close()
	// The claimant answers the confirmation from its own address, as a
	// two-interface receiver may. The UDN matches, but the ECP flag was
	// never advertised by the described receiver's own address.
	claim := "HTTP/1.1 200 OK\r\nLOCATION: http://" + labB + ":8060/\r\nST: roku:ecp\r\nUSN: " + id + "\r\n\r\n"
	l.sockets(claim, always(labA), labA, labB)
	if got, want := l.find(), []string{labB + " dlna Renderer"}; !slices.Equal(got, want) {
		t.Fatalf("found %v, want %v", got, want)
	}
}
