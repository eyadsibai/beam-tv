// Package mediaserver simulates a UPnP ContentDirectory, separate from a TV renderer.
package mediaserver

import (
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const UDN = "uuid:fixture-media-server"
const service = "urn:schemas-upnp-org:service:ContentDirectory:1"

// Sim serves a deterministic two-level library, with mutable faults and request counters.
type Sim struct {
	server   *httptest.Server
	mu       sync.Mutex
	faults   map[string]string
	requests map[string]int
}

func Start(t testing.TB) *Sim {
	t.Helper()
	s := &Sim{faults: map[string]string{}, requests: map[string]int{}}
	s.server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.server.Close)
	return s
}

// Stop simulates losing a server between browsing and playback.
func (s *Sim) Stop() { s.server.Close() }

func (s *Sim) Description() string     { return s.server.URL + "/description.xml" }
func (s *Sim) Set(field, value string) { s.mu.Lock(); defer s.mu.Unlock(); s.faults[field] = value }
func (s *Sim) Count(path string) int   { s.mu.Lock(); defer s.mu.Unlock(); return s.requests[path] }
func escape(s string) string           { var b strings.Builder; xml.EscapeText(&b, []byte(s)); return b.String() }

func (s *Sim) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests[r.URL.Path]++
	if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
		http.Error(w, "unexpected credentials", 400)
		return
	}
	switch r.URL.Path {
	case "/description.xml":
		if target := s.faults["description_redirect"]; target != "" {
			http.Redirect(w, r, target, 307)
			return
		}
		if body := s.faults["description"]; body != "" {
			fmt.Fprint(w, body)
			return
		}
		base := s.faults["base"]
		control := s.faults["control"]
		if control == "" {
			control = "/control"
		}
		fmt.Fprintf(w, `<root xmlns="urn:schemas-upnp-org:device-1-0"><URLBase>%s</URLBase><device><deviceType>urn:schemas-upnp-org:device:MediaServer:1</deviceType><friendlyName>Fixture NAS</friendlyName><UDN>%s</UDN><serviceList><service><serviceType>%s</serviceType><controlURL>%s</controlURL></service></serviceList></device></root>`, escape(base), UDN, service, escape(control))
	case "/control":
		if target := s.faults["control_redirect"]; target != "" {
			http.Redirect(w, r, target, 307)
			return
		}
		s.control(w, r)
	case "/media.mp4":
		if target := s.faults["media_redirect"]; target != "" {
			http.Redirect(w, r, target, 307)
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		if file := s.faults["file"]; file != "" {
			fmt.Fprint(w, file)
			return
		}
		http.ServeContent(w, r, "fixture.mp4", time.Time{}, strings.NewReader("0123456789abcdef"))
	case "/captions.srt":
		fmt.Fprint(w, "1\n00:00:00,000 --> 00:00:01,000\nFixture\n")
	default:
		http.NotFound(w, r)
	}
}

func (s *Sim) control(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Body struct {
			Search struct {
				SearchCriteria                string
				StartingIndex, RequestedCount int
			}
			Browse struct {
				ObjectID, BrowseFlag          string
				StartingIndex, RequestedCount int
			}
		}
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil || xml.Unmarshal(data, &request) != nil {
		http.Error(w, "bad SOAP", 400)
		return
	}
	if r.Header.Get("SOAPAction") == `"`+service+`#GetSearchCapabilities"` {
		s.reply(w, "GetSearchCapabilities", "<SearchCaps>"+escape(s.faults["search"])+"</SearchCaps>")
		return
	}
	action := "Browse"
	if r.Header.Get("SOAPAction") == `"`+service+`#Search"` {
		action = "Search"
		s.requests["Search"]++
		if s.faults["no_search"] != "" {
			http.Error(w, "unsupported", 500)
			return
		}
	} else if r.Header.Get("SOAPAction") != `"`+service+`#Browse"` {
		http.Error(w, "unknown SOAPAction", 400)
		return
	}
	b := request.Body.Browse
	q := request.Body.Search
	if action == "Search" {
		b.RequestedCount = q.RequestedCount
		b.StartingIndex = q.StartingIndex
	} else {
		s.requests["Browse"]++
	}
	movie := func(id, title, parent string) string {
		media := s.faults["media"]
		if media == "" {
			media = "/media.mp4"
		}
		resources := s.faults["resources"]
		if resources == "" {
			resources = `<res protocolInfo="http-get:*:video/mp4:*">` + escape(media) + `</res>`
		}
		if s.faults["returned_id"] != "" {
			id = "wrong"
		}
		return fmt.Sprintf(`<item id="%s" parentID="%s"><dc:title>%s</dc:title><upnp:class>object.item.videoItem.movie</upnp:class>%s</item>`, escape(id), escape(parent), escape(title), resources)
	}
	folder := `<container id="folder &amp; &lt;films&gt;" parentID="0"><dc:title>Films</dc:title><upnp:class>object.container.storageFolder</upnp:class></container>`
	var items []string
	switch {
	case action == "Search":
		switch q.SearchCriteria {
		case `upnp:class derivedfrom "object.item.videoItem" and dc:title contains "arrival"`:
			items = []string{movie("movie & <1>", "Arrival", "0")}
		case `upnp:class derivedfrom "object.item.videoItem" and dc:title contains "A\" & <B>"`:
			s.requests["escaped"]++
		default:
			http.Error(w, "unsupported criteria", 400)
			return
		}
	case b.BrowseFlag == "BrowseMetadata" && (b.ObjectID == "nested/2" || b.ObjectID == "nested/3"):
		name := "Other film"
		if b.ObjectID == "nested/3" {
			name = "A second film"
		}
		items = []string{movie(b.ObjectID, name, "folder & <films>")}
	case b.BrowseFlag == "BrowseMetadata" && b.ObjectID == "folder & <films>":
		items = []string{folder}
	case b.BrowseFlag == "BrowseMetadata" && b.ObjectID == "movie & <1>":
		items = []string{movie(b.ObjectID, "Arrival", "0")}
	case b.BrowseFlag == "BrowseDirectChildren" && b.ObjectID == "0":
		items = []string{folder, movie("movie & <1>", "Arrival", "0")}
	case b.BrowseFlag == "BrowseDirectChildren" && b.ObjectID == "folder & <films>":
		items = []string{movie("nested/2", "Other film", b.ObjectID), movie("nested/3", "A second film", b.ObjectID)}
	default:
		http.Error(w, "unknown object", 404)
		return
	}
	total := len(items)
	start := b.StartingIndex
	if s.faults["repeat_page"] != "" && b.ObjectID != "0" {
		start = 0
	}
	count := b.RequestedCount
	if s.faults["short_page"] != "" {
		count = 1
	}
	if start < 0 || start > total || count < 1 {
		http.Error(w, "bad page", 400)
		return
	}
	items = items[start:min(start+count, total)]
	didl := `<DIDL-Lite xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/">` + strings.Join(items, "") + `</DIDL-Lite>`
	if s.faults["result"] != "" {
		didl = "<broken>"
	}
	n := strconv.Itoa(len(items))
	if s.faults["count"] != "" {
		n = s.faults["count"]
	}
	update := 1
	if s.faults["changing_update"] != "" {
		update = b.StartingIndex + 1
	}
	s.reply(w, action, fmt.Sprintf("<Result>%s</Result><NumberReturned>%s</NumberReturned><TotalMatches>%d</TotalMatches><UpdateID>%d</UpdateID>", escape(didl), n, total, update))
}

func (s *Sim) reply(w http.ResponseWriter, action, fields string) {
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:%sResponse xmlns:u="%s">%s</u:%sResponse></s:Body></s:Envelope>`, action, service, fields, action)
}
