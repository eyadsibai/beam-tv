//go:build linux || darwin

package caster

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	dlnasim "github.com/eyadsibai/rimokon/core/internal/sim/dlna"
)

// The pages are turned by another command too: a key binding, or the phone's page.
func TestPresentCLIOtherCommandsTurnThePages(t *testing.T) {
	f := newFixture(t)
	f.realMediaTools("ffmpeg", "ffprobe")
	f.Beam("present", "status").Want(0, "no presentation is running\n", "")
	f.Beam("present", "status", "--json").Want(0, "{}\n", "")
	if r := f.Beam("present", "next"); r.Code != 1 || !strings.Contains(r.Err, "no presentation is running") {
		t.Errorf("next with nothing presented: exit %d, %q", r.Code, r.Err)
	}
	dir := filepath.Dir(photoPages(t)[0].path)
	p := f.Start("present", "living", dir)
	presentPage(t, f, p, "Page 1/2")
	f.Beam("present", "status", "--json").Want(0, `{"page":1,"pages":2,"tvs":["living"]}`+"\n", "")
	f.Beam("present", "next").Want(0, "Page 2/2\n", "") // said once the TV shows it
	mediaEqual(t, f.tv.State().State, "PAUSED_PLAYBACK")
	assertPhotoColor(t, f, shownClip(t, f), false)
	f.Beam("present", "next").Want(0, "Last page\n", "")
	f.Beam("present", "1").Want(0, "Page 1/2\n", "")
	f.Beam("present", "7").Want(0, "There are 2 pages\n", "")
	// What else casts from here says what's in its way, and at once
	began := time.Now()
	f.Beam("cast", "status")
	if took := time.Since(began); took > 4*time.Second {
		t.Errorf("cast status took %v during a presentation", took)
	}
	for _, args := range [][]string{{"cast", "play", filepath.Join(dir, "01.png")}, {"present", "living", dir}} {
		if r := f.Beam(args...); r.Code != 1 || !strings.Contains(r.Err, "present stop") {
			t.Errorf("%v during a presentation: exit %d, %q", args[:2], r.Code, r.Err)
		}
	}
	f.configure(tvConfig{"living", "dlna", f.tv.Host()}, tvConfig{"bed", "dlna", "127.0.0.99"})
	for _, ends := range [][2]string{{"living", "bed"}, {"bed", "living"}} {
		if r := f.Beam("-t", "="+ends[0], "move", "="+ends[1]); r.Code != 1 || !strings.Contains(r.Err, "living shows a presentation; end it with: rimokon present stop") {
			t.Errorf("a move from %s during a presentation: exit %d, %q", ends[0], r.Code, r.Err)
		}
	}
	f.Beam("present", "stop").Want(0, "", "")
	mediaEqual(t, f.tv.State().State, "STOPPED") // by the time stop has ended
	if r := p.Wait(); r.Code != 0 || r.Err != "" {
		t.Fatalf("after stop: exit %d, %q", r.Code, r.Err)
	}
	presentGone(t, f)
	if _, err := os.Stat(f.Path("run/cast/present.sock")); !os.IsNotExist(err) {
		t.Error("the presentation's socket was left behind")
	}
}

// One that was killed leaves its socket: the next one takes its place.
func TestPresentCLIAfterOneThatWasKilled(t *testing.T) {
	f := newFixture(t)
	f.realMediaTools("ffmpeg", "ffprobe")
	dir := filepath.Dir(photoPages(t)[0].path)
	must(t, os.MkdirAll(f.Path("run/cast"), 0o700))
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: f.Path("run/cast/present.sock"), Net: "unix"})
	must(t, err)
	l.SetUnlinkOnClose(false)
	l.Close()
	f.Beam("present", "status").Want(0, "no presentation is running\n", "")
	p := f.Start("present", "living", dir)
	presentPage(t, f, p, "Page 1/2")
	f.Beam("present", "stop").Want(0, "", "")
	p.Wait()
}

// Several TVs show the same page. One that somebody puts something else on is left to them, and the
// others go on.
func TestPresentCLISeveralTVs(t *testing.T) {
	if contract.OneLoopback() {
		t.Skip("two TVs need two addresses")
	}
	f := newFixture(t, "living", "bedroom")
	f.realMediaTools("ffmpeg", "ffprobe")
	bedroom := f.tvs["bedroom"]
	p := f.Start("present", "living,bedroom", filepath.Dir(photoPages(t)[0].path))
	presentPage(t, f, p, "Page 1/2")
	for _, tv := range []*dlnasim.Sim{f.tv, bedroom} {
		state := tv.State()
		mediaEqual(t, state.State, "PAUSED_PLAYBACK")
		code, _, b, err := photoFetch(t, tv.Host(), state.URI)
		must(t, err)
		mediaEqual(t, code, 200)
		assertPhotoColor(t, f, b, true)
	}
	if f.tv.State().URI == bedroom.State().URI {
		t.Error("both TVs have the same private link")
	}
	other, release := presentForeign(t, f, photoDLNAOn(t, f, bedroom))
	defer release()
	f.Beam("present", "next").Want(0, "Page 2/2\n", "")
	if !strings.Contains(p.Out(), "bedroom: another video or app replaced the presentation") {
		t.Errorf("said %q", p.Out())
	}
	f.Beam("present", "status", "--json").Want(0, `{"page":2,"pages":2,"tvs":["living"]}`+"\n", "")
	assertPhotoRefused(t, bedroom.Host(), f.tv.State().URI) // nothing of ours is for that TV any more
	f.Beam("present", "stop").Want(0, "", "")
	if r := p.Wait(); r.Code != 0 || r.Err != "" {
		t.Errorf("exit %d, %q", r.Code, r.Err)
	}
	mediaEqual(t, bedroom.State().URI, other)
	mediaEqual(t, bedroom.State().State, "PAUSED_PLAYBACK")
	mediaEqual(t, f.tv.State().State, "STOPPED")
	presentGone(t, f)
}

// At the start they all have to show it: who planned for two TVs is told, and none is left with a page.
func TestPresentCLISeveralTVsStartTogether(t *testing.T) {
	if contract.OneLoopback() {
		t.Skip("two TVs need two addresses")
	}
	f := newFixture(t, "living", "bedroom")
	f.realMediaTools("ffmpeg", "ffprobe")
	_, release := presentForeign(t, f, photoDLNAOn(t, f, f.tvs["bedroom"]))
	defer release()
	dir := filepath.Dir(photoPages(t)[0].path)
	r := f.Beam("present", "living,bedroom", dir)
	if r.Code != 1 || !strings.Contains(r.Err, "bedroom: ") || !strings.Contains(r.Err, "occupied") {
		t.Errorf("exit %d, %q", r.Code, r.Err)
	}
	mediaEqual(t, f.tvs["bedroom"].State().State, "PAUSED_PLAYBACK")
	if state := f.tv.State().State; state != "STOPPED" && state != "NO_MEDIA_PRESENT" {
		t.Errorf("the living room was left %s", state)
	}
	for _, names := range []string{"living,living", "living,", "living,nobody"} {
		if r := f.Beam("present", names, dir); r.Code == 0 {
			t.Errorf("%q was taken", names)
		}
	}
	presentGone(t, f)
}

// A page that can't be drawn is said, and the others are still there.
func TestPresentCLIAPageThatCannotBeDrawn(t *testing.T) {
	f := newFixture(t)
	f.realMediaTools("ffmpeg", "ffprobe")
	f.documentTools(3)
	draw := f.read("bin/pdftoppm")
	f.File("bin/pdftoppm", strings.Replace(draw, "\n", "\n[ \"$2\" = 2 ] && exit 1\n", 1), 0o755)
	p := f.Start("present", "living", f.document("a.pdf", "%PDF-1.7"))
	presentPage(t, f, p, "Page 1/3")
	f.Beam("present", "next").Want(0, "couldn't draw page 2 of the document\n", "")
	f.Beam("present", "3").Want(0, "Page 3/3\n", "")
	f.Beam("present", "stop").Want(0, "", "")
	if r := p.Wait(); r.Code != 0 {
		t.Errorf("exit %d, %q", r.Code, r.Err)
	}
}
