// Package mqtt owns the Home Assistant discovery records and the device
// allowlist. Packet handling belongs to the broker client.
package mqtt

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
)

type Export struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	// Scenes are reviewed for a specific TV. App choices must be configured IDs.
	TV   string   `json:"tv,omitempty"`
	Apps []string `json:"apps,omitempty"`
}

type Profile struct {
	Broker         string      `json:"broker"`
	Plaintext      bool        `json:"plaintext"`
	CAFile         string      `json:"ca_file"`
	LocalPlaintext bool        `json:"local_plaintext"`
	Username       string      `json:"username"`
	Password       string      `json:"password"`
	Export         []Export    `json:"export"`
	TLS            *tls.Config `json:"-"`
}

func readPrivate(path string, dst any) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() > 1<<20 {
		return errors.New("MQTT needs a private regular file (chmod 600)")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(info, st) {
		return errors.New("MQTT file changed; try again")
	}
	dec := json.NewDecoder(io.LimitReader(f, (1<<20)+1))
	dec.DisallowUnknownFields()
	if dec.Decode(dst) != nil || dec.Decode(new(any)) != io.EOF {
		return errors.New("check the syntax and fields in the private MQTT file")
	}
	return nil
}

func validName(s string) bool {
	return s != "" && len(s) <= 96 && strings.TrimSpace(s) == s && strings.IndexFunc(s, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || strings.ContainsRune(`/+#*`, r)
	}) < 0
}

func homeIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
}

// Only the explicit exception accepts a private network. Old loopback
// settings must never start sending their login across the network.
func (p Profile) permitsPlaintext(host string) bool {
	if p.CAFile != "" || p.LocalPlaintext == p.Plaintext {
		return false
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.IsLoopback() || p.Plaintext && homeIP(ip)
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	label, ok := strings.CutSuffix(host, ".local")
	return p.Plaintext && ok && label != "" && !strings.HasSuffix(label, ".") && !strings.HasPrefix(label, ".") && !strings.Contains(label, "..")
}

// Warn only when the login may leave this machine. Read permits a
// hostname in plain mode only with explicit home-network permission.
func (p Profile) UnencryptedNetworkLogin() bool {
	if !p.Plaintext {
		return false
	}
	u, err := url.Parse(p.Broker)
	if err != nil {
		return false
	}
	ip, err := netip.ParseAddr(u.Hostname())
	return err != nil || !ip.IsLoopback()
}

func Read(path string) (Profile, error) {
	var p Profile
	if err := readPrivate(path, &p); err != nil {
		return Profile{}, err
	}
	u, err := url.Parse(p.Broker)
	bad := errors.New("use mqtts://host:port and separate credentials; plaintext needs explicit permission and a local broker")
	if err != nil || u.User != nil || u.Hostname() == "" || u.Hostname() == "*" || u.Path != "" || u.ForceQuery || u.RawQuery != "" || u.RawPath != "" || u.Fragment != "" || strings.ContainsAny(p.Broker, "#%?") {
		return Profile{}, bad
	}
	port, e := strconv.ParseUint(u.Port(), 10, 16)
	if e != nil || port == 0 {
		return Profile{}, bad
	}
	switch u.Scheme {
	case "mqtts":
		if p.LocalPlaintext || p.Plaintext {
			return Profile{}, bad
		}
		p.TLS = &tls.Config{ServerName: u.Hostname(), MinVersion: tls.VersionTLS12}
		if p.CAFile != "" {
			pathCA := p.CAFile
			if !filepath.IsAbs(pathCA) {
				pathCA = filepath.Join(filepath.Dir(path), pathCA)
			}
			data, err := os.ReadFile(pathCA)
			p.TLS.RootCAs = x509.NewCertPool()
			if err != nil || !p.TLS.RootCAs.AppendCertsFromPEM(data) {
				return Profile{}, errors.New("ca_file needs the broker's CA certificate in PEM format")
			}
		}
	case "mqtt":
		if !p.permitsPlaintext(u.Hostname()) {
			return Profile{}, bad
		}
	default:
		return Profile{}, bad
	}
	if p.Username == "" || p.Password == "" || strings.ContainsRune(p.Username+p.Password, 0) {
		return Profile{}, errors.New("set broker credentials in the private MQTT file")
	}
	if len(p.Export) > 32 {
		return Profile{}, errors.New("review at most 32 MQTT targets at a time")
	}
	seen := map[string]bool{}
	for _, e := range p.Export {
		key := e.Kind + "/" + e.Name
		if seen[key] || !validName(e.Name) || len(e.Apps) > 32 || e.Kind != "tv" && len(e.Apps) > 0 || e.Kind != "scene" && e.TV != "" {
			return Profile{}, errors.New("check duplicate or ambiguous MQTT exports")
		}
		seen[key] = true
		switch e.Kind {
		case "tv", "speaker":
		case "scene":
			if !validName(e.TV) {
				return Profile{}, errors.New("an exported scene needs a specific TV")
			}
		default:
			return Profile{}, errors.New("only named TVs, speakers and scenes can be exported")
		}
		apps := map[string]bool{}
		for _, id := range e.Apps {
			if !validName(id) || strings.EqualFold(id, "None") || apps[id] || strings.ContainsAny(id, "?&:=") {
				return Profile{}, errors.New("use distinct, literal app IDs")
			}
			apps[id] = true
		}
	}
	return p, nil
}
