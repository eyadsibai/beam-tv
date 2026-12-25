//go:build linux || darwin

package caster

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	beamcaster "github.com/eyadsibai/rimokon/core/internal/caster"
	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/shared/castv2"
	"github.com/eyadsibai/rimokon/core/internal/shared/dlna"
	dlnasim "github.com/eyadsibai/rimokon/core/internal/sim/dlna"
)

type photoPage struct {
	path, mime string
}

func photoPages(t *testing.T) []photoPage {
	t.Helper()
	dir := t.TempDir()
	pages := []photoPage{
		{filepath.Join(dir, "01.png"), "image/png"},
		{filepath.Join(dir, "02.jpg"), "image/jpeg"},
	}
	for i, page := range pages {
		img := image.NewRGBA(image.Rect(0, 0, 160, 120))
		draw.Draw(img, img.Bounds(), image.NewUniform([]color.RGBA{{R: 255, A: 255}, {B: 255, A: 255}}[i]), image.Point{}, draw.Src)
		file, err := os.Create(page.path)
		must(t, err)
		var encodeErr error
		if i == 0 {
			encodeErr = png.Encode(file, img)
		} else {
			encodeErr = jpeg.Encode(file, img, nil)
		}
		closeErr := file.Close()
		must(t, encodeErr)
		must(t, closeErr)
	}
	return pages
}

// Native photo sender experiment. Cast records and acknowledges LOAD; unlike
// DLNA, its simulator does not download the media. The independent HTTP request
// below uses the Cast simulator's address and checks exactly what it could fetch.
type photoReceiver struct {
	host    string
	load    func(link, mime string, size int64)
	pause   func()
	stop    func()
	observe func() photoObservation
	peer    func() photoReceiver
	// Cast's simulator has an independently configured clip duration.
	clipDuration func()
}

// Test-only simulator observations establish the transport experiment. The
// presentation command itself obtains fresh URI and session identity from
// the receiver protocol instead of using this simulator state.
type photoObservation struct {
	link, state string
	position    float64
}

func (o photoObservation) playing() bool {
	return o.state == "PLAYING" || o.state == "PAUSED" || o.state == "PAUSED_PLAYBACK" || o.state == "BUFFERING" || o.state == "TRANSITIONING"
}

func (o photoObservation) paused() bool {
	return o.state == "PAUSED" || o.state == "PAUSED_PLAYBACK"
}

func photoDLNA(t *testing.T, f *fixture) photoReceiver { return photoDLNAOn(t, f, f.tv) }

func photoDLNAOn(t *testing.T, f *fixture, tv *dlnasim.Sim) photoReceiver {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	player, err := dlna.FindPlayer(ctx, tv.Host(), 0)
	must(t, err)
	return photoReceiver{
		host: tv.Host(),
		peer: func() photoReceiver { return photoDLNAOn(t, f, tv) },
		observe: func() photoObservation {
			state := tv.State()
			return photoObservation{state.URI, state.State, float64(state.Position)}
		},
		pause:        func() { must(t, player.Pause(ctx)) },
		clipDuration: func() {},
		load: func(link, mime string, size int64) {
			t.Helper()
			before := len(tv.State().Fetches)
			must(t, player.Load(ctx, dlna.Video{URL: link, MIME: mime, Title: "Page", Seekable: true}))
			must(t, player.Play(ctx, 5*time.Second))
			f.Within(5*time.Second, "DLNA simulator's complete page fetch", func() bool {
				fetches := tv.State().Fetches
				return len(fetches) > before && fetches[before].Done
			})
			fetch := tv.State().Fetches[before]
			if fetch.Status != 200 && fetch.Status != 206 {
				t.Errorf("DLNA page fetch status: %d", fetch.Status)
			}
			mediaEqual(t, fetch.Bytes, size)
			mediaEqual(t, tv.State().State, "PLAYING")
			if tv.State().URI != link {
				t.Error("DLNA loaded a different page")
			}
			if !strings.Contains(f.metadata(), "http-get:*:"+mime+":") {
				t.Error("DLNA protocolInfo did not name the media type")
			}
			if strings.HasPrefix(mime, "image/") && strings.Contains(f.metadata(), "object.item.videoItem") {
				t.Log("DLNA still announces a videoItem for a picture")
			}
		},
		stop: func() {
			t.Helper()
			must(t, player.Stop(ctx))
			mediaEqual(t, tv.State().State, "STOPPED")
		},
	}
}

func photoCast(t *testing.T, device *contract.Sim) photoReceiver {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	conn, err := castv2.Dial(ctx, device.Host())
	must(t, err)
	t.Cleanup(func() { must(t, conn.Close()) })
	app, err := conn.Launch(ctx, castv2.MediaReceiver)
	must(t, err)
	return photoReceiver{
		host: device.Host(),
		peer: func() photoReceiver { return photoCast(t, device) },
		observe: func() photoObservation {
			media := obj(deviceState(device)["media"])
			pos, ok := media["position"].(float64)
			if media != nil && !ok {
				t.Fatal("Cast simulator did not report the media position")
			}
			return photoObservation{text(media["content"]), text(media["state"]), pos}
		},
		pause: func() {
			_, err := conn.MediaCommand(ctx, app.TransportID, "PAUSE", nil)
			must(t, err)
		},
		clipDuration: func() { device.Set(object{"duration": 2}) },
		load: func(link, mime string, _ int64) {
			t.Helper()
			_, err := conn.Load(ctx, app, castv2.Video{URL: link, Mime: mime, Title: "Page"})
			must(t, err)
			loads := deviceLoads(device)
			media := obj(obj(loads[len(loads)-1])["media"])
			mediaEqual(t, media["contentType"], mime)
			if strings.HasPrefix(mime, "image/") {
				t.Logf("Cast LOAD picture metadata type: %v", obj(media["metadata"])["metadataType"])
			}
			if media["contentId"] != link {
				t.Error("Cast loaded a different page")
			}
			status, err := conn.MediaStatus(ctx, app.TransportID)
			must(t, err)
			mediaEqual(t, status.PlayerState, "PLAYING")
		},
		stop: func() {
			t.Helper()
			_, err := conn.MediaCommand(ctx, app.TransportID, "STOP", nil)
			must(t, err)
			mediaEqual(t, deviceState(device)["media"], nil)
		},
	}
}

func photoReceivers(t *testing.T, test func(*testing.T, *fixture, photoReceiver)) {
	t.Helper()
	t.Run("DLNA", func(t *testing.T) {
		f := newFixture(t)
		test(t, f, photoDLNA(t, f))
	})
	t.Run("Cast", func(t *testing.T) {
		f, device := newCastFixture(t)
		test(t, f, photoCast(t, device))
	})
}

func photoFetch(t *testing.T, host, link string) (int, string, []byte, error) {
	t.Helper()
	transport := mediaTransport(host)
	transport.DisableKeepAlives = true
	defer transport.CloseIdleConnections()
	client := mediaClient(transport)
	client.Timeout = 5 * time.Second
	response, err := client.Get(link)
	if err != nil {
		// The generated media URL contains a private token. Client errors
		// wrap the URL even when only the network error caused failure.
		var requestErr *url.Error
		if errors.As(err, &requestErr) {
			err = requestErr.Err
		}
		return 0, "", nil, fmt.Errorf("page fetch: %w", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	return response.StatusCode, response.Header.Get("Content-Type"), body, err
}

// For this direct probe a test origin supplies the correct picture MIME.
// The caster's normal file server still serves these extensions as video/mp4;
// this experiment does not make the simulator a substitute for a real display.
func TestPresentationNativePictures(t *testing.T) {
	photoReceivers(t, func(t *testing.T, _ *fixture, receiver photoReceiver) {
		pages := photoPages(t)
		entries := map[string]mediaPage{}
		for _, page := range pages {
			entries["/"+filepath.Base(page.path)] = mediaPage{kind: page.mime, data: mediaFileBytes(t, page.path)}
		}
		site := newMediaSite(t, entries)
		for _, index := range []int{0, 1, 0} {
			page := pages[index]
			link := site.URL + "/" + filepath.Base(page.path)
			bytes := mediaFileBytes(t, page.path)
			status, kind, got, err := photoFetch(t, receiver.host, link)
			must(t, err)
			mediaEqual(t, status, 200)
			mediaEqual(t, kind, page.mime)
			mediaEqual(t, got, bytes)
			receiver.load(link, page.mime, int64(len(bytes)))
		}
		receiver.stop()
	})
}

// This is a bounded experiment with generated images, not a product renderer.
// Two seconds of repeated frames show whether the native video protocols can
// carry a page, but cannot establish that a real TV holds the page indefinitely.
func renderPhoto(t *testing.T, f *fixture, page photoPage) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "page.mp4")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	args := []string{"-v", "error", "-nostdin", "-protocol_whitelist", "file", "-loop", "1", "-framerate", "5", "-i", page.path,
		"-t", "2", "-an", "-c:v", "libx264", "-threads", "1", "-filter_threads", "1", "-vf", "scale=in_range=auto:out_range=tv", "-color_range", "tv", "-pix_fmt", "yuv420p", "-movflags", "+faststart", path}
	base := f.mediaCommand("ffmpeg", args...)
	cmd := exec.CommandContext(ctx, base.Path, args...)
	cmd.Env = base.Env
	out, err := cmd.CombinedOutput()
	contract.Need(t, err == nil, "could not make still-video clip: "+strings.TrimSpace(string(out)))
	return path
}

// These two operations model an independent presentation owner. The probe
// has no video queue and keeps no background encoder or refresh loop.
func canShowPhoto(receiver photoReceiver, ownedLink string) bool {
	now := receiver.observe()
	if ownedLink != "" {
		return now.link == ownedLink && now.paused()
	}
	switch now.state {
	case "", "IDLE", "STOPPED", "NO_MEDIA_PRESENT":
		return true
	default:
		return false
	}
}

func stopOwnedPhoto(receiver photoReceiver, ownedLink string) bool {
	now := receiver.observe()
	if ownedLink == "" || now.link != ownedLink || !now.playing() {
		return false
	}
	receiver.stop()
	return true
}

// Observe throughout an interval longer than the generated clip. The check
// must fail if the sender does not pause, or if the receiver advances or
// replaces the page. A simulator cannot tell us that pixels remain visible.
func assertPhotoHeld(t *testing.T, receiver photoReceiver, link string) {
	t.Helper()
	initial := receiver.observe()
	if initial.link != link || !initial.paused() {
		t.Fatalf("page not held: state %s", initial.state)
	}
	end := time.Now().Add(2500 * time.Millisecond)
	for {
		now := receiver.observe()
		if now != initial {
			t.Fatalf("held page changed: %s at %g to %s at %g", initial.state, initial.position, now.state, now.position)
		}
		if time.Now().After(end) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestPresentationStillVideoTransport(t *testing.T) {
	photoReceivers(t, func(t *testing.T, f *fixture, receiver photoReceiver) {
		f.realMediaTools("ffmpeg", "ffprobe")
		var clips []string
		for _, page := range photoPages(t) {
			clip := renderPhoto(t, f, page)
			cmd := f.mediaCommand("ffprobe", "-v", "error", "-show_entries", "format=duration:stream=codec_name,width,height,pix_fmt,nb_frames", "-of", "json", clip)
			out, err := cmd.Output()
			must(t, err)
			var probe struct {
				Format  struct{ Duration string }
				Streams []struct {
					Codec         string `json:"codec_name"`
					Width, Height int
					PixFmt        string `json:"pix_fmt"`
					Frames        string `json:"nb_frames"`
				}
			}
			must(t, json.Unmarshal(out, &probe))
			duration, err := strconv.ParseFloat(probe.Format.Duration, 64)
			must(t, err)
			mediaEqual(t, duration, 2.0)
			mediaEqual(t, len(probe.Streams), 1)
			stream := probe.Streams[0]
			mediaEqual(t, []any{stream.Codec, stream.Width, stream.Height, stream.PixFmt, stream.Frames}, []any{"h264", 160, 120, "yuv420p", "10"})
			clips = append(clips, clip)
		}
		receiver.clipDuration()
		server := &beamcaster.Server{}
		base, done, err := server.Open("127.0.0.1", []string{receiver.host})
		must(t, err)
		defer done()
		var previous *beamcaster.Sent
		var previousLink string
		peer := receiver.peer()
		foreignServer := &beamcaster.Server{}
		foreignBase, foreignDone, err := foreignServer.Open("127.0.0.1", []string{peer.host})
		must(t, err)
		defer foreignDone()
		foreign := &beamcaster.Sent{File: clips[1], Cast: true}
		foreignServer.Send(foreign)
		defer foreign.Back()
		foreignLink := foreignBase + foreign.FilePath()
		foreignBytes := mediaFileBytes(t, clips[1])
		peer.load(foreignLink, "video/mp4", int64(len(foreignBytes)))
		peer.pause()
		if canShowPhoto(receiver, "") {
			t.Error("presentation would replace an occupied receiver")
		}
		if stopOwnedPhoto(receiver, "") {
			t.Error("presentation stopped a receiver it did not own")
		}
		if got := receiver.observe(); got.link != foreignLink || !got.paused() {
			t.Errorf("occupied receiver was changed: state %s", got.state)
		}
		peer.stop() // The existing viewer ends playback.
		defer func() {
			if previous != nil {
				previous.Back()
			}
		}()
		for i, index := range []int{0, 1, 0} {
			if !canShowPhoto(receiver, previousLink) {
				t.Fatal("presentation refused an idle or owned receiver")
			}
			sent := &beamcaster.Sent{File: clips[index], Cast: true}
			server.Send(sent)
			link := base + sent.FilePath()
			bytes := mediaFileBytes(t, clips[index])
			status, mime, got, err := photoFetch(t, receiver.host, link)
			must(t, err)
			mediaEqual(t, []any{status, mime}, []any{200, "video/mp4"})
			mediaEqual(t, got, bytes)
			receiver.load(link, "video/mp4", int64(len(bytes)))
			receiver.pause()
			if i == 0 {
				assertPhotoHeld(t, receiver, link)
			}
			if previous != nil {
				previous.Back()
				code, _, _, err := photoFetch(t, receiver.host, previousLink)
				must(t, err)
				mediaEqual(t, code, 404)
			}
			previous, previousLink = sent, link
			if !contract.OneLoopback() {
				// Contract simulator addresses occupy the higher ranges.
				const stranger = "127.9.8.7"
				code, _, _, err := photoFetch(t, stranger, link)
				if err == nil && code != 403 {
					t.Errorf("unselected receiver was not refused: HTTP %d", code)
				}
			}
		}
		if !stopOwnedPhoto(receiver, previousLink) {
			t.Fatal("presentation could not stop its own page")
		}
		previous.Back()
		previous = nil
		code, _, _, err := photoFetch(t, receiver.host, previousLink)
		must(t, err)
		mediaEqual(t, code, 404)

		sent := &beamcaster.Sent{File: clips[0], Cast: true}
		server.Send(sent)
		defer sent.Back()
		link := base + sent.FilePath()
		receiver.load(link, "video/mp4", int64(len(mediaFileBytes(t, clips[0]))))
		receiver.pause()
		// A new sender takes over after our page was paused.
		peer.load(foreignLink, "video/mp4", int64(len(foreignBytes)))
		peer.pause()
		if canShowPhoto(receiver, link) {
			t.Error("next page would replace a foreign load")
		}
		if stopOwnedPhoto(receiver, link) {
			t.Error("presentation stopped a foreign load")
		}
		if got := receiver.observe(); got.link != foreignLink || !got.paused() {
			t.Errorf("foreign page changed: state %s", got.state)
		}
		sent.Back()
		code, _, _, err = photoFetch(t, receiver.host, link)
		must(t, err)
		mediaEqual(t, code, 404)
		// Closing the presentation's own server must leave the other
		// sender's server and paused media alone.
		done()
		code, _, _, err = photoFetch(t, peer.host, foreignLink)
		must(t, err)
		mediaEqual(t, code, 200)
		if got := receiver.observe(); got.link != foreignLink || !got.paused() {
			t.Errorf("foreign page changed during cleanup: state %s", got.state)
		}
		peer.stop()
	})
}
