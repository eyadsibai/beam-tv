//go:build linux || darwin

package caster

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	castsim "github.com/eyadsibai/rimokon/core/internal/sim/cast"
)

// The guide uses the public beam command with an implicit play operation
// and flags after the file. Check the actual receiver effects for those forms.
func TestDocumentedBroadcastCommands(t *testing.T) {
	f := newFixture(t, "living", "bedroom")
	film := f.video("movie.mkv", nil, nil)
	both := object{"living": "playing", "bedroom": "playing"}
	f.Beam("cast", film, "--to", "living,bedroom").Want(0, "", "")
	f.groupStates(both)
	f.Beam("cast", "pause").Want(0, "", "")
	f.groupStates(object{"living": "paused", "bedroom": "paused"})
	f.Beam("cast", "resync").Want(0, "", "")
	f.groupStates(object{"living": "paused", "bedroom": "paused"})
	f.Beam("cast", "resume").Want(0, "", "")
	f.groupStates(both)

	r := f.Beam("cast", "status", "--json")
	r.Want(0, r.Out, "")
	var st object
	must(t, json.Unmarshal([]byte(r.Out), &st))
	equal(t, len(list(st["group"])), 2)

	f.Beam("cast", f.video("all.mkv", nil, nil), "--all").Want(0, "", "")
	f.until(object{"state": "playing", "title": "all.mkv"})
	f.groupStates(both)
	f.Beam("-t", "bedroom", "cast", film).Want(0, "", "")
	f.until(object{"state": "playing", "title": "movie.mkv"})
	f.Until("only the bedroom TV playing", func() bool {
		return f.tv.State().State == "STOPPED" && f.tvs["bedroom"].State().State == "PLAYING"
	})
}

// The guide's --library and --folder examples use the full ID from the
// library list, not the private stream URL or a shortened ID. The fake
// Jellyfin season has a prior episode, the chosen one, and its successor.
func TestDocumentedLibraryCommands(t *testing.T) {
	f := &mediaLibrary{fixture: newFixture(t), serverID: "jf-1"}
	episodes := make([]object, 3)
	for i, id := range []string{"e1", "e2", "e3"} {
		episode := maps.Clone(mediaMovie)
		episode["Id"], episode["Name"], episode["Type"] = id, "Episode "+id, "Episode"
		episode["SeriesName"], episode["SeasonId"], episode["ParentId"] = "Fixture show", "s1", "s1"
		episode["ParentIndexNumber"], episode["IndexNumber"] = 1, i+1
		episodes[i] = episode
	}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/Items" && strings.Contains(r.Header.Get("Authorization"), `Token="`+mediaSecret+`"`) {
			var items []object
			if r.URL.Query().Get("ParentId") == "s1" {
				items = episodes
			} else {
				for _, episode := range episodes {
					if r.URL.Query().Get("Ids") == episode["Id"] {
						items = []object{episode}
						break
					}
				}
			}
			if items != nil {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(object{"Items": items})
				return
			}
		}
		if strings.HasPrefix(r.URL.Path, "/Videos/e") && strings.HasSuffix(r.URL.Path, "/stream.mkv") &&
			strings.Contains(r.Header.Get("Authorization"), `Token="`+mediaSecret+`"`) {
			w.Header().Set("Content-Type", "video/x-matroska")
			_, _ = w.Write([]byte("the episode"))
			return
		}
		f.serve(w, r)
	}))
	t.Cleanup(f.server.Close)
	f.add()
	f.Beam("cast", "--library", "jf:m…").Want(1, "", "cast: not a library item: jf:m… (see: rimokon library search)\n")
	f.Beam("cast", "--library", "jf:m1").Want(0, "", "")
	f.until(object{"state": "playing", "src": "library:jf:m1"})
	f.Beam("cast", "--folder", "--library", "jf:e2").Want(0, "", "")
	state := f.until(object{"state": "playing", "src": "library:jf:e2"})
	queue := list(state["queue"])
	var sources []any
	for _, entry := range queue {
		sources = append(sources, obj(entry)["src"])
	}
	equal(t, sources, []any{"library:jf:e2", "library:jf:e3"})
}

// A conversion is shared among receivers using the same format. In a
// mixed broadcast, the DLNA and Cast streams have separate formats.
func TestDocumentedBroadcastFormats(t *testing.T) {
	if contract.OneLoopback() {
		t.Skip(contract.TwoSimulators)
	}
	f := newFixture(t, "living")
	device := contract.NewSim(t, func() (contract.Simulator, error) {
		return castsim.Start(castsim.Options{Host: contract.Loopback(t, castsim.CastPort, castsim.HTTPSPort, castsim.HTTPPort)})
	})
	f.Home = f.With("NO_PROXY="+device.Host(), "no_proxy="+device.Host())
	f.configure(tvConfig{"living", "dlna", f.tv.Host()}, tvConfig{"den", "chromecast", device.Host()})
	f.Beam("cast", f.video("movie.avi", nil, aviProbe()), "--all").Want(0, "", "")
	group := f.groupStates(object{"living": "playing", "den": "playing"})
	equal(t, group["living"]["mode"], "stream")
	equal(t, group["den"]["mode"], "stream")
	loads := deviceLoads(device)
	equal(t, len(loads), 1)
	castURL := text(obj(obj(loads[0])["media"])["contentId"])
	if castURL == f.tv.State().URI || castURL == "" {
		t.Fatal("a mixed broadcast did not publish its two distinct stream formats")
	}
	// The Cast simulator captures the URL; fetch it from the sealed
	// computer to exercise the separate transcoder as the receiver would.
	code, _, body := f.mediaRequest(mediaPath(t, castURL), "127.0.0.1", "GET", 0)
	equal(t, code, 200)
	equal(t, len(body), streamBytes)
	f.Until("both conversions to start", func() bool { return len(f.toolRuns("ffmpeg")) >= 2 })
	equal(t, len(f.toolRuns("ffmpeg")), 2)
}

// The stdin example uses the same queue as the positional form. Keep the
// source as an input line to Beam, so the CLI never needs it as an argument.
func TestDocumentedQueueStdinCommands(t *testing.T) {
	f := newFixture(t)
	first := f.video("first.mp4", nil, nil)
	second := f.video("second.mp4", nil, nil)
	f.Input(first+"\n").Beam("cast", "--stdin").Want(0, "", "")
	f.until(object{"state": "playing", "title": "first.mp4"})
	f.Input(second+"\n").Run("cast", "add", "--stdin").Want(0, "", "")
	f.Beam("cast", "next").Want(0, "", "")
	f.until(object{"state": "playing", "title": "second.mp4"})
	f.Beam("cast", "stop").Want(0, "", "")
	f.until(object{"state": "stopped"})
	f.Input(first+"\n").Run("cast", "play", "--stdin").Want(0, "", "")
	f.until(object{"state": "playing", "title": "first.mp4"})
	f.Beam("cast", "--transcode", first).Want(0, "", "")
	f.until(object{"state": "playing", "title": "first.mp4", "mode": "stream"})
}

// A link entered at the terminal can be a positional argument; the stdin
// form is available for the same command when it contains a private token.
func TestDocumentedCastLinkCommands(t *testing.T) {
	f := newMediaLinks(t)
	f.setPlan(object{"link": object{
		"title": "Fixture link", "duration": 100, "vcodec": "avc1.64", "acodec": "mp4a.40.2",
		"url": f.web.URL + "/media.mp4?token=" + mediaSecret,
	}})
	f.Beam("cast", f.web.URL+"/watch").Want(0, "", "")
	f.until(object{"state": "playing", "title": "Fixture link", "kind": "url"})
	f.Input(f.link+"\n").Beam("cast", "--stdin").Want(0, "", "")
	f.Until("the second link to play", func() bool {
		state := f.status()
		return state["state"] == "playing" && state["src"] == f.link && len(f.toolRuns("yt-dlp")) >= 2
	})
	runs := f.toolRuns("yt-dlp")
	equal(t, len(runs), 2)
	if runs[0]["stdin"] != f.web.URL+"/watch\n" || runs[1]["stdin"] != f.link+"\n" {
		t.Fatal("the documented link commands did not preserve the resolver input")
	}
	for _, run := range runs {
		if strings.Contains(strings.Join(mediaArgs(t, run), " "), mediaSecret) {
			t.Fatal("the private link reached the resolver's arguments")
		}
	}
}
