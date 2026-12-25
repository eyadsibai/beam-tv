package dlna

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/runtime"
)

// A hint never supplies a control URL. Fetch the description again and
// require the same renderer for a direct hit. A fresh SSDP response
// supersedes any stale identity, for instance after a factory reset.
type rendererHint struct {
	Location string `json:"location"`
	Identity string `json:"identity"`
}

func hintPath(host string) string {
	return filepath.Join(config.StateDir(), "renderers", fmt.Sprintf("%x.json", sha256.Sum256([]byte(host))))
}

// Don't persist credentials, queries or hostnames that could resolve to a
// different address later. Recheck the numeric address on every read.
func usableLocation(loc string, addrs map[string]bool) bool {
	u, err := url.Parse(loc)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") &&
		u.User == nil && u.RawQuery == "" && u.Fragment == "" &&
		net.ParseIP(u.Hostname()) != nil && addrs[u.Hostname()]
}

func loadRendererHint(path string, addrs map[string]bool) rendererHint {
	var h rendererHint
	dir, err := os.Lstat(filepath.Dir(path))
	if err != nil || !dir.IsDir() || dir.Mode().Perm()&0o022 != 0 {
		return rendererHint{}
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || info.Size() > 8192 {
		return rendererHint{}
	}
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &h) != nil || !usableLocation(h.Location, addrs) {
		return rendererHint{}
	}
	if id, err := hex.DecodeString(h.Identity); err != nil || len(id) != sha256.Size {
		return rendererHint{}
	}
	return h
}

// Keep legacy discovery for devices with incomplete descriptions, but
// never learn an identity from a different device or an unrelated service.
func rendererID(data []byte, loc, ctrl string) string {
	var root struct {
		Devices []struct {
			Kinds    []string `xml:"deviceType"`
			UDNs     []string `xml:"UDN"`
			Services []struct {
				Type    string `xml:"serviceType"`
				Control string `xml:"controlURL"`
			} `xml:"serviceList>service"`
		} `xml:"device"`
	}
	if xml.Unmarshal(data, &root) != nil || len(root.Devices) != 1 {
		return ""
	}
	d := root.Devices[0]
	if len(d.UDNs) != 1 || len(d.Kinds) != 1 {
		return ""
	}
	id := strings.TrimSpace(d.UDNs[0])
	if !strings.HasPrefix(d.Kinds[0], "urn:schemas-upnp-org:device:MediaRenderer:") || !strings.HasPrefix(id, "uuid:") || len(id) <= 5 {
		return ""
	}
	base, err := url.Parse(loc)
	if err != nil {
		return ""
	}
	for _, s := range d.Services {
		if s.Type != AVT || strings.TrimSpace(s.Control) == "" {
			continue
		}
		u, err := base.Parse(strings.TrimSpace(s.Control))
		if err == nil && u.String() == ctrl && u.User == nil && u.Hostname() == base.Hostname() {
			return fmt.Sprintf("%x", sha256.Sum256([]byte(id)))
		}
	}
	return ""
}

type playerResult struct {
	ctrl string
	hint rendererHint
	err  error
}

func readPlayer(ctx context.Context, host, loc string, addrs map[string]bool) playerResult {
	ctrl, data, err := readService(ctx, host, AVT, loc, addrs)
	if err != nil {
		return playerResult{err: err}
	}
	id := rendererID(data, loc, ctrl)
	return playerResult{ctrl: ctrl, hint: rendererHint{Location: loc, Identity: id}}
}

// directWait is how long a read of the known address may take (a var for tests).
var directWait = time.Second

// Keep the usual SSDP budget even when the old HTTP port accepts connections
// but never replies. The winner cancels the other request. A failed hint
// never hides the normal search's more useful diagnostic.
func playerControl(ctx context.Context, host string, port int) (string, error) {
	addrs := hostAddresses(ctx, host)
	path := hintPath(host)
	old := loadRendererHint(path, addrs)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var direct, normal <-chan playerResult
	read := func() <-chan playerResult {
		out := make(chan playerResult, 1)
		go func() {
			short, stop := context.WithTimeout(ctx, directWait)
			defer stop()
			out <- readPlayer(short, host, old.Location, addrs)
		}()
		return out
	}
	// A search that insists has the address read again too, as often as fits in it: a firewall may drop
	// every reply.
	again, sent := repeats(ctx)
	defer again.Stop()
	left := 0
	if old.Location != "" {
		direct, left = read(), 2
	}
	// Also with discovery off: this asks a TV at an address Rimokon was given, and looks for no other.
	out := make(chan playerResult, 1)
	normal = out
	go func() {
		loc, err := searchDescription(ctx, host, AVT, port, addrs)
		if err != nil {
			out <- playerResult{err: err}
			return
		}
		out <- readPlayer(ctx, host, loc, addrs)
	}()
	why := fmt.Errorf("%s %w", host, ErrDiscoveryTimeout)
	for direct != nil || normal != nil {
		var due <-chan time.Time
		if direct == nil && left > 0 {
			due = again.C
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case hit := <-direct:
			if hit.err == nil && hit.hint == old {
				return hit.ctrl, nil
			}
			if hit.err == nil { // something else is there now
				left = 0
			}
			direct = nil
		case <-due:
			left--
			sent()
			direct = read()
		case found := <-normal:
			if found.err != nil {
				why = found.err
				normal = nil
				continue
			}
			cancel()
			if found.hint != old {
				found.hint.save(path, addrs)
			}
			return found.ctrl, nil
		}
	}
	return "", why
}

// Caching is optional. Never let missing permissions prevent a cast.
func (h rendererHint) save(path string, addrs map[string]bool) {
	if h.Identity == "" || !usableLocation(h.Location, addrs) {
		return
	}
	// A read-only file can still be replaced with rename when its
	// directory is writable. Leave managed files and links alone.
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() || info.Mode().Perm()&0200 == 0 {
			return
		}
	} else if !os.IsNotExist(err) {
		return
	}
	if _, err := runtime.PrivateDir(filepath.Dir(path)); err != nil {
		return
	}
	data, _ := json.Marshal(h)
	_ = config.WritePrivate(path, data)
}
