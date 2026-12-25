package discover

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/netdial"
)

// maxDescription is as much as is read of what a device says about itself, which is a few KiB.
const maxDescription = 256 * 1024

// patience is how long a device may take to say what it is.
const patience = 5 * time.Second

// asker fetches from the device that answered and from nowhere else: no proxy, and no redirect,
// which could lead off it.
var asker = &http.Client{
	Timeout:       patience,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			c, err := netdial.Dialer{Timeout: 3 * time.Second}.DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			return &loose{Conn: c, in: bufio.NewReaderSize(c, maxHead)}, nil
		},
		DisableKeepAlives:      true,
		DisableCompression:     true,
		MaxResponseHeaderBytes: maxHead,
	},
}

// ask is what the device at ip answers at link, or nil. The link must be http, on ip itself.
func ask(ctx context.Context, link string, ip netip.Addr) []byte {
	if ctx.Err() != nil {
		return nil
	}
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
	// What came before the end, an error's too: a device may say it's longer than it is
	body, _ := io.ReadAll(io.LimitReader(r.Body, maxDescription))
	return body
}

// maxHead is as much as is read of an answer's headers.
const maxHead = 64 * 1024

// loose is a connection to a device whose answer's headers may be wrong in ways Python's
// http.client let pass and net/http doesn't (a name with a space, two lengths, a length that's
// no number): all it hands on of them is the status, how the body is sent, and its length when
// that's a number.
type loose struct {
	net.Conn
	in   *bufio.Reader
	head *strings.Reader // nil until it's been read
}

func (c *loose) Read(p []byte) (int, error) {
	if c.head == nil {
		head, err := c.readHead()
		if err != nil {
			return 0, err
		}
		c.head = strings.NewReader(head)
	}
	if c.head.Len() > 0 {
		return c.head.Read(p)
	}
	return c.in.Read(p)
}

func (c *loose) readHead() (string, error) {
	status, length, chunked, read := "", "", false, 0
	for {
		line, err := c.in.ReadSlice('\n')
		if read += len(line); err != nil || read > maxHead {
			return "", errors.Join(errors.New("not an HTTP answer"), err)
		}
		l := strings.TrimSpace(string(line))
		if status == "" {
			status = l
			continue
		}
		if l == "" {
			break
		}
		name, value, _ := strings.Cut(l, ":")
		value = strings.TrimSpace(value)
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "content-length":
			if length == "" && py.IsDigits(value) && len(value) < 10 {
				length = value
			}
		case "transfer-encoding":
			chunked = chunked || strings.EqualFold(value, "chunked")
		}
	}
	switch {
	case chunked:
		status += "\r\nTransfer-Encoding: chunked"
	case length != "":
		status += "\r\nContent-Length: " + length
	}
	return status + "\r\nConnection: close\r\n\r\n", nil
}

// description is what a device says it is. Its texts are its own, cleaned (Clean).
type description struct {
	name, maker, model string
	plays              bool // it has AVTransport: a video can be cast to it
	heos, musicCast    bool
	roku               bool // verified ECP at the answering address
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

// udns are the device ids (UDN) a description gives: its root device's and those of the devices in it.
func udns(xml string) []string {
	var ids []string
	for _, part := range strings.Split(xml, "<UDN>")[1:] {
		if id, _, closed := strings.Cut(part, "</UDN>"); closed {
			ids = append(ids, strings.TrimSpace(id))
		}
	}
	return ids
}

// tag is the text of the first <name> element.
func tag(xml, name string) string {
	_, rest, _ := strings.Cut(xml, "<"+name+">")
	text, _, closed := strings.Cut(rest, "</"+name+">")
	if !closed {
		return ""
	}
	return short(Clean(html.UnescapeString(text)))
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
			return short(Clean(v))
		case float64:
			return fmt.Sprint(v)
		}
		return ""
	}
	return text("name"), text("modelName"), true
}
