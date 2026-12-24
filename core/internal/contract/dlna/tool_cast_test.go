//go:build linux || darwin

package dlna

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/py"
)

const videoPayload = "0123456789abcdef"
const subtitlePayload = "1\n00:00:01,000 --> 00:00:02,000\nHello\n"
const dlnaFlags = "DLNA.ORG_OP=01;DLNA.ORG_FLAGS=01700000000000000000000000000000"

func (h *toolHome) video(name string) string {
	h.t.Helper()
	must(h.t, os.MkdirAll(h.Path("videos"), 0700))
	h.File(filepath.Join("videos", name), videoPayload, 0600)
	return h.Path("videos", name)
}

func (h *toolHome) playback(repeat bool, script ...playbackFrame) {
	h.r.change(func() { h.r.script, h.r.repeat, h.r.fetchPort = script, repeat, fmt.Sprint(h.port) })
}

func xmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// expectedMetadata uses the expected title and URL supplied by the test, including the
// literal truncated title and percent escapes. It never calls the production DIDL encoder.
func expectedMetadata(title, url, subtitle string) string {
	sub := ""
	if subtitle != "" {
		sub = `<res protocolInfo="http-get:*:text/srt:*">` + xmlEscape(subtitle) + `</res><sec:CaptionInfoEx sec:type="srt">` + xmlEscape(subtitle) + `</sec:CaptionInfoEx>`
	}
	return `<DIDL-Lite xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" xmlns:sec="http://www.sec.co.kr/"><item id="0" parentID="-1" restricted="1"><dc:title>` + xmlEscape(title) + `</dc:title><upnp:class>object.item.videoItem</upnp:class><res protocolInfo="http-get:*:video/mp4:*">` + xmlEscape(url) + `</res>` + sub + `</item></DIDL-Lite>`
}

func (h *toolHome) castURI(title, path, subtitles string) {
	h.t.Helper()
	url := h.base() + path
	h.sent("SetAVTransportURI", avt, -1, "InstanceID", "0", "CurrentURI", xmlEscape(url), "CurrentURIMetaData", xmlEscape(expectedMetadata(title, url, subtitles)))
}

func (h *toolHome) base() string { return fmt.Sprintf("http://127.0.0.1:%d", h.port) }

func (h *toolHome) actionNames() []string {
	_, calls, _, _, _ := h.r.recorded()
	var names []string
	for _, c := range calls {
		names = append(names, c.Action)
	}
	return names
}

func TestToolCastMissingFiles(t *testing.T) {
	h := newTool(t)
	h.dlna("cast", "nothing.mp4").Want(1, "", "dlna: no such file: nothing.mp4\n")
	h.dlna("cast", h.video("a.mp4"), "none.srt").Want(1, "", "dlna: no such subtitle file: none.srt\n")
	h.noSearches()
}

func TestToolCastFollowsAndFinishes(t *testing.T) {
	h := newTool(t)
	vid := h.video("a b.beamtest")
	h.playback(false, playbackFrame{"PLAYING", "0:00:03", "0:00:40"}, playbackFrame{"PAUSED_PLAYBACK", "0:00:05", "0:00:40"}, playbackFrame{"TRANSITIONING", "NOT_IMPLEMENTED", "0:00:40"}, playbackFrame{"PLAYING", "7", "0:00:00"})
	h.dlna("cast", vid).Want(0, "casting a b.beamtest. Ctrl-C to stop.\nplaying on the TV.\nposition 3 40 PLAYING\nposition 5 40 PAUSED_PLAYBACK\nposition 7 0 PLAYING\nfinished.\n", "")
	names := h.actionNames()
	if len(names) < 2 || !slices.Equal(names[:2], []string{"Stop", "SetAVTransportURI"}) || slices.Contains(names[2:], "Stop") {
		t.Errorf("action order %q", names)
	}
	h.sent("Stop", avt, 0, "InstanceID", "0")
	h.castURI("a b.beamtest", "/a%20b.beamtest", "")
	h.sent("Play", avt, -1, "InstanceID", "0", "Speed", "1")
	h.Within(10*time.Second, "the renderer's completed media fetch", func() bool { _, _, _, _, f := h.r.recorded(); return len(f) > 0 })
	_, _, _, _, fetches := h.r.recorded()
	if !slices.Equal(fetches, []int{206}) {
		t.Errorf("media fetches %v", fetches)
	}
}

func TestToolCastOnTerminal(t *testing.T) {
	h := newTool(t)
	vid := h.video("t.mp4")
	h.playback(false, playbackFrame{"PLAYING", "0:00:03", "0:00:40"}, playbackFrame{"PAUSED_PLAYBACK", "1:00:05", ""})
	tm := h.OutputTerminal("dlna", "cast", h.r.host, vid)
	tm.End().Want(0, "", "")
	want := "casting t.mp4. Ctrl-C to stop.\r\nplaying on the TV.\r\n\r0:00:03 / 0:00:40  playing  \r1:00:05 / ?  paused  \r\nfinished.\r\n"
	if got := tm.Screen(); got != want {
		t.Errorf("terminal: got %q, want %q", got, want)
	}
}

func (h *toolHome) startCast(vid string, ignore bool) *contract.Process {
	h.t.Helper()
	var p *contract.Process
	if ignore {
		p = h.Script("trap '' INT; exec dlna cast " + h.r.host + " " + py.ShellQuote(vid))
		p.CloseInput()
	} else {
		p = h.Program("dlna", "cast", h.r.host, vid)
	}
	h.Within(40*time.Second, "casting on the TV", func() bool { return p.Ended() || strings.Contains(p.Out(), "playing on the TV.\n") })
	if p.Ended() {
		r := p.Wait()
		h.t.Fatalf("cast ended too soon: %+v", r)
	}
	return p
}

func (h *toolHome) waitPosition(p *contract.Process) {
	h.t.Helper()
	h.Within(10*time.Second, "the first printed position", func() bool { return p.Ended() || strings.Contains(p.Out(), "position 1 40 PLAYING\n") })
	if p.Ended() {
		h.t.Fatalf("cast ended too soon: %+v", p.Wait())
	}
}

func TestToolCastCtrlC(t *testing.T) {
	h := newTool(t)
	h.playback(true, playbackFrame{"PLAYING", "0:00:01", "0:00:40"})
	p := h.startCast(h.video("c.mp4"), false)
	h.waitPosition(p)
	p.Signal(syscall.SIGINT)
	p.Wait().WantMatch(0, `casting c\.mp4\. Ctrl-C to stop\.\nplaying on the TV\.\n(position 1 40 PLAYING\n)+\nstopped\.\n`, "")
	h.wantLastStop()
}

// Hold an in-flight transport poll until the signal either cancels it or
// sends Stop. If Stop is sent prematurely, keep its reply pending while the
// old poll returns PLAYING and requests a position after Stop.
func TestToolCastSignalCancelsPollBeforeStop(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			h := newTool(t)
			h.playback(true, playbackFrame{"PLAYING", "0:00:01", "0:00:40"})
			p := h.startCast(h.video("race.mp4"), false)
			h.waitPosition(p)
			transport, cancelled, stop, late := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
			var firstPoll, firstStop, firstLate sync.Once
			h.reply("GetTransportInfo", 200, "<CurrentTransportState>PLAYING</CurrentTransportState>", nil)
			h.r.change(func() {
				h.r.afterSOAP = func(ctx context.Context, action string) {
					switch action {
					case "GetTransportInfo":
						firstPoll.Do(func() {
							close(transport)
							select {
							case <-ctx.Done():
								close(cancelled)
							case <-stop:
							case <-time.After(5 * time.Second):
								t.Error("transport poll was neither cancelled nor released by Stop")
							}
						})
					case "Stop":
						firstStop.Do(func() {
							close(stop)
							select {
							case <-cancelled:
							case <-late:
							case <-time.After(5 * time.Second):
								// The client can finish cancellation before the
								// server observes the closed socket. Give a late
								// poll time to arrive before replying to Stop.
							}
						})
					case "GetPositionInfo":
						select {
						case <-stop:
							firstLate.Do(func() { close(late) })
						default:
						}
					}
				}
			})
			h.Within(10*time.Second, "the blocked transport poll", func() bool {
				select {
				case <-transport:
					return true
				default:
					return false
				}
			})
			p.Signal(sig)
			h.Within(4*time.Second, "Stop after the signal without waiting for the blocked poll", func() bool {
				select {
				case <-stop:
					return true
				default:
					return false
				}
			})
			p.Wait().WantMatch(0, `casting race\.mp4\. Ctrl-C to stop\.\nplaying on the TV\.\n(position 1 40 PLAYING\n)+\nstopped\.\n`, "")
			h.wantLastStop()
		})
	}
}

func (h *toolHome) wantLastStop() {
	h.t.Helper()
	names := h.actionNames()
	if len(names) == 0 || names[len(names)-1] != "Stop" {
		h.t.Errorf("actions: %q", names)
	}
	h.sent("Stop", avt, -1, "InstanceID", "0")
}

func TestToolCastIgnoredCtrlC(t *testing.T) {
	h := newTool(t)
	frame := playbackFrame{"PLAYING", "0:00:01", "0:00:40"}
	h.playback(false, frame, frame, frame)
	p := h.startCast(h.video("i.mp4"), true)
	h.waitPosition(p)
	p.Signal(syscall.SIGINT)
	p.Wait().Want(0, "casting i.mp4. Ctrl-C to stop.\nplaying on the TV.\n"+strings.Repeat("position 1 40 PLAYING\n", 3)+"finished.\n", "")
}

func TestToolCastTermAndServer(t *testing.T) {
	h := newTool(t)
	name := strings.Repeat("é", 60) + " & <x>.mp4"
	vid := h.video(name)
	subtitle := strings.TrimSuffix(name, ".mp4") + ".srt"
	h.File(filepath.Join("videos", subtitle), subtitlePayload, 0600)
	h.File(filepath.Join("videos", strings.TrimSuffix(name, ".mp4")+".en.srt"), "not this one", 0600)
	h.playback(true, playbackFrame{"PLAYING", "0:00:01", "0:00:40"})
	p := h.startCast(vid, false)
	path := "/" + strings.Repeat("%C3%A9", 60) + "%20%26%20%3Cx%3E.mp4"
	h.castURI(strings.Repeat("é", 53)+"…", path, h.base()+"/subtitles.srt")
	h.checkServer(path)
	p.Signal(syscall.SIGTERM)
	prefix := fmt.Sprintf("casting %s with subtitles %s. Ctrl-C to stop.\nplaying on the TV.\n", name, subtitle)
	p.Wait().WantMatch(0, regexp.QuoteMeta(prefix)+`(position 1 40 PLAYING\n)*\nstopped\.\n`, "")
	h.wantLastStop()
}

func (h *toolHome) checkServer(path string) {
	h.t.Helper()
	get := func(method, path, rangeHeader string, status int, headers map[string]string, body string) {
		h.t.Helper()
		// Read the wire headers without Go's usual canonicalization. The previous Python
		// case checked their exact case, including the DLNA-specific header spellings.
		addr := "127.0.0.1:" + strconv.Itoa(h.port)
		conn, err := net.DialTimeout("tcp4", addr, 10*time.Second)
		must(h.t, err)
		defer conn.Close()
		must(h.t, conn.SetDeadline(time.Now().Add(10*time.Second)))
		req := method + " " + path + " HTTP/1.1\r\nHost: " + addr + "\r\nConnection: close\r\n"
		if rangeHeader != "" {
			req += "Range: " + rangeHeader + "\r\n"
		}
		_, err = io.WriteString(conn, req+"\r\n")
		must(h.t, err)
		read := bufio.NewReader(conn)
		line, err := read.ReadString('\n')
		must(h.t, err)
		fields := strings.Fields(line)
		if len(fields) < 2 {
			h.t.Fatalf("invalid HTTP response: %q", line)
		}
		if fields[1] != strconv.Itoa(status) {
			h.t.Errorf("%s %s (%q): status %q, want %d", method, path, rangeHeader, line, status)
		}
		if headers == nil {
			return
		}
		gotHeaders := map[string]string{}
		for {
			line, err = read.ReadString('\n')
			must(h.t, err)
			if line == "\r\n" {
				break
			}
			k, v, ok := strings.Cut(strings.TrimSuffix(line, "\r\n"), ":")
			if !ok {
				h.t.Fatalf("invalid HTTP header %q", line)
			}
			if k != "Date" && k != "Server" && k != "Connection" {
				gotHeaders[k] = strings.TrimSpace(v)
			}
		}
		data, err := io.ReadAll(read)
		must(h.t, err)
		if !reflect.DeepEqual(gotHeaders, headers) || string(data) != body {
			h.t.Errorf("%s %s (%q): headers %+v, body %q; want %+v, %q", method, path, rangeHeader, gotHeaders, data, headers, body)
		}
	}
	videoHeaders := func(n int, contentRange string) map[string]string {
		hdr := map[string]string{"Content-Type": "video/mp4", "Accept-Ranges": "bytes", "Content-Length": fmt.Sprint(n), "transferMode.dlna.org": "Streaming", "contentFeatures.dlna.org": dlnaFlags, "CaptionInfo.sec": h.base() + "/subtitles.srt"}
		if contentRange != "" {
			hdr["Content-Range"] = contentRange
		}
		return hdr
	}
	get("GET", path, "", 200, videoHeaders(16, ""), videoPayload)
	get("GET", "/anything", "bytes=4-9", 206, videoHeaders(6, "bytes 4-9/16"), videoPayload[4:10])
	get("GET", path, "bytes=-5", 206, videoHeaders(5, "bytes 11-15/16"), videoPayload[11:])
	get("GET", path, "bytes=10-99", 206, videoHeaders(6, "bytes 10-15/16"), videoPayload[10:])
	get("GET", path, "bytes=0-1,4-5", 206, videoHeaders(2, "bytes 0-1/16"), videoPayload[:2])
	get("GET", path, "pages=1-2", 200, videoHeaders(16, ""), videoPayload)
	get("GET", path, "bytes=٣-", 200, videoHeaders(16, ""), videoPayload)
	get("HEAD", path, "bytes=2-3", 206, videoHeaders(2, "bytes 2-3/16"), "")
	for _, bad := range []string{"bytes=50-60", "bytes=9-3", "bytes=-0"} {
		get("GET", path, bad, 416, nil, "")
	}
	subsHeaders := map[string]string{"Content-Type": "text/srt", "Content-Length": fmt.Sprint(len(subtitlePayload))}
	get("GET", "/subtitles.srt", "bytes=0-1", 200, subsHeaders, subtitlePayload)
	get("HEAD", "/x.srt", "", 200, subsHeaders, "")
	get("POST", path, "", 501, nil, "")
}

// Only the TV, by its own address, and this computer get the file: nobody else on the network.
func TestToolCastServesOnlyTheTV(t *testing.T) {
	if contract.OneLoopback() {
		t.Skip("the TV, this computer and a stranger need three loopback addresses")
	}
	h := newTool(t)
	h.playback(true, playbackFrame{"PLAYING", "0:00:01", "0:00:40"})
	p := h.startCast(h.video("c.mp4"), false)
	stranger := contract.Loopback(t)
	for stranger == h.r.host {
		stranger = contract.Loopback(t)
	}
	for _, c := range []struct {
		who, from string
		status    int
		body      string
	}{{"the TV", h.r.host, 200, videoPayload}, {"this computer", "127.0.0.1", 200, videoPayload}, {"a stranger", stranger, 403, ""}} {
		client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true,
			DialContext: (&net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(c.from)}}).DialContext}}
		resp, err := client.Get(h.base() + "/c.mp4")
		must(t, err)
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		must(t, err)
		if resp.StatusCode != c.status || (string(body) == videoPayload) != (c.body != "") {
			t.Errorf("%s got %d and %q, want %d and %q", c.who, resp.StatusCode, body, c.status, c.body)
		}
	}
	p.Signal(syscall.SIGTERM)
	p.Wait()
	h.wantLastStop()
}
