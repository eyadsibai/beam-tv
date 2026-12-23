package discover

import (
	"bytes"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// Both discovery sweeps read at most 9000 bytes from each datagram. Keep the
// fuzz input at that boundary, and never call the network-facing sweep.
func FuzzSSDPPacket(f *testing.F) {
	f.Add([]byte("HTTP/1.1 200 OK\r\nST: urn:schemas-upnp-org:device:MediaRenderer:1\r\nUSN: uuid:fixture::urn:schemas-upnp-org:device:MediaRenderer:1\r\nLOCATION: http://192.0.2.10/description.xml\r\nSERVER: Fixture/1 UPnP/1.1\r\n\r\n"))
	f.Add([]byte("st:\t urn:lge-com:service:webos-second-screen:1\nlocation: http://[2001:db8::10]/desc\nUSN: uuid:fixture\n"))
	f.Add([]byte("ST: urn:samsung.com:device:RemoteControlReceiver:1\nST: other\nLOCATION: \nUSN: \x00\xff\n"))
	f.Add([]byte("ST: urn:schemas-denon-com:device:ACT-Denon:1\nSERVER: \xff\x80\n"))
	f.Add([]byte("\nloCAtion:0\n")) // retained from a fuzz run
	f.Add(bytes.Repeat([]byte("x"), 9000))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, packet []byte) {
		if len(packet) > 9000 {
			return
		}
		var got heard
		got.add(packet)
		// An identical datagram must not change accumulated observations, and
		// an extracted location must retain the corresponding answer's USN.
		before := got
		got.add(packet)
		if got != before || got.location != "" && got.id != deviceID(packet) {
			t.Fatal("repeating an SSDP reply changed its identity or service flags")
		}
	})
}

func FuzzUPnPDescription(f *testing.F) {
	f.Add([]byte(`<root><device><friendlyName>[LG] Fixture TV</friendlyName><manufacturer>LG</manufacturer><modelName>Fixture</modelName><UDN>uuid:tv</UDN><serviceList><service><serviceType>urn:schemas-upnp-org:service:AVTransport:1</serviceType></service></serviceList></device></root>`))
	f.Add([]byte(`<root xmlns="urn:schemas-upnp-org:device-1-0"><device><deviceType>urn:roku-com:device:player:1-0</deviceType><friendlyName>Roku Fixture</friendlyName><manufacturer>Roku</manufacturer><modelName>Fixture</modelName><UDN>uuid:roku</UDN><serviceList><service><serviceType>urn:roku-com:service:ecp:1</serviceType></service></serviceList></device></root>`))
	f.Add([]byte(`<root><device><roomName>Room &amp; music</roomName><manufacturer>Sonos</manufacturer><UDN>uuid:room</UDN><deviceList><device><UDN>uuid:satellite</UDN></device></deviceList></device></root>`))
	f.Add([]byte(`<device><modelDescription>&#27;&#10;&amp;unknown;</modelDescription><yamaha:X_yxcControlURL>/YamahaExtendedControl/v1/</yamaha:X_yxcControlURL></device>`))
	f.Add([]byte("<friendlyName>\xff\x1b\r\n</friendlyName><UDN>truncated"))
	f.Add([]byte("<friendlyName>" + strings.Repeat("x", maxDescription-len("<friendlyName></friendlyName>")) + "</friendlyName>"))
	f.Fuzz(func(t *testing.T, body []byte) {
		if len(body) > maxDescription {
			return
		}
		got := describe(body)
		for _, text := range []string{got.name, got.maker, got.model} {
			if !utf8.ValidString(text) || utf8.RuneCountInString(text) > 128 || strings.ContainsFunc(text, func(r rune) bool { return !unicode.IsPrint(r) }) {
				t.Fatal("a description returned text outside the display boundary")
			}
		}
		// The same reply supplies UDNs for discovery's identity check.
		for _, id := range udns(string(body)) {
			if strings.TrimSpace(id) != id {
				t.Fatal("description identity was not trimmed")
			}
		}
	})
}
