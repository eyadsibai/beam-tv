package sonos

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/xml"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/drivers/speakerutil"
	"github.com/eyadsibai/rimokon/core/internal/shared/netdial"
)

const (
	eventPath  = "/MediaRenderer/AVTransport/Event"
	eventLimit = 128 * 1024
)

type trackEvent struct {
	sid, show string
}

// radioShow makes one best-effort AVTransport subscription, just as soco-cli
// does for radio tracks. The initial event can arrive before SUBSCRIBE returns.
func (s *Speaker) radioShow(ctx context.Context) string {
	ip := net.ParseIP(s.info.Host)
	if ip == nil {
		return ""
	}
	// A UDP connect selects the local interface without sending a packet.
	route, err := (netdial.Dialer{Timeout: time.Second}).DialContext(ctx, "udp", net.JoinHostPort(ip.String(), strconv.Itoa(s.port)))
	if err != nil {
		return ""
	}
	local := route.LocalAddr().(*net.UDPAddr)
	route.Close()
	listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: local.IP, Zone: local.Zone})
	if err != nil {
		return ""
	}
	defer listener.Close()
	token := make([]byte, 16)
	if _, err := rand.Read(token); err != nil {
		return ""
	}
	path := "/" + hex.EncodeToString(token)
	events := make(chan trackEvent, 8)
	server := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			receiveTrackEvent(w, r, ip, path, events)
		}),
		ReadHeaderTimeout: time.Second, ReadTimeout: time.Second,
		WriteTimeout: time.Second, MaxHeaderBytes: 4096,
	}
	defer server.Close()
	go server.Serve(listener)

	callback := (&url.URL{Scheme: "http", Host: listener.Addr().String(), Path: path}).String()
	subscribe, cancel := context.WithTimeout(ctx, 2*time.Second)
	sid := s.eventRequest(subscribe, "SUBSCRIBE", http.Header{
		"Callback": {"<" + callback + ">"},
		"Nt":       {"upnp:event"},
		"Timeout":  {"Second-300"},
	})
	cancel()
	if sid == "" {
		return ""
	}
	defer func() {
		// Even a canceled command should release an established subscription.
		cleanup, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		s.eventRequest(cleanup, "UNSUBSCRIBE", http.Header{"Sid": {sid}})
	}()
	wait, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	for {
		select {
		case event := <-events:
			if event.sid == sid {
				return event.show
			}
		case <-wait.Done():
			return ""
		}
	}
}

// eventRequest uses the same direct connection as SOAP, without proxies or
// redirect following. A refusal is optional data missing, never a track error.
func (s *Speaker) eventRequest(ctx context.Context, method string, headers http.Header) string {
	endpoint := (&url.URL{
		Scheme: "http", Host: net.JoinHostPort(s.info.Host, strconv.Itoa(s.port)), Path: eventPath,
	}).String()
	req, err := http.NewRequestWithContext(ctx, method, endpoint, nil)
	if err != nil {
		return ""
	}
	req.Header = headers
	var seen speakerutil.FirstLine
	tr := transport(ctx, &seen)
	defer tr.CloseIdleConnections()
	resp, err := tr.RoundTrip(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	sid := resp.Header.Get("SID")
	if !strings.HasPrefix(sid, "uuid:") || len(sid) > 256 {
		return ""
	}
	return sid
}

func receiveTrackEvent(w http.ResponseWriter, r *http.Request, peer net.IP, path string, events chan<- trackEvent) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !peer.Equal(net.ParseIP(host)) || r.URL.Path != path || r.URL.RawQuery != "" ||
		r.Method != "NOTIFY" || r.Header.Get("NT") != "upnp:event" ||
		r.Header.Get("NTS") != "upnp:propchange" || r.Header.Get("SEQ") != "0" {
		w.WriteHeader(http.StatusPreconditionFailed)
		return
	}
	sid := r.Header.Get("SID")
	if !strings.HasPrefix(sid, "uuid:") || len(sid) > 256 {
		w.WriteHeader(http.StatusPreconditionFailed)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, eventLimit))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	var property struct {
		LastChange string `xml:"property>LastChange"`
	}
	var change struct {
		Instances []struct {
			ID       string `xml:"val,attr"`
			Metadata struct {
				Value string `xml:"val,attr"`
			} `xml:"CurrentTrackMetaData"`
		} `xml:"InstanceID"`
	}
	if xml.Unmarshal(body, &property) != nil || xml.Unmarshal([]byte(property.LastChange), &change) != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	for _, instance := range change.Instances {
		if instance.ID != "0" {
			continue
		}
		metadata, err := parseTrackMetadata(instance.Metadata.Value)
		if err == nil {
			// The suffix is a schedule identifier; soco-cli removes it.
			show := metadata.Item.RadioShow
			if i := strings.LastIndexByte(show, ','); i >= 0 {
				show = show[:i]
			} else {
				show = ""
			}
			select {
			case events <- trackEvent{sid: sid, show: show}:
			default:
			}
		}
		break
	}
	w.WriteHeader(http.StatusOK)
}
