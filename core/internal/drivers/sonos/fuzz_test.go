package sonos

import (
	"bytes"
	"encoding/xml"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

const trackSeed = `<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" xmlns:r="urn:schemas-rinconnetworks-com:metadata-1-0/"><item><dc:title>Fixture</dc:title><dc:creator>Artist</dc:creator><upnp:album>Album</upnp:album><r:streamContent>TYPE=SNG|TITLE Fixture|ARTIST Artist</r:streamContent><r:radioShowMd>Show,1</r:radioShowMd></item></DIDL-Lite>`

func quotedXML(text string) string {
	var out bytes.Buffer
	xml.EscapeText(&out, []byte(text))
	return out.String()
}

func FuzzSonosSOAPReply(f *testing.F) {
	f.Add(uint8(0), []byte(`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><GetPositionInfoResponse><Track>1</Track><TrackDuration>0:00:00</TrackDuration><RelTime>0:00:01</RelTime><TrackURI>x-sonosapi-stream:fixture</TrackURI><TrackMetaData>`+quotedXML(trackSeed)+`</TrackMetaData></GetPositionInfoResponse></s:Body></s:Envelope>`))
	f.Add(uint8(1), []byte(`<GetTransportInfoResponse><CurrentTransportState>PLAYING</CurrentTransportState><CurrentTransportStatus>OK</CurrentTransportStatus><CurrentSpeed>1</CurrentSpeed></GetTransportInfoResponse>`))
	f.Add(uint8(2), []byte(`<GetZoneGroupStateResponse><ZoneGroupState>`+quotedXML(`<ZoneGroupState><ZoneGroups><ZoneGroup Coordinator="fixture"><ZoneGroupMember UUID="fixture" Location="http://127.0.0.1:1400/xml/device_description.xml"><Satellite UUID="satellite"/></ZoneGroupMember></ZoneGroup></ZoneGroups></ZoneGroupState>`)+`</ZoneGroupState></GetZoneGroupStateResponse>`))
	f.Add(uint8(1), []byte(`<GetVolumeResponse><CurrentVolume>9223372036854775808</CurrentVolume></GetVolumeResponse><errorCode>701</errorCode>`))
	f.Add(uint8(1), []byte(`<CurrentVolume>٢٥</CurrentVolume><CurrentTransportState>PLAYING</CurrentTransportState>`))
	f.Add(uint8(0), []byte(`<GetPositionInfoResponse><Track>not a number</Track><TrackMetaData>&lt;item&gt;</TrackMetaData>`))
	f.Add(uint8(0), []byte("<GetPositionInfoResponse>\xff\x00</GetPositionInfoResponse>"))
	f.Add(uint8(0), []byte(`<GetPositionInfoResponse>`+strings.Repeat("<a>", 10001)))
	f.Fuzz(func(t *testing.T, target uint8, body []byte) {
		if len(body) > replyLimit {
			return
		}
		actions := [...]string{"GetPositionInfo", "GetTransportInfo", "GetZoneGroupState"}
		text := string(body)
		if n, err := number(text, "CurrentVolume"); err == nil && n < 0 {
			t.Fatal("unsigned Sonos field overflowed into a negative number")
		}
		field(text, "CurrentTransportState")
		faultCode.FindStringSubmatch(text)
		action := actions[target%uint8(len(actions))]
		fields, err := responseFields(text, action)
		if err != nil {
			return
		}
		switch action {
		case "GetPositionInfo":
			metadata, err := parseTrackMetadata(fields["TrackMetaData"])
			if err == nil {
				formatTrack("PLAYING", fields, metadata, "", "")
			}
		case "GetZoneGroupState":
			// The production topology types and group search,
			// without a call to the speaker that returned the topology.
			var topology struct {
				Groups []topologyGroup `xml:"ZoneGroups>ZoneGroup"`
			}
			if xml.Unmarshal([]byte(fields["ZoneGroupState"]), &topology) == nil {
				findGroup(topology.Groups, func(m topologyMember) bool { return m.UID == "fixture" })
			}
		}
	})
}

func FuzzSonosTrackMetadata(f *testing.F) {
	f.Add(trackSeed, "0:00:00")
	f.Add(trackSeed, "0:04:30")
	f.Add(`<DIDL-Lite xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" xmlns:r="urn:schemas-rinconnetworks-com:metadata-1-0/"><item><upnp:class>object.item.audioItem.podcast</upnp:class><r:podcast>Fixture</r:podcast><r:releaseDate>2026</r:releaseDate></item></DIDL-Lite>`, "0:10:00")
	f.Add(`<DIDL-Lite xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" xmlns:r="urn:schemas-rinconnetworks-com:metadata-1-0/"><item><upnp:class>object.item.audioItem.audioBook</upnp:class><r:narrator>Reader</r:narrator></item></DIDL-Lite>`, "0:10:00")
	f.Add("NOT_IMPLEMENTED", "")
	f.Add("<a>\xff\x00", "invalid")
	f.Fuzz(func(t *testing.T, body, duration string) {
		if len(body)+len(duration) > replyLimit {
			return
		}
		metadata, err := parseTrackMetadata(body)
		if err == nil {
			output, err := formatTrack("PLAYING", map[string]string{"TrackURI": "x-sonosapi-stream:fixture", "Track": "1", "TrackDuration": duration}, metadata, "", "")
			if err == nil && !strings.ContainsRune(body, 0) && !strings.ContainsRune(duration, 0) && strings.ContainsRune(output, 0) {
				t.Fatal("track formatting introduced a NUL")
			}
		}
	})
}

func FuzzSonosTrackEvent(f *testing.F) {
	change := `<Event><InstanceID val="0"><CurrentTrackMetaData val="` + quotedXML(trackSeed) + `"/></InstanceID></Event>`
	event := `<propertyset><property><LastChange>` + quotedXML(change) + `</LastChange></property></propertyset>`
	f.Add([]byte(event))
	f.Add([]byte(`<propertyset><property><LastChange>&lt;Event&gt;</LastChange></property></propertyset>`))
	f.Add([]byte("\xff\x00"))
	f.Add([]byte(event + strings.Repeat(" ", eventLimit+1-len(event))))
	f.Fuzz(func(t *testing.T, body []byte) {
		if len(body) > eventLimit+1 {
			return
		}
		req := httptest.NewRequest("NOTIFY", "/fixture", bytes.NewReader(body))
		req.RemoteAddr = "127.0.0.1:1"
		req.Header.Set("NT", "upnp:event")
		req.Header.Set("NTS", "upnp:propchange")
		req.Header.Set("SEQ", "0")
		req.Header.Set("SID", "uuid:fixture")
		rec := httptest.NewRecorder()
		events := make(chan trackEvent, 1)
		receiveTrackEvent(rec, req, net.ParseIP("127.0.0.1"), "/fixture", events)
		if len(body) > eventLimit && rec.Code != http.StatusBadRequest {
			t.Fatal("oversized Sonos event was accepted")
		}
		if rec.Code != http.StatusOK && rec.Code != http.StatusBadRequest {
			t.Fatalf("unexpected callback status %d", rec.Code)
		}
		if rec.Code != http.StatusOK && len(events) != 0 {
			t.Fatal("invalid callback produced an event")
		}
	})
}

func FuzzSonosCoordinatorLocation(f *testing.F) {
	f.Add("http://127.0.0.1:1400/xml/device_description.xml")
	f.Add("http://127.0.0.1:1400/xml/device_description.xml?query=1")
	f.Add("http://192.0.2.10:1400/xml/device_description.xml")
	f.Add("http://[::1]:1400/xml/device_description.xml")
	f.Add("http://\xff:1400/xml/device_description.xml")
	f.Fuzz(func(t *testing.T, location string) {
		if len(location) > replyLimit {
			return
		}
		s := &Speaker{info: device.Info{Host: "127.0.0.1"}, port: 1400}
		if selected, err := s.coordinatorAt(location); err == nil {
			ip := net.ParseIP(selected.info.Host)
			if ip == nil || !ip.IsLoopback() || selected.port < 1 || selected.port > 65535 {
				t.Fatal("loopback coordinator escaped its address boundary")
			}
		}
	})
}
