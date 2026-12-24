package sonos

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/drivers/speakerutil"
	"github.com/eyadsibai/rimokon/core/internal/shared/netdial"
)

// transportFault retains the protocol code that soco-cli displays. The older
// native speaker commands still use the device.Error's original wording.
type transportFault struct {
	code, host string
	service    service
}

func (e *transportFault) Error() string { return "UPnP error " + e.code }

var upnpDescriptions = map[string]string{
	"400": "Bad Request", "401": "Invalid Action", "402": "Invalid Args", "404": "Invalid Var",
	"412": "Precondition Failed", "501": "Action Failed", "600": "Argument Value Invalid",
	"601": "Argument Value Out of Range", "602": "Optional Action Not Implemented",
	"603": "Out Of Memory", "604": "Human Intervention Required", "605": "String Argument Too Long",
	"606": "Action Not Authorized", "607": "Signature Failure", "608": "Signature Missing",
	"609": "Not Encrypted", "610": "Invalid Sequence", "611": "Invalid Control URL", "612": "No Such Session",
}

var avDescriptions = map[string]string{
	"701": "Transition not available", "702": "No contents", "703": "Read error",
	"704": "Format not supported for playback", "705": "Transport is locked", "706": "Write error",
	"707": "Media is protected or not writeable", "708": "Format not supported for recording",
	"709": "Media is full", "710": "Seek mode not supported", "711": "Illegal seek target",
	"712": "Play mode not supported", "713": "Record quality not supported",
	"714": "Illegal MIME-Type", "715": `Content "BUSY"`, "716": "Resource Not found",
	"717": "Play speed not supported", "718": "Invalid InstanceID", "737": "No DNS Server",
	"738": "Bad Domain Name", "739": "Server Error",
}

func transportError(err error) error {
	var fault *transportFault
	if !errors.As(err, &fault) {
		return err
	}
	description := upnpDescriptions[fault.code]
	if fault.service == avTransport && avDescriptions[fault.code] != "" {
		description = avDescriptions[fault.code]
	}
	return device.Wrap(device.ErrRefused, fmt.Sprintf("UPnP Error %s received: %s from %s", fault.code, description, fault.host), err)
}

// TransportCommand is the coordinator-aware subset of soco-cli. Playback(),
// Volume() and Muted() deliberately remain queries of the selected speaker.
func (s *Speaker) TransportCommand(ctx context.Context, command string) (string, error) {
	coordinator, err := s.coordinator(ctx)
	if err != nil {
		return "", transportError(err)
	}
	var output string
	switch command {
	case "state":
		var state string
		state, err = coordinator.transportState(ctx)
		if err == nil && strings.TrimSpace(state) != "" {
			output = strings.TrimRight(state, " \t\r\n") + "\n"
		}
	case "play":
		_, err = coordinator.call(ctx, avTransport, "Play", []arg{{"InstanceID", "0"}, {"Speed", "1"}})
	case "pause":
		_, err = coordinator.call(ctx, avTransport, "Pause", []arg{{"InstanceID", "0"}})
	case "stop":
		_, err = coordinator.call(ctx, avTransport, "Stop", []arg{{"InstanceID", "0"}})
	case "track":
		output, err = coordinator.track(ctx)
	default:
		err = device.Errorf(device.ErrCantDo, "unknown Sonos transport command")
	}
	return output, transportError(err)
}

// responseFields reads the SOAP response's leaf values, including decoded XML
// entities in metadata and topology. The older flat-text queries remain unchanged.
func responseFields(body, action string) (map[string]string, error) {
	decoder := xml.NewDecoder(strings.NewReader(body))
	for {
		token, err := decoder.Token()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil, device.Errorf(device.ErrBadReply, "the speaker's reply had no "+action+"Response")
			}
			return nil, device.Wrap(device.ErrBadReply, "invalid Sonos SOAP reply", err)
		}
		if start, ok := token.(xml.StartElement); ok && start.Name.Local == action+"Response" {
			var response struct {
				Fields []struct {
					XMLName xml.Name
					Value   string `xml:",chardata"`
				} `xml:",any"`
			}
			if err := decoder.DecodeElement(&response, &start); err != nil {
				return nil, device.Wrap(device.ErrBadReply, "invalid Sonos SOAP reply", err)
			}
			fields := make(map[string]string, len(response.Fields))
			for _, field := range response.Fields {
				fields[field.XMLName.Local] = field.Value
			}
			return fields, nil
		}
	}
}

func (s *Speaker) fields(ctx context.Context, svc service, action string, args []arg, required ...string) (map[string]string, error) {
	body, err := s.call(ctx, svc, action, args)
	if err != nil {
		return nil, err
	}
	fields, err := responseFields(body, action)
	if err != nil {
		return nil, err
	}
	for _, key := range required {
		if _, ok := fields[key]; !ok {
			return nil, device.Errorf(device.ErrBadReply, "'"+key+"'")
		}
	}
	return fields, nil
}

func (s *Speaker) transportState(ctx context.Context) (string, error) {
	fields, err := s.fields(ctx, avTransport, "GetTransportInfo", []arg{{"InstanceID", "0"}},
		"CurrentTransportState", "CurrentTransportStatus", "CurrentSpeed")
	return fields["CurrentTransportState"], err
}

type topologyMember struct {
	UID        string           `xml:"UUID,attr"`
	Location   string           `xml:"Location,attr"`
	Invisible  string           `xml:"Invisible,attr"` // "1": no room of its own
	Satellites []topologyMember `xml:"Satellite"`
}

type topologyGroup struct {
	Coordinator string           `xml:"Coordinator,attr"`
	Members     []topologyMember `xml:"ZoneGroupMember"`
}

func (s *Speaker) topology(ctx context.Context) ([]topologyGroup, error) {
	fields, err := s.fields(ctx, zoneGroupTopology, "GetZoneGroupState", nil, "ZoneGroupState")
	if err != nil {
		return nil, err
	}
	var topology struct {
		Groups []topologyGroup `xml:"ZoneGroups>ZoneGroup"`
	}
	if err := xml.Unmarshal([]byte(fields["ZoneGroupState"]), &topology); err != nil {
		return nil, device.Wrap(device.ErrBadReply, "invalid Sonos group topology", err)
	}
	return topology.Groups, nil
}

func (s *Speaker) coordinator(ctx context.Context) (*Speaker, error) {
	groups, err := s.topology(ctx)
	if err != nil {
		return nil, err
	}
	// Compare the endpoint, not the room name (which can be duplicated).
	// If the configured address is a hostname or the speaker advertises
	// another interface, its own description identifies the UUID instead.
	group := findGroup(groups, func(member topologyMember) bool {
		uri, err := url.Parse(member.Location)
		return err == nil && strings.EqualFold(uri.Hostname(), s.info.Host) && uri.Port() == strconv.Itoa(s.port)
	})
	if group == nil {
		uid, err := s.uid(ctx)
		if err != nil {
			return nil, err
		}
		group = findGroup(groups, func(member topologyMember) bool { return member.UID == uid })
	}
	if group == nil || group.Coordinator == "" {
		return nil, device.Errorf(device.ErrBadReply, "the Sonos group topology has no coordinator for this speaker")
	}
	for _, member := range group.Members {
		if member.UID == group.Coordinator {
			return s.coordinatorAt(member.Location)
		}
	}
	return nil, device.Errorf(device.ErrBadReply, "the Sonos group topology has no coordinator address")
}

func findGroup(groups []topologyGroup, match func(topologyMember) bool) *topologyGroup {
	for i := range groups {
		for _, member := range groups[i].Members {
			if match(member) {
				return &groups[i]
			}
			for _, satellite := range member.Satellites {
				if match(satellite) {
					return &groups[i]
				}
			}
		}
	}
	return nil
}

// Topology is device-supplied data. Accept only a Sonos description endpoint on
// an IP address and the UPnP port, never a redirect or arbitrary URL. Distinct
// loopback fixture ports support the same group test on Linux and macOS.
func (s *Speaker) coordinatorAt(location string) (*Speaker, error) {
	uri, err := url.Parse(location)
	if err != nil || uri.Scheme != "http" || uri.User != nil || uri.RawQuery != "" || uri.Fragment != "" ||
		uri.Path != "/xml/device_description.xml" {
		return nil, device.Errorf(device.ErrBadReply, "invalid Sonos coordinator location")
	}
	ip := net.ParseIP(uri.Hostname())
	selected, isLiteral := netdial.Literal(s.info.Host)
	local := isLiteral && selected.Unmap().IsLoopback() || strings.EqualFold(strings.TrimSuffix(s.info.Host, "."), "localhost")
	port, err := strconv.Atoi(uri.Port())
	if ip == nil || ip.IsUnspecified() || ip.IsMulticast() || err != nil || port < 1 || port > 65535 ||
		(port != s.port && !(local && ip.IsLoopback())) ||
		(local && !ip.IsLoopback()) {
		return nil, device.Errorf(device.ErrBadReply, "invalid Sonos coordinator address")
	}
	return (&Speaker{info: device.Info{Kind: "sonos", Host: uri.Hostname()}, addr: uri.Hostname(), port: port}).withURLHost(), nil
}

func (s *Speaker) withURLHost() *Speaker {
	if strings.Contains(s.addr, ":") {
		s.addr = "[" + s.addr + "]"
	}
	return s
}

func (s *Speaker) uid(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	endpoint := (&url.URL{Scheme: "http", Host: net.JoinHostPort(s.info.Host, strconv.Itoa(s.port)), Path: "/xml/device_description.xml"}).String()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	var seen speakerutil.FirstLine
	tr := transport(ctx, &seen)
	defer tr.CloseIdleConnections()
	resp, err := tr.RoundTrip(req)
	if err != nil {
		return "", s.noAnswer(urlopenError(err, &seen, false), err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", device.Errorf(device.ErrRefused, "the speaker refused its device description")
	}
	var description struct {
		UID string `xml:"device>UDN"`
	}
	if err := xml.NewDecoder(io.LimitReader(resp.Body, replyLimit)).Decode(&description); err != nil || description.UID == "" {
		return "", device.Errorf(device.ErrBadReply, "the Sonos device description has no UDN")
	}
	return strings.TrimPrefix(description.UID, "uuid:"), nil
}
