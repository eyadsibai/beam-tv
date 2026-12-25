package dlna

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/sim/mediaserver"
)

func TestMain(m *testing.M) {
	os.Setenv("RIMOKON_NO_DISCOVERY", "1")
	os.Setenv("BEAM_NO_DISCOVERY", "1")
	os.Exit(m.Run())
}

func TestContentDirectoryPagesAndMetadata(t *testing.T) {
	sim := mediaserver.Start(t)
	ctx := context.Background()
	client, err := Open(ctx, sim.Description(), mediaserver.UDN)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if client.UDN != mediaserver.UDN || client.Name != "Fixture NAS" {
		t.Fatal("device not verified")
	}
	root, err := client.Browse(ctx, "0", 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(root.Items) != 1 || !root.Items[0].Container || root.Items[0].ID != "folder & <films>" || root.NextOffset == nil || *root.NextOffset != 1 {
		t.Fatalf("root page %#v", root)
	}
	page, err := client.Browse(ctx, "0", 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].Title != "Arrival" || page.NextOffset != nil {
		t.Fatalf("second page %#v", page)
	}
	entry, err := client.Metadata(ctx, "movie & <1>")
	if err != nil {
		t.Fatal(err)
	}
	if entry.ID != "movie & <1>" || !strings.HasSuffix(entry.Media, "/media.mp4") {
		t.Fatalf("wrong metadata %#v", entry)
	}
	response, err := client.Get(ctx, entry.Media, "bytes=4-7")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != 206 || string(body) != "4567" {
		t.Fatalf("range %d %q %v", response.StatusCode, body, err)
	}
	if _, err := EncodeID("invalid\x01"); err == nil {
		t.Fatal("invalid XML identifier accepted")
	}
	encoded, err := EncodeID(entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeID(encoded)
	if err != nil || decoded != entry.ID {
		t.Fatalf("opaque id round trip: %q %v", decoded, err)
	}
	for _, bad := range []string{"", "u_!", "u_" + strings.Repeat("YQ", 400)} {
		if _, err := DecodeID(bad); err == nil {
			t.Fatal("invalid id accepted")
		}
	}
}

func TestDeviceIdentityAndRedirect(t *testing.T) {
	var hits atomic.Int32
	trap := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); w.WriteHeader(200) }))
	defer trap.Close()
	sim := mediaserver.Start(t)
	ctx := context.Background()
	if c, err := Open(ctx, sim.Description(), "uuid:another-device"); err == nil {
		c.Close()
		t.Fatal("wrong UDN accepted")
	}
	for _, field := range []string{"base", "control", "description_redirect"} {
		t.Run(field, func(t *testing.T) {
			sim.Set(field, trap.URL+"/trap")
			defer sim.Set(field, "")
			if c, err := Open(ctx, sim.Description(), mediaserver.UDN); err == nil {
				c.Close()
				t.Fatal("unapproved origin accepted")
			}
			if hits.Load() != 0 {
				t.Fatal("unapproved endpoint was contacted")
			}
		})
	}
	client, err := Open(ctx, sim.Description(), mediaserver.UDN)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	for _, field := range []string{"media", "control_redirect"} {
		t.Run(field, func(t *testing.T) {
			sim.Set(field, trap.URL+"/trap")
			defer sim.Set(field, "")
			if _, err := client.Metadata(ctx, "movie & <1>"); err == nil {
				t.Fatal("unapproved resource accepted")
			}
			if hits.Load() != 0 {
				t.Fatal("unapproved endpoint was contacted")
			}
		})
	}
	if _, err := client.Get(ctx, trap.URL, ""); err == nil || hits.Load() != 0 {
		t.Fatal("media fetch escaped its origin")
	}
}

func TestAddressAndXMLLimits(t *testing.T) {
	for _, ip := range []string{"192.0.2.1", "169.254.169.254", "224.0.0.1", "0.0.0.0", "fe80::1", "::"} {
		if localAddress(netip.MustParseAddr(ip)) {
			t.Fatalf("unsafe address %s", ip)
		}
	}
	for _, ip := range []string{"127.0.0.1", "::1", "10.0.0.1", "fd00::1"} {
		if !localAddress(netip.MustParseAddr(ip)) {
			t.Fatalf("local address refused: %s", ip)
		}
	}
	var output struct{}
	for _, body := range []string{"<!DOCTYPE root><root/>", "<root>" + strings.Repeat("<a>", xmlDepth) + strings.Repeat("</a>", xmlDepth) + "</root>", "<root/>" + strings.Repeat(" ", xmlLimit), "<root/><root/>"} {
		if err := readXML([]byte(body), &output); err == nil {
			t.Fatal("unsafe XML accepted")
		}
	}
	if err := readXML([]byte("<?xml version='1.0'?><root><child/></root>"), &output); err != nil {
		t.Fatal(err)
	}
}

func TestMalformedDocuments(t *testing.T) {
	sim := mediaserver.Start(t)
	ctx := context.Background()
	for _, body := range []string{"<root>", "<!DOCTYPE root [<!ENTITY secret SYSTEM 'file:///no-read'>]><root/>", strings.Repeat("<a>", 65) + strings.Repeat("</a>", 65), strings.Repeat("x", xmlLimit+1)} {
		sim.Set("description", body)
		if c, err := Open(ctx, sim.Description(), mediaserver.UDN); err == nil {
			c.Close()
			t.Fatal("malformed or excessive XML accepted")
		}
	}
	sim.Set("description", "")
	client, err := Open(ctx, sim.Description(), mediaserver.UDN)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	for _, field := range []string{"count", "result", "returned_id"} {
		sim.Set(field, "0")
		if _, err := client.Metadata(ctx, "movie & <1>"); err == nil {
			t.Fatalf("bad %s accepted", field)
		}
		sim.Set(field, "")
	}
}

func TestSearchFallbackAndChangedPages(t *testing.T) {
	sim := mediaserver.Start(t)
	ctx := context.Background()
	client, err := Open(ctx, sim.Description(), mediaserver.UDN)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	rows, err := client.Search(ctx, "ARRIVAL", 10)
	if err != nil || len(rows) != 1 || rows[0].Title != "Arrival" {
		t.Fatalf("search %#v %v", rows, err)
	}
	sim.Set("short_page", "yes")
	sim.Set("changing_update", "yes")
	if _, err := client.Search(ctx, "ARRIVAL", 10); err == nil {
		t.Fatal("search accepted changed pages")
	}
	sim.Set("changing_update", "")
	sim.Set("repeat_page", "yes")
	if _, err := client.Search(ctx, "ARRIVAL", 10); err == nil {
		t.Fatal("search accepted repeated pages")
	}
}

func TestDLNASelectionAndSidecarsArePinned(t *testing.T) {
	sim := mediaserver.Start(t)
	ctx := context.Background()
	c, err := Open(ctx, sim.Description(), mediaserver.UDN)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var hits atomic.Int32
	trap := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer trap.Close()
	sim.Set("resources", `<res protocolInfo="http-get:*:video/x-matroska:*">/other.mkv</res><res protocolInfo="http-get:*:video/mp4:*">/media.mp4?sig=x</res><res protocolInfo="http-get:*:text/plain:*">/captions.srt</res>`)
	item, err := c.Metadata(ctx, "movie & <1>")
	if err != nil || !strings.HasSuffix(item.Media, "/media.mp4?sig=x") || item.Format != "srt" {
		t.Fatalf("bad selection %+v %v", item, err)
	}
	if c.Resource(item.Media).Direct(item.MIME) != "" {
		t.Fatal("signed resource handed directly to TV")
	}
	d, err := c.Resource(item.Caption).Text(ctx)
	if err != nil || !strings.Contains(string(d), "Fixture") {
		t.Fatal("subtitles missing", err)
	}
	sim.Set("resources", `<res protocolInfo="http-get:*:video/mp4:*">/media.mp4</res><res protocolInfo="http-get:*:text/srt:*">`+trap.URL+`/secret</res>`)
	item, err = c.Metadata(ctx, "movie & <1>")
	if err != nil || item.Caption != "" || hits.Load() != 0 {
		t.Fatal("foreign sidecar used")
	}
	for _, v := range []string{"#EXTM3U\n" + trap.URL + "/trap", "<MPD>trap</MPD>", ""} {
		sim.Set("file", v)
		if v == "" {
			sim.Set("media_redirect", trap.URL+"/private")
		}
		if err := c.Resource(item.Media).Check(ctx); err == nil || hits.Load() != 0 {
			t.Fatal("unsafe media was used")
		}
	}
}

func TestDLNATitleSearchAndUnsupportedService(t *testing.T) {
	sim := mediaserver.Start(t)
	sim.Set("search", "dc:title")
	c, err := Open(context.Background(), sim.Description(), mediaserver.UDN)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	rows, err := c.Search(context.Background(), "arrival", 4)
	if err != nil || len(rows) != 1 || rows[0].Title != "Arrival" || sim.Count("Search") != 1 || sim.Count("Browse") != 0 {
		t.Fatalf("no native search: %v %d %v", err, sim.Count("Search"), rows)
	}
	if r, err := c.Search(context.Background(), "A\" & <B>", 2); err != nil || len(r) != 0 || sim.Count("escaped") != 1 {
		t.Fatalf("wrong query escaping %v", err)
	}
	sim.Set("no_search", "fault")
	if r, err := c.Search(context.Background(), "other", 3); err != nil || len(r) != 1 || sim.Count("Browse") == 0 {
		t.Fatal("Browse fallback failed", err)
	}
}
