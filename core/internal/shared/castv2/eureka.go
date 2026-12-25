package castv2

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/netdial"
)

// The ports the device serves its eureka_info page on, HTTPS first, and how long each
// try takes at most (pychromecast's: half of chromecast.py's 4 s). Tests change them.
var (
	EurekaHTTPSPort = 8443
	EurekaHTTPPort  = 8008
	EurekaTimeout   = 2 * time.Second
)

const eurekaPath = "/setup/eureka_info?params=device_info,name"

// Info is the device's own description: its name and model, as pychromecast's
// get_device_info reads them ("Unknown Chromecast" and "Unknown model name" where it
// leaves them out; a name that isn't text is ""). NameKnown says whether the device
// supplied a non-empty text name, even if that name equals the default. ModelKnown
// similarly identifies a supplied model. VideoKnown records an explicit display
// capability.
type Info struct {
	Name, Model string
	NameKnown   bool
	ModelKnown  bool
	VideoKnown  bool
	Video       bool
	ID          string // the device's own, a UUID that its mDNS id is too; "" when it gives none
}

var deviceID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// DeviceInfo is the device's name and model from its eureka_info page: over HTTPS on
// 8443, then plain HTTP on 8008 when that doesn't answer or refuses. A 403 is asked again
// with an empty Host header, which a device takes from a sender that reached it by
// address. ok is false when neither port gives an answer that's JSON.
func DeviceInfo(ctx context.Context, host string) (Info, bool) {
	body, err := eureka(ctx, host, EurekaHTTPSPort, true)
	if err != nil {
		if _, ok := err.(badJSON); ok {
			return Info{}, false
		}
		if body, err = eureka(ctx, host, EurekaHTTPPort, false); err != nil {
			return Info{}, false
		}
	}
	return parseInfo(body), true
}

// badJSON is an answer that isn't a JSON object: no point asking the other port.
type badJSON struct{ error }

func parseInfo(st map[string]any) Info {
	info := Info{Name: "Unknown Chromecast", Model: "Unknown model name"}
	text := func(v any) string { s, _ := v.(string); return s }
	setName := func(v any) {
		info.Name = text(v)
		info.NameKnown = info.Name != ""
	}
	if v, ok := st["name"]; ok {
		setName(v)
	}
	if di, ok := st["device_info"].(map[string]any); ok {
		if v, ok := di["name"]; ok {
			setName(v)
		}
		if v, ok := di["model_name"]; ok {
			info.Model = text(v)
			info.ModelKnown = info.Model != ""
		}
		if id := strings.ToLower(text(di["ssdp_udn"])); deviceID.MatchString(id) {
			info.ID = id
		}
		if capabilities, ok := di["capabilities"].(map[string]any); ok {
			info.Video, info.VideoKnown = capabilities["display_supported"].(bool)
		}
	}
	return info
}

// eureka asks one port, a second time with an empty Host header after a 403.
func eureka(ctx context.Context, host string, port int, secure bool) (map[string]any, error) {
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	st, err := eurekaGet(ctx, addr, addr, secure)
	if he, ok := err.(statusError); ok && he == http.StatusForbidden {
		st, err = eurekaGet(ctx, addr, "", secure)
	}
	return st, err
}

type statusError int

func (e statusError) Error() string { return fmt.Sprintf("HTTP %d", int(e)) }

// eurekaGet is one GET of the page with this Host header, written by hand: Go's client
// can't send an empty one.
func eurekaGet(ctx context.Context, addr, hostHeader string, secure bool) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, EurekaTimeout)
	defer cancel()
	var conn net.Conn
	var err error
	if secure {
		// the device's own certificate, as Dial
		conn, err = netdial.DialTLS(ctx, "tcp", addr, &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12})
	} else {
		conn, err = netdial.Dialer{}.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		conn.SetDeadline(dl)
	}
	defer context.AfterFunc(ctx, func() { conn.SetDeadline(time.Unix(1, 0)) })() // cancelled: give up now
	req := "GET " + eurekaPath + " HTTP/1.1\r\nHost: " + hostHeader + "\r\nContent-Type: application/json\r\n" +
		"Accept-Encoding: identity\r\nUser-Agent: Beam\r\nConnection: close\r\n\r\n"
	if _, err := io.WriteString(conn, req); err != nil {
		return nil, err
	}
	// Discovery can query any device answering a Cast probe. Bound the raw
	// response headers before parsing, and then replenish the same reader
	// for the separately bounded body (including bytes buffered by the parser).
	limited := &io.LimitedReader{R: conn, N: 64 << 10}
	resp, err := http.ReadResponse(bufio.NewReader(limited), nil)
	if err != nil {
		return nil, err
	}
	limited.N = 1 << 20
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, statusError(resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	var st map[string]any
	if err := json.Unmarshal(b, &st); err != nil || st == nil {
		return nil, badJSON{fmt.Errorf("not a JSON object")}
	}
	return st, nil
}
