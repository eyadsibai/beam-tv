// Package dlna reads a UPnP media server's ContentDirectory. The server's answers
// cannot expand the authority granted by the explicitly configured description URL.
package dlna

import (
	"context"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/netdial"
)

const (
	xmlLimit      = 2 << 20
	xmlDepth      = 64
	idLimit       = 512
	queryTimeout  = 20 * time.Second
	deviceNS      = "urn:schemas-upnp-org:device-1-0"
	devicePrefix  = "urn:schemas-upnp-org:device:MediaServer:"
	servicePrefix = "urn:schemas-upnp-org:service:ContentDirectory:"
	soapNS        = "http://schemas.xmlsoap.org/soap/envelope/"
	didlNS        = "urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/"
)

var (
	errOrigin = errors.New("DLNA server returned an address outside its approved origin; only the configured scheme, host and port are supported")
	errXML    = errors.New("DLNA server returned invalid or excessive XML")
	errPage   = errors.New("DLNA server returned an inconsistent ContentDirectory page")
	errID     = errors.New("invalid DLNA object ID")
)

// Client is a single operation's verified device and its pinned network destination.
// Close it after completing the browse, search or media resolution.
type Client struct {
	UDN, Name             string
	Peer                  netip.Addr
	origin, base, control *url.URL
	service               string
	http                  *http.Client
	transport             *http.Transport
}

// Item is a container or a video with a resource approved by the client's origin guard.
// Media is internal to playback resolution and must not be copied into library rows or logs.
type Item struct {
	ID, Parent, Title, Media, MIME, Caption, Format string
	Container                                       bool
}

type Page struct {
	Items      []Item
	NextOffset *int
	update     uint64
	ids        []string // include unsupported entries when checking page progression
}

// Open verifies both the device's identity and its own ContentDirectory service. It
// never sends credentials, follows description redirects or queries another device.
func Open(ctx context.Context, address, expectedUDN string) (*Client, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	address, err := DescriptionURL(address)
	if err != nil {
		return nil, err
	}
	origin, _ := parseURL(address)
	if discover.Off() && !discover.Allowed(origin.Hostname()) {
		return nil, errOrigin
	}
	ips, err := netdial.LookupIPAddr(ctx, origin.Hostname())
	if err != nil || len(ips) == 0 {
		return nil, errors.New("cannot resolve the DLNA description host")
	}
	var pinned netip.Addr
	for _, ip := range ips {
		addr, ok := netip.AddrFromSlice(ip.IP)
		if !ok || ip.Zone != "" || !localAddress(addr.Unmap()) || !discover.Allowed(addr.Unmap().String()) {
			return nil, errors.New("DLNA description must resolve only to private or loopback addresses")
		}
		if !pinned.IsValid() {
			pinned = addr.Unmap()
		}
	}
	transport := &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil || !strings.EqualFold(host, origin.Hostname()) || port != effectivePort(origin) {
			return nil, errOrigin
		}
		conn, err := (netdial.Dialer{}).DialContext(ctx, network, net.JoinHostPort(pinned.String(), port))
		if err != nil {
			return nil, err
		}
		peer, ok := conn.RemoteAddr().(*net.TCPAddr)
		if !ok || peer.AddrPort().Addr().Unmap() != pinned {
			conn.Close()
			return nil, errOrigin
		}
		return conn, nil
	}, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 10 * time.Second, MaxResponseHeaderBytes: 64 << 10, DisableCompression: true, IdleConnTimeout: 5 * time.Second}
	c := &Client{Peer: pinned, origin: origin, base: origin, transport: transport}
	c.http = &http.Client{Transport: transport, CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
	if err := c.describe(ctx, expectedUDN); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func (c *Client) Close() { c.transport.CloseIdleConnections() }

func localAddress(ip netip.Addr) bool { return ip.Zone() == "" && (ip.IsPrivate() || ip.IsLoopback()) }

// DescriptionURL validates the explicit URL without resolving it or contacting a server.
func DescriptionURL(address string) (string, error) {
	origin, err := parseURL(address)
	if err != nil || origin.ForceQuery || origin.RawQuery != "" || origin.Fragment != "" || strings.ContainsAny(address, " \t\r\n#") {
		return "", errors.New("give the DLNA description's HTTP(S) URL without a query, fragment or user information")
	}
	return origin.String(), nil
}

func parseURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.User != nil || u.Hostname() == "" || strings.Contains(u.Hostname(), "%") || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errOrigin
	}
	if p := u.Port(); p != "" {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil || n == 0 {
			return nil, errOrigin
		}
	}
	return u, nil
}

func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		n, _ := strconv.ParseUint(p, 10, 16)
		return strconv.FormatUint(n, 10)
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
}

func (c *Client) approved(u *url.URL) bool {
	return u.Scheme == c.origin.Scheme && strings.EqualFold(u.Hostname(), c.origin.Hostname()) && effectivePort(u) == effectivePort(c.origin)
}

func (c *Client) resolve(base *url.URL, raw string) (*url.URL, error) {
	if strings.TrimSpace(raw) == "" || strings.ContainsAny(raw, "\r\n\x00") {
		return nil, errOrigin
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, errOrigin
	}
	u, err = parseURL(base.ResolveReference(u).String())
	if err != nil || u.Fragment != "" || !c.approved(u) {
		return nil, errOrigin
	}
	return u, nil
}

func (c *Client) request(ctx context.Context, method string, u *url.URL, body io.Reader, action, byteRange string) (*http.Response, error) {
	if !c.approved(u) || u.User != nil || u.Fragment != "" {
		return nil, errOrigin
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, errors.New("invalid DLNA request")
	}
	if action != "" {
		req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
		req.Header.Set("SOAPAction", `"`+c.service+"#"+action+`"`)
	}
	if byteRange != "" {
		req.Header.Set("Range", byteRange)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("cannot reach the DLNA server")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		resp.Body.Close()
		return nil, fmt.Errorf("DLNA server refused the request (HTTP %d)", resp.StatusCode)
	}
	return resp, nil
}

// Get fetches a media or sidecar resource with the same origin and address pin as
// the metadata. The caller owns the response and controls its stream deadline.
func (c *Client) Get(ctx context.Context, address, byteRange string) (*http.Response, error) {
	return c.Read(ctx, http.MethodGet, address, byteRange)
}

// Read is the relay's entire authority. It carries no user headers and follows
// neither redirects nor manifests. The caller closes the response.
func (c *Client) Read(ctx context.Context, method, address, byteRange string) (*http.Response, error) {
	if method != http.MethodGet && method != http.MethodHead {
		return nil, errOrigin
	}
	u, err := c.resolve(c.base, address)
	if err != nil {
		return nil, err
	}
	return c.request(ctx, method, u, nil, "", byteRange)
}

func (c *Client) document(ctx context.Context, method string, u *url.URL, body io.Reader, action string, result any) error {
	resp, err := c.request(ctx, method, u, body, action, "")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, xmlLimit+1))
	if err != nil {
		return errors.New("could not read DLNA server response")
	}
	return readXML(data, result)
}

// readXML checks the complete document before decoding it. The standard decoder
// performs no network/entity fetches; directives, extra roots and excessive depth
// are refused explicitly, including inside escaped DIDL documents.
func readXML(data []byte, out any) error {
	if len(data) > xmlLimit {
		return errXML
	}
	d := xml.NewDecoder(strings.NewReader(string(data)))
	depth, roots := 0, 0
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return errXML
		}
		switch x := tok.(type) {
		case xml.Directive:
			return errXML
		case xml.StartElement:
			if depth == 0 {
				roots++
			}
			depth++
			if depth > xmlDepth {
				return errXML
			}
		case xml.EndElement:
			depth--
		case xml.CharData:
			if depth == 0 && strings.TrimSpace(string(x)) != "" {
				return errXML
			}
		}
	}
	if roots != 1 || depth != 0 || xml.Unmarshal(data, out) != nil {
		return errXML
	}
	return nil
}

type description struct {
	XMLName xml.Name `xml:"urn:schemas-upnp-org:device-1-0 root"`
	Bases   []string `xml:"URLBase"`
	Devices []struct {
		Types    []string `xml:"deviceType"`
		IDs      []string `xml:"UDN"`
		Names    []string `xml:"friendlyName"`
		Services []struct {
			Type     string   `xml:"serviceType"`
			Controls []string `xml:"controlURL"`
		} `xml:"serviceList>service"`
	} `xml:"device"`
}

func versioned(value, prefix string) bool {
	v, ok := strings.CutPrefix(strings.TrimSpace(value), prefix)
	n, err := strconv.ParseUint(v, 10, 16)
	return ok && err == nil && n > 0
}

func (c *Client) describe(ctx context.Context, expected string) error {
	var d description
	if err := c.document(ctx, http.MethodGet, c.origin, nil, "", &d); err != nil {
		return err
	}
	if len(d.Devices) != 1 || len(d.Bases) > 1 {
		return errXML
	}
	device := d.Devices[0]
	if len(device.Types) != 1 || !versioned(device.Types[0], devicePrefix) || len(device.IDs) != 1 || len(device.Names) != 1 {
		return errors.New("description does not identify one UPnP media server")
	}
	udn := strings.TrimSpace(device.IDs[0])
	if !strings.HasPrefix(udn, "uuid:") || len(udn) <= 5 || len(udn) > 256 || strings.ContainsAny(udn, " \t\r\n\x00") {
		return errors.New("DLNA server has no valid device identity")
	}
	if expected != "" && expected != udn {
		return errors.New("DLNA server identity has changed; add the library again")
	}
	if len(d.Bases) == 1 && strings.TrimSpace(d.Bases[0]) != "" {
		base, err := c.resolve(c.origin, d.Bases[0])
		if err != nil {
			return err
		}
		c.base = base
	}
	for _, service := range device.Services {
		if !versioned(service.Type, servicePrefix) {
			continue
		}
		if c.control != nil || len(service.Controls) != 1 {
			return errors.New("DLNA server has ambiguous ContentDirectory services")
		}
		control, err := c.resolve(c.base, service.Controls[0])
		if err != nil {
			return err
		}
		c.control = control
		c.service = strings.TrimSpace(service.Type)
	}
	if c.control == nil {
		return errors.New("DLNA server has no ContentDirectory service")
	}
	c.UDN, c.Name = udn, strings.TrimSpace(device.Names[0])
	return nil
}

func validID(id string) bool {
	return len(id) > 0 && len(id) <= idLimit && utf8.ValidString(id) && !strings.ContainsFunc(id, func(r rune) bool {
		return r < 0x20 && r != '\t' && r != '\n' && r != '\r' || r == 0xfffe || r == 0xffff
	})
}
func EncodeID(id string) (string, error) {
	if !validID(id) {
		return "", errID
	}
	return "u_" + base64.RawURLEncoding.EncodeToString([]byte(id)), nil
}
func DecodeID(encoded string) (string, error) {
	raw, ok := strings.CutPrefix(encoded, "u_")
	if !ok || len(raw) > base64.RawURLEncoding.EncodedLen(idLimit) {
		return "", errID
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(raw)
	id := string(data)
	if err != nil || !validID(id) || base64.RawURLEncoding.EncodeToString(data) != raw {
		return "", errID
	}
	return id, nil
}

func xmlText(value string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(value))
	return b.String()
}

type envelope struct {
	XMLName xml.Name `xml:"http://schemas.xmlsoap.org/soap/envelope/ Envelope"`
	Bodies  []struct {
		Response []struct {
			XMLName  xml.Name
			Caps     []string `xml:"SearchCaps"`
			Results  []string `xml:"Result"`
			Returned []string `xml:"NumberReturned"`
			Totals   []string `xml:"TotalMatches"`
			Updates  []string `xml:"UpdateID"`
		} `xml:",any"`
	} `xml:"http://schemas.xmlsoap.org/soap/envelope/ Body"`
}

type didl struct {
	XMLName xml.Name `xml:"urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/ DIDL-Lite"`
	Entries []struct {
		XMLName   xml.Name
		ID        string `xml:"id,attr"`
		Parent    string `xml:"parentID,attr"`
		Title     string `xml:"http://purl.org/dc/elements/1.1/ title"`
		Class     string `xml:"urn:schemas-upnp-org:metadata-1-0/upnp/ class"`
		Resources []struct {
			Protocol string `xml:"protocolInfo,attr"`
			URL      string `xml:",chardata"`
		} `xml:"urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/ res"`
	} `xml:",any"`
}

func singleNumber(values []string) (uint64, error) {
	if len(values) != 1 {
		return 0, errPage
	}
	n, e := strconv.ParseUint(strings.TrimSpace(values[0]), 10, 32)
	if e != nil {
		return 0, errPage
	}
	return n, nil
}

func (c *Client) browse(ctx context.Context, id, flag string, offset, limit int) (Page, error) {
	return c.page(ctx, id, flag, "", offset, limit)
}

func (c *Client) page(ctx context.Context, id, flag, criteria string, offset, limit int) (Page, error) {
	if !validID(id) || offset < 0 || uint64(offset) > uint64(^uint32(0))-uint64(limit) || limit < 1 || limit > 200 {
		return Page{}, errors.New("invalid DLNA browse ID, offset or limit")
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	action := "Browse"
	selection := "<ObjectID>" + xmlText(id) + "</ObjectID><BrowseFlag>" + flag + "</BrowseFlag>"
	if criteria != "" {
		action = "Search"
		selection = "<ContainerID>" + xmlText(id) + "</ContainerID><SearchCriteria>" + xmlText(criteria) + "</SearchCriteria>"
	}
	body := c.envelope(action, selection+fmt.Sprintf("<Filter>*</Filter><StartingIndex>%d</StartingIndex><RequestedCount>%d</RequestedCount><SortCriteria></SortCriteria>", offset, limit))
	var r envelope
	if err := c.document(ctx, http.MethodPost, c.control, body, action, &r); err != nil {
		return Page{}, err
	}
	if len(r.Bodies) != 1 || len(r.Bodies[0].Response) != 1 {
		return Page{}, errXML
	}
	response := r.Bodies[0].Response[0]
	if response.XMLName.Space != c.service || response.XMLName.Local != action+"Response" || len(response.Results) != 1 {
		return Page{}, errXML
	}
	n, err := singleNumber(response.Returned)
	total, e2 := singleNumber(response.Totals)
	update, e3 := singleNumber(response.Updates)
	if err != nil || e2 != nil || e3 != nil || n > uint64(limit) || (total != 0 && n > 0 && uint64(offset)+n > total) {
		return Page{}, errPage
	}
	var result didl
	if err := readXML([]byte(response.Results[0]), &result); err != nil {
		return Page{}, err
	}
	if n != uint64(len(result.Entries)) {
		return Page{}, errPage
	}
	page := Page{Items: []Item{}, update: update}
	seen := map[string]bool{}
	for _, entry := range result.Entries {
		if entry.XMLName.Space != didlNS || !validID(entry.ID) || seen[entry.ID] || (criteria == "" && flag == "BrowseDirectChildren" && entry.Parent != id) {
			return Page{}, errPage
		}
		seen[entry.ID] = true
		page.ids = append(page.ids, entry.ID)
		item := Item{ID: entry.ID, Parent: entry.Parent, Title: strings.TrimSpace(entry.Title)}
		switch entry.XMLName.Local {
		case "container":
			item.Container = true
		case "item":
			if entry.Class != "object.item.videoItem" && !strings.HasPrefix(entry.Class, "object.item.videoItem.") {
				continue
			}
			for _, res := range entry.Resources {
				parts := strings.SplitN(res.Protocol, ":", 4)
				if len(parts) != 4 || !strings.EqualFold(parts[0], "http-get") {
					continue
				}
				u, e := c.resolve(c.base, res.URL)
				if e != nil {
					continue
				}
				mime := strings.ToLower(strings.TrimSpace(parts[2]))
				switch mime {
				case "video/mp4", "video/webm", "video/x-matroska", "video/mpeg", "video/mp2t", "video/quicktime", "video/x-msvideo":
					// Keep the first approved resource unless a more widely playable MP4 follows.
					if item.Media == "" || (mime == "video/mp4" && item.MIME != "video/mp4") {
						item.Media, item.MIME = u.String(), mime
					}
				case "application/x-subrip", "text/srt", "text/vtt", "text/plain":
					if mime == "text/plain" && !strings.HasSuffix(strings.ToLower(u.Path), ".srt") {
						continue
					}
					if item.Caption == "" {
						item.Caption, item.Format = u.String(), "srt"
						if mime == "text/vtt" {
							item.Format = "vtt"
						}
					}
				}
			}
			if item.Media == "" {
				continue
			}
		default:
			continue
		}
		page.Items = append(page.Items, item)
	}
	if n > 0 && (total == 0 || uint64(offset)+n < total) {
		next := offset + int(n)
		page.NextOffset = &next
	}
	return page, nil
}

// Browse reads one page of immediate children. Unsupported entries still advance
// the server's offset. The caller can use NextOffset without inventing an index.
func (c *Client) Browse(ctx context.Context, id string, offset, limit int) (Page, error) {
	return c.browse(ctx, id, "BrowseDirectChildren", offset, limit)
}

// Metadata re-resolves exactly one ID; a mismatched reply or an unsupported or
// out-of-origin video resource cannot be selected for playback.
func (c *Client) Metadata(ctx context.Context, id string) (Item, error) {
	it, err := c.Lookup(ctx, id)
	if err == nil && it.Container {
		return Item{}, errors.New("select a video in this DLNA folder")
	}
	return it, err
}

// Lookup verifies the selected object, including a requested folder.
func (c *Client) Lookup(ctx context.Context, id string) (Item, error) {
	page, err := c.browse(ctx, id, "BrowseMetadata", 0, 1)
	if err != nil {
		return Item{}, err
	}
	if len(page.Items) != 1 || page.Items[0].ID != id {
		return Item{}, errors.New("DLNA item has no matching video resource on the approved origin")
	}
	return page.Items[0], nil
}

// Children enumerates one snapshot in server order, within the same limits
// as search. Queue construction must never silently truncate a folder.
func (c *Client) Children(ctx context.Context, id string) ([]Item, error) {
	return c.walk(ctx, id, "", "", 2000, false)
}

// Search walks a server's containers within fixed object, page, depth and time
// budgets. An exhausted or inconsistent scan is reported as an error, never as
// a successful partial search. This baseline works with Browse-only servers.
func (c *Client) Search(ctx context.Context, query string, limit int) ([]Item, error) {
	if limit < 1 || limit > 200 {
		return nil, errors.New("invalid DLNA search limit")
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if c.supportsTitle(ctx) {
		// SearchCriteria has its own string syntax, inside the SOAP XML.
		escaped := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(query)
		criteria := `upnp:class derivedfrom "object.item.videoItem" and dc:title contains "` + escaped + `"`
		if result, e := c.walk(ctx, "0", query, criteria, limit, false); e == nil {
			return result, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return c.walk(ctx, "0", query, "", limit, true)
}

func (c *Client) envelope(action, fields string) io.Reader {
	return strings.NewReader(fmt.Sprintf(`<s:Envelope xmlns:s="%s" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body><u:%s xmlns:u="%s">%s</u:%s></s:Body></s:Envelope>`, soapNS, action, c.service, fields, action))
}

func (c *Client) supportsTitle(ctx context.Context) bool {
	const action = "GetSearchCapabilities"
	var reply envelope
	if err := c.document(ctx, http.MethodPost, c.control, c.envelope(action, ""), action, &reply); err != nil || len(reply.Bodies) != 1 || len(reply.Bodies[0].Response) != 1 {
		return false
	}
	r := reply.Bodies[0].Response[0]
	if r.XMLName.Space != c.service || r.XMLName.Local != action+"Response" || len(r.Caps) != 1 {
		return false
	}
	for _, x := range strings.Split(r.Caps[0], ",") {
		if x = strings.TrimSpace(x); x == "*" || x == "dc:title" {
			return true
		}
	}
	return false
}

func (c *Client) walk(ctx context.Context, root, query, criteria string, limit int, recurse bool) ([]Item, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	query = strings.ToLower(query)
	var rows []Item
	found := map[string]bool{}
	seen := map[string]bool{}
	requests, objects := 0, 0
	var visit func(string, int) error
	visit = func(id string, depth int) error {
		if depth > 16 || seen[id] {
			return errPage
		}
		seen[id] = true
		var children []string
		var update uint64
		ids := map[string]bool{}
		for offset := 0; ; {
			if requests >= 80 || objects >= 2000 {
				return errors.New("DLNA search exceeded its browsing budget")
			}
			requests++
			page, err := c.page(ctx, id, "BrowseDirectChildren", criteria, offset, min(50, 2000-objects))
			if err != nil {
				return err
			}
			if offset == 0 {
				update = page.update
			} else if update != page.update {
				return errPage
			}
			for _, child := range page.ids {
				if ids[child] {
					return errPage
				}
				ids[child] = true
				objects++
			}
			for _, item := range page.Items {
				if item.Container {
					if criteria != "" {
						return errPage
					}
					if recurse {
						children = append(children, item.ID)
					}
				} else if strings.Contains(strings.ToLower(item.Title), query) && len(rows) < limit && !found[item.ID] {
					found[item.ID] = true
					rows = append(rows, item)
				}
			}
			if recurse && len(rows) >= limit {
				return nil
			}
			if page.NextOffset == nil {
				break
			}
			offset = *page.NextOffset
		}
		for _, child := range children {
			if err := visit(child, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := visit(root, 0); err != nil {
		return nil, err
	}
	return rows, nil
}
