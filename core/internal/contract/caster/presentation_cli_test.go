//go:build linux || darwin

package caster

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	beamcaster "github.com/eyadsibai/rimokon/core/internal/caster"
	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/shared/castv2"
)

func presentPage(t *testing.T, f *fixture, p *contract.Process, text string) {
	t.Helper()
	f.Home.Within(30*time.Second, text, func() bool {
		if strings.Contains(p.Out(), text) {
			return true
		}
		if p.Ended() {
			t.Fatalf("presentation ended before %s: %s", text, p.Err())
		}
		return false
	})
}

func presentGone(t *testing.T, f *fixture) {
	t.Helper()
	matches, err := filepath.Glob(f.Path("run/cast/presentation-*"))
	must(t, err)
	if len(matches) != 0 {
		t.Fatal("presentation scratch was not removed")
	}
	if _, err := os.Stat(f.Path("run/cast/control.sock")); !os.IsNotExist(err) {
		t.Fatal("presentation started the video caster")
	}
}

// Decode the actual page bytes fetched from the selected receiver's address.
// The simulator can't show pixels, so check the decoded centre of each page.
func assertPhotoColor(t *testing.T, f *fixture, clip []byte, red bool) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "page.mp4")
	must(t, os.WriteFile(path, clip, 0o600))
	rgb, err := f.mediaCommand("ffmpeg", "-v", "error", "-i", path,
		"-vf", "crop=2:2:(iw-2)/2:(ih-2)/2,format=rgb24", "-frames:v", "1", "-f", "rawvideo", "pipe:1").Output()
	must(t, err)
	if len(rgb) != 12 || red && (rgb[0] < 200 || rgb[2] > 60) || !red && (rgb[2] < 200 || rgb[0] > 60) {
		t.Fatal("the receiver's page did not contain the expected photo")
	}
}

func assertPhotoRefused(t *testing.T, host, link string) {
	t.Helper()
	u, err := url.Parse(link)
	if err != nil {
		t.Fatal("invalid private page URL")
	}
	dialer := net.Dialer{Timeout: 5 * time.Second, LocalAddr: &net.TCPAddr{IP: net.ParseIP(host)}}
	conn, err := dialer.Dial("tcp", u.Host)
	must(t, err)
	defer conn.Close()
	must(t, conn.SetDeadline(time.Now().Add(5*time.Second)))
	// The media listener denies an unselected source at Accept, before an
	// HTTP transport can register its request. Read that real response even
	// if it had already started closing when the request was written.
	_, _ = io.WriteString(conn, "GET "+u.RequestURI()+" HTTP/1.1\r\nHost: "+u.Host+"\r\nConnection: close\r\n\r\n")
	response, err := http.ReadResponse(bufio.NewReader(conn), nil)
	must(t, err)
	defer response.Body.Close()
	mediaEqual(t, response.StatusCode, 403)
}

func TestPresentCLIPhotoQueueIndependentDLNA(t *testing.T) {
	// Navigation, page revocation and saved queue checks also run on macOS,
	// where a second receiver cannot bind to a different address.
	names := []string{"living"}
	if !contract.OneLoopback() {
		names = append(names, "other")
	}
	f := newFixture(t, names...)
	other := f.tvs["other"]
	f.realMediaTools("ffmpeg", "ffprobe")
	pages := photoPages(t)
	dir := filepath.Dir(pages[0].path)
	must(t, os.Rename(pages[0].path, filepath.Join(dir, "page2.png")))
	must(t, os.Rename(pages[1].path, filepath.Join(dir, "page10.jpg")))
	must(t, os.MkdirAll(f.Path("state/cast"), 0o700))
	f.File("state/cast/queue.json", "preserved queue", 0o600)
	f.File("state/cast/positions.json", "preserved positions", 0o600)
	home := f.Home
	if other != nil {
		home = home.With("BEAM_TV=other", "CAST_HOST="+other.Host())
	}
	p := home.Start("present", "living", dir)
	presentPage(t, f, p, "Page 1/2")
	mediaEqual(t, f.tv.State().State, "PAUSED_PLAYBACK")
	first := f.tv.State().URI
	code, mime, b, err := photoFetch(t, f.tv.Host(), first)
	must(t, err)
	if code != 200 || mime != "video/mp4" || len(b) == 0 {
		t.Fatal("first page not served as a clip")
	}
	assertPhotoColor(t, f, b, true)
	if other != nil {
		assertPhotoRefused(t, other.Host(), first)
	}
	p.Write("prev\n")
	presentPage(t, f, p, "First page")
	if f.tv.State().URI != first {
		t.Fatal("first boundary reloaded the page")
	}
	p.Write("next\n")
	presentPage(t, f, p, "Page 2/2")
	f.Until("second page held", func() bool { return f.tv.State().URI != first && f.tv.State().State == "PAUSED_PLAYBACK" })
	second := f.tv.State().URI
	code, _, b, err = photoFetch(t, f.tv.Host(), second)
	must(t, err)
	mediaEqual(t, code, 200)
	assertPhotoColor(t, f, b, false)
	code, _, _, err = photoFetch(t, f.tv.Host(), first)
	must(t, err)
	mediaEqual(t, code, 404)
	p.Write("next\n")
	presentPage(t, f, p, "Last page")
	if f.tv.State().URI != second {
		t.Fatal("last boundary reloaded the page")
	}
	p.Write("prev\n")
	f.Until("first page shown again", func() bool { return f.tv.State().URI != second && f.tv.State().State == "PAUSED_PLAYBACK" })
	p.Write("stop\n")
	p.CloseInput()
	r := p.Wait()
	r.Want(0, r.Out, "")
	mediaEqual(t, f.tv.State().State, "STOPPED")
	if other != nil {
		mediaEqual(t, len(f.actions(other)), 0)
	}
	mediaEqual(t, f.read("state/cast/queue.json"), "preserved queue")
	mediaEqual(t, f.read("state/cast/positions.json"), "preserved positions")
	presentGone(t, f)
}

func presentForeign(t *testing.T, f *fixture, peer photoReceiver) (string, func()) {
	t.Helper()
	file := f.video("foreign.mp4", []byte("another sender"), nil)
	s := &beamcaster.Server{}
	base, release, err := s.Open("127.0.0.1", []string{peer.host})
	must(t, err)
	sent := &beamcaster.Sent{File: file, Cast: true}
	s.Send(sent)
	link := base + sent.FilePath()
	peer.load(link, "video/mp4", int64(len("another sender")))
	peer.pause()
	return link, func() { sent.Back(); release() }
}

func TestPresentCLIProtectsForeignDLNA(t *testing.T) {
	f := newFixture(t)
	f.realMediaTools("ffmpeg", "ffprobe")
	dir := filepath.Dir(photoPages(t)[0].path)
	peer := photoDLNA(t, f)
	link, release := presentForeign(t, f, peer)
	defer release()
	before := f.actions()
	r := f.Beam("present", "living", dir)
	if r.Code != 1 || !strings.Contains(r.Err, "occupied") {
		t.Fatalf("occupied receiver: exit %d, %q", r.Code, r.Err)
	}
	mediaEqual(t, f.actions(), before)
	if f.tv.State().URI != link || f.tv.State().State != "PAUSED_PLAYBACK" {
		t.Fatal("occupied sender changed")
	}
	peer.stop()
	p := f.Start("present", "living", dir)
	presentPage(t, f, p, "Page 1/2")
	link2, release2 := presentForeign(t, f, peer)
	defer release2()
	p.Write("next\n")
	p.CloseInput()
	r = p.Wait()
	if r.Code == 0 || !strings.Contains(r.Err, "replaced") {
		t.Fatalf("foreign next: exit %d, %q", r.Code, r.Err)
	}
	if f.tv.State().URI != link2 || f.tv.State().State != "PAUSED_PLAYBACK" {
		t.Fatal("foreign sender was replaced or stopped")
	}
	presentGone(t, f)
}

func TestPresentCLICastSessionAndCancellation(t *testing.T) {
	f, sim := newCastFixture(t)
	f.realMediaTools("ffmpeg", "ffprobe")
	dir := filepath.Dir(photoPages(t)[0].path)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := castv2.Dial(ctx, sim.Host())
	must(t, err)
	defer conn.Close()
	app, err := conn.Launch(ctx, castv2.YouTubeApp)
	must(t, err)
	r := f.Beam("present", "kitchen", dir)
	if r.Code != 1 || !strings.Contains(r.Err, "occupied") {
		t.Fatalf("occupied Cast app: exit %d, %q", r.Code, r.Err)
	}
	after, err := conn.GetStatus(ctx)
	must(t, err)
	mediaEqual(t, after.SessionID, app.SessionID)
	// The viewer explicitly closes their app before starting.
	_, err = conn.Request(ctx, castv2.Platform, castv2.NSReceiver, castv2.Payload{"type": "STOP", "sessionId": app.SessionID})
	must(t, err)
	p := f.Start("present", "kitchen", dir)
	presentPage(t, f, p, "Page 1/2")
	media := obj(deviceState(sim)["media"])
	mediaEqual(t, media["state"], "PAUSED")
	link := text(media["content"])
	code, mime, b, err := photoFetch(t, sim.Host(), link)
	must(t, err)
	if code != 200 || mime != "video/mp4" || len(b) == 0 {
		t.Fatal("Cast page not privately served")
	}
	assertPhotoColor(t, f, b, true)
	p.Write("next\n")
	presentPage(t, f, p, "Page 2/2")
	media = obj(deviceState(sim)["media"])
	if text(media["content"]) == link || media["state"] != "PAUSED" {
		t.Fatal("Cast page did not advance and hold")
	}
	p.Signal(syscall.SIGINT)
	r = p.Wait()
	if r.Code != -int(syscall.SIGINT) {
		t.Fatalf("interrupt exit %d, %q", r.Code, r.Err)
	}
	mediaEqual(t, deviceState(sim)["media"], nil)
	presentGone(t, f)
}

func TestPresentCLICastRefusedNextCleansItsPage(t *testing.T) {
	f, sim := newCastFixture(t)
	f.realMediaTools("ffmpeg", "ffprobe")
	dir := filepath.Dir(photoPages(t)[0].path)
	p := f.Start("present", "kitchen", dir)
	presentPage(t, f, p, "Page 1/2")
	sim.Set(object{"refuse_load": true})
	p.Write("next\n")
	p.CloseInput()
	r := p.Wait()
	if r.Code == 0 || !strings.Contains(r.Err, "refused") {
		t.Fatalf("refused next: exit %d, %q", r.Code, r.Err)
	}
	mediaEqual(t, deviceState(sim)["media"], nil)
	presentGone(t, f)
}

func TestPresentCLICastProtectsForeignMedia(t *testing.T) {
	f, sim := newCastFixture(t)
	f.realMediaTools("ffmpeg", "ffprobe")
	dir := filepath.Dir(photoPages(t)[0].path)
	peer := photoCast(t, sim)
	link, release := presentForeign(t, f, peer)
	defer release()
	r := f.Beam("present", "kitchen", dir)
	if r.Code != 1 || !strings.Contains(r.Err, "occupied") {
		t.Fatalf("occupied receiver: exit %d, %q", r.Code, r.Err)
	}
	if got := peer.observe(); got.link != link || !got.paused() {
		t.Fatal("occupied Cast media was changed")
	}
	peer.stop()
	p := f.Start("present", "kitchen", dir)
	presentPage(t, f, p, "Page 1/2")
	link2, release2 := presentForeign(t, f, peer)
	defer release2()
	p.Write("stop\n")
	p.CloseInput()
	r = p.Wait()
	if r.Code == 0 || !strings.Contains(r.Err, "replaced") {
		t.Fatalf("foreign stop: exit %d, %q", r.Code, r.Err)
	}
	if got := peer.observe(); got.link != link2 || !got.paused() {
		t.Fatal("foreign Cast media was stopped")
	}
	presentGone(t, f)
}

func TestPresentCLICastSameURLIsNotSameSession(t *testing.T) {
	f, sim := newCastFixture(t)
	f.realMediaTools("ffmpeg", "ffprobe")
	p := f.Start("present", "kitchen", filepath.Dir(photoPages(t)[0].path))
	presentPage(t, f, p, "Page 1/2")
	before := obj(deviceState(sim)["media"])
	link := text(before["content"])
	peer := photoCast(t, sim)
	peer.load(link, "video/mp4", 0)
	peer.pause()
	foreign := obj(deviceState(sim)["media"])
	if foreign["session"] == before["session"] {
		t.Fatal("peer did not create a new media session")
	}
	p.Write("stop\n")
	p.CloseInput()
	r := p.Wait()
	if r.Code == 0 || !strings.Contains(r.Err, "replaced") {
		t.Fatalf("same-URL foreign session: exit %d, %q", r.Code, r.Err)
	}
	after := obj(deviceState(sim)["media"])
	if after["session"] != foreign["session"] || after["state"] != "PAUSED" {
		t.Fatal("the other sender's same-URL session was stopped")
	}
	presentGone(t, f)
}

func TestPresentCLIRefusesExistingCaster(t *testing.T) {
	f := newFixture(t)
	f.play(f.video("movie.mp4", nil, nil))
	uri := f.tv.State().URI
	queue := f.read("state/cast/queue.json")
	r := f.Beam("present", "living", filepath.Dir(photoPages(t)[0].path))
	if r.Code != 1 || !strings.Contains(r.Err, "caster session is running") {
		t.Fatalf("existing caster: exit %d, %q", r.Code, r.Err)
	}
	if f.tv.State().URI != uri || f.read("state/cast/queue.json") != queue {
		t.Fatal("presentation touched the existing caster")
	}
}

func TestPresentCLIInvalidInputDoesNotTouchTV(t *testing.T) {
	f := newFixture(t)
	f.realMediaTools("ffmpeg", "ffprobe")
	dir := filepath.Dir(photoPages(t)[0].path)
	r := f.Beam("present", "liv", dir)
	if r.Code != 2 {
		t.Fatalf("a TV name prefix was accepted: exit %d", r.Code)
	}
	for _, prefix := range [][]string{{"-t", "living"}, {"--tv", "living"}, {"--tv="}} {
		r := f.Beam(append(prefix, "present", "living", dir)...)
		if r.Code != 2 || !strings.Contains(r.Err, "rimokon present") {
			t.Errorf("accepted two selectors: %v %d %s", prefix, r.Code, r.Err)
		}
	}
	const private = "private-album-photo-marker"
	must(t, os.WriteFile(filepath.Join(dir, private+".png"), []byte("not a picture"), 0o600))
	for _, args := range [][]string{{"present", "living", dir}, {"present", "living"}, {"present", "living", "https://example.invalid/album"}} {
		r := f.Beam(args...)
		if r.Code == 0 {
			t.Fatalf("invalid presentation accepted: %v", args[:2])
		}
	}
	for _, a := range f.actions() {
		if slices.Contains([]string{"SetAVTransportURI", "Play", "Pause", "Stop"}, a) {
			t.Fatal("invalid presentation touched TV")
		}
	}
	if strings.Contains(f.beamText(), private) || strings.Contains(f.beamText(), dir) {
		t.Fatal("a private photo path reached the log")
	}
	presentGone(t, f)
}

func TestPresentCLIRenderFailureDoesNotTouchTV(t *testing.T) {
	f := newFixture(t)
	f.Stub("ffmpeg", "exit 1")
	r := f.Beam("present", "living", filepath.Dir(photoPages(t)[0].path))
	if r.Code != 1 || !strings.Contains(r.Err, "couldn't render") {
		t.Fatalf("failed render: exit %d, %q", r.Code, r.Err)
	}
	mediaEqual(t, len(f.actions()), 0)
	presentGone(t, f)
}

func TestPresentCLIInterruptDuringRender(t *testing.T) {
	f := newFixture(t)
	sleep, err := exec.LookPath("sleep") // Nix has none in /bin
	must(t, err)
	f.Stub("ffmpeg", `: > "$HOME/presentation-render-started"; exec `+sleep+` 60`)
	p := f.Start("present", "living", filepath.Dir(photoPages(t)[0].path))
	f.Home.Within(10*time.Second, "renderer started", func() bool { return exists(f.Path("presentation-render-started")) })
	p.Signal(syscall.SIGINT)
	r := p.Wait()
	if r.Code != -int(syscall.SIGINT) || r.Err != "" {
		t.Fatalf("render interrupt: exit %d, %q", r.Code, r.Err)
	}
	mediaEqual(t, len(f.actions()), 0)
	presentGone(t, f)
}

func TestPresentCLIRejectsInvalidRenderedClip(t *testing.T) {
	f := newFixture(t)
	f.realMediaTools("ffprobe")
	f.Stub("ffmpeg", `for a in "$@"; do last=$a; done; printf 'garbage' > "$last"`)
	r := f.Beam("present", "living", filepath.Dir(photoPages(t)[0].path))
	if r.Code != 1 || !strings.Contains(r.Err, "rendered presentation page") {
		t.Fatalf("invalid rendered clip: exit %d, %q", r.Code, r.Err)
	}
	mediaEqual(t, len(f.actions()), 0)
	presentGone(t, f)
}
