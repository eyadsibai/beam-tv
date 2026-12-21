//go:build linux || darwin

package sonos

import (
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/netdial"
	"github.com/eyadsibai/beam-tv/core/internal/sim/simkit"
)

// EventCounts exposes the fixture's subscription lifetime to tests.
func (s *Sim) EventCounts() (subscribed, unsubscribed int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.subscribed, s.unsubscribed
}

// A fixture may supply an initial AVTransport LastChange event. Otherwise the
// older simulated device's unsupported-method response remains unchanged.
func (s *Sim) trackEvent(w http.ResponseWriter, r *http.Request) bool {
	s.mu.Lock()
	var metadata string
	if s.track != nil {
		metadata = s.track.EventMetadata
	}
	s.mu.Unlock()
	if metadata == "" {
		return false
	}
	sid := "uuid:" + s.uid + "-event"
	switch r.Method {
	case "SUBSCRIBE":
		callback, err := url.Parse(strings.Trim(r.Header.Get("CALLBACK"), "<>"))
		if err != nil || callback.Scheme != "http" || callback.User != nil ||
			callback.RawQuery != "" || callback.Fragment != "" ||
			!net.ParseIP(callback.Hostname()).IsLoopback() || callback.Port() == "" ||
			r.Header.Get("NT") != "upnp:event" {
			w.WriteHeader(http.StatusPreconditionFailed)
			return true
		}
		s.mu.Lock()
		s.subscribed++
		s.mu.Unlock()
		w.Header().Set("SID", sid)
		w.Header().Set("TIMEOUT", "Second-300")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		s.notifyTrack(callback.String(), sid, metadata)
	case "UNSUBSCRIBE":
		if r.Header.Get("SID") != sid {
			w.WriteHeader(http.StatusPreconditionFailed)
			return true
		}
		s.mu.Lock()
		s.unsubscribed++
		s.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	default:
		return false
	}
	return true
}

func (s *Sim) notifyTrack(callback, sid, metadata string) {
	// The metadata appears in an XML attribute inside another XML document.
	attribute := strings.ReplaceAll(simkit.EscapeXML(metadata), "\"", "&quot;")
	change := `<Event xmlns="urn:schemas-upnp-org:metadata-1-0/AVT/"><InstanceID val="0"><CurrentTrackMetaData val="` +
		attribute + `"/></InstanceID></Event>`
	body := `<e:propertyset xmlns:e="urn:schemas-upnp-org:event-1-0"><e:property><LastChange>` +
		simkit.EscapeXML(change) + `</LastChange></e:property></e:propertyset>`
	req, err := http.NewRequest("NOTIFY", callback, strings.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "text/xml")
	req.Header.Set("NT", "upnp:event")
	req.Header.Set("NTS", "upnp:propchange")
	req.Header.Set("SID", sid)
	req.Header.Set("SEQ", "0")
	dialer := netdial.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(s.host)}}
	transport := &http.Transport{DialContext: dialer.DialContext}
	defer transport.CloseIdleConnections()
	client := &http.Client{Timeout: time.Second, Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if resp, err := client.Do(req); err == nil {
		resp.Body.Close()
	}
}
