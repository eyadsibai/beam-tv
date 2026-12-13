package discover

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/netdial"
)

// maxDescription is as much as is read of what a device says about itself, which is a few KiB.
const maxDescription = 256 * 1024

// asker fetches from the device that answered and from nowhere else: no proxy, and no redirect,
// which could lead off it.
var asker = &http.Client{
	Timeout:       5 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Transport: &http.Transport{
		DialContext:            netdial.Dialer{Timeout: 3 * time.Second}.DialContext,
		DisableKeepAlives:      true,
		DisableCompression:     true,
		MaxResponseHeaderBytes: 64 * 1024,
	},
}

// ask is what the device at ip answers at link, or nil. The link must be http, on ip itself.
func ask(ctx context.Context, link string, ip netip.Addr) []byte {
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "http" || u.Hostname() != ip.String() || !Allowed(ip.String()) {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return nil
	}
	r, err := asker.Do(req)
	if err != nil {
		return nil
	}
	defer r.Body.Close()
	if r.StatusCode < 200 || r.StatusCode > 299 {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxDescription))
	if err != nil {
		return nil
	}
	return body
}

// description is what a device says it is. Its texts are its own, cleaned (Clean).
type description struct {
	name, maker, model string
	plays              bool // it has AVTransport: a video can be cast to it
	heos, musicCast    bool
}

var (
	bracketed = regexp.MustCompile(`^\[([\p{L}\p{N}_]+)\]\s*`)
	// The check aiomusiccast makes for Home Assistant: Yamaha's X_device block names this path
	yamahaControl = regexp.MustCompile(`<yamaha:X_yxcControlURL>\s*/YamahaExtendedControl/v1/?\s*</yamaha:X_yxcControlURL>`)
)

// describe reads a UPnP device description.
func describe(body []byte) description {
	xml := py.DecodeIgnore(body)
	// A Sonos calls itself "<ip> - <model> - RINCON_..."; people know its room
	name := tag(xml, "roomName")
	if name == "" {
		name = tag(xml, "friendlyName")
	}
	model := tag(xml, "modelName")
	if model == "" {
		model = tag(xml, "modelDescription")
	}
	return description{
		name:  bracketed.ReplaceAllString(name, "$1 "), // "[LG] webOS TV OLED83" is "LG webOS TV OLED83"
		maker: tag(xml, "manufacturer"), model: model,
		plays: strings.Contains(xml, "AVTransport"),
		heos:  strings.Contains(xml, "urn:schemas-denon-com:device:ACT-Denon:1"), musicCast: yamahaControl.MatchString(xml),
	}
}

// tag is the text of the first <name> element.
func tag(xml, name string) string {
	_, rest, _ := strings.Cut(xml, "<"+name+">")
	text, _, closed := strings.Cut(rest, "</"+name+">")
	if !closed {
		return ""
	}
	return Clean(html.UnescapeString(text))
}

// samsungInfo is what a Samsung TV says it is at its remote's port; ok is false when it
// doesn't.
func samsungInfo(body []byte) (name, model string, ok bool) {
	var info map[string]any
	if json.Unmarshal(body, &info) != nil || info == nil {
		return "", "", false
	}
	device, isObject := info["device"].(map[string]any)
	if _, there := info["device"]; there && !isObject {
		return "", "", false
	}
	text := func(k string) string {
		switch v := device[k].(type) {
		case string:
			return Clean(v)
		case float64:
			return fmt.Sprint(v)
		}
		return ""
	}
	return text("name"), text("modelName"), true
}
