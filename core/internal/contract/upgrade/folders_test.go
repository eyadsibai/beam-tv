//go:build linux

package upgrade

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// jellyfin is a media server that takes one key.
func jellyfin(t *testing.T) *httptest.Server {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if !strings.Contains(r.Header.Get("Authorization")+r.Header.Get("X-Emby-Token")+r.URL.RawQuery, "the-key") {
			w.WriteHeader(401)
			return
		}
		fmt.Fprint(w, `{"Items":[{"Id":"m1","Name":"Dune","Type":"Movie","RunTimeTicks":36000000000,"UserData":{}}],"TotalRecordCount":1}`)
	}))
	t.Cleanup(s.Close)
	return s
}

// lived is a living room that the old program has been used in for a while: everything it keeps
// has something in it, written by itself where a command does that.
func lived(t *testing.T) *room {
	t.Helper()
	r := living(t)
	js := jellyfin(t)
	r.write("config/beam/config.toml", r.read("config/beam/config.toml")+
		"[library.films]\nkind = 'jellyfin'\nurl = '"+js.URL+"'\nuser = 'u1'\nserver = 'jf-1'\n")
	r.write("config/beam/keys/library/films.token", `{"url": "`+js.URL+`", "token": "the-key"}`+"\n")
	r.write("config/beam/keys/living.lg-devmode-token", "a-token\n")
	r.ok("beam", "library", "list")
	r.ok("beam", "use", "bed")
	r.ok("beam", "use", "living")
	r.startFilm()
	r.ok("beam", "cast", "seek", "20:00")
	r.Until("the jump", func() bool { return r.at() >= 1200 })
	r.saved(film, 1195)
	r.ok("beam", "cast", "quit")
	ph := r.web("beam")
	ph.stop()
	r.write("cache/beam/thumbs/a.jpg", "a picture")
	return r
}

// sums is every file under the folder, by its path in it. The log is written all the time.
func (p *place) sums(folder string) map[string]string {
	p.t.Helper()
	root, err := filepath.EvalSymlinks(p.Path(folder))
	must(p.t, err)
	all := map[string]string{}
	must(p.t, filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() || strings.HasPrefix(e.Name(), "beam.log") {
			return err
		}
		st, err := e.Info()
		if err != nil {
			return err
		}
		b, _ := os.ReadFile(path)
		rel, _ := filepath.Rel(root, path)
		all[rel] = fmt.Sprintf("%o %x", st.Mode().Perm(), sha256.Sum256(b))
		return nil
	}))
	return all
}

func (p *place) same(when string, was, now map[string]string) {
	p.t.Helper()
	for name, sum := range was {
		if now[name] != sum {
			p.t.Errorf("%s: %s was %s, is %q", when, name, sum[:12], now[name])
		}
	}
	for name := range now {
		if _, had := was[name]; !had {
			p.t.Logf("%s: %s is new", when, name)
		}
	}
}

// everything is there for a program: by what its commands show.
func (r *room) everything(name, when string) {
	r.t.Helper()
	contains(r.t, r.ok(name, "tvs"), "living", "bed")
	contains(r.t, r.ok(name, "scenes"), "quiet")
	contains(r.t, r.ok(name, "library", "list"), "films")
	contains(r.t, r.ok(name, "library", "search", "dune"), "Dune")
	r.ok(name, "quiet")
	if v := r.state().Volume; v != 5 {
		r.t.Errorf("%s: the scene left the volume at %d", when, v)
	}
	r.ok(name, "vol", "12")
	var film object
	for _, v := range r.videos() {
		if strings.HasSuffix(fmt.Sprint(v["path"]), "/"+"film.mp4") {
			film = v
		}
	}
	if at, _ := film["position"].(float64); at < 1195 {
		r.t.Errorf("%s: the film's place: %v", when, film)
	}
	r.notAskedAgain()
}

// leftAt is where a film was left, as the caster keeps it.
func (r *room) leftAt(film string) float64 {
	var all map[string]struct{ Pos float64 }
	b, err := os.ReadFile(r.Path("state/cast/positions.json"))
	if err != nil {
		return 0
	}
	must(r.t, json.Unmarshal(b, &all))
	return all[r.Path(film)].Pos
}

func (r *room) saved(film string, at float64) {
	r.t.Helper()
	r.Within(40*time.Second, "the film's place to be saved", func() bool { return r.leftAt(film) >= at })
}

// videos is cast videos: the local ones with a saved place.
func (r *room) videos() (all []object) {
	r.t.Helper()
	out := r.ok("cast", "videos")
	var one object
	if json.Unmarshal([]byte(out), &all) == nil {
		return all
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if json.Unmarshal([]byte(line), &one) == nil {
			all = append(all, one)
		}
	}
	return all
}

func TestTheMoveKeepsEverything(t *testing.T) {
	r := lived(t)
	r.everything("beam", "before")
	was := map[string]map[string]string{}
	for _, f := range []string{"config", "state", "cache"} {
		was[f] = r.sums(f + "/beam")
	}
	cast := r.sums("state/cast")
	r.upgrade()
	r.everything("rimokon", "upgraded")
	r.everything("beam", "upgraded")
	r.ok("rimokon", "settings", "move")
	for f, sums := range was {
		r.same("moved "+f, sums, r.sums(f+"/rimokon"))
		if to, err := os.Readlink(r.Path(f, "beam")); err != nil || to != "rimokon" {
			t.Errorf("%s/beam: %q, %v", f, to, err)
		}
	}
	r.same("the caster's", cast, r.sums("state/cast"))
	r.everything("rimokon", "moved")
	r.everything("beam", "moved")
	// The queue is there to be played from
	r.ok("rimokon", "cast", "resume")
	r.playing("the saved queue")
	r.ok("rimokon", "cast", "quit")
}

func TestGoingBack(t *testing.T) {
	for _, moved := range []bool{false, true} {
		t.Run(fmt.Sprintf("moved %t", moved), func(t *testing.T) {
			r := lived(t)
			r.upgrade()
			r.everything("rimokon", "upgraded")
			if moved {
				r.ok("rimokon", "settings", "move")
			}
			// Used for a while: what it writes, the old one has to read
			r.ok("rimokon", "use", "bed")
			r.ok("rimokon", "use", "living")
			r.write("config/beam/scenes/loud", "vol 30\n")
			r.ok("rimokon", "cast", "play", r.Path(second))
			r.playing("the second film")
			r.ok("rimokon", "cast", "seek", "10:00")
			r.Until("the jump", func() bool { return r.at() >= 600 })
			r.saved(second, 595)
			r.ok("rimokon", "cast", "quit")
			was := r.sums("config/beam")
			r.goBack()
			r.everything("beam", "gone back")
			r.same("gone back", was, r.sums("config/beam"))
			contains(t, r.ok("beam", "scenes"), "loud")
			for _, v := range r.videos() {
				if at, _ := v["position"].(float64); strings.HasSuffix(fmt.Sprint(v["path"]), "/second.mp4") && at < 595 {
					t.Errorf("the place saved by the new one: %v", v)
				}
			}
			// The old one writes, then upgraded again
			r.ok("beam", "use", "bed")
			r.upgrade()
			if got := r.ok("rimokon", "tv", "host"); got != "127.0.0.3\n" {
				t.Errorf("what the old one chose: %q", got)
			}
			for _, f := range []string{"config", "state", "cache"} {
				st, err := os.Lstat(r.Path(f, "beam"))
				must(t, err)
				if link := st.Mode()&fs.ModeSymlink != 0; link != moved {
					t.Errorf("%s/beam is a link: %t", f, link)
				}
			}
			r.notAskedAgain()
		})
	}
}

// ---------- dotfiles ----------

// dotfiles moves what's named into a folder of the person's own, and links it back.
func (p *place) dotfiles(names ...string) {
	p.t.Helper()
	for _, name := range names {
		to := p.Path("dotfiles", name)
		must(p.t, os.MkdirAll(filepath.Dir(to), 0o700))
		must(p.t, os.Rename(p.Path(name), to))
		must(p.t, os.Symlink(to, p.Path(name)))
	}
}

func TestDotfiles(t *testing.T) {
	for _, c := range []struct {
		name   string
		links  []string
		locked bool // read-only, as home-manager's store is
		stays  bool // the settings folder isn't moved
	}{
		{"the folder is a link (stow, folded)", []string{"config/beam"}, false, true},
		{"the config is a link (home-manager)", []string{"config/beam/config.toml"}, true, true},
		{"the config and a scene are links (stow)", []string{"config/beam/config.toml", "config/beam/scenes/quiet"}, false, true},
		{"all of ~/.config is a link", []string{"config"}, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := lived(t)
			r.dotfiles(c.links...)
			if c.locked {
				for _, l := range c.links {
					must(t, os.Chmod(r.Path("dotfiles", l), 0o400))
				}
			}
			before := r.Run("beam", "use", "bed")
			r.Run("beam", "use", "living")
			r.everything("beam", "before")
			was := r.sums("config/beam")
			r.upgrade()
			after := r.Run("rimokon", "use", "bed")
			r.Run("rimokon", "use", "living")
			if before.Code != after.Code || before.Out != after.Out {
				t.Errorf("use: before %+v\nafter %+v", before, after)
			}
			r.everything("rimokon", "upgraded")
			m := r.Run("rimokon", "settings", "move")
			t.Logf("settings move: exit %d\n%s%s", m.Code, m.Out, m.Err)
			_, err := os.Lstat(r.Path("config/rimokon"))
			if stayed := err != nil; stayed != c.stays {
				t.Errorf("the settings folder stayed: %t", stayed)
			}
			for _, l := range c.links {
				if to, err := os.Readlink(r.Path(l)); err != nil || to != r.Path("dotfiles", l) {
					t.Errorf("%s: %q, %v", l, to, err)
				}
			}
			r.same("moved", was, r.sums("config/beam"))
			r.everything("rimokon", "moved")
			r.everything("beam", "moved")
			r.goBack()
			r.everything("beam", "gone back")
		})
	}
}

// ---------- where the folders are ----------

// With no XDG variables they're in the home; with one folder for all, there's one.
func TestWhereTheFoldersAre(t *testing.T) {
	for _, c := range []struct {
		name string
		env  func(r *room)
		dirs []string
	}{
		{"no XDG variables", func(r *room) {
			for from, to := range map[string]string{"config": ".config", "state": ".local/state", "cache": ".cache"} {
				must(r.t, os.MkdirAll(filepath.Dir(r.Path(to)), 0o700))
				must(r.t, os.Rename(r.Path(from), r.Path(to)))
			}
			r.withoutXDG()
		}, []string{".config", ".local/state", ".cache"}},
		{"only the settings elsewhere, by a path with a / at its end", func(r *room) {
			must(r.t, os.MkdirAll(r.Path("my own"), 0o700))
			must(r.t, os.Rename(r.Path("config"), r.Path("my own/config")))
			r.Home = r.With("XDG_CONFIG_HOME=" + r.Path("my own/config") + "/")
		}, []string{"my own/config", "state", "cache"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := lived(t)
			c.env(r)
			r.everything("beam", "before")
			r.upgrade()
			r.everything("beam", "upgraded")
			r.ok("rimokon", "settings", "move")
			for _, d := range c.dirs {
				if to, err := os.Readlink(r.Path(d, "beam")); err != nil || to != "rimokon" {
					t.Errorf("%s/beam: %q, %v", d, to, err)
				}
			}
			r.everything("rimokon", "moved")
			r.goBack()
			r.everything("beam", "gone back")
			for _, d := range []string{"config", "state", "cache", ".config", ".cache", ".local/state"} {
				if _, err := os.Lstat(r.Path(d, "beam")); err == nil && !strings.Contains(strings.Join(c.dirs, " ")+" ", d+" ") {
					t.Errorf("%s/beam was made", d)
				}
			}
		})
	}
}

// Old commands that were started before the upgrade, or by something that still has the old
// program, change the settings while they're moved: nothing is lost, and no folder is made again.
func TestOldCommandsDuringTheMove(t *testing.T) {
	r := lived(t)
	r.upgrade()
	must(t, os.Mkdir(r.Path("install/was"), 0o700))
	must(t, os.Link(r.Path("install/old"), r.Path("install/was/beam")))
	r.Stub("old", `exec "$HOME/install/was/beam" "$@"`)
	keys := r.sums("config/beam/keys")
	var running []*contract.Process
	for i := range 16 {
		if i == 8 {
			running = append(running, r.Program("rimokon", "settings", "move"))
		}
		running = append(running, r.Program([]string{"old", "rimokon"}[i%4/2], "use", []string{"living", "bed"}[i%2]))
	}
	for _, p := range running {
		if res := p.Wait(); res.Code != 0 {
			t.Errorf("%+v", res)
		}
	}
	for _, f := range []string{"config", "state", "cache"} {
		if to, err := os.Readlink(r.Path(f, "beam")); err != nil || to != "rimokon" {
			t.Errorf("%s/beam: %q, %v", f, to, err)
		}
	}
	r.same("the keys", keys, r.sums("config/rimokon/keys"))
	r.ok("old", "use", "living")
	r.everything("rimokon", "moved")
	r.everything("old", "moved")
}

// The old program's cast service, idle since a film earlier, makes way at once: it would have stayed
// for an hour.
func TestAnIdleOldServiceMakesWay(t *testing.T) {
	r := living(t)
	r.startFilm()
	r.ok("beam", "cast", "stop")
	r.upgrade()
	r.ok("rimokon", "settings", "move")
}

// window is the remote's, open: it runs "cast watch" again 2 s after it has ended (Service.qml),
// which starts the service again. seen is what it was told, and when that ended.
func (r *room) window() (seen func() string) {
	r.t.Helper()
	w := r.Script("while [ ! -e closed ]; do cast watch >>seen; echo ended >>seen; sleep 2; done")
	r.t.Cleanup(func() {
		r.write("closed", "")
		r.Run("rimokon", "cast", "quit")
		w.Wait()
	})
	seen = func() string { b, _ := os.ReadFile(r.Path("seen")); return string(b) }
	r.Until("the window to have the state", func() bool { return strings.Contains(seen(), `"state"`) })
	return seen
}

// The window was open before the upgrade, so the service may be the old program's still. The move
// ends it; the window goes on by itself, and shows the next film.
func TestTheMoveWithTheRemoteOpen(t *testing.T) {
	r := living(t)
	seen := r.window()
	r.upgrade()
	r.ok("rimokon", "settings", "move")
	r.Until("the window to have the state again", func() bool {
		_, after, _ := strings.Cut(seen(), "ended\n") // nothing, until the first watch has ended
		return strings.Contains(after, `"state"`)
	})
	r.startFilm()
	r.Until("the window to show the film", func() bool { return strings.Contains(seen(), `"playing"`) })
	for _, f := range []string{"config", "state", "cache"} {
		if to, err := os.Readlink(r.Path(f, "beam")); err != nil || to != "rimokon" {
			t.Errorf("%s/beam: %q, %v", f, to, err)
		}
	}
	r.notAskedAgain()
}

// With a film on, or paused, it's refused and the film goes on. What the refusal says is enough,
// though the window starts another service before the move is typed again.
func TestTheMoveWithAFilmOnAndTheRemoteOpen(t *testing.T) {
	r := living(t)
	r.startFilm()
	r.window()
	r.upgrade()
	refused := func(state string) {
		t.Helper()
		m := r.Run("rimokon", "settings", "move")
		if m.Code != 1 || m.Out != "" {
			t.Errorf("settings move, %s: %+v", state, m)
		}
		contains(t, m.Err, "playing or paused", "rimokon cast quit")
		if got := r.state().DLNA.State; got != state {
			t.Errorf("the film: %s, was %s", got, state)
		}
	}
	refused("PLAYING")
	r.ok("rimokon", "cast", "pause")
	r.Until("the pause", func() bool { return r.state().DLNA.State == "PAUSED_PLAYBACK" })
	refused("PAUSED_PLAYBACK")
	r.ok("rimokon", "cast", "quit")
	pause(4 * time.Second) // to type the next one
	r.ok("rimokon", "settings", "move")
}
