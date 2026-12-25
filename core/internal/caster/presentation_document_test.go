package caster

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// slidesWithALink are two slides, one with a picture that's on a web server.
func slidesWithALink(link string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<office:document xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" xmlns:draw="urn:oasis:names:tc:opendocument:xmlns:drawing:1.0" xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0" xmlns:svg="urn:oasis:names:tc:opendocument:xmlns:svg-compatible:1.0" xmlns:style="urn:oasis:names:tc:opendocument:xmlns:style:1.0" xmlns:xlink="http://www.w3.org/1999/xlink" office:version="1.2" office:mimetype="application/vnd.oasis.opendocument.presentation">
<office:automatic-styles/><office:master-styles><style:master-page style:name="Default" style:page-layout-name="p"/></office:master-styles>
<office:body><office:presentation>
<draw:page draw:name="one" draw:master-page-name="Default"><draw:frame svg:width="10cm" svg:height="3cm" svg:x="2cm" svg:y="2cm"><draw:text-box><text:p>One</text:p></draw:text-box></draw:frame></draw:page>
<draw:page draw:name="two" draw:master-page-name="Default"><draw:frame svg:width="10cm" svg:height="5cm" svg:x="2cm" svg:y="2cm"><draw:image xlink:href="` + link + `" xlink:type="simple"/></draw:frame></draw:page>
</office:presentation></office:body></office:document>`
}

// The real LibreOffice, where it is: slides become pages, and a picture they link to isn't fetched, as that
// would tell its owner who opened them.
func TestLibreOfficeMakesPagesAndFetchesNothing(t *testing.T) {
	for _, tool := range []string{"soffice", "pdfinfo", "pdftoppm"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s here", tool)
		}
	}
	var asked atomic.Int32
	web := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { asked.Add(1) }))
	web.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			asked.Add(1)
		}
	}
	web.Start()
	defer web.Close()
	t.Setenv("HOME", t.TempDir())
	slides := filepath.Join(t.TempDir(), "talk.odp")
	if err := os.WriteFile(slides, []byte(slidesWithALink(web.URL+"/picture.png")), 0o600); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	got, err := presentationPages(t.Context(), slides, t.TempDir(), &out)
	if err != nil {
		t.Fatal(err)
	}
	if got.count != 2 {
		t.Errorf("%d pages, want 2", got.count)
	}
	drawn, err := got.draw(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(drawn); err != nil || info.Size() == 0 {
		t.Error("the second page wasn't drawn")
	}
	if n := asked.Load(); n != 0 {
		t.Errorf("the slides' web server was asked %d times", n)
	}
}

func TestADocumentOverTheLimitIsRefused(t *testing.T) {
	big := filepath.Join(t.TempDir(), "big.pdf")
	if err := os.WriteFile(big, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(big, documentBytes+1); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if _, err := presentationPages(t.Context(), big, t.TempDir(), &out); err == nil || !strings.Contains(err.Error(), "200 MiB") {
		t.Errorf("said %v", err)
	}
}
