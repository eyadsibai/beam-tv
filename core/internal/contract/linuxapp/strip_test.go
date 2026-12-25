//go:build linux

package linuxapp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// The remote's strip follows what's on the TV, as `status --remote-controls` says it (#264).

const (
	searchKey = "Search YouTube"
	inputsKey = "Show another of the TV's inputs"
)

// stripStatus is a status with this app on the TV, and the strip's one control for it ("" for none).
func stripStatus(t *testing.T, tv, app, mode, control string, volume int) string {
	t.Helper()
	var status map[string]any
	if err := json.Unmarshal([]byte(fakeStatus), &status); err != nil {
		t.Fatal(err)
	}
	on := status["tv"].(map[string]any)
	on["id"], on["app"], on["volume"] = tv, app, volume
	delete(on, "app_builtin")
	status["tvs"] = []any{map[string]any{"id": "living_room", "kind": "lg"}, map[string]any{"id": "den", "kind": "lg"}}
	controls := []any{}
	if control != "" {
		controls = append(controls, map[string]any{"action": control, "enabled": true})
	}
	status["contextual"] = map[string]any{"mode": mode, "target": tv, "route": "tv", "controls": controls}
	text, err := json.Marshal(status)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

func youTubeOn(t *testing.T, volume int) string {
	return stripStatus(t, "living_room", "youtube.leanback.v4", "youtube", "search_youtube", volume)
}

func inputOn(t *testing.T, id string, volume int) string {
	return stripStatus(t, "living_room", "com.webos.app."+id, "hdmi", "inputs", volume)
}

func netflixOn(t *testing.T, volume int) string {
	return stripStatus(t, "living_room", "netflix", "basic", "", volume)
}

// put gives a file these words, whole at once.
func (s *controls) put(name, text string) {
	s.t.Helper()
	s.write("new", text, 0600)
	if err := os.Rename(filepath.Join(s.home, "new"), filepath.Join(s.home, name)); err != nil {
		s.t.Fatal(err)
	}
}

// now has beam say this of the TV from here on, and the app ask.
func (s *controls) now(status string) {
	s.t.Helper()
	s.put("status-living_room.json", status)
	if s.proc != nil {
		s.call("testAsk")
	}
}

func (s *controls) gone(names ...string) {
	s.t.Helper()
	for _, name := range names {
		if err := os.Remove(filepath.Join(s.home, name)); err != nil {
			s.t.Fatal(err)
		}
	}
}

func (s *controls) there(name string) {
	s.t.Helper()
	s.until(name, func() bool { _, err := os.Stat(filepath.Join(s.home, name)); return err == nil })
}

func (l looked) key(tip string) bool {
	return slices.ContainsFunc(l.Keys, func(k lookedKey) bool { return k.Tip == tip })
}

// stays is an error unless every key that was there is still where it was, but for these.
func (l looked) stays(t *testing.T, what string, before looked) {
	t.Helper()
	for _, k := range before.Keys {
		if !slices.Contains(l.Keys, k) {
			t.Errorf("%s: the key %q moved from %+v; the keys are now %+v", what, k.Tip, k, l.Keys)
		}
	}
	if !reflect.DeepEqual(l.Groups, before.Groups) {
		t.Errorf("%s: the strip went from %v to %v", what, before.Groups, l.Groups)
	}
}

// strip is a remote on the living room's TV, with Netflix on it.
func strip(t *testing.T, env ...string) *controls {
	t.Helper()
	s := controlsOn(t, netflixOn(t, 12), env...)
	s.now(netflixOn(t, 12))
	return s
}

func (s *controls) remote(what string, want func(looked) bool) looked {
	s.t.Helper()
	return s.sees("remote", what, func(l looked) bool {
		return len(l.Keys) > 0 && l.Keys[0].Width > 0 && slices.Contains(l.Buttons, "Netflix") && want(l)
	})
}

// An answer that was asked for before this app opened another one, or while it did, says what was on
// then: the buttons for that don't come back with it.
func TestALateAnswerDoesntBringTheOldButtonsBack(t *testing.T) {
	s := strip(t)
	s.now(youTubeOn(t, 13))
	s.remote("YouTube's search", func(l looked) bool { return l.key(searchKey) && l.text("13") })
	hold := func() {
		t.Helper()
		s.write("hold-status-living_room", "", 0600)
		s.call("testAsk")
		s.there("status-started-living_room")
		s.gone("hold-status-living_room")
	}
	release := func(volume string) {
		t.Helper()
		s.write("release-status-living_room", "", 0600)
		s.remote("the late answer's volume", func(l looked) bool {
			if l.text(volume) && l.key(searchKey) {
				t.Fatalf("with a late answer the search is back: %+v", l)
			}
			return l.text(volume)
		})
		s.gone("release-status-living_room", "status-started-living_room")
	}

	hold() // asked before Netflix was opened
	s.write("hold-actions", "", 0600)
	s.one("testPress", "remote", "Netflix")
	s.there("action-started")
	s.remote("no search once another app opens", func(l looked) bool { return !l.key(searchKey) })
	s.put("status-living_room.json", youTubeOn(t, 14))
	release("14")
	s.now(youTubeOn(t, 17)) // asked and answered while it opened
	s.remote("no search while the other app opens", func(l looked) bool { return l.text("17") && !l.key(searchKey) })

	hold() // asked while it opened, answered later
	s.put("status-living_room.json", youTubeOn(t, 15))
	s.write("release-action", "", 0600)
	s.there("action-done")
	s.waitFor("the action's end", func(state appState) bool { return !state.PendingActions })
	release("15")

	s.now(youTubeOn(t, 16)) // it didn't leave YouTube after all
	s.remote("the search again, from a new answer", func(l looked) bool { return l.key(searchKey) && l.text("16") })
	s.quit()
}

// Another input is another source: the list that was open goes with the one before, and so does an
// answer to the press before.
func TestAnotherInputClosesTheList(t *testing.T) {
	s := strip(t)
	s.now(inputOn(t, "hdmi1", 13))
	s.remote("the inputs' key", func(l looked) bool { return l.key(inputsKey) })
	s.one("testPress", "remote", inputsKey)
	s.remote("the list", func(l looked) bool { return slices.Contains(l.Buttons, "Game Console") })
	s.now(inputOn(t, "hdmi2", 14))
	s.remote("no list on another input", func(l looked) bool {
		return l.text("14") && l.key(inputsKey) && !slices.Contains(l.Buttons, "Game Console")
	})
	s.write("hold-inputs", "", 0600)
	s.one("testPress", "remote", inputsKey)
	s.now(inputOn(t, "hdmi1", 15))
	s.remote("the first input again", func(l looked) bool { return l.text("15") })
	s.gone("hold-inputs")
	s.now(inputOn(t, "hdmi1", 16))
	s.remote("no late list", func(l looked) bool {
		if slices.Contains(l.Buttons, "Game Console") {
			t.Fatalf("a late list came: %v", l.Buttons)
		}
		return l.text("16")
	})
	s.quit()
}

// YouTube has its search in the strip and an HDMI input has the inputs; the other keys stay where they
// are, and so does the strip.
func TestTheStripHasTheKeyForWhatsOn(t *testing.T) {
	s := strip(t)
	before := s.remote("the basic strip", func(l looked) bool { return !l.key(searchKey) && !l.key(inputsKey) })

	s.now(youTubeOn(t, 13))
	on := s.remote("YouTube's search", func(l looked) bool { return l.key(searchKey) })
	on.stays(t, "on YouTube", before)
	if on.key(inputsKey) || len(on.Keys) != len(before.Keys)+1 {
		t.Errorf("on YouTube the keys are %+v", on.Keys)
	}
	s.one("testPress", "remote", searchKey)
	s.remote("the box to search in", func(l looked) bool { return l.Typing })

	s.now(inputOn(t, "hdmi1", 14))
	on = s.remote("the inputs' key", func(l looked) bool { return l.key(inputsKey) && !l.key(searchKey) })
	on.stays(t, "on an input", before)

	s.now(netflixOn(t, 15))
	s.remote("the basic strip again", func(l looked) bool { return !l.key(searchKey) && !l.key(inputsKey) }).stays(t, "on Netflix", before)
	s.quit()
}

// What YouTube plays shows without moving a key. It isn't what's on once the TV shows an input.
func TestWhatPlaysMovesNoKey(t *testing.T) {
	s := strip(t)
	s.now(youTubeOn(t, 13))
	before := s.remote("YouTube's search", func(l looked) bool { return l.key(searchKey) })
	title := func(l looked) bool { return strings.Contains(strings.Join(l.Texts, "\n"), "A ferry crosses the sea") }
	s.says("tv", `{"playing":{"app":"YouTube","title":"A ferry crosses the sea","channel":"Boats","state":"playing","position":61,"duration":601}}`)
	s.remote("what plays", title).stays(t, "while a video plays", before)
	s.now(inputOn(t, "hdmi1", 14))
	s.remote("no video on an input", func(l looked) bool { return l.key(inputsKey) && !title(l) })
	s.quit()
}

const boats = `"queue":[{"title":"Harbour","src":"/v/a.mkv"},{"title":"Boats","src":"/v/b.mkv"},{"title":"Rain","src":"/v/c.mkv"}],"index":1,"title":"Boats","src":"/v/b.mkv","position":61,"duration":601,"subtitles":true`

// A cast shows in the Remote tab: its title, its place in the queue, its subtitles and where it is. No
// key moves for it, and what YouTube played before it isn't what's on.
func TestACastShowsInTheRemote(t *testing.T) {
	s := strip(t)
	before := s.remote("the basic strip", func(l looked) bool { return !l.text("Boats") })
	s.says("tv", `{"playing":{"app":"YouTube","title":"A ferry crosses the sea","state":"playing","position":61,"duration":300}}`)
	s.remote("YouTube's video", func(l looked) bool { return slices.Contains(l.Bars, 300) })
	s.says("cast", `{"state":"playing","tv":"living_room",`+boats+`}`)
	on := s.remote("the cast", func(l looked) bool {
		return l.text("Boats") && l.text("Playing on the TV · 2 of 3 · subtitles") && l.text("1:01") && slices.Contains(l.Bars, 601)
	})
	on.stays(t, "while casting", before)
	if slices.Contains(on.Bars, 300) {
		t.Error("YouTube's bar is still there beside the cast's")
	}
	s.one("testPress", "remote", "Next in the queue")
	s.one("testDrag", "remote", "601", "120", "release")
	requireCalls(t, s.smoke, "beam -t =living_room cast next", "beam -t =living_room cast seek 120")

	s.says("cast", `{"state":"playing","tv":"living_room","live":true,"queue":[{"title":"Radio"}],"index":0,"title":"Radio","position":61,"duration":0}`)
	s.remote("a radio station", func(l looked) bool { return l.text("Radio") && l.text("Playing on the TV · live") })
	s.says("cast", `{"state":"idle","queue":[],"index":-1,"position":0,"duration":0}`)
	s.remote("no cast", func(l looked) bool { return !l.text("Radio") }).stays(t, "after the cast", before)
	s.quit()
}

// A cast on another TV than the remote's says which, as the phone page does, and its buttons name
// that TV.
func TestACastOnAnotherTVSaysWhich(t *testing.T) {
	for _, tc := range []struct{ lang, playing, paused, failed string }{
		{"en", "Casting on den · 2 of 3 · subtitles", "Casting on den · Paused · 2 of 3 · subtitles", "den · The TV can't play this · 2 of 3 · subtitles"},
		{"ar", "البث على \u2068den\u2069 · 2 من 3 · ترجمة", "البث على \u2068den\u2069 · متوقف مؤقتًا · 2 من 3 · ترجمة", "\u2068den\u2069 · \u2068The TV can't play this\u2069 · 2 من 3 · ترجمة"},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			words := appWords(t, tc.lang)
			s := strip(t, "LANGUAGE="+tc.lang)
			s.says("tv", `{"playing":{"app":"YouTube","title":"A ferry crosses the sea","state":"paused","position":61,"duration":300}}`)
			s.says("cast", `{"state":"playing","tv":"den",`+boats+`}`)
			s.remote("the other TV's name, and this one's video", func(l looked) bool {
				return l.text(tc.playing) && slices.Contains(l.Bars, 300) && !slices.Contains(l.Bars, 601)
			})
			s.one("testPress", "remote", words["remote.cast.next"].(string))
			s.one("testPress", "remote", words["remote.cast.pause"].(string))
			s.one("testPress", "remote", words["remote.cast.stop"].(string))
			requireCalls(t, s.smoke, "beam -t =den cast next", "beam -t =den cast toggle", "beam -t =den cast stop")
			s.says("cast", `{"state":"paused","tv":"den",`+boats+`}`)
			s.remote("the pause there", func(l looked) bool { return l.text(tc.paused) })
			s.says("cast", `{"state":"error","tv":"den","message":"The TV can't play this",`+boats+`}`)
			s.remote("the failure there", func(l looked) bool { return l.text(tc.failed) })
			s.one("testPress", "remote", words["remote.tab.cast"].(string))
			s.says("cast", `{"state":"playing","tv":"den",`+boats+`}`)
			s.sees("remote", "the other TV's name in the Cast tab", func(l looked) bool { return l.text(tc.playing) && slices.Contains(l.Bars, 601) })
			s.one("testDrag", "remote", "601", "120", "release")
			requireCalls(t, s.smoke, "beam -t =den cast seek 120")
			s.quit()
		})
	}
}

// A title stands at the side the window begins at, whatever language it's in: at the right in Arabic,
// over the line that says how it plays. YouTube's has its mark in the same line, and that comes first.
func TestATitleStandsWhereTheWindowBegins(t *testing.T) {
	for lang, right := range map[string]bool{"en": false, "ar": true} {
		t.Run(lang, func(t *testing.T) {
			s := strip(t, "LANGUAGE="+lang)
			at := func(surface, title string) {
				t.Helper()
				l := s.sees(surface, title, func(l looked) bool { return l.text(title) })
				if slices.Contains(l.Rights, title) != right {
					t.Errorf("%s: %q is at the right: %v", surface, title, !right)
				}
			}
			s.says("tv", `{"playing":{"app":"YouTube","title":"A ferry crosses the sea","channel":"Boats","state":"playing","position":61,"duration":300}}`)
			video := "󰐊  A ferry crosses the sea · Boats"
			if right {
				video = "\u200f\u2068󰐊\u2069  \u2068A ferry crosses the sea\u2069 · \u2068Boats\u2069"
			}
			at("remote", video)
			// The mark counts as a Latin letter for Qt, and would turn a line that ends in a number around
			s.says("tv", `{"playing":{"app":"YouTube","title":"A ferry crosses the sea","state":"paused","position":61,"duration":0}}`)
			paused := "󰏤  A ferry crosses the sea · 1:01"
			if right {
				paused = "\u200f\u2068󰏤\u2069  \u2068A ferry crosses the sea\u2069 · 1:01"
			}
			at("remote", paused)
			s.says("cast", `{"state":"playing",`+boats+`}`)
			const cast = "Boats"
			at("remote", cast)
			at("cast", cast)
			at("cast", "Harbour") // in the queue
			file := "Videos · 1 MB"
			if right {
				file = "\u200f\u2068Videos\u2069 · \u20681 MB\u2069"
			}
			at("cast", file) // under a video's name
			s.quit()
		})
	}
}

// Saved shows share the favourite row, but opening one is a change of
// source. A status from while it opens can't restore the previous keys.
func TestShowButtonsChangeTheSourceAndKeepTheRestOfTheRemoteStill(t *testing.T) {
	for _, lang := range []string{"en", "ar"} {
		t.Run(lang, func(t *testing.T) {
			const apps = `{"checked":true,"apps":[{"id":"netflix","label":"Netflix","available":true}]`
			const saved = `,"shows":[{"name":"family_night","service":"Netflix","app_only":true},{"name":"news","service":"Netflix","app_only":false},{"name":"سهرة_العائلة_في_نهاية_الأسبوع_بعد_العشاء","service":"Shahid","app_only":true}]}`
			s := strip(t, "LANGUAGE="+lang)
			s.remote("favourites before saving", func(l looked) bool { return l.text("12") })
			// Wait for the GridLayout to have laid out its children after the model change.
			s.now(netflixOn(t, 13))
			before := s.remote("the favourites once laid out", func(l looked) bool { return l.text("13") })
			s.put("apps.json", apps+saved)
			s.call("testRefreshApps")
			s.remote("the two shows from one service", func(l looked) bool {
				return slices.Contains(l.Buttons, "family night") && slices.Contains(l.Buttons, "news") && slices.Contains(l.Buttons, "سهرة العائلة في نهاية الأسبوع بعد العشاء")
			})
			s.now(netflixOn(t, 14))
			after := s.remote("the show buttons once laid out", func(l looked) bool { return l.text("14") && slices.Contains(l.Buttons, "news") })
			after.stays(t, "adding three shows", before)
			if strings.Contains(strings.Join(after.Buttons, " "), "app only") {
				t.Fatal("a mark on every button")
			}
			s.now(youTubeOn(t, 12))
			if lang == "en" {
				s.remote("YouTube's strip", func(l looked) bool { return l.key(searchKey) })
			}
			s.write("hold-actions", "", 0600)
			s.one("testPress", "remote", "family night")
			requireCalls(t, s.smoke, "beam -t =living_room show family_night")
			s.there("action-started")
			s.now(youTubeOn(t, 15))
			s.remote("opening removes the stale strip", func(l looked) bool { return l.text("15") && !l.key(searchKey) })
			s.write("release-action", "", 0600)
			s.waitFor("the end of the command", func(st appState) bool { return !st.PendingActions })
			want := appWords(t, lang)["service.action.appOnly"].(string)
			notice := strings.Replace(want, "%1", "Netflix", 1)
			s.remote("one notice about the app", func(l looked) bool { return slices.Contains(l.Texts, notice) })
			s.one("testPress", "remote", "news")
			requireCalls(t, s.smoke, "beam -t =living_room show news")
			s.put("apps.json", apps+"}")
			s.call("testRefreshApps")
			s.remote("the last show is gone", func(l looked) bool {
				return !slices.Contains(l.Buttons, "family night") && !slices.Contains(l.Buttons, "news")
			}).stays(t, "removing the shows", before)
			s.quit()
		})
	}
}

// A fifth or ninth button takes a new row from the touchpad. The fourth
// favourite is still one tap away, even in the smallest remote.
func TestShowsWhenEveryFavouriteSlotIsFull(t *testing.T) {
	for _, lang := range []string{"en", "ar"} {
		t.Run(lang, func(t *testing.T) {
			s := strip(t, "LANGUAGE="+lang)
			s.call("testSmallRemote")
			const four = `{"checked":true,"apps":[
				{"id":"netflix","label":"Netflix","available":true},
				{"id":"amazon","label":"Prime","available":true},
				{"id":"plex","label":"Plex","available":true},
				{"id":"youtube","label":"YouTube","available":true}]`
			s.put("apps.json", four+"}")
			s.call("testRefreshApps")
			before := s.remote("all four apps at minimum size", func(l looked) bool {
				return len(l.Launchers) == 4 && l.Launchers["YouTube"].Y > 0 &&
					l.Power.Width > 0 && l.Pad.Width > 0 && l.Pad.Width < 400
			})
			shows := []string{"news", "family night", "series", "sport", "سهرة العائلة في نهاية الأسبوع بعد العشاء"}
			pad := before.Pad.Height
			for _, count := range []int{1, 5} {
				var entries []string
				for _, name := range shows[:count] {
					entries = append(entries, `{"name":"`+strings.ReplaceAll(name, " ", "_")+`","service":"Netflix","app_only":false}`)
				}
				s.put("apps.json", four+`,"shows":[`+strings.Join(entries, ",")+"]}")
				s.call("testRefreshApps")
				after := s.remote("all the app and show buttons", func(l looked) bool {
					return l.Launchers[shows[count-1]].Y > 0
				})
				after.stays(t, "adding show rows", before)
				if after.Power != before.Power {
					t.Errorf("power moved from %v to %v", before.Power, after.Power)
				}
				if after.Pad.Height < 48 || after.Pad.Height >= pad {
					t.Errorf("the pad went from %v to %v with %d shows", pad, after.Pad.Height, count)
				}
				pad = after.Pad.Height
				for _, name := range append([]string{"Netflix", "Prime", "Plex", "YouTube"}, shows[:count]...) {
					b := after.Launchers[name]
					if b.Width <= 0 || b.Height != before.Launchers["Netflix"].Height ||
						b.Y < after.Pad.Y+after.Pad.Height || b.X < after.Pad.X || b.X+b.Width > after.Pad.X+after.Pad.Width {
						t.Errorf("%q not fully visible at minimum size: %+v (pad %+v)", name, b, after.Pad)
					}
					for _, key := range after.Keys {
						if key.Y < b.Y+b.Height {
							t.Errorf("%q at %+v overlaps the keys: %+v", name, b, key)
						}
					}
					for other, slot := range after.Launchers {
						if name != other && b.X < slot.X+slot.Width && slot.X < b.X+b.Width &&
							b.Y < slot.Y+slot.Height && slot.Y < b.Y+b.Height {
							t.Errorf("%q overlaps %q: %v, %v", name, other, b, slot)
						}
					}
				}
			}
			s.quit()
		})
	}
}
