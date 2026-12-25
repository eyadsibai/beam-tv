package dlna

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// Resource is the authority to read exactly one approved URL using the same
// peer that supplied its metadata. It never follows a redirect or a playlist.
type Resource struct {
	client  *Client
	address string
}

func (c *Client) Resource(address string) *Resource { return &Resource{client: c, address: address} }

func (s *Resource) Read(ctx context.Context, method, address, byteRange string) (*http.Response, error) {
	if address != s.address || method != http.MethodHead && method != http.MethodGet {
		return nil, errOrigin
	}
	u, err := s.client.resolve(s.client.base, address)
	if err != nil {
		return nil, err
	}
	return s.client.request(ctx, method, u, nil, "", byteRange)
}
func (s *Resource) Check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	resp, err := s.Read(ctx, http.MethodGet, s.address, "bytes=0-4095")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	typ := strings.ToLower(resp.Header.Get("Content-Type"))
	sample := bytes.TrimSpace(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf}))
	if err != nil || len(sample) == 0 || strings.Contains(typ, "mpegurl") || strings.Contains(typ, "dash+xml") || bytes.HasPrefix(sample, []byte("#EXTM3U")) || sample[0] == '<' {
		return errors.New("DLNA server did not return a plain video file")
	}
	return nil
}

// Text reads an explicitly associated text track, with its own time and size limits.
func (s *Resource) Text(ctx context.Context) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	resp, err := s.Read(ctx, http.MethodGet, s.address, "")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	const limit = 2 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) > limit {
		return nil, errors.New("could not read DLNA subtitles")
	}
	return data, nil
}

// Direct leaves no name for the TV to resolve and no token to put in its URL.
func (s *Resource) Direct(mime string) string {
	u, err := url.Parse(s.address)
	if err != nil || !s.client.approved(u) || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || mime != "video/mp4" || !strings.HasSuffix(strings.ToLower(u.Path), ".mp4") {
		return ""
	}
	ip, err := netip.ParseAddr(u.Hostname())
	if err != nil || !ip.IsPrivate() || ip.IsLoopback() {
		return ""
	}
	return u.String()
}
