package sonos

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/drivers/speaker"
)

const (
	// Search is what a Sonos answers a search for, and says it is.
	Search = "urn:schemas-upnp-org:device:ZonePlayer:1"

	descriptionLimit = 256 * 1024
	longestID        = 128
)

// ID asks the Sonos at c.Host for its own id, RINCON_ and more: "" for one that gives none, and false when it
// doesn't answer as a speaker does.
func ID(ctx context.Context, c device.SpeakerConfig) (id string, said bool) {
	port, err := Port()
	if err != nil {
		return "", false
	}
	host := c.Host
	if strings.Contains(host, ":") {
		host = "[" + strings.Replace(strings.Trim(host, "[]"), "%", "%25", 1) + "]"
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://%s:%d/xml/device_description.xml", host, port), nil)
	if err != nil {
		return "", false
	}
	var seen speaker.FirstLine
	tr := transport(ctx, &seen)
	defer tr.CloseIdleConnections()
	resp, err := tr.RoundTrip(req)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false
	}
	var doc struct {
		XMLName xml.Name `xml:"root"`
		Device  struct {
			Type string `xml:"deviceType"`
			UDN  string `xml:"UDN"`
		} `xml:"device"`
	}
	if xml.NewDecoder(io.LimitReader(resp.Body, descriptionLimit)).Decode(&doc) != nil {
		return "", false
	}
	id, ok := strings.CutPrefix(strings.TrimSpace(doc.Device.UDN), "uuid:")
	if !ok || strings.TrimSpace(doc.Device.Type) != Search || !strings.HasPrefix(id, "RINCON_") || id == "RINCON_" || len(id) > longestID {
		return "", true
	}
	return id, true
}
