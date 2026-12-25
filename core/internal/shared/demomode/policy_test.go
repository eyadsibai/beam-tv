package demomode

import (
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/testguard"
)

func TestMain(m *testing.M) { testguard.Main(m) }

func endpoints() Endpoints {
	return Endpoints{
		LGSSAP: netip.MustParseAddrPort("127.0.0.1:3000"), LGTLS: netip.MustParseAddrPort("127.0.0.1:3001"),
		LGDIAL: netip.MustParseAddrPort("127.0.0.1:36866"), LGControl: netip.MustParseAddrPort("127.0.0.1:1817"),
		Speaker: netip.MustParseAddrPort("127.0.0.1:1400"),
	}
}

func TestPolicyAcceptsOnlyOwnedEndpoints(t *testing.T) {
	p, err := NewPolicy(endpoints())
	if err != nil {
		t.Fatal(err)
	}
	for _, address := range []string{"127.0.0.1:3000", "127.0.0.1:3001", "127.0.0.1:36866", "127.0.0.1:1817", "127.0.0.1:1400"} {
		if !p.AllowsTCP(address) {
			t.Errorf("owned endpoint denied: %s", address)
		}
	}
	for _, address := range []string{"127.0.0.2:3000", "127.0.0.1:80", "localhost:3000", "127.1:3000", "2130706433:3000", "[::ffff:127.0.0.1]:3000", "[::1]:3000", "192.0.2.1:3000", "127.0.0.1:03000", "127.0.0.1:0"} {
		if p.AllowsTCP(address) {
			t.Errorf("unowned endpoint allowed: %s", address)
		}
	}
	if !p.AllowsHost("127.0.0.1") || p.AllowsHost("localhost") || p.AllowsHost("127.1") || p.AllowsHost("127.0.0.2") {
		t.Fatal("host policy did not require an owned numeric address")
	}
	for _, raw := range []string{"http://127.0.0.1:1817/dmr.xml", "wss://127.0.0.1:3001/"} {
		if !p.AllowsURL(parseURL(t, raw)) {
			t.Errorf("owned URL refused: %s", raw)
		}
	}
	for _, raw := range []string{"http://user@127.0.0.1:1817/", "http://127.0.0.1:1817/#secret", "http://localhost:1817/", "http://127.0.0.1:80/", "file://127.0.0.1:1817/", "http://127.0.0.1/"} {
		if p.AllowsURL(parseURL(t, raw)) {
			t.Errorf("unsafe URL allowed: %s", raw)
		}
	}
}

func TestPolicyRejectsInvalidEndpointMaps(t *testing.T) {
	for _, bad := range []netip.AddrPort{netip.AddrPort{}, netip.MustParseAddrPort("127.0.0.1:0"), netip.MustParseAddrPort("192.0.2.1:3000"), netip.MustParseAddrPort("[::ffff:127.0.0.1]:3000"), netip.MustParseAddrPort("127.0.0.1:3001")} {
		e := endpoints()
		e.LGSSAP = bad
		if _, err := NewPolicy(e); err == nil {
			t.Errorf("invalid endpoint accepted: %s", bad)
		}
	}
}

func TestMediaPolicyChangesOnlyWithOwnedListener(t *testing.T) {
	p, err := NewPolicy(endpoints())
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	raw := "http://" + l.Addr().String() + "/file/clip"
	u := parseURL(t, raw)
	if p.AllowsMedia(u) || p.AllowsTCP(l.Addr().String()) {
		t.Fatal("unregistered listener permitted")
	}
	if err := p.RegisterMedia(l); err != nil {
		t.Fatal(err)
	}
	if !p.AllowsMedia(u) || p.AllowsMedia(parseURL(t, "http://127.0.0.1:1817/dmr.xml")) {
		t.Fatal("media policy is not limited to the caster")
	}
	if p.AllowsMedia(parseURL(t, "https://"+l.Addr().String()+"/file/clip")) {
		t.Fatal("HTTPS media permitted")
	}
	p.ClearMedia(l)
	if p.AllowsMedia(u) {
		t.Fatal("cleared media registration stayed valid")
	}
	if err := p.RegisterMedia(l); err != nil {
		t.Fatal(err)
	}
	l.Close()
	if p.AllowsMedia(u) || p.AllowsTCP(u.Host) {
		t.Fatal("closed media listener stayed authorized")
	}
	p.ClearMedia(l)
	if err := p.RegisterMedia(l); err == nil {
		t.Fatal("registered a closed media listener")
	}
}

func parseURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestProfilePolicyAllowsOnlyStagedFiles(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	media := filepath.Join(root, "media")
	if err := os.Mkdir(media, 0700); err != nil {
		t.Fatal(err)
	}
	p, err := NewProfilePolicy(endpoints(), root)
	if err != nil {
		t.Fatal(err)
	}
	if p.ProfileRoot() != root {
		t.Fatal("profile identity was lost")
	}
	file := filepath.Join(media, "sample.mp4")
	if err := os.WriteFile(file, []byte("clip"), 0600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "outside.mp4")
	if err := os.WriteFile(outside, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(media, "link.mp4")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if !p.AllowsMediaFile(file) {
		t.Fatal("sample rejected")
	}
	otherClip := filepath.Join(media, "other.mp4")
	if err := os.WriteFile(otherClip, []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{outside, link, otherClip, media, "https://example.invalid/clip.mp4", filepath.Join(media, "missing.mp4")} {
		if p.AllowsMediaFile(name) {
			t.Fatalf("non-staged file accepted: %s", name)
		}
	}
	if err := os.Rename(media, media+"-old"); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "sample.mp4"), []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, media); err != nil {
		t.Fatal(err)
	}
	if p.AllowsMediaFile(file) {
		t.Fatal("replacement media directory redirected the policy")
	}
	if _, err := NewProfilePolicy(endpoints(), "relative"); err == nil {
		t.Fatal("relative root accepted")
	}
}
